package migrate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/profiles"
)

func newTestKeypair(t *testing.T, id string, useSeed bool) (ed25519.PublicKey, ed25519.PrivateKey, LegacyKeypair) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	rawPriv := []byte(priv)
	if useSeed {
		rawPriv = priv.Seed()
	}
	sum := sha256.Sum256(pub)
	kp := LegacyKeypair{
		ID:          id,
		Name:        "Key " + id,
		PublicKey:   base64.StdEncoding.EncodeToString(pub),
		PrivateKey:  base64.StdEncoding.EncodeToString(rawPriv),
		Fingerprint: hex.EncodeToString(sum[:]),
	}
	return pub, priv, kp
}

func writePrivateExport(t *testing.T, dir, name string, payload any) string {
	t.Helper()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	b, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func snapshotDirBytes(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	snap := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			t.Fatalf("unexpected temp/sub directory in %s: %s", dir, e.Name())
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		snap[e.Name()] = b
	}
	return snap
}

func TestMigrateHappyPathAndSignatures(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := filepath.Join(t.TempDir(), "profiles")

	pubA, privA, kpA := newTestKeypair(t, "prod-a", false)
	pubB, privB, kpB := newTestKeypair(t, "prod-b-key", true) // 32-byte seed form

	const bearerSecret = "snt_live_super_secret_bearer_token_987654321"
	pinHexA := strings.Repeat("ab", 32)
	pinHexB := strings.Repeat("cd", 32)

	exp := LegacyExport{
		Version: "1",
		Instances: []LegacyInstance{
			{
				ID:        "prod-a",
				Name:      "Primary Control",
				Addr:      "https://control-a.example.invalid:8443",
				Project:   "crm",
				Transport: "server",
			},
		},
		Runtimes: []LegacyInstance{
			{
				ID:          "prod-b",
				Name:        "Secondary Runtime",
				Addr:        "https://control-b.example.invalid",
				Project:     "billing",
				Transport:   "server",
				BearerToken: bearerSecret,
				KeypairID:   "prod-b-key",
			},
		},
		Keypairs: []LegacyKeypair{kpA, kpB},
		CertPins: []LegacyCertPin{
			{HarnessAddr: "https://control-a.example.invalid:8443", Fingerprint: "sha256:" + pinHexA},
			{HarnessAddr: "https://control-b.example.invalid", Fingerprint: pinHexB, ProfileID: "prod-b"},
		},
	}

	exportFile := writePrivateExport(t, srcDir, "sentinel-dash-export.json", exp)

	// Dry-run must validate cleanly without creating dstDir.
	dryRes, err := Migrate(Options{From: exportFile, To: dstDir, DryRun: true})
	if err != nil {
		t.Fatalf("dry-run failed: %v", err)
	}
	if !dryRes.DryRun || len(dryRes.MigratedProfiles) != 2 || len(dryRes.MigratedPins) != 2 {
		t.Fatalf("unexpected dry-run result: %+v", dryRes)
	}
	if _, err := os.Stat(dstDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run must not create destination directory, stat err=%v", err)
	}

	// Real migration.
	res, err := Migrate(Options{From: exportFile, To: dstDir})
	if err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	if res.DryRun || len(res.MigratedProfiles) != 2 || len(res.MigratedPins) != 2 {
		t.Fatalf("unexpected result: %+v", res)
	}

	// Zero secret leakage in Result JSON.
	rawRes, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{bearerSecret, kpA.PrivateKey, kpB.PrivateKey} {
		if strings.Contains(string(rawRes), secret) {
			t.Fatalf("secret leaked into Result JSON")
		}
	}

	// Verify 0700 directory and 0600 file permissions and zero temp leftovers.
	di, err := os.Stat(dstDir)
	if err != nil || di.Mode().Perm() != 0700 {
		t.Fatalf("expected 0700 destination dir, got mode=%v err=%v", di.Mode(), err)
	}
	entries, err := os.ReadDir(dstDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			t.Fatalf("unexpected leftover entry in destination: %s", e.Name())
		}
		fi, err := os.Stat(filepath.Join(dstDir, e.Name()))
		if err != nil || fi.Mode().Perm() != 0600 {
			t.Fatalf("expected 0600 file %s, got mode=%v err=%v", e.Name(), fi.Mode(), err)
		}
	}

	// Load migrated profiles via internal/profiles and prove identical Ed25519 signatures.
	store := profiles.Store{Path: dstDir}
	payload := []byte("sentinel-request-v2:parity-payload")

	metaA, credA, err := LoadMigratedCredential(store, "prod-a")
	if err != nil || metaA.Endpoint != "https://control-a.example.invalid:8443" {
		t.Fatalf("load prod-a: meta=%+v err=%v", metaA, err)
	}
	origSigA, err := auth.Sign(privA, payload)
	if err != nil {
		t.Fatal(err)
	}
	migSigA, err := auth.Sign(credA.PrivateKey, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origSigA, migSigA) || !auth.Verify(pubA, payload, migSigA) {
		t.Fatal("migrated Ed25519 key for prod-a did not produce identical signature")
	}

	metaB, credB, err := LoadMigratedCredential(store, "prod-b")
	if err != nil || metaB.Endpoint != "https://control-b.example.invalid" || credB.BearerToken != bearerSecret {
		t.Fatalf("load prod-b: meta=%+v err=%v", metaB, err)
	}
	origSigB, err := auth.Sign(privB, payload)
	if err != nil {
		t.Fatal(err)
	}
	migSigB, err := auth.Sign(credB.PrivateKey, payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(origSigB, migSigB) || !auth.Verify(pubB, payload, migSigB) {
		t.Fatal("migrated Ed25519 seed key for prod-b did not produce identical signature")
	}

	// Verify migrated cert pins via profiles.PinStore.
	pinA, err := (profiles.PinStore{
		Path: dstDir,
		Target: model.Provenance{
			SourceKind: model.SourceLive,
			ProfileID:  "prod-a",
			InstanceID: "https://control-a.example.invalid:8443",
			Generation: 1,
		},
	}).Get()
	if err != nil || pinA != pinHexA {
		t.Fatalf("pinA=%q err=%v", pinA, err)
	}
	pinB, err := (profiles.PinStore{
		Path: dstDir,
		Target: model.Provenance{
			SourceKind: model.SourceLive,
			ProfileID:  "prod-b",
			InstanceID: "https://control-b.example.invalid",
			Generation: 1,
		},
	}).Get()
	if err != nil || pinB != pinHexB {
		t.Fatalf("pinB=%q err=%v", pinB, err)
	}
}

func TestMigrateDirectoryExportWithPerProfileKeys(t *testing.T) {
	exportDir := filepath.Join(t.TempDir(), "legacy-export")
	if err := os.MkdirAll(filepath.Join(exportDir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(exportDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(exportDir, "keys"), 0700); err != nil {
		t.Fatal(err)
	}

	_, priv, kp := newTestKeypair(t, "dir-prof", false)
	writePrivateExport(t, exportDir, "profiles.json", LegacyExport{
		Instances: []LegacyInstance{{
			ID:        "dir-prof",
			Addr:      "https://dir.example.invalid",
			Transport: "server",
		}},
	})
	writePrivateExport(t, filepath.Join(exportDir, "keys"), "dir-prof.json", kp)

	dstDir := filepath.Join(t.TempDir(), "dst")
	res, err := Migrate(Options{From: exportDir, To: dstDir})
	if err != nil || len(res.MigratedProfiles) != 1 {
		t.Fatalf("directory migrate failed: res=%+v err=%v", res, err)
	}
	_, cred, err := LoadMigratedCredential(profiles.Store{Path: dstDir}, "dir-prof")
	if err != nil || !bytes.Equal(cred.PrivateKey, priv) {
		t.Fatalf("expected migrated key from keys/ subdir, err=%v", err)
	}
}

func TestKnownBadAtomicRollbackOnCorruptBatch(t *testing.T) {
	dstDir := filepath.Join(t.TempDir(), "profiles")
	store := profiles.Store{Path: dstDir}
	if err := store.Save(profiles.Metadata{ID: "existing", Endpoint: "https://existing.example.invalid"}, []byte(`{"existing":true}`)); err != nil {
		t.Fatal(err)
	}
	before := snapshotDirBytes(t, dstDir)

	// Case 1: Malformed/truncated JSON export.
	srcDir := t.TempDir()
	if err := os.Chmod(srcDir, 0700); err != nil {
		t.Fatal(err)
	}
	truncated := filepath.Join(srcDir, "truncated.json")
	if err := os.WriteFile(truncated, []byte(`{"instances":[{"id":"p1","addr":"https://a.example.invalid"`), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: truncated, To: dstDir}); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("expected ErrInvalidProfile for truncated JSON, got %v", err)
	}
	afterTrunc := snapshotDirBytes(t, dstDir)
	if !equalSnapshots(before, afterTrunc) {
		t.Fatal("destination mutated after truncated JSON failure")
	}

	// Case 2: Valid batch #1 + mismatched Ed25519 keypair in batch #2.
	_, _, kpGood := newTestKeypair(t, "good-1", false)
	_, _, kpBad := newTestKeypair(t, "bad-2", false)
	_, _, kpOther := newTestKeypair(t, "other", false)
	kpBad.PublicKey = kpOther.PublicKey // mismatched pubkey vs private key

	badBatch := writePrivateExport(t, srcDir, "bad-batch.json", LegacyExport{
		Instances: []LegacyInstance{
			{ID: "good-1", Addr: "https://good.example.invalid", Transport: "server"},
			{ID: "bad-2", Addr: "https://bad.example.invalid", Transport: "server"},
		},
		Keypairs: []LegacyKeypair{kpGood, kpBad},
	})
	if _, err := Migrate(Options{From: badBatch, To: dstDir}); !errors.Is(err, ErrInvalidKeypair) {
		t.Fatalf("expected ErrInvalidKeypair for mismatched batch #2, got %v", err)
	}
	afterBad := snapshotDirBytes(t, dstDir)
	if !equalSnapshots(before, afterBad) {
		t.Fatal("destination mutated after mismatched keypair in batch #2")
	}
}

func TestKnownBadSQLiteRejected(t *testing.T) {
	srcDir := t.TempDir()
	if err := os.Chmod(srcDir, 0700); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(t.TempDir(), "profiles")

	// Direct .db file.
	dbPath := filepath.Join(srcDir, "sentinel-dash.db")
	if err := os.WriteFile(dbPath, append([]byte("SQLite format 3\x00"), make([]byte, 64)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: dbPath, To: dstDir}); !errors.Is(err, ErrSQLiteUnsupported) {
		t.Fatalf("expected ErrSQLiteUnsupported for .db, got %v", err)
	}

	// SQLite bytes disguised with .json extension.
	disguised := filepath.Join(srcDir, "export.json")
	if err := os.WriteFile(disguised, append([]byte("SQLite format 3\x00"), make([]byte, 64)...), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: disguised, To: dstDir}); !errors.Is(err, ErrSQLiteUnsupported) {
		t.Fatalf("expected ErrSQLiteUnsupported for disguised SQLite file, got %v", err)
	}

	// Directory containing a .sqlite file alongside profiles.json.
	dirSrc := filepath.Join(t.TempDir(), "dir-with-db")
	if err := os.MkdirAll(dirSrc, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dirSrc, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dirSrc, "state.sqlite"), []byte("SQLite format 3\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: dirSrc, To: dstDir}); !errors.Is(err, ErrSQLiteUnsupported) {
		t.Fatalf("expected ErrSQLiteUnsupported for dir containing .sqlite, got %v", err)
	}
}

func TestKnownBadInsecurePermissionsAndSymlink(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := filepath.Join(t.TempDir(), "profiles")
	_, _, kp := newTestKeypair(t, "perm-test", false)

	exportFile := writePrivateExport(t, srcDir, "export.json", LegacyExport{
		Instances: []LegacyInstance{{ID: "perm-test", Addr: "https://perm.example.invalid", Transport: "server"}},
		Keypairs:  []LegacyKeypair{kp},
	})

	// World-readable 0644 must be rejected.
	if err := os.Chmod(exportFile, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: exportFile, To: dstDir}); !errors.Is(err, ErrInsecurePermissions) {
		t.Fatalf("expected ErrInsecurePermissions for 0644 file, got %v", err)
	}

	// Restore 0600 and test symlinked source file.
	if err := os.Chmod(exportFile, 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(srcDir, "link.json")
	if err := os.Symlink(exportFile, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(Options{From: link, To: dstDir}); !errors.Is(err, ErrInsecurePermissions) {
		t.Fatalf("expected ErrInsecurePermissions for symlinked file, got %v", err)
	}
}

func TestKnownBadPathTraversalProfileID(t *testing.T) {
	srcDir := t.TempDir()
	dstDir := filepath.Join(t.TempDir(), "profiles")
	exportFile := writePrivateExport(t, srcDir, "bad-id.json", LegacyExport{
		Instances: []LegacyInstance{{
			ID:          "../escape",
			Addr:        "https://escape.example.invalid",
			Transport:   "server",
			BearerToken: "token",
		}},
	})
	if _, err := Migrate(Options{From: exportFile, To: dstDir}); !errors.Is(err, ErrInvalidProfile) {
		t.Fatalf("expected ErrInvalidProfile for path traversal ID, got %v", err)
	}
}

func TestNoDatabaseImportsInMigrate(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob failed: %v", err)
	}
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			name := strings.ToLower(imp.Path.Value)
			if strings.Contains(name, "database/sql") || strings.Contains(name, "sqlite") {
				t.Fatalf("forbidden database import in %s: %s", path, name)
			}
		}
	}
}

func equalSnapshots(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		vb, ok := b[k]
		if !ok || !bytes.Equal(va, vb) {
			return false
		}
	}
	return true
}

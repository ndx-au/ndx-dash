package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/migrate"
	"github.com/ndx-au/ndx-dash/internal/profiles"
)

func TestMigrateCLI(t *testing.T) {
	srcDir := t.TempDir()
	if err := os.Chmod(srcDir, 0700); err != nil {
		t.Fatal(err)
	}
	dstDir := filepath.Join(t.TempDir(), "profiles")

	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv)
	const bearer = "cli_secret_bearer_token_do_not_leak"

	exp := migrate.LegacyExport{
		Instances: []migrate.LegacyInstance{{
			ID:          "cli-prof",
			Name:        "CLI Profile",
			Addr:        "https://cli.example.invalid",
			Transport:   "server",
			BearerToken: bearer,
		}},
		Keypairs: []migrate.LegacyKeypair{{
			ID:          "cli-prof",
			PublicKey:   base64.StdEncoding.EncodeToString(pub),
			PrivateKey:  privB64,
			Fingerprint: hex.EncodeToString(sum[:]),
		}},
		CertPins: []migrate.LegacyCertPin{{
			HarnessAddr: "https://cli.example.invalid",
			Fingerprint: strings.Repeat("ef", 32),
		}},
	}
	raw, _ := json.Marshal(exp)
	srcFile := filepath.Join(srcDir, "export.json")
	if err := os.WriteFile(srcFile, raw, 0600); err != nil {
		t.Fatal(err)
	}

	// Dry-run JSON output.
	var dryOut bytes.Buffer
	if err := runMigrate([]string{"--from-sentinel-dash", srcFile, "--to", dstDir, "--dry-run", "--json"}, &dryOut); err != nil {
		t.Fatalf("dry-run CLI failed: %v", err)
	}
	if strings.Contains(dryOut.String(), bearer) || strings.Contains(dryOut.String(), privB64) {
		t.Fatal("secret leaked in dry-run JSON output")
	}
	var dryRes migrate.Result
	if err := json.Unmarshal(dryOut.Bytes(), &dryRes); err != nil || !dryRes.DryRun || len(dryRes.MigratedProfiles) != 1 {
		t.Fatalf("bad dry-run JSON: %s (err=%v)", dryOut.String(), err)
	}
	if _, err := os.Stat(dstDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry-run wrote to destination")
	}

	// Real run text output.
	var textOut bytes.Buffer
	if err := runMigrate([]string{"--from-sentinel-dash", srcFile, "--to", dstDir}, &textOut); err != nil {
		t.Fatalf("migrate CLI failed: %v", err)
	}
	if strings.Contains(textOut.String(), bearer) || strings.Contains(textOut.String(), privB64) {
		t.Fatal("secret leaked in text output")
	}
	if !strings.Contains(textOut.String(), "cli-prof") || !strings.Contains(textOut.String(), "migrated") {
		t.Fatalf("unexpected text output: %s", textOut.String())
	}

	// Confirm profile persisted and readable.
	meta, cred, err := migrate.LoadMigratedCredential(profiles.Store{Path: dstDir}, "cli-prof")
	if err != nil || meta.ID != "cli-prof" || !bytes.Equal(cred.PrivateKey, priv) {
		t.Fatalf("persisted profile check failed: meta=%+v err=%v", meta, err)
	}

	// SQLite file rejected via CLI.
	dbFile := filepath.Join(srcDir, "legacy.db")
	if err := os.WriteFile(dbFile, []byte("SQLite format 3\x00"), 0600); err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	if err := runMigrate([]string{"--from-sentinel-dash", dbFile, "--to", dstDir}, &errOut); !errors.Is(err, migrate.ErrSQLiteUnsupported) {
		t.Fatalf("expected ErrSQLiteUnsupported from CLI, got %v", err)
	}
}

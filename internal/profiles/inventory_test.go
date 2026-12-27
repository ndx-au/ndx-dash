package profiles

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestInventoryStoreRoundTripAndPermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inventory")
	store := InventoryStore{Path: dir}

	p1 := ConnectionProfile{
		ID:              "srv-syd-1",
		WorkspaceID:     "ws-live",
		TargetID:        "target-syd-1",
		Alias:           "Sydney Server",
		Kind:            "sentinel_server",
		Transport:       "http",
		Endpoint:        "https://srv1.example:8443",
		Authority:       "srv1.example:8443",
		PermittedCaps:   []string{"sentinel.catalog.read", "sentinel.execution.history"},
		IntervalSeconds: 15,
		Site:            "syd",
		Tags:            []string{"prod", "tier1"},
		Enabled:         true,
	}
	p2 := ConnectionProfile{
		ID:              "comp-local",
		WorkspaceID:     "ws-live",
		TargetID:        "target-local",
		Alias:           "Local Companion",
		Kind:            "sentinel_companion",
		Transport:       "unix",
		Socket:          "/var/run/sentinel/operator.sock",
		Authority:       "local-companion",
		IntervalSeconds: 5,
		Enabled:         true,
	}

	must(t, store.Save(p1, []byte("secret-srv-1")))
	must(t, store.SaveWithoutCredential(p2))

	// Check strict 0700 directory and 0600 file permissions.
	info, err := os.Stat(dir)
	must(t, err)
	if info.Mode().Perm() != 0700 {
		t.Fatalf("inventory dir mode = %o, want 0700", info.Mode().Perm())
	}
	for _, name := range []string{invName(p1.ID, "json"), invName(p1.ID, "credential"), invName(p2.ID, "json"), inventoryIndexFile} {
		fi, err := os.Stat(filepath.Join(dir, name))
		must(t, err)
		if fi.Mode().Perm() != 0600 {
			t.Fatalf("%s mode = %o, want 0600", name, fi.Mode().Perm())
		}
	}

	got1, sec1, err := store.Load(p1.ID)
	must(t, err)
	if !reflect.DeepEqual(got1, p1) || string(sec1) != "secret-srv-1" {
		t.Fatalf("loaded p1 mismatch: %+v, %q", got1, string(sec1))
	}

	got2, sec2, err := store.Load(p2.ID)
	must(t, err)
	if !reflect.DeepEqual(got2, p2) || len(sec2) != 0 {
		t.Fatalf("loaded p2 mismatch: %+v, %q", got2, string(sec2))
	}

	list, err := store.List()
	must(t, err)
	if len(list) != 2 || list[0].ID != "comp-local" || list[1].ID != "srv-syd-1" {
		t.Fatalf("unexpected sorted List(): %+v", list)
	}

	// Attempting to overwrite a credentialed profile via SaveWithoutCredential must fail closed.
	if err := store.SaveWithoutCredential(p1); err == nil {
		t.Fatal("expected SaveWithoutCredential to reject stripping existing credential")
	}

	// Delete removes profile cleanly.
	must(t, store.Delete(p1.ID))
	if _, _, err := store.Load(p1.ID); err == nil {
		t.Fatal("expected Load after Delete to fail")
	}
	list, err = store.List()
	must(t, err)
	if len(list) != 1 || list[0].ID != p2.ID {
		t.Fatalf("unexpected List() after Delete: %+v", list)
	}
}

func TestInventoryStoreRejectsRelocatedCredentialBinding(t *testing.T) {
	base := ConnectionProfile{
		ID:              "srv-a",
		WorkspaceID:     "ws-live",
		TargetID:        "target-a",
		Kind:            "sentinel_server",
		Transport:       "http",
		Endpoint:        "https://a.example:8443",
		Socket:          "/run/a.sock",
		Authority:       "a.example:8443",
		IntervalSeconds: 10,
		Enabled:         true,
	}

	mutations := []struct {
		name   string
		mutate func(*ConnectionProfile)
	}{
		{"endpoint", func(p *ConnectionProfile) { p.Endpoint = "https://evil.example:8443" }},
		{"authority", func(p *ConnectionProfile) { p.Authority = "evil.example:8443" }},
		{"socket", func(p *ConnectionProfile) { p.Socket = "/run/evil.sock" }},
		{"kind", func(p *ConnectionProfile) { p.Kind = "directory" }},
		{"transport", func(p *ConnectionProfile) { p.Transport = "mesh" }},
		{"id", func(p *ConnectionProfile) { p.ID = "srv-b" }},
	}

	for _, tc := range mutations {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "inv")
			store := InventoryStore{Path: dir}
			must(t, store.Save(base, []byte("secret-a")))

			// Tamper with stored profile metadata without re-binding credential.
			tampered := base
			tc.mutate(&tampered)
			raw, err := json.Marshal(storedProfileFile{Profile: tampered, HasCredential: true})
			must(t, err)
			profPath := filepath.Join(dir, invName(base.ID, "json"))
			must(t, os.WriteFile(profPath, raw, 0600))

			if _, _, err := store.Load(base.ID); err == nil {
				t.Fatalf("Load accepted credential relocated via %s mutation", tc.name)
			}
			if _, err := store.List(); err == nil {
				t.Fatalf("List accepted credential relocated via %s mutation", tc.name)
			}
		})
	}
}

func TestInventoryStoreRejectsSwappedCredentialsAndUnsafePermissions(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "inv")
	store := InventoryStore{Path: dir}

	pA := ConnectionProfile{ID: "a", Kind: "sentinel_server", Transport: "http", Endpoint: "https://a.example", Authority: "a.example", Enabled: true}
	pB := ConnectionProfile{ID: "b", Kind: "sentinel_server", Transport: "http", Endpoint: "https://b.example", Authority: "b.example", Enabled: true}
	must(t, store.Save(pA, []byte("cred-a")))
	must(t, store.Save(pB, []byte("cred-b")))

	// Swap credential files on disk.
	must(t, os.Rename(filepath.Join(dir, invName("a", "credential")), filepath.Join(dir, invName("b", "credential"))))
	if _, _, err := store.Load("b"); err == nil {
		t.Fatal("accepted swapped credential file")
	}

	// Restore valid state for permission & symlink checks.
	must(t, store.Save(pA, []byte("cred-a")))
	must(t, os.Chmod(filepath.Join(dir, invName("a", "credential")), 0644))
	if _, _, err := store.Load("a"); err == nil {
		t.Fatal("accepted world-readable credential file")
	}
	must(t, os.Chmod(filepath.Join(dir, invName("a", "credential")), 0600))
	must(t, os.Chmod(dir, 0755))
	if _, _, err := store.Load("a"); err == nil {
		t.Fatal("accepted world-readable inventory dir")
	}
	must(t, os.Chmod(dir, 0700))

	link := filepath.Join(t.TempDir(), "symlink-inv")
	must(t, os.Symlink(dir, link))
	if _, _, err := (InventoryStore{Path: link}).Load("a"); err == nil {
		t.Fatal("accepted symlinked inventory directory")
	}
}

func TestMigrateLegacyDeterministicAndRejectsCrossEndpointMismatch(t *testing.T) {
	root := t.TempDir()
	legacy := Store{Path: filepath.Join(root, "legacy")}
	inv := InventoryStore{Path: filepath.Join(root, "inventory")}

	must(t, legacy.Save(Metadata{ID: "prod-1", Endpoint: "https://Sentinel.Example:8443/v2"}, []byte("ed25519-key-1")))
	must(t, legacy.Save(Metadata{ID: "prod-2", Endpoint: "https://other.example:8443"}, []byte("ed25519-key-2")))

	// Deterministic migration succeeds.
	migrated, err := inv.MigrateLegacy(legacy, "prod-1", "sentinel_server", "http")
	must(t, err)
	if migrated.ID != "prod-1" || migrated.TargetID != "prod-1" || migrated.Endpoint != "https://Sentinel.Example:8443/v2" || migrated.Authority != "sentinel.example:8443" {
		t.Fatalf("unexpected migrated profile: %+v", migrated)
	}
	loaded, secret, err := inv.Load("prod-1")
	must(t, err)
	if !reflect.DeepEqual(loaded, migrated) || string(secret) != "ed25519-key-1" {
		t.Fatalf("migrated load mismatch: %+v, %q", loaded, string(secret))
	}

	// Idempotent re-migration with identical binding and secret succeeds.
	again, err := inv.MigrateLegacy(legacy, "prod-1", "sentinel_server", "http")
	must(t, err)
	if !reflect.DeepEqual(again, migrated) {
		t.Fatalf("re-migration not deterministic: %+v vs %+v", again, migrated)
	}

	// Conflicting re-migration (different transport or kind) must fail closed without overwriting.
	if _, err := inv.MigrateLegacy(legacy, "prod-1", "sentinel_server", "mesh"); err == nil {
		t.Fatal("expected conflicting transport re-migration to fail closed")
	}
	stillLoaded, stillSec, err := inv.Load("prod-1")
	must(t, err)
	if !reflect.DeepEqual(stillLoaded, migrated) || string(stillSec) != "ed25519-key-1" {
		t.Fatal("failed re-migration corrupted existing destination profile")
	}

	// Known-bad control: cross-endpoint credential swap in legacy store fails closed.
	must(t, os.Rename(
		filepath.Join(legacy.Path, name("prod-1", "credential")),
		filepath.Join(legacy.Path, name("prod-2", "credential")),
	))
	if _, err := inv.MigrateLegacy(legacy, "prod-2", "sentinel_server", "http"); err == nil {
		t.Fatal("expected MigrateLegacy to reject cross-endpoint credential mismatch")
	}
	if _, _, err := inv.Load("prod-2"); err == nil {
		t.Fatal("failed migration should not have written prod-2 to inventory")
	}

	// Known-bad control: destination already holds same ID bound to a different endpoint.
	must(t, legacy.Save(Metadata{ID: "prod-3", Endpoint: "https://new.example"}, []byte("key-3")))
	must(t, inv.Save(ConnectionProfile{
		ID: "prod-3", Kind: "sentinel_server", Transport: "http",
		Endpoint: "https://old.example", Authority: "old.example", Enabled: true,
	}, []byte("key-3")))
	if _, err := inv.MigrateLegacy(legacy, "prod-3", "sentinel_server", "http"); err == nil {
		t.Fatal("expected MigrateLegacy to reject destination cross-endpoint conflict")
	}
}

func TestInventoryStoreConcurrentAccess(t *testing.T) {
	store := InventoryStore{Path: filepath.Join(t.TempDir(), "inv-race")}
	base := ConnectionProfile{
		ID: "concurrent-1", Kind: "sentinel_server", Transport: "http",
		Endpoint: "https://race.example", Authority: "race.example", Enabled: true,
	}
	must(t, store.Save(base, []byte("secret-race")))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := store.Save(base, []byte("secret-race")); err != nil {
					t.Errorf("Save failed: %v", err)
					return
				}
				p, sec, err := store.Load(base.ID)
				if err != nil {
					t.Errorf("Load failed: %v", err)
					return
				}
				if p.Endpoint != base.Endpoint || string(sec) != "secret-race" {
					t.Errorf("unexpected load: %+v %q", p, string(sec))
					return
				}
			}
		}()
	}
	wg.Wait()
}

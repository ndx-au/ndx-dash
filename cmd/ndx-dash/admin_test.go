package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/admin"
	"github.com/ndx-au/ndx-dash/internal/model"
)

func TestAdminCLI(t *testing.T) {
	adminPub, adminPriv, adminSPKI := func() (ed25519.PublicKey, ed25519.PrivateKey, string) {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		d, err := admin.SPKIDigest(pub)
		if err != nil {
			t.Fatal(err)
		}
		return pub, priv, d
	}()
	obsPub, obsPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	observerSPKI, err := admin.SPKIDigest(obsPub)
	if err != nil {
		t.Fatal(err)
	}

	prov := model.Provenance{SourceKind: model.SourceLive, ProfileID: "mesh-1", InstanceID: "dir-1", Generation: 1}
	cred, err := admin.NewAdminCredential("cli-admin", admin.RoleAdmin, prov, adminPriv)
	if err != nil {
		t.Fatal(err)
	}
	obsCred, err := admin.NewAdminCredential("cli-obs", admin.RoleObserver, prov, obsPriv)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "creds", "admin.json")
	obsKeyPath := filepath.Join(dir, "creds", "observer.json")
	if err := admin.SaveCredential(keyPath, cred); err != nil {
		t.Fatal(err)
	}
	if err := admin.SaveCredential(obsKeyPath, obsCred); err != nil {
		t.Fatal(err)
	}

	verifier := admin.NewRequestVerifier(5 * time.Minute)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if r.Header.Get(admin.HeaderAdminSPKI) != adminSPKI {
			http.Error(w, "forbidden", 403)
			return
		}
		signed, err := verifier.VerifyRequest(adminPub, body, r.Header.Get(admin.HeaderAdminSignature), r.Header.Get(admin.HeaderAdminNonce), r.Header.Get(admin.HeaderAdminTimestamp), time.Now().UTC())
		if err != nil {
			http.Error(w, err.Error(), 403)
			return
		}
		switch r.URL.Path {
		case "/v3/admin/publish":
			_ = json.NewEncoder(w).Encode(admin.AdminResponse{OK: true, Accepted: true, Action: "publish", Generation: 5})
		case "/v3/admin/revoke":
			var p struct {
				Tombstone admin.Tombstone `json:"tombstone"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(admin.AdminResponse{OK: true, Accepted: true, Action: "revoke", Generation: p.Tombstone.Generation, Tombstone: &p.Tombstone})
		case "/v3/admin/rollback":
			_ = json.NewEncoder(w).Encode(admin.AdminResponse{OK: true, Accepted: true, Action: "rollback", Generation: 7})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	// Refuses without --admin-mode
	var out bytes.Buffer
	if err := runAdmin(context.Background(), []string{"publish", "--admin-key", keyPath, "--observer-spki", observerSPKI, "--endpoint", ts.URL}, &out); err == nil {
		t.Fatal("expected refusal without --admin-mode")
	}

	// Refuses --demo
	if err := runAdmin(context.Background(), []string{"publish", "--admin-mode", "--demo", "--admin-key", keyPath, "--observer-spki", observerSPKI, "--endpoint", ts.URL}, &out); !errors.Is(err, admin.ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden, got %v", err)
	}

	// B01: Refuses malformed observer SPKI
	if err := runAdmin(context.Background(), []string{"publish", "--admin-mode", "--admin-key", keyPath, "--observer-spki", "short", "--endpoint", ts.URL}, &out); !errors.Is(err, admin.ErrInvalidObserverSPKI) {
		t.Fatalf("expected ErrInvalidObserverSPKI, got %v", err)
	}

	// Publish (--json) using --observer-key to derive SPKI
	envPath := filepath.Join(dir, "env.json")
	envBytes, _ := json.Marshal(admin.RecordEnvelope{
		NetworkID: "mesh-1", Generation: 5, PrevGeneration: 4, Payload: []byte(`{"ok":true}`), PreAuthSig: []byte("sig"),
	})
	if err := os.WriteFile(envPath, envBytes, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runAdmin(context.Background(), []string{
		"publish", "--admin-mode", "--admin-key", keyPath, "--observer-key", obsKeyPath,
		"--endpoint", ts.URL, "--envelope", envPath, "--current-gen", "4", "--json",
	}, &out); err != nil {
		t.Fatalf("publish CLI failed: %v", err)
	}
	var pubResp admin.AdminResponse
	if err := json.Unmarshal(out.Bytes(), &pubResp); err != nil || !pubResp.OK || pubResp.Generation != 5 {
		t.Fatalf("unexpected publish JSON: %s %v", out.String(), err)
	}

	// Revoke (human output) with --cluster
	confirm := admin.RevokeConfirmDigest("mesh-1", "laptop-1", 5)
	out.Reset()
	if err := runAdmin(context.Background(), []string{
		"revoke", "--admin-mode", "--admin-key", keyPath, "--observer-spki", observerSPKI,
		"--endpoint", ts.URL, "--cluster", "mesh-1", "--target", "laptop-1", "--current-gen", "5", "--confirm", confirm,
	}, &out); err != nil {
		t.Fatalf("revoke CLI failed: %v", err)
	}
	if !strings.Contains(out.String(), "admin revoke accepted") || !strings.Contains(out.String(), "verified generation 6") || !strings.Contains(out.String(), "laptop-1") {
		t.Fatalf("unexpected revoke output: %s", out.String())
	}

	// Rollback (human output)
	tomb := admin.Tombstone{TombstoneID: "tomb-1", Generation: 6, TargetID: "laptop-1", RevokedAt: time.Now().UTC()}
	curPath := filepath.Join(dir, "cur.json")
	rbPath := filepath.Join(dir, "rb.json")
	curBytes, _ := json.Marshal(admin.ClusterState{Generation: 6, Tombstones: []admin.Tombstone{tomb}})
	rbBytes, _ := json.Marshal(admin.ClusterState{Generation: 7, Tombstones: []admin.Tombstone{tomb}})
	_ = os.WriteFile(curPath, curBytes, 0600)
	_ = os.WriteFile(rbPath, rbBytes, 0600)

	out.Reset()
	if err := runAdmin(context.Background(), []string{
		"rollback", "--admin-mode", "--admin-key", keyPath, "--observer-spki", observerSPKI,
		"--endpoint", ts.URL, "--target-gen", "4", "--new-gen", "7",
		"--current-state", curPath, "--rollback-state", rbPath,
	}, &out); err != nil {
		t.Fatalf("rollback CLI failed: %v", err)
	}
	if !strings.Contains(out.String(), "admin rollback accepted") || !strings.Contains(out.String(), "verified generation 7") {
		t.Fatalf("unexpected rollback output: %s", out.String())
	}
}

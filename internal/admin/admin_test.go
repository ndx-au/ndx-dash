package admin

import (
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
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
)

func testKeypair(t *testing.T) (ed25519.PublicKey, ed25519.PrivateKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := SPKIDigest(pub)
	if err != nil {
		t.Fatal(err)
	}
	return pub, priv, digest
}

func testLiveProv() model.Provenance {
	return model.Provenance{
		SourceKind: model.SourceLive,
		ProfileID:  "prod-mesh",
		InstanceID: "dir-primary",
		Generation: 1,
	}
}

func TestCredentialStorageAndBoundary(t *testing.T) {
	_, adminPriv, adminSPKI := testKeypair(t)
	_, _, observerSPKI := testKeypair(t)

	cred, err := NewAdminCredential("admin-1", RoleAdmin, testLiveProv(), adminPriv)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "admin-creds")
	credPath := filepath.Join(dir, "admin.json")
	if err := SaveCredential(credPath, cred); err != nil {
		t.Fatal(err)
	}
	stDir, err := os.Stat(dir)
	if err != nil || stDir.Mode().Perm() != 0700 {
		t.Fatalf("expected 0700 dir, got %v %v", stDir, err)
	}
	stFile, err := os.Stat(credPath)
	if err != nil || stFile.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 file, got %v %v", stFile, err)
	}

	loaded, err := LoadCredential(credPath)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.SPKIDigest != adminSPKI || loaded.Role != RoleAdmin {
		t.Fatalf("unexpected loaded credential: %+v", loaded)
	}
	if err := RequireAdmin(loaded, observerSPKI); err != nil {
		t.Fatalf("expected valid admin credential, got %v", err)
	}

	// Known-bad: world-readable permissions rejected.
	if err := os.Chmod(credPath, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadCredential(credPath); err == nil {
		t.Fatal("expected 0644 credential to be rejected")
	}
}

func TestAdminPublishRevokeRollbackAndControls(t *testing.T) {
	adminPub, adminPriv, adminSPKI := testKeypair(t)
	_, obsPriv, observerSPKI := testKeypair(t)

	adminCred, err := NewAdminCredential("admin-ops", RoleAdmin, testLiveProv(), adminPriv)
	if err != nil {
		t.Fatal(err)
	}
	obsCred, err := NewAdminCredential("observer-ops", RoleObserver, testLiveProv(), obsPriv)
	if err != nil {
		t.Fatal(err)
	}
	demoCred, err := NewAdminCredential("demo-admin", RoleAdmin, model.Provenance{
		SourceKind: model.SourceDemo, ProfileID: "demo", InstanceID: "sim", Generation: 1,
	}, adminPriv)
	if err != nil {
		t.Fatal(err)
	}

	var calls int
	var lastAction string
	var lastBody []byte
	var lastSig string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", 400)
			return
		}
		sig := r.Header.Get(HeaderAdminSignature)
		if r.Header.Get(HeaderAdminSPKI) != adminSPKI || !VerifyAdminRequest(adminPub, body, sig) {
			http.Error(w, "invalid admin signature", 403)
			return
		}
		var signed SignedAdminRequest
		if err := json.Unmarshal(body, &signed); err != nil {
			http.Error(w, "bad json", 400)
			return
		}
		calls++
		lastAction = signed.Action
		lastBody = body
		lastSig = sig

		switch r.URL.Path {
		case "/v3/admin/publish":
			var p struct {
				Envelope RecordEnvelope `json:"envelope"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Action: "publish", Generation: p.Envelope.Generation})
		case "/v3/admin/revoke":
			var p struct {
				Tombstone Tombstone `json:"tombstone"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Action: "revoke", Generation: p.Tombstone.Generation, Tombstone: &p.Tombstone})
		case "/v3/admin/rollback":
			var p struct {
				NewGeneration uint64       `json:"new_generation"`
				RollbackState ClusterState `json:"rollback_state"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Action: "rollback", Generation: p.NewGeneration})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := &Client{HTTP: ts.Client()}
	ctx := context.Background()
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// 1. Happy path: Publish
	pubReq := PublishRequest{
		Endpoint:          ts.URL,
		CurrentGeneration: 10,
		Now:               now,
		Envelope: RecordEnvelope{
			NetworkID:      "mesh-alpha",
			Generation:     11,
			PrevGeneration: 10,
			Payload:        []byte(`{"grant":"laptop->crm"}`),
			PreAuthSig:     []byte("preauth-sig-bytes"),
		},
	}
	pubResp, err := client.Publish(ctx, adminCred, observerSPKI, pubReq)
	if err != nil {
		t.Fatalf("Publish failed: %v", err)
	}
	if !pubResp.OK || pubResp.Generation != 11 || lastAction != "publish" || !VerifyAdminRequest(adminPub, lastBody, lastSig) {
		t.Fatalf("unexpected Publish response: %+v", pubResp)
	}

	// 2. Happy path: Revoke with explicit confirmation digest
	confirm := RevokeConfirmDigest("device-laptop", 11)
	revResp, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint:          ts.URL,
		TargetID:          "device-laptop",
		CurrentGeneration: 11,
		ConfirmDigest:     confirm,
		Reason:            "lost device",
		Now:               now,
	})
	if err != nil {
		t.Fatalf("Revoke failed: %v", err)
	}
	if !revResp.OK || revResp.Generation != 12 || revResp.Tombstone == nil || revResp.Tombstone.TargetID != "device-laptop" {
		t.Fatalf("unexpected Revoke response: %+v", revResp)
	}
	tomb := *revResp.Tombstone

	// 3. Happy path: Forward-only Rollback preserving all tombstones
	rbResp, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint:      ts.URL,
		TargetGen:     10,
		NewGeneration: 13,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 13, Tombstones: []Tombstone{tomb}},
		Reason:        "rollback bad config while preserving revocation",
		Now:           now,
	})
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if !rbResp.OK || rbResp.Generation != 13 || lastAction != "rollback" {
		t.Fatalf("unexpected Rollback response: %+v", rbResp)
	}

	beforeBad := calls

	// Known-bad 1: Read-only observer credential attempting publish/revoke/rollback -> ErrObserverCredential
	if _, err := client.Publish(ctx, obsCred, observerSPKI, pubReq); !errors.Is(err, ErrObserverCredential) {
		t.Fatalf("expected ErrObserverCredential on publish, got %v", err)
	}
	if _, err := client.Revoke(ctx, obsCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: confirm,
	}); !errors.Is(err, ErrObserverCredential) {
		t.Fatalf("expected ErrObserverCredential on revoke, got %v", err)
	}
	if _, err := client.Rollback(ctx, obsCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 13,
		CurrentState: ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 13, Tombstones: []Tombstone{tomb}},
	}); !errors.Is(err, ErrObserverCredential) {
		t.Fatalf("expected ErrObserverCredential on rollback, got %v", err)
	}

	// Known-bad 2: Admin key sharing SPKI with observer -> ErrSharedSPKI
	if _, err := client.Publish(ctx, adminCred, adminSPKI, pubReq); !errors.Is(err, ErrSharedSPKI) {
		t.Fatalf("expected ErrSharedSPKI, got %v", err)
	}

	// Known-bad 3: Unconfirmed revocation -> ErrUnconfirmed
	if _, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: "",
	}); !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("expected ErrUnconfirmed on empty digest, got %v", err)
	}
	if _, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: "deadbeef",
	}); !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("expected ErrUnconfirmed on mismatched digest, got %v", err)
	}

	// Known-bad 4: Backward/equal-generation rollback -> ErrNonMonotonicRollback
	for _, badGen := range []uint64{10, 12} {
		if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
			Endpoint: ts.URL, TargetGen: 10, NewGeneration: badGen,
			CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
			RollbackState: ClusterState{Generation: badGen, Tombstones: []Tombstone{tomb}},
		}); !errors.Is(err, ErrNonMonotonicRollback) {
			t.Fatalf("expected ErrNonMonotonicRollback for gen=%d, got %v", badGen, err)
		}
	}

	// Known-bad 5: Rollback attempting to drop/resurrect a revoked tombstone -> ErrTombstoneDropped
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: nil},
	}); !errors.Is(err, ErrTombstoneDropped) {
		t.Fatalf("expected ErrTombstoneDropped, got %v", err)
	}

	// Additional controls: Demo provenance rejected, non-HTTPS remote URL rejected.
	if _, err := client.Publish(ctx, demoCred, observerSPKI, pubReq); !errors.Is(err, ErrDemoForbidden) {
		t.Fatalf("expected ErrDemoForbidden, got %v", err)
	}
	badURLReq := pubReq
	badURLReq.Endpoint = "http://directory.example.com"
	if _, err := client.Publish(ctx, adminCred, observerSPKI, badURLReq); !errors.Is(err, ErrInsecureEndpoint) {
		t.Fatalf("expected ErrInsecureEndpoint, got %v", err)
	}

	if calls != beforeBad {
		t.Fatalf("known-bad controls must fail closed before network I/O: calls %d != %d", calls, beforeBad)
	}
}

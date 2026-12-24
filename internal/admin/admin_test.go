package admin

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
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
	_, obsPriv, observerSPKI := testKeypair(t)

	cred, err := NewAdminCredential("admin-1", RoleAdmin, testLiveProv(), adminPriv)
	if err != nil {
		t.Fatal(err)
	}
	obsCred, err := NewAdminCredential("obs-1", RoleObserver, testLiveProv(), obsPriv)
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "admin-creds")
	credPath := filepath.Join(dir, "admin.json")
	obsPath := filepath.Join(dir, "observer.json")
	if err := SaveCredential(credPath, cred); err != nil {
		t.Fatal(err)
	}
	if err := SaveCredential(obsPath, obsCred); err != nil {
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
	derivedObsSPKI, err := ObserverSPKIFromKey(obsPath)
	if err != nil || derivedObsSPKI != observerSPKI {
		t.Fatalf("ObserverSPKIFromKey failed: %q %v", derivedObsSPKI, err)
	}
	if err := RequireAdmin(loaded, derivedObsSPKI); err != nil {
		t.Fatalf("expected valid admin credential, got %v", err)
	}

	// B01: malformed or empty observer SPKI must fail closed with ErrInvalidObserverSPKI.
	for _, badSPKI := range []string{"", "not-hex", "deadbeef", "zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"} {
		if err := RequireAdmin(loaded, badSPKI); !errors.Is(err, ErrInvalidObserverSPKI) {
			t.Fatalf("expected ErrInvalidObserverSPKI for %q, got %v", badSPKI, err)
		}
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

	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	verifier := NewRequestVerifier(5 * time.Minute)
	var calls int
	var lastAction string
	var lastBody []byte
	var lastSig, lastNonce, lastTS string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", 400)
			return
		}
		if r.Header.Get(HeaderAdminSPKI) != adminSPKI {
			http.Error(w, "spki mismatch", 403)
			return
		}
		sig := r.Header.Get(HeaderAdminSignature)
		nonce := r.Header.Get(HeaderAdminNonce)
		tsHdr := r.Header.Get(HeaderAdminTimestamp)
		signed, err := verifier.VerifyRequest(adminPub, body, sig, nonce, tsHdr, now)
		if err != nil {
			http.Error(w, err.Error(), 403)
			return
		}
		calls++
		lastAction = signed.Action
		lastBody = body
		lastSig = sig
		lastNonce = nonce
		lastTS = tsHdr

		switch r.URL.Path {
		case "/v3/admin/publish":
			var p struct {
				Envelope RecordEnvelope `json:"envelope"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "publish", Generation: p.Envelope.Generation})
		case "/v3/admin/revoke":
			var p struct {
				Tombstone Tombstone `json:"tombstone"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "revoke", Generation: p.Tombstone.Generation, Tombstone: &p.Tombstone})
		case "/v3/admin/rollback":
			var p struct {
				NewGeneration uint64       `json:"new_generation"`
				RollbackState ClusterState `json:"rollback_state"`
			}
			_ = json.Unmarshal(signed.Payload, &p)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "rollback", Generation: p.NewGeneration})
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	client := &Client{HTTP: ts.Client()}
	ctx := context.Background()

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
	if !pubResp.OK || pubResp.Generation != 11 || lastAction != "publish" {
		t.Fatalf("unexpected Publish response: %+v", pubResp)
	}

	// B02: Replay of the exact same signed request nonce must fail with ErrReplay.
	if _, err := verifier.VerifyRequest(adminPub, lastBody, lastSig, lastNonce, lastTS, now); !errors.Is(err, ErrReplay) {
		t.Fatalf("expected ErrReplay on replayed nonce, got %v", err)
	}
	// B02: Expired timestamp outside ±5m window must fail with ErrExpiredTimestamp.
	expiredVerifier := NewRequestVerifier(5 * time.Minute)
	if _, err := expiredVerifier.VerifyRequest(adminPub, lastBody, lastSig, lastNonce, lastTS, now.Add(10*time.Minute)); !errors.Is(err, ErrExpiredTimestamp) {
		t.Fatalf("expected ErrExpiredTimestamp, got %v", err)
	}

	// 2. Happy path: Revoke with explicit confirmation digest bound to clusterID + targetID + generation
	confirm := RevokeConfirmDigest("mesh-alpha", "device-laptop", 11)
	revResp, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint:          ts.URL,
		ClusterID:         "mesh-alpha",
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

	// 3. Happy path: Forward-only Rollback preserving all tombstones identically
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
		Endpoint: ts.URL, ClusterID: "mesh-alpha", TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: confirm,
	}); !errors.Is(err, ErrObserverCredential) {
		t.Fatalf("expected ErrObserverCredential on revoke, got %v", err)
	}
	if _, err := client.Rollback(ctx, obsCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 13,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 13, Tombstones: []Tombstone{tomb}},
	}); !errors.Is(err, ErrObserverCredential) {
		t.Fatalf("expected ErrObserverCredential on rollback, got %v", err)
	}

	// Known-bad 2: Admin key sharing SPKI with observer -> ErrSharedSPKI
	if _, err := client.Publish(ctx, adminCred, adminSPKI, pubReq); !errors.Is(err, ErrSharedSPKI) {
		t.Fatalf("expected ErrSharedSPKI, got %v", err)
	}

	// Known-bad 3: Unconfirmed / wrong-cluster revocation -> ErrUnconfirmed
	if _, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, ClusterID: "mesh-alpha", TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: "",
	}); !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("expected ErrUnconfirmed on empty digest, got %v", err)
	}
	if _, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, ClusterID: "mesh-beta", TargetID: "device-laptop", CurrentGeneration: 11, ConfirmDigest: confirm,
	}); !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("expected ErrUnconfirmed on cluster mismatch, got %v", err)
	}

	// N01: Generation overflow guard on Revoke (math.MaxUint64 -> ErrGenerationOverflow).
	if _, err := client.Revoke(ctx, adminCred, observerSPKI, RevokeRequest{
		Endpoint: ts.URL, ClusterID: "mesh-alpha", TargetID: "device-laptop", CurrentGeneration: math.MaxUint64,
		ConfirmDigest: RevokeConfirmDigest("mesh-alpha", "device-laptop", math.MaxUint64),
	}); !errors.Is(err, ErrGenerationOverflow) {
		t.Fatalf("expected ErrGenerationOverflow, got %v", err)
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

	// Known-bad 5 & B04: Rollback dropping tombstone, altering tombstone generation/timestamp, or containing duplicates
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: nil},
	}); !errors.Is(err, ErrTombstoneDropped) {
		t.Fatalf("expected ErrTombstoneDropped, got %v", err)
	}
	alteredGen := tomb
	alteredGen.Generation = 99
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: []Tombstone{alteredGen}},
	}); !errors.Is(err, ErrTombstoneDropped) {
		t.Fatalf("expected ErrTombstoneDropped on altered generation, got %v", err)
	}
	alteredTime := tomb
	alteredTime.RevokedAt = tomb.RevokedAt.Add(time.Minute)
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: []Tombstone{alteredTime}},
	}); !errors.Is(err, ErrTombstoneDropped) {
		t.Fatalf("expected ErrTombstoneDropped on altered timestamp, got %v", err)
	}
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb, tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: []Tombstone{tomb}},
	}); !errors.Is(err, ErrDuplicateTombstone) {
		t.Fatalf("expected ErrDuplicateTombstone on duplicate current tombstone, got %v", err)
	}
	if _, err := client.Rollback(ctx, adminCred, observerSPKI, RollbackRequest{
		Endpoint: ts.URL, TargetGen: 10, NewGeneration: 14,
		CurrentState:  ClusterState{Generation: 12, Tombstones: []Tombstone{tomb}},
		RollbackState: ClusterState{Generation: 14, Tombstones: []Tombstone{tomb, tomb}},
	}); !errors.Is(err, ErrDuplicateTombstone) {
		t.Fatalf("expected ErrDuplicateTombstone on duplicate rollback tombstone, got %v", err)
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

func TestAdminRedirectAndResponseValidation(t *testing.T) {
	_, adminPriv, _ := testKeypair(t)
	_, _, observerSPKI := testKeypair(t)
	adminCred, err := NewAdminCredential("admin-ops", RoleAdmin, testLiveProv(), adminPriv)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)

	// B03: Redirects must fail closed without following Location.
	redirectHit := false
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectHit = true
		w.WriteHeader(200)
	}))
	defer sink.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, sink.URL+"/v3/admin/publish", http.StatusFound)
	}))
	defer redirector.Close()

	client := &Client{HTTP: redirector.Client()}
	_, err = client.Publish(context.Background(), adminCred, observerSPKI, PublishRequest{
		Endpoint: redirector.URL, CurrentGeneration: 1, Now: now,
		Envelope: RecordEnvelope{NetworkID: "m", Generation: 2, PrevGeneration: 1, Payload: []byte("{}"), PreAuthSig: []byte("sig")},
	})
	if !errors.Is(err, ErrRedirectForbidden) || redirectHit {
		t.Fatalf("expected ErrRedirectForbidden with zero sink hits, got err=%v hit=%v", err, redirectHit)
	}

	// B05: Unaccepted response, lower generation, or omitted tombstone on Revoke must fail closed with ErrInvalidResponse.
	badRespSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/admin/publish":
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: false, Accepted: false, Action: "publish", Generation: 2})
		case "/v3/admin/revoke":
			// Directory omits Tombstone -> client must NOT synthesize it!
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "revoke", Generation: 12, Tombstone: nil})
		case "/v3/admin/rollback":
			// Directory returns generation < requested newGen
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "rollback", Generation: 10})
		}
	}))
	defer badRespSrv.Close()

	badClient := &Client{HTTP: badRespSrv.Client()}
	if _, err := badClient.Publish(context.Background(), adminCred, observerSPKI, PublishRequest{
		Endpoint: badRespSrv.URL, CurrentGeneration: 1, Now: now,
		Envelope: RecordEnvelope{NetworkID: "m", Generation: 2, PrevGeneration: 1, Payload: []byte("{}"), PreAuthSig: []byte("sig")},
	}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on OK=false publish, got %v", err)
	}
	if _, err := badClient.Revoke(context.Background(), adminCred, observerSPKI, RevokeRequest{
		Endpoint: badRespSrv.URL, ClusterID: "m", TargetID: "dev-1", CurrentGeneration: 11,
		ConfirmDigest: RevokeConfirmDigest("m", "dev-1", 11), Now: now,
	}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse when directory omits tombstone, got %v", err)
	}
	if _, err := badClient.Rollback(context.Background(), adminCred, observerSPKI, RollbackRequest{
		Endpoint: badRespSrv.URL, TargetGen: 10, NewGeneration: 15,
		CurrentState: ClusterState{Generation: 12}, RollbackState: ClusterState{Generation: 15}, Now: now,
	}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse when directory returns lower generation, got %v", err)
	}
}

func TestPass2HardeningControls(t *testing.T) {
	_, adminPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, obsPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	adminCred, _ := NewAdminCredential("admin-p2", RoleAdmin, model.Provenance{SourceKind: model.SourceLive, ProfileID: "p2"}, adminPriv)
	observerSPKI, _ := SPKIDigest(obsPriv.Public().(ed25519.PublicKey))

	// B01: whitespace-padded SPKI must be rejected.
	if _, err := ValidateSPKIDigest(" " + observerSPKI + " "); !errors.Is(err, ErrInvalidObserverSPKI) {
		t.Fatalf("expected ErrInvalidObserverSPKI for whitespace-padded digest, got %v", err)
	}

	// N01: delimiter collision in clusterID/targetID must produce distinct confirmation digests.
	if RevokeConfirmDigest("a:b", "c", 1) == RevokeConfirmDigest("a", "b:c", 1) {
		t.Fatalf("RevokeConfirmDigest collided across delimiter boundary")
	}

	// B02: extreme future timestamp (year 3000, >292y duration overflow) must fail closed as ErrExpiredTimestamp.
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	farFuture := time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC)
	nonce := auth.Token()
	rawBody, _ := json.Marshal(SignedAdminRequest{
		Action: "publish", AdminSPKI: adminCred.SPKIDigest, Nonce: nonce, Timestamp: farFuture, Payload: json.RawMessage(`{}`),
	})
	sig, _ := auth.Sign(adminPriv, rawBody)
	verifier := NewRequestVerifier(5 * time.Minute)
	if _, err := verifier.VerifyRequest(adminPriv.Public().(ed25519.PublicKey), rawBody, base64.StdEncoding.EncodeToString(sig), nonce, farFuture.Format(time.RFC3339Nano), now); !errors.Is(err, ErrExpiredTimestamp) {
		t.Fatalf("expected ErrExpiredTimestamp on extreme future timestamp, got %v", err)
	}

	// B05: missing Action or altered RevokedAt in server response must fail closed with ErrInvalidResponse.
	badMetaSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v3/admin/publish":
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "", Generation: 2})
		case "/v3/admin/revoke":
			var signed SignedAdminRequest
			_ = json.NewDecoder(r.Body).Decode(&signed)
			var payload struct {
				Tombstone Tombstone `json:"tombstone"`
			}
			_ = json.Unmarshal(signed.Payload, &payload)
			altered := payload.Tombstone
			altered.RevokedAt = altered.RevokedAt.Add(time.Minute)
			_ = json.NewEncoder(w).Encode(AdminResponse{OK: true, Accepted: true, Action: "revoke", Generation: 12, Tombstone: &altered})
		}
	}))
	defer badMetaSrv.Close()
	c := &Client{HTTP: badMetaSrv.Client()}
	if _, err := c.Publish(context.Background(), adminCred, observerSPKI, PublishRequest{
		Endpoint: badMetaSrv.URL, CurrentGeneration: 1, Now: now,
		Envelope: RecordEnvelope{NetworkID: "m", Generation: 2, PrevGeneration: 1, Payload: []byte("{}"), PreAuthSig: []byte("sig")},
	}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on missing Action, got %v", err)
	}
	if _, err := c.Revoke(context.Background(), adminCred, observerSPKI, RevokeRequest{
		Endpoint: badMetaSrv.URL, ClusterID: "m", TargetID: "dev-1", CurrentGeneration: 11,
		ConfirmDigest: RevokeConfirmDigest("m", "dev-1", 11), Now: now,
	}); !errors.Is(err, ErrInvalidResponse) {
		t.Fatalf("expected ErrInvalidResponse on altered RevokedAt, got %v", err)
	}
}

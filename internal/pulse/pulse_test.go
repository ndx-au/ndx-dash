package pulse

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
)

const liveCompanionBinary = "/mnt/build/job.h67xSVPd/bin/snlitedev"

func loadPulseFixture(t *testing.T, name string) []byte {
	t.Helper()
	p := filepath.Join("..", "contracts", "testdata", "pulse", "v1", name)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read pulse fixture %s: %v", name, err)
	}
	return raw
}

func sampleObservation(pubID, kitID, kitName string, seq uint64, obsAt time.Time, includeUsage bool) ObservationDoc {
	doc := ObservationDoc{
		Schema:      SchemaKitPulseV1,
		PublisherID: pubID,
		KitID:       kitID,
		Sequence:    seq,
		ObservedAt:  obsAt.UTC().Format(time.RFC3339),
		WindowDays:  7,
		Kit: KitMetaDoc{
			Name:             kitName,
			Namespace:        "agent",
			Revision:         "sha256:4a9c0f1b2e3d4c5b6a79880716253443526170899a8b7c6d5e4f3a2b1c0d9e8f",
			DevelopmentState: "active",
		},
		Quality: QualityDoc{
			Validation:     "pass",
			Tests:          "pass",
			TestCount:      6,
			TestedRevision: "sha256:4a9c0f1b2e3d4c5b6a79880716253443526170899a8b7c6d5e4f3a2b1c0d9e8f",
		},
		Dependencies: DependenciesDoc{
			OriginCount:    1,
			SecretRefCount: 1,
			StoreCount:     1,
		},
		Demand: DemandDoc{
			ScheduledExecution: true,
			SharedExecution:    false,
		},
		Publication: PublicationDoc{
			State: "unpublished",
		},
	}
	if includeUsage {
		doc.Usage = &UsageDoc{
			Runs:       28,
			Successful: 27,
			ActiveDays: 5,
		}
	}
	return doc
}

func openTestStore(t *testing.T, cfg StoreConfig) *Store {
	t.Helper()
	if cfg.DataDir == "" {
		dir := filepath.Join(t.TempDir(), "pulse-store")
		cfg.DataDir = dir
	}
	st, err := OpenStore(cfg)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestFixturePackRoundTrip(t *testing.T) {
	t.Run("kit-observation.json", func(t *testing.T) {
		raw := loadPulseFixture(t, "kit-observation.json")

		batch, err := DecodeBatchObservation(raw)
		if err != nil {
			t.Fatalf("DecodeBatchObservation: %v", err)
		}
		if batch.PublisherID != "workstation-alice" || batch.Sequence != 14 || len(batch.Kits) != 1 {
			t.Fatalf("unexpected batch decode: %+v", batch)
		}
		reEncoded, err := json.Marshal(batch)
		if err != nil {
			t.Fatalf("Marshal batch: %v", err)
		}
		batch2, err := DecodeBatchObservation(reEncoded)
		if err != nil {
			t.Fatalf("round-trip DecodeBatchObservation: %v", err)
		}
		if batch2.Kits[0].Kit != "acme.crm_sync" || batch2.Kits[0].Tests.Total != 6 {
			t.Fatalf("round-trip mismatch: %+v", batch2)
		}

		// Also decodes cleanly through DecodeObservation into single ObservationDoc + model.KitPulse.
		obs, err := DecodeObservation(raw)
		if err != nil {
			t.Fatalf("DecodeObservation(fixture): %v", err)
		}
		mp := ToModelPulse(obs)
		if mp.Schema != SchemaKitPulseV1 || mp.PublisherID != "workstation-alice" || mp.KitID != "acme.crm_sync" {
			t.Fatalf("unexpected model.KitPulse: %+v", mp)
		}
		if !mp.UsageKnown || mp.Runs != 28 || mp.Successful != 27 {
			t.Fatalf("unexpected usage mapping: %+v", mp)
		}
		if mp.OriginCount != 1 || mp.SecretRefCount != 1 || mp.TestStatus != "pass" || mp.TestCount != 6 {
			t.Fatalf("unexpected quality/dep mapping: %+v", mp)
		}
	})

	t.Run("migration-candidate.json", func(t *testing.T) {
		raw := loadPulseFixture(t, "migration-candidate.json")

		cand, err := DecodeMigrationCandidate(raw)
		if err != nil {
			t.Fatalf("DecodeMigrationCandidate: %v", err)
		}
		if cand.ID != "MC-2026-0001" || cand.SourcePublisher != "workstation-alice" || cand.TargetServer != "ops-server-eu" {
			t.Fatalf("unexpected candidate decode: %+v", cand)
		}
		reEncoded, err := json.Marshal(cand)
		if err != nil {
			t.Fatalf("Marshal candidate: %v", err)
		}
		cand2, err := DecodeMigrationCandidate(reEncoded)
		if err != nil {
			t.Fatalf("round-trip DecodeMigrationCandidate: %v", err)
		}
		if cand2.Assessment == nil || cand2.Assessment.Readiness != "ready" || cand2.Preflight == nil || !cand2.Preflight.NDXIPGrantAllowed {
			t.Fatalf("round-trip candidate lost fields: %+v", cand2)
		}

		mc := ToModelCandidate(cand)
		if mc.Schema != SchemaMigrationCandidateV1 || mc.ID != "MC-2026-0001" || mc.PublisherID != "workstation-alice" ||
			mc.KitName != "acme.crm_sync" || mc.DestinationTarget != "ops-server-eu" || mc.State != model.MigrationNominated || mc.DraftOnly {
			t.Fatalf("unexpected model.MigrationCandidate: %+v", mc)
		}
	})
}

func TestSchemaUsageOmittedNeverFabricated(t *testing.T) {
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	doc := sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 1, now, false)
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"usage"`) {
		t.Fatalf("expected omitted usage field in JSON, got %s", raw)
	}
	decoded, err := DecodeObservation(raw)
	if err != nil {
		t.Fatalf("DecodeObservation: %v", err)
	}
	if decoded.Usage != nil {
		t.Fatalf("expected nil Usage, got %+v", decoded.Usage)
	}
	mp := ToModelPulse(decoded)
	if mp.UsageKnown {
		t.Fatalf("expected UsageKnown=false when usage omitted")
	}

	// Invalid usage invariants fail closed.
	badRuns := sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 2, now, true)
	badRuns.Usage.Successful = badRuns.Usage.Runs + 1
	if err := badRuns.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for successful > runs, got %v", err)
	}

	badDays := sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 3, now, true)
	badDays.Usage.ActiveDays = badDays.WindowDays + 1
	if err := badDays.Validate(); !errors.Is(err, ErrInvalidSchema) {
		t.Fatalf("expected ErrInvalidSchema for active_days > window_days, got %v", err)
	}
}

func TestReceiverKnownBadControls(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	currentTime := now
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return currentTime
	}
	setClock := func(ts time.Time) {
		mu.Lock()
		defer mu.Unlock()
		currentTime = ts
	}

	store := openTestStore(t, StoreConfig{
		StaleAfter:   1 * time.Hour,
		RetentionTTL: 24 * time.Hour,
	})
	const aliceTok = "alice-enrolled-pulse-auth-01"
	const revokedTok = "bob-revoked-pulse-auth-02"
	if err := store.EnrollPublisher(PublisherRecord{
		PublisherID: "workstation-alice",
		TokenSHA256: HashToken(aliceTok),
		Label:       "Alice Laptop",
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.EnrollPublisher(PublisherRecord{
		PublisherID: "workstation-bob",
		TokenSHA256: HashToken(revokedTok),
		Label:       "Bob Laptop",
		Revoked:     true,
	}); err != nil {
		t.Fatal(err)
	}

	rec, err := NewReceiver(ReceiverConfig{
		Store: store,
		Now:   clock,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(rec.Handler())
	t.Cleanup(srv.Close)

	post := func(path, authHeader string, body []byte) *http.Response {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, srv.URL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// 1. Non-POST rejected with 405; unrelated routes return 404 (isolated mux).
	getResp, err := srv.Client().Get(srv.URL + KitObservationsRoute)
	if err != nil {
		t.Fatal(err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET pulse route: want 405, got %d", getResp.StatusCode)
	}
	otherResp, err := srv.Client().Get(srv.URL + "/api/status")
	if err != nil {
		t.Fatal(err)
	}
	otherResp.Body.Close()
	if otherResp.StatusCode != http.StatusNotFound {
		t.Fatalf("non-pulse route: want 404, got %d", otherResp.StatusCode)
	}

	// 2. Unregistered publisher -> 403.
	unregBody, _ := json.Marshal(sampleObservation("workstation-mallory", "agent.invoice_sync", "invoice_sync", 1, now, false))
	resp := post(KitObservationsRoute, "Bearer some-random-token", unregBody)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("unregistered publisher: want 403, got %d", resp.StatusCode)
	}

	// 3. Revoked publisher -> 403.
	revokedBody, _ := json.Marshal(sampleObservation("workstation-bob", "agent.invoice_sync", "invoice_sync", 1, now, false))
	resp = post(KitObservationsRoute, "Bearer "+revokedTok, revokedBody)
	resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("revoked publisher: want 403, got %d", resp.StatusCode)
	}

	// 4. Valid observation -> 202 Accepted.
	validBody, _ := json.Marshal(sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 5, now, false))
	resp = post(KitObservationsRoute, "Bearer "+aliceTok, validBody)
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("valid observation: want 202, got %d", resp.StatusCode)
	}
	var ack map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&ack); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if ack["ok"] != true || ack["publisher_id"] != "workstation-alice" || ack["kit_id"] != "agent.invoice_sync" || ack["sequence"] != float64(5) {
		t.Fatalf("unexpected 202 body: %+v", ack)
	}

	// 5. Replayed sequence (same or lower) -> 409 Conflict.
	for _, replaySeq := range []uint64{5, 4} {
		rb, _ := json.Marshal(sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", replaySeq, now.Add(time.Minute), false))
		r := post(KitObservationsRoute, "Bearer "+aliceTok, rb)
		r.Body.Close()
		if r.StatusCode != http.StatusConflict {
			t.Fatalf("replay seq=%d: want 409, got %d", replaySeq, r.StatusCode)
		}
	}

	// 6. Resurrecting expired observation with old sequence -> 409 Conflict!
	future := now.Add(48 * time.Hour)
	setClock(future)
	purged, err := store.PurgeExpired(future)
	if err != nil || purged != 1 {
		t.Fatalf("PurgeExpired: purged=%d err=%v", purged, err)
	}
	activeAfterPurge, err := store.ListActive(future)
	if err != nil || len(activeAfterPurge) != 0 {
		t.Fatalf("expected 0 active after purge, got %d (err=%v)", len(activeAfterPurge), err)
	}
	resurrectBody, _ := json.Marshal(sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 5, future, false))
	r := post(KitObservationsRoute, "Bearer "+aliceTok, resurrectBody)
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("resurrect expired observation with old seq=5: want 409, got %d", r.StatusCode)
	}
	// Higher sequence (6) at current time succeeds.
	freshBody, _ := json.Marshal(sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 6, future, false))
	r = post(KitObservationsRoute, "Bearer "+aliceTok, freshBody)
	r.Body.Close()
	if r.StatusCode != http.StatusAccepted {
		t.Fatalf("higher seq=6 after expiry: want 202, got %d", r.StatusCode)
	}

	// 7. Forbidden secret, source code, filesystem/SQLite path, and unknown JSON field -> 400.
	forbiddenPayloads := []struct {
		name    string
		mutate  func(map[string]any)
		rawJSON string
	}{
		{
			name: "unknown_top_level_field",
			mutate: func(m map[string]any) {
				m["raw_lua_source"] = "print(1)"
			},
		},
		{
			name: "unknown_dependency_url_field",
			mutate: func(m map[string]any) {
				deps := m["dependencies"].(map[string]any)
				deps["raw_urls"] = []string{"https://api.example.com"}
			},
		},
		{
			name: "secret_bearer",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "bearer abc123"
			},
		},
		{
			name: "secret_sk_prefix",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "sk_live_987654321"
			},
		},
		{
			name: "secret_ndx_cmp",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "ndx_cmp_secretvalue"
			},
		},
		{
			name: "secret_pem_block",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "-----BEGIN PRIVATE KEY-----"
			},
		},
		{
			name: "secret_password",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "my_password_kit"
			},
		},
		{
			name: "secret_token_equals",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "token=abc123"
			},
		},
		{
			name: "path_home",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "/home/alice/kits"
			},
		},
		{
			name: "path_users",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "/Users/alice/kits"
			},
		},
		{
			name: "path_windows",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = `C:\Users\alice\kit`
			},
		},
		{
			name: "path_sqlite",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "ledger.sqlite"
			},
		},
		{
			name: "path_control_db",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "control.db"
			},
		},
		{
			name: "lua_function_ctx",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "function(ctx) end"
			},
		},
		{
			name: "lua_return_function",
			mutate: func(m map[string]any) {
				m["kit"].(map[string]any)["name"] = "return function() end"
			},
		},
	}

	baseDoc := sampleObservation("workstation-alice", "agent.invoice_sync", "invoice_sync", 99, future, false)
	baseBytes, _ := json.Marshal(baseDoc)
	for _, tc := range forbiddenPayloads {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			var obj map[string]any
			if err := json.Unmarshal(baseBytes, &obj); err != nil {
				t.Fatal(err)
			}
			tc.mutate(obj)
			payload, _ := json.Marshal(obj)
			resp := post(KitObservationsRoute, "Bearer "+aliceTok, payload)
			resp.Body.Close()
			if resp.StatusCode != http.StatusBadRequest {
				t.Fatalf("%s: want 400, got %d", tc.name, resp.StatusCode)
			}
		})
	}

	// 8. Payload > 32 KiB -> 413 Request Entity Too Large.
	oversized := bytes.Repeat([]byte("a"), MaxObservationBytes+10)
	r = post(KitObservationsRoute, "Bearer "+aliceTok, oversized)
	r.Body.Close()
	if r.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized payload: want 413, got %d", r.StatusCode)
	}
}

func TestNonLoopbackReceiverRequiresTLS(t *testing.T) {
	store := openTestStore(t, StoreConfig{})
	for _, addr := range []string{"0.0.0.0:8443", "[::]:8443", "198.51.100.10:8443", "pulse.example.com:8443"} {
		if _, err := NewReceiver(ReceiverConfig{
			ListenAddr: addr,
			Store:      store,
		}); !errors.Is(err, ErrTLSRequired) {
			t.Fatalf("non-loopback %s without TLS: want ErrTLSRequired, got %v", addr, err)
		}
	}

	// Loopback without TLS is allowed.
	if _, err := NewReceiver(ReceiverConfig{
		ListenAddr: "127.0.0.1:0",
		Store:      store,
	}); err != nil {
		t.Fatalf("loopback without TLS should succeed: %v", err)
	}

	// Non-loopback WITH TLS cert/key is accepted.
	certFile, keyFile, _ := writeSelfSignedTLS(t, t.TempDir())
	if _, err := NewReceiver(ReceiverConfig{
		ListenAddr:  "0.0.0.0:8443",
		Store:       store,
		TLSCertFile: certFile,
		TLSKeyFile:  keyFile,
	}); err != nil {
		t.Fatalf("non-loopback with TLS should succeed: %v", err)
	}
}

func TestIdenticalKitNameIsolatedAcrossPublishersInStoreAndInbox(t *testing.T) {
	now := time.Date(2026, 12, 27, 11, 0, 0, 0, time.UTC)
	store := openTestStore(t, StoreConfig{
		StaleAfter:   30 * time.Minute,
		RetentionTTL: 24 * time.Hour,
	})

	docA := sampleObservation("pub-alice", "agent.invoice_sync", "agent.invoice_sync", 1, now, false)
	docA.Kit.Revision = "sha256:1111111111111111111111111111111111111111111111111111111111111111"
	docB := sampleObservation("pub-bob", "agent.invoice_sync", "agent.invoice_sync", 1, now.Add(-2*time.Hour), true)
	docB.Kit.Revision = "sha256:2222222222222222222222222222222222222222222222222222222222222222"

	if err := store.RecordObservation(now, docA); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordObservation(now, docB); err != nil {
		t.Fatal(err)
	}

	active, err := store.ListActive(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 2 {
		t.Fatalf("expected 2 isolated active observations, got %d", len(active))
	}
	if active[0].PublisherID != "pub-alice" || active[0].Stale || active[0].Pulse.UsageKnown || active[0].Pulse.Revision != docA.Kit.Revision {
		t.Fatalf("unexpected pub-alice active obs: %+v", active[0])
	}
	if active[1].PublisherID != "pub-bob" || !active[1].Stale || !active[1].Pulse.UsageKnown || active[1].Pulse.Revision != docB.Kit.Revision {
		t.Fatalf("unexpected pub-bob active obs: %+v", active[1])
	}

	// PollInbox isolates identical kit.name ("agent.invoice_sync") across publishers.
	repoDir := t.TempDir()
	nomDir := filepath.Join(repoDir, ".ops-base", "nominations")
	if err := os.MkdirAll(nomDir, 0700); err != nil {
		t.Fatal(err)
	}
	candA := CandidateDoc{
		Schema:          SchemaMigrationCandidateV1,
		ID:              "MC-2026-0101",
		Kit:             "agent.invoice_sync",
		KitID:           "agent.invoice_sync",
		KitRevision:     docA.Kit.Revision,
		Stage:           "nominated",
		SourcePublisher: "pub-alice",
		TargetServer:    "ops-server-eu",
		NominatedUnix:   1800001000,
		Rationale:       "Alice invoice sync ready for team server.",
	}
	candB := CandidateDoc{
		Schema:          SchemaMigrationCandidateV1,
		ID:              "MC-2026-0102",
		Kit:             "agent.invoice_sync",
		KitID:           "agent.invoice_sync",
		KitRevision:     docB.Kit.Revision,
		Stage:           "nominated",
		SourcePublisher: "pub-bob",
		TargetServer:    "ops-server-us",
		NominatedUnix:   1800001200,
		Rationale:       "Bob invoice sync nominated independently.",
	}
	writeJSONFile(t, filepath.Join(nomDir, "MC-2026-0101.json"), candA)
	writeJSONFile(t, filepath.Join(nomDir, "MC-2026-0102.json"), candB)

	aliceInbox, err := PollInbox(repoDir, "pub-alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(aliceInbox) != 1 || aliceInbox[0].ID != "MC-2026-0101" || aliceInbox[0].SourcePublisher != "pub-alice" {
		t.Fatalf("pub-alice inbox leaked or missed nominations: %+v", aliceInbox)
	}

	bobInbox, err := PollInbox(repoDir, "pub-bob", []string{"agent.invoice_sync"})
	if err != nil {
		t.Fatal(err)
	}
	if len(bobInbox) != 1 || bobInbox[0].ID != "MC-2026-0102" || bobInbox[0].SourcePublisher != "pub-bob" {
		t.Fatalf("pub-bob inbox leaked or missed nominations: %+v", bobInbox)
	}
}

func TestStoreLimitsAndConcurrency(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	store := openTestStore(t, StoreConfig{
		MaxPublishers: 2,
		MaxKits:       2,
	})

	if err := store.RecordObservation(now, sampleObservation("pub-1", "k1", "k1", 1, now, false)); err != nil {
		t.Fatal(err)
	}
	if err := store.RecordObservation(now, sampleObservation("pub-2", "k2", "k2", 1, now, false)); err != nil {
		t.Fatal(err)
	}
	// Exceeding MaxPublishers fails closed.
	if err := store.RecordObservation(now, sampleObservation("pub-3", "k3", "k3", 1, now, false)); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded for MaxPublishers, got %v", err)
	}
	// Exceeding MaxKits on existing publisher fails closed.
	if err := store.RecordObservation(now, sampleObservation("pub-1", "k3", "k3", 1, now, false)); !errors.Is(err, ErrCapacityExceeded) {
		t.Fatalf("expected ErrCapacityExceeded for MaxKits, got %v", err)
	}
	// Updating an existing (pub-1, k1) with seq 2 succeeds within caps.
	if err := store.RecordObservation(now, sampleObservation("pub-1", "k1", "k1", 2, now, false)); err != nil {
		t.Fatalf("updating existing kit should succeed within cap: %v", err)
	}

	// Concurrent store updates under -race.
	raceStore := openTestStore(t, StoreConfig{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		pub := "pub-race-" + string(rune('a'+i))
		wg.Add(1)
		go func(pubID string) {
			defer wg.Done()
			for seq := uint64(1); seq <= 5; seq++ {
				if err := raceStore.RecordObservation(now, sampleObservation(pubID, "agent.sync", "sync", seq, now, false)); err != nil {
					t.Errorf("concurrent RecordObservation(%s, %d): %v", pubID, seq, err)
				}
				if _, err := raceStore.ListActive(now); err != nil {
					t.Errorf("concurrent ListActive: %v", err)
				}
			}
		}(pub)
	}
	wg.Wait()
}

func TestPublisherEndToEndWithMockCompanionAndTLSReceiver(t *testing.T) {
	now := time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)

	// 1. Mock local Companion HTTP server serving /hl/kt and /fl.
	companionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer cmp-local-auth" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/hl/kt":
			_, _ = w.Write([]byte(`{"ok":true,"kits":[
				{"namespace":"agent","kit_name":"invoice_sync","version":"0.4.0","has_ui":false},
				{"namespace":"private","kit_name":"secret_notes","version":"0.1.0","has_ui":false}
			]}`))
		case "/fl":
			_, _ = w.Write([]byte(`{"ok":true,"flows":[
				{"id":"agent-invoice_sync:reconcile","name":"reconcile","kit":"agent.invoice_sync","ver":"0.4.0","triggers":["cron"]},
				{"id":"private-secret_notes:read","name":"read","kit":"private.secret_notes","ver":"0.1.0"}
			]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(companionSrv.Close)

	// 2. Real TLS Pulse Receiver + Store.
	store := openTestStore(t, StoreConfig{})
	const pubTok = "alice-tls-publisher-credential"
	if err := store.EnrollPublisher(PublisherRecord{
		PublisherID: "workstation-alice",
		TokenSHA256: HashToken(pubTok),
	}); err != nil {
		t.Fatal(err)
	}

	certFile, keyFile, rootCAs := writeSelfSignedTLS(t, t.TempDir())
	rec, err := NewReceiver(ReceiverConfig{
		ListenAddr:  "127.0.0.1:0",
		Store:       store,
		TLSCertFile: certFile,
		TLSKeyFile:  keyFile,
		Now:         func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	doneCh := make(chan error, 1)
	go func() { doneCh <- rec.ServeListener(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-doneCh
	})

	stateDir := filepath.Join(t.TempDir(), "pub-state")
	pub, err := NewPublisher(PublisherProfile{
		PublisherID:     "workstation-alice",
		ReceiverURL:     "https://" + ln.Addr().String(),
		ReceiverToken:   pubTok,
		CompanionURL:    companionSrv.URL,
		CompanionBearer: "cmp-local-auth",
		StateDir:        stateDir,
		AllowedKits:     []string{"agent.invoice_sync"},
	}, WithRootCAs(rootCAs), WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}

	// Dry-run preview returns ONLY consented kit, omits usage, and does NOT advance sequence.
	preview1, err := pub.BuildObservations(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview1) != 1 || preview1[0].KitID != "agent.invoice_sync" || preview1[0].Sequence != 1 || preview1[0].Usage != nil {
		t.Fatalf("unexpected dry-run preview: %+v", preview1)
	}
	if !preview1[0].Demand.ScheduledExecution {
		t.Fatalf("expected cron trigger to set ScheduledExecution=true")
	}

	// Publish pushes seq=1 to Receiver over HTTPS.
	results, err := pub.Publish(ctx)
	if err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if len(results) != 1 || results[0].Sequence != 1 || results[0].StatusCode != http.StatusAccepted {
		t.Fatalf("unexpected Publish results: %+v", results)
	}

	// Store has ONLY consented kit (non-consented private.secret_notes stays invisible!).
	active, err := store.ListActive(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].KitID != "agent.invoice_sync" || active[0].Pulse.UsageKnown {
		t.Fatalf("unexpected active store state: %+v", active)
	}

	// Second Publish advances persisted sequence to 2.
	results2, err := pub.Publish(ctx)
	if err != nil {
		t.Fatalf("second Publish: %v", err)
	}
	if len(results2) != 1 || results2[0].Sequence != 2 || results2[0].Revision != results[0].Revision {
		t.Fatalf("expected deterministic revision and seq=2, got %+v", results2)
	}

	// Outbound Git nomination inbox matches published kit & revision.
	repoDir := t.TempDir()
	nomDir := filepath.Join(repoDir, ".ops-base", "nominations")
	if err := os.MkdirAll(nomDir, 0700); err != nil {
		t.Fatal(err)
	}
	writeJSONFile(t, filepath.Join(nomDir, "MC-2026-0201.json"), CandidateDoc{
		Schema:          SchemaMigrationCandidateV1,
		ID:              "MC-2026-0201",
		Kit:             "agent.invoice_sync",
		KitID:           "agent.invoice_sync",
		KitRevision:     results[0].Revision,
		Stage:           "nominated",
		SourcePublisher: "workstation-alice",
		TargetServer:    "ops-server-eu",
		NominatedUnix:   now.Unix(),
		Rationale:       "Scheduled cron execution detected; ready for server review.",
	})
	inbox, err := PollInbox(repoDir, "workstation-alice", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(inbox) != 1 || inbox[0].KitRevision != results[0].Revision {
		t.Fatalf("unexpected inbox results: %+v", inbox)
	}
}

func TestLiveCompanionSnlitedevEndToEnd(t *testing.T) {
	if _, err := os.Stat(liveCompanionBinary); err != nil {
		t.Skipf("live companion binary %s not present: %v", liveCompanionBinary, err)
	}

	baseDir, err := os.MkdirTemp("", "sn-pulse-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(baseDir) })
	if err := os.Chmod(baseDir, 0700); err != nil {
		t.Fatal(err)
	}

	root := filepath.Join(baseDir, "sre")
	sockDir := filepath.Join(baseDir, "s")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(sockDir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(sockDir, "c.sock")

	runSnlite := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(liveCompanionBinary, args...)
		cmd.Env = os.Environ()
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("snlitedev %v failed: %v\n%s", args, err, string(out))
		}
		return strings.TrimSpace(string(out))
	}

	runSnlite("-p", root, "sre", "init")
	runSnlite("-p", root, "sre", "kit", "new", "acme.demo")
	runSnlite("-p", root, "sre", "flow", "new", "--kit", "acme.demo", "ping")
	runSnlite("-p", root, "sre", "kit", "new", "personal.scratch")
	cmpToken := runSnlite("-p", root, "client", "add", "pulse-pub", "--harness", "ndx-dash")
	if cmpToken == "" {
		t.Fatal("expected non-empty companion token")
	}

	var stderr bytes.Buffer
	daemon := exec.Command(liveCompanionBinary, "-p", root, "harness", "start", "--socket", sockPath)
	daemon.Env = os.Environ()
	daemon.Stdout = &stderr
	daemon.Stderr = &stderr
	if err := daemon.Start(); err != nil {
		t.Fatalf("start snlitedev: %v", err)
	}
	t.Cleanup(func() {
		if daemon.Process != nil {
			_ = daemon.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- daemon.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = daemon.Process.Kill()
				<-done
			}
		}
	})

	deadline := time.Now().Add(10 * time.Second)
	for {
		conn, err := net.DialTimeout("unix", sockPath, 200*time.Millisecond)
		if err == nil {
			_ = conn.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("snlitedev socket %s did not become ready: %v\nlogs:\n%s", sockPath, err, stderr.String())
		}
		time.Sleep(50 * time.Millisecond)
	}

	now := time.Now().UTC().Truncate(time.Second)
	store := openTestStore(t, StoreConfig{DataDir: filepath.Join(baseDir, "store")})
	const pubTok = "live-snlitedev-pulse-tok"
	if err := store.EnrollPublisher(PublisherRecord{
		PublisherID: "workstation-live",
		TokenSHA256: HashToken(pubTok),
	}); err != nil {
		t.Fatal(err)
	}
	rec, err := NewReceiver(ReceiverConfig{
		Store: store,
		Now:   func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	recSrv := httptest.NewServer(rec.Handler())
	t.Cleanup(recSrv.Close)

	pub, err := NewPublisher(PublisherProfile{
		PublisherID:     "workstation-live",
		ReceiverURL:     recSrv.URL,
		ReceiverToken:   pubTok,
		CompanionSocket: sockPath,
		CompanionBearer: cmpToken,
		StateDir:        filepath.Join(baseDir, "state"),
		AllowedKits:     []string{"acme.demo"},
	}, WithNow(func() time.Time { return now }))
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	results, err := pub.Publish(ctx)
	if err != nil {
		t.Fatalf("live snlitedev Publish: %v", err)
	}
	if len(results) != 1 || results[0].KitID != "acme.demo" || !strings.HasPrefix(results[0].Revision, "sha256:") {
		t.Fatalf("unexpected live publish result: %+v", results)
	}

	active, err := store.ListActive(now)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].KitID != "acme.demo" || active[0].PublisherID != "workstation-live" || active[0].Pulse.UsageKnown {
		t.Fatalf("unexpected live active observations: %+v", active)
	}
}

func writeJSONFile(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
}

func writeSelfSignedTLS(t *testing.T, dir string) (certPath, keyPath string, pool *x509.CertPool) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1"), net.ParseIP("::1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})

	certPath = filepath.Join(dir, "cert.pem")
	keyPath = filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	pool = x509.NewCertPool()
	if !pool.AppendCertsFromPEM(certPEM) {
		t.Fatal("failed to append test cert")
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, pool
}

// Verify PollInbox rejects symlinks cleanly.
func TestPollInboxRejectsSymlink(t *testing.T) {
	repoDir := t.TempDir()
	nomDir := filepath.Join(repoDir, ".ops-base", "nominations")
	if err := os.MkdirAll(nomDir, 0700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(repoDir, "outside.json")
	if err := os.WriteFile(outside, loadPulseFixture(t, "migration-candidate.json"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(nomDir, "MC-2026-9999.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := PollInbox(repoDir, "workstation-alice", nil); err == nil {
		t.Fatal("expected PollInbox to reject symlink nomination file")
	}
}

// Verify Publisher rejects non-loopback plaintext HTTP receiver_url.
func TestPublisherRejectsPlaintextRemoteReceiverURL(t *testing.T) {
	_, err := NewPublisher(PublisherProfile{
		PublisherID:   "workstation-alice",
		ReceiverURL:   "http://pulse.example.com:8443",
		ReceiverToken: "tok-123",
		CompanionURL:  "http://127.0.0.1:18080",
	}, WithCatalogReader(&stubCatalog{}))
	if !errors.Is(err, ErrTLSRequired) {
		t.Fatalf("expected ErrTLSRequired for non-loopback http receiver_url, got %v", err)
	}
}

type stubCatalog struct{}

func (stubCatalog) ListKits(context.Context) ([]catalog.KitDoc, error)   { return nil, nil }
func (stubCatalog) ListFlows(context.Context) ([]catalog.FlowDoc, error) { return nil, nil }

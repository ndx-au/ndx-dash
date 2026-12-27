package ndxip

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"github.com/ndx-au/ndx-ip/core/crypto"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

func TestP09DirectoryDiagnostics200Vs403(t *testing.T) {
	at := time.Now().Unix()
	srvOK := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/diagnostics" {
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(rw, `{"mode":2,"generation":5004,"raft_id":1,"raft_leader":1,"admin_count":2,"viewer_count":6,"cert_not_after_unix":%d}`, at+3600)
	}))
	srvOK.EnableHTTP2 = true
	srvOK.StartTLS()
	defer srvOK.Close()

	// Known-bad authorization server: responds over valid hybrid TLS with HTTP 403
	// and a deceptive body claiming leader/cert fields.
	srv403 := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		rw.WriteHeader(http.StatusForbidden)
		fmt.Fprintf(rw, `{"mode":2,"generation":9999,"raft_id":2,"raft_leader":2,"admin_count":9,"viewer_count":9,"cert_not_after_unix":%d}`, at+7200)
	}))
	srv403.EnableHTTP2 = true
	srv403.StartTLS()
	defer srv403.Close()

	// Known-bad schema drift server: returns HTTP 200 with an unknown field.
	srvDrift := httptest.NewUnstartedServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		fmt.Fprint(rw, `{"mode":2,"raft_leader_id":1}`)
	}))
	srvDrift.EnableHTTP2 = true
	srvDrift.StartTLS()
	defer srvDrift.Close()

	// Unreachable endpoint (closed listener).
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	closedAddr := closedLn.Addr().String()
	must(t, closedLn.Close())

	// Combined TLS root pool trusting all httptest servers.
	pool := x509.NewCertPool()
	for _, s := range []*httptest.Server{srvOK, srv403, srvDrift} {
		pool.AddCert(s.Certificate())
	}
	client := &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS13},
			ForceAttemptHTTP2: true,
		},
	}

	okReport := ProbeDirectory(t.Context(), client, srvOK.URL+"/v3/stream")
	if !okReport.Reachable || !okReport.Authorized || okReport.StatusCode != 200 || okReport.Error != "" {
		t.Fatalf("expected authorized 200 report, got %+v", okReport)
	}
	if okReport.Mode != 2 || okReport.Generation != 5004 || okReport.RaftID != 1 || okReport.RaftLeader != 1 || okReport.AdminCount != 2 || okReport.ViewerCount != 6 || okReport.CertNotAfterUnix != at+3600 {
		t.Fatalf("missing decoded /v3/diagnostics fields: %+v", okReport)
	}

	deniedReport := ProbeDirectory(t.Context(), client, srv403.URL+"/v3/stream")
	if !deniedReport.Reachable || deniedReport.Authorized || deniedReport.StatusCode != 403 || deniedReport.Error == "" {
		t.Fatalf("403 must be reachable=true, authorized=false: %+v", deniedReport)
	}
	if deniedReport.Generation != 0 || deniedReport.RaftLeader != 0 || deniedReport.CertNotAfterUnix != 0 {
		t.Fatalf("403 must not populate diagnostics fields: %+v", deniedReport)
	}

	driftReport := ProbeDirectory(t.Context(), client, srvDrift.URL+"/v3/stream")
	if !driftReport.Reachable || driftReport.Authorized || driftReport.Error == "" {
		t.Fatalf("unknown field drift must fail decode: %+v", driftReport)
	}

	downReport := ProbeDirectory(t.Context(), client, "https://"+closedAddr+"/v3/stream")
	if downReport.Reachable || downReport.Authorized || downReport.Error == "" {
		t.Fatalf("unreachable endpoint must report reachable=false, authorized=false: %+v", downReport)
	}

	// Wire into Collector.poll() and confirm 403 never adds a cert expiry item or fabricates quorum.
	n, src, _ := network(t)
	pin := n.Pin
	pin.OnlineMode = 1
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "diag-test", InstanceID: "viewer", Generation: 1}
	c, err := NewCollector(Config{
		ProfileID: p.ProfileID,
		Pin:       pin,
		Viewer:    src,
		Store:     profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "pins")},
		Streams:   []string{srv403.URL + "/v3/stream", srvOK.URL + "/v3/stream"},
		Client:    client,
	})
	must(t, err)
	c.poll(t.Context())

	dirs := c.Directories()
	if len(dirs) != 2 {
		t.Fatalf("expected 2 directory reports, got %d", len(dirs))
	}
	if !dirs[0].Reachable || dirs[0].Authorized || dirs[0].StatusCode != 403 {
		t.Fatalf("expected first directory to be 403 unauthorized, got %+v", dirs[0])
	}
	if !dirs[1].Reachable || !dirs[1].Authorized || dirs[1].Generation != 5004 {
		t.Fatalf("expected second directory to be 200 authorized, got %+v", dirs[1])
	}
	topo := c.Topology()
	if topo.Value.Quorum.Verification == m.Verified {
		t.Fatal("directory diagnostics must never fabricate verified quorum")
	}
	// Only the authorized 200 server should contribute a directory certificate expiry item.
	certItems := 0
	for _, item := range topo.Value.Expiry {
		if strings.HasPrefix(item.Name, "Directory certificate ") {
			certItems++
			if strings.Contains(item.Subject, srv403.Listener.Addr().String()) {
				t.Fatalf("403 server must not contribute cert expiry item: %+v", item)
			}
		}
	}
	if certItems != 1 {
		t.Fatalf("expected exactly 1 authorized cert expiry item, got %d", certItems)
	}
}

func TestP09CompactedAuthorityCheckpoint(t *testing.T) {
	now := time.Now()
	at := uint64(now.Unix() - 10)
	n, err := enrollment.Init(at)
	must(t, err)
	reader, err := n.Enroll("default", "reader", at)
	must(t, err)
	_, err = n.Enroll("default", "provider", at)
	must(t, err)
	revokedDev, err := n.Enroll("default", "revoked", at)
	must(t, err)
	must(t, n.Grant("reader", "provider", at))
	n.Pin.OnlineMode = 1

	dirKey, err := crypto.NewEd25519FromSeed(n.Offline)
	must(t, err)
	rootKey, err := crypto.FromSeed(4, n.Seed)
	must(t, err)

	must(t, n.Revoke(w.ID(revokedDev)))
	tombRec, err := rootKey.Sign(w.Body{
		Kind: 10, Suite: 1, Sequence: 1, Start: at, End: n.End,
		Fields: w.RevocationTombstone{Zone: n.Pin.Authority.Zone, TargetKind: 1, Target: w.ID(revokedDev), Reason: 1},
	})
	must(t, err)
	tombRaw, err := tombRec.Marshal()
	must(t, err)
	tombs := [][]byte{tombRaw}

	// Capture cold pin before advancing compacted floor past 5,000 generations.
	coldPin := n.Pin
	must(t, n.AdvanceMinimum(5000, at+1))

	prevAnchor := w.ID{0xaa}
	raw5000, err := n.OnlineRecords(1, 5000, prevAnchor, tombs, at+2)
	must(t, err)
	z5000, err := enrollment.VerifyZone(raw5000, coldPin, at+2)
	must(t, err)
	_, sid5000, err := z5000.Checkpoint(dirKey, w.ID{0xbb})
	must(t, err)
	z5000.Pin.Snapshot = sid5000
	view5000, _, err := z5000.Publish(dirKey, w.ID(reader), at+2, enrollment.Cursor{})
	must(t, err)

	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "compacted", InstanceID: "reader", Generation: 1}
	c, err := NewCollector(Config{
		ProfileID: p.ProfileID,
		Pin:       coldPin,
		Viewer:    w.ID(reader),
		Store:     profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "pins")},
		Streams:   []string{"https://dir.example.com/v3/stream"},
		Client:    &http.Client{},
	})
	must(t, err)

	// Cold sync directly to compacted generation 5000 via Collector.apply.
	must(t, c.apply(view5000))
	st := c.CollectorStatus()
	if st.Generation != 5000 || st.CheckpointFloor != 5000 || st.CheckpointID != formatIDHex(z5000.Pin.Checkpoint) || st.ViewSequence == 0 || st.ObservationRevision != 1 {
		t.Fatalf("unexpected compacted CollectorStatus: %+v", st)
	}

	// Known-bad control: corrupt the compacted checkpoint chain link (Previous) in a fresh cold collector.
	badView := make([][]byte, len(view5000))
	copy(badView, view5000)
	corrupted := false
	for i, raw := range badView {
		rec, err := w.Parse(raw)
		must(t, err)
		if rec.Body.Kind == w.KindAuthorityCheckpoint {
			cp := rec.Body.Fields.(w.AuthorityCheckpoint)
			cp.Previous[0] ^= 0xff
			rec.Body.Fields = cp
			// Re-sign with a mismatched anchor or tamper raw bytes so link/signature fails.
			badBytes := slices.Clone(raw)
			badBytes[len(badBytes)-1] ^= 0x01
			badView[i] = badBytes
			corrupted = true
		}
	}
	if !corrupted {
		t.Fatal("failed to locate AuthorityCheckpoint in compacted view")
	}

	badCollector, err := NewCollector(Config{
		ProfileID: p.ProfileID,
		Pin:       coldPin,
		Viewer:    w.ID(reader),
		Store:     profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "bad-pins")},
		Streams:   []string{"https://dir.example.com/v3/stream"},
		Client:    &http.Client{},
	})
	must(t, err)
	if err := badCollector.apply(badView); err == nil {
		t.Fatal("expected corrupted compacted checkpoint to fail closed")
	}
	if badCollector.CollectorStatus().Generation != 0 {
		t.Fatalf("failed compacted apply mutated status: %+v", badCollector.CollectorStatus())
	}

	// Known-bad control 2: validly signed checkpoint at generation 5001 whose Previous does NOT link to 5000.
	brokenLinkRaw, err := n.OnlineRecords(1, 5001, w.ID{0xcc}, tombs, at+3)
	must(t, err)
	brokenPin := z5000.Pin
	brokenPin.Checkpoint = w.ID{0xcc}
	zBroken, err := enrollment.VerifyZone(brokenLinkRaw, brokenPin, at+3)
	must(t, err)
	brokenView, _, err := zBroken.Publish(dirKey, w.ID(reader), at+3, enrollment.Cursor{})
	must(t, err)
	if err := c.apply(brokenView); err == nil {
		t.Fatal("expected broken checkpoint link (5001 not linking to 5000) to fail closed")
	}
	if c.CollectorStatus().Generation != 5000 {
		t.Fatalf("broken checkpoint link mutated generation: %+v", c.CollectorStatus())
	}
}

func TestP09PQStrictProjectionAndUnknownPeerReadiness(t *testing.T) {
	now := time.Now()
	at := uint64(now.Unix() - 5)

	nPQ, err := enrollment.InitProfile(at, w.ProfilePQStrict)
	must(t, err)
	reader, err := nPQ.Enroll("default", "reader", at)
	must(t, err)
	_, err = nPQ.Enroll("default", "provider", at)
	must(t, err)
	must(t, nPQ.Grant("reader", "provider", at))

	// Offline Mode 0 bundle projection.
	bundleBytes, err := nPQ.Build(at)
	must(t, err)
	tmpDir := t.TempDir()
	bundlePath := filepath.Join(tmpDir, "bundle-pq.ndx")
	pinPath := filepath.Join(tmpDir, "pin.json")
	pinJSON, err := json.Marshal(nPQ.Pin)
	must(t, err)
	must(t, os.WriteFile(bundlePath, bundleBytes, 0600))
	must(t, os.WriteFile(pinPath, pinJSON, 0600))

	obs, bundleStatus, err := InspectBundleStatus(bundlePath, pinPath, now)
	must(t, err)
	if bundleStatus.SecurityProfile != SecurityProfilePQStrict || bundleStatus.ProfileCode != w.ProfilePQStrict {
		t.Fatalf("expected PQ_STRICT profile projection, got %+v", bundleStatus)
	}
	if bundleStatus.PeerRuntimeReadiness != PeerReadinessUnknown {
		t.Fatalf("peer runtime readiness must remain unknown from manifest alone, got %q", bundleStatus.PeerRuntimeReadiness)
	}
	if !strings.Contains(obs.Value.Authority, "PQ_STRICT") {
		t.Fatalf("expected Authority to display PQ_STRICT, got %q", obs.Value.Authority)
	}

	// Online Mode 1 Collector projection + known-bad downgrade rejection.
	nPQ.Pin.OnlineMode = 1
	dirKey, err := crypto.NewEd25519FromSeed(nPQ.Offline)
	must(t, err)
	raw1, err := nPQ.OnlineRecords(1, 1, w.ID{}, nil, at)
	must(t, err)
	z1, err := enrollment.VerifyZone(raw1, nPQ.Pin, at)
	must(t, err)
	view1, cur1, err := z1.Publish(dirKey, w.ID(reader), at, enrollment.Cursor{})
	must(t, err)

	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "pq-test", InstanceID: "reader", Generation: 1}
	c, err := NewCollector(Config{
		ProfileID: p.ProfileID,
		Pin:       nPQ.Pin,
		Viewer:    w.ID(reader),
		Store:     profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "pins")},
		Streams:   []string{"https://dir.example.com/v3/stream"},
		Client:    &http.Client{},
	})
	must(t, err)
	must(t, c.apply(view1))

	st := c.CollectorStatus()
	if st.SecurityProfile != SecurityProfilePQStrict || st.ProfileCode != w.ProfilePQStrict || st.PeerRuntimeReadiness != PeerReadinessUnknown {
		t.Fatalf("unexpected online PQ_STRICT CollectorStatus: %+v", st)
	}

	// Known-bad control: validly signed downgrade from PQ_STRICT to STANDARD must fail closed.
	must(t, nPQ.SetProfile(w.ProfileStandard, at+1))
	rawDowngrade, err := nPQ.OnlineRecords(1, 2, z1.Pin.Checkpoint, nil, at+1)
	must(t, err)
	pubPin := z1.Pin
	pubPin.Profile = w.ProfileStandard
	zDown, err := enrollment.VerifyZone(rawDowngrade, pubPin, at+1)
	must(t, err)
	downView, _, err := zDown.Publish(dirKey, w.ID(reader), at+1, cur1)
	must(t, err)

	err = c.apply(downView)
	var wireErr *w.Error
	if !errors.As(err, &wireErr) || wireErr.Code != w.POLICY {
		t.Fatalf("expected POLICY error on PQ_STRICT downgrade, got %v", err)
	}
	if c.CollectorStatus().SecurityProfile != SecurityProfilePQStrict || c.CollectorStatus().Generation != 1 {
		t.Fatalf("downgrade attempt mutated collector state: %+v", c.CollectorStatus())
	}
}

func TestP09SameGenerationViewSequenceEvents(t *testing.T) {
	at := uint64(time.Now().Unix() - 5)
	n, src, ref := network(t)
	n.Pin.OnlineMode = 1

	// Register a relay ID on the manifest so a mapping is permitted in PeerView.
	relayID := w.ID{0x42}
	rMan, err := w.Parse(n.Manifest)
	must(t, err)
	man := rMan.Body.Fields.(w.NetworkManifest)
	man.Relays = w.IDs{relayID}
	rootKey, err := crypto.FromSeed(4, n.Seed)
	must(t, err)
	manRec, err := rootKey.Sign(w.Body{
		Suite: 1, Kind: w.KindNetworkManifest, Sequence: rMan.Body.Sequence + 1,
		Start: rMan.Body.Start, End: rMan.Body.End, Fields: man,
	})
	must(t, err)
	n.Manifest, err = manRec.Marshal()
	must(t, err)

	dirKey, err := crypto.NewEd25519FromSeed(n.Offline)
	must(t, err)
	raw1, err := n.OnlineRecords(1, 1, w.ID{}, nil, at)
	must(t, err)
	z1, err := enrollment.VerifyZone(raw1, n.Pin, at)
	must(t, err)

	view1, cur1, err := z1.Publish(dirKey, src, at, enrollment.Cursor{})
	must(t, err)

	// Same-generation /v3/mappings update (generation remains 1, ViewSequence increments).
	mapping := enrollment.Mapping{
		Viewer:  src,
		Handle:  w.Handle{Device: ref.Provider, Server: relayID, Value: w.Nonce{1, 2, 3, 4}},
		Expires: at + 45,
	}
	view2, cur2, err := z1.Publish(dirKey, src, at+1, cur1, mapping)
	must(t, err)
	if cur2.Generation != cur1.Generation || cur2.ViewSequence <= cur1.ViewSequence {
		t.Fatalf("expected same generation with advancing view sequence: cur1=%+v cur2=%+v", cur1, cur2)
	}

	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "same-gen", InstanceID: "viewer", Generation: 1}
	bus := events.New(16)
	must(t, bus.SwitchSource(p))
	c, err := NewCollector(Config{
		ProfileID: p.ProfileID,
		Pin:       n.Pin,
		Viewer:    src,
		Store:     profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "pins")},
		Streams:   []string{"https://dir.example.com/v3/stream"},
		Client:    &http.Client{},
		Bus:       bus,
	})
	must(t, err)

	must(t, c.apply(view1))
	st1 := c.CollectorStatus()
	must(t, c.apply(view2))
	st2 := c.CollectorStatus()

	if st1.Generation != 1 || st2.Generation != 1 {
		t.Fatalf("expected generation 1 for both updates: %+v %+v", st1, st2)
	}
	if st2.ViewSequence <= st1.ViewSequence || st2.ObservationRevision != st1.ObservationRevision+1 {
		t.Fatalf("expected advancing ViewSequence and ObservationRevision: st1=%+v st2=%+v", st1, st2)
	}

	evs, err := bus.Replay(p, 0)
	must(t, err)
	if len(evs) != 2 {
		t.Fatalf("expected 2 topology events, got %d (%+v)", len(evs), evs)
	}
	want1 := fmt.Sprintf("1:%d:1", st1.ViewSequence)
	want2 := fmt.Sprintf("1:%d:2", st2.ViewSequence)
	if evs[0].Payload != want1 || evs[1].Payload != want2 || evs[0].Payload == evs[1].Payload {
		t.Fatalf("expected distinct gen:seq:rev payloads %q and %q, got %q and %q", want1, want2, evs[0].Payload, evs[1].Payload)
	}
}

func TestP09RelayClientDiagnostics(t *testing.T) {
	at := time.Now().Unix()

	t.Run("draining-and-reload-error", func(t *testing.T) {
		srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/diagnostics" {
				rw.WriteHeader(http.StatusNotFound)
				return
			}
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(rw, `{"active_sessions":3,"active_connections":4,"trust_revision":9,"draining":true,"cert_not_after_unix":%d,"last_reload_error":"DENIED: invalid relay trust","last_reload_unix":%d}`, at+1800, at-5)
		}))
		defer srv.Close()

		rc, err := NewRelayClient(RelayConfig{Endpoint: srv.URL, Client: srv.Client()})
		must(t, err)
		rep, err := rc.Diagnostics(t.Context())
		must(t, err)
		if !rep.Reachable || !rep.Authorized || rep.PathUsed != "/diagnostics" || !rep.Draining || rep.TrustRevision != 9 || rep.ActiveSessions != 3 || rep.ActiveConnections != 4 || rep.LastReloadError != "DENIED: invalid relay trust" || rep.LastReloadUnix != at-5 {
			t.Fatalf("unexpected relay report: %+v", rep)
		}
	})

	t.Run("v1-diagnostics-fallback-on-404", func(t *testing.T) {
		var calls []string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			calls = append(calls, r.URL.Path)
			if r.URL.Path == "/v1/diagnostics" {
				rw.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(rw, `{"active_sessions":1,"active_connections":1,"trust_revision":2,"draining":false,"cert_not_after_unix":%d,"last_reload_error":"","last_reload_unix":0}`, at+600)
				return
			}
			rw.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		rc, err := NewRelayClient(RelayConfig{Endpoint: srv.URL, Client: srv.Client()})
		must(t, err)
		rep, err := rc.Diagnostics(t.Context())
		must(t, err)
		if !rep.Authorized || rep.PathUsed != "/v1/diagnostics" || len(calls) != 2 || calls[0] != "/diagnostics" || calls[1] != "/v1/diagnostics" {
			t.Fatalf("expected /diagnostics -> /v1/diagnostics fallback, got calls=%v rep=%+v", calls, rep)
		}
	})

	t.Run("unauthorized-403-rejected-without-fallback", func(t *testing.T) {
		var count atomic.Int32
		srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			count.Add(1)
			http.Error(rw, "denied", http.StatusForbidden)
		}))
		defer srv.Close()

		rc, err := NewRelayClient(RelayConfig{Endpoint: srv.URL, Client: srv.Client()})
		must(t, err)
		rep, err := rc.Diagnostics(t.Context())
		if !errors.Is(err, ErrRelayUnauthorized) {
			t.Fatalf("expected ErrRelayUnauthorized, got %v", err)
		}
		if !rep.Reachable || rep.Authorized || rep.StatusCode != 403 || rep.TrustRevision != 0 {
			t.Fatalf("403 report must be reachable=true, authorized=false: %+v", rep)
		}
		if count.Load() != 1 {
			t.Fatalf("403 must not retry /v1/diagnostics, got %d requests", count.Load())
		}
	})

	t.Run("known-bad-configs-and-unknown-field", func(t *testing.T) {
		if _, err := NewRelayClient(RelayConfig{Endpoint: "http://127.0.0.1:8443"}); err == nil {
			t.Fatal("expected non-https relay endpoint rejection")
		}
		if _, err := NewRelayClient(RelayConfig{Endpoint: "https://relay.example.com/v1/relay"}); err == nil {
			t.Fatal("expected unsupported relay path rejection")
		}
		srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			fmt.Fprint(rw, `{"active_sessions":1,"unknown_field":true}`)
		}))
		defer srv.Close()
		rc, err := NewRelayClient(RelayConfig{Endpoint: srv.URL, Client: srv.Client()})
		must(t, err)
		rep, err := rc.Diagnostics(t.Context())
		if err == nil || rep.Authorized {
			t.Fatalf("expected unknown field rejection, got rep=%+v err=%v", rep, err)
		}
	})
}

func TestP09MetricsParserAllowlistBoundsAndRates(t *testing.T) {
	t.Run("allowlist-enforcement", func(t *testing.T) {
		body := strings.Join([]string{
			"# HELP ndx_ipd_generation Current committed signed authority generation.",
			"# TYPE ndx_ipd_generation gauge",
			"ndx_ipd_generation 5004",
			"# TYPE go_goroutines gauge",
			"go_goroutines 42",
			`evil_high_card{user="alice"} 999`,
			"# TYPE ndx_ipd_auth_failures_total counter",
			"ndx_ipd_auth_failures_total 7",
			"",
		}, "\n")
		snap, err := ParseMetrics(strings.NewReader(body), DirectoryMetricsAllowlist(), MaxMetricsBytes)
		must(t, err)
		if snap.FilteredCount != 2 || len(snap.Samples) != 2 {
			t.Fatalf("expected 2 allowlisted samples and 2 filtered, got samples=%d filtered=%d", len(snap.Samples), snap.FilteredCount)
		}
		if v, ok := snap.Value("ndx_ipd_generation"); !ok || v != 5004 {
			t.Fatalf("missing ndx_ipd_generation: ok=%v v=%v", ok, v)
		}
		if _, ok := snap.Value("go_goroutines"); ok {
			t.Fatal("non-allowlisted metric leaked into snapshot")
		}
	})

	t.Run("oversized-and-malformed-rejected", func(t *testing.T) {
		oversized := strings.Repeat("ndx_ipd_generation 1\n", 100)
		if _, err := ParseMetrics(strings.NewReader(oversized), DirectoryMetricsAllowlist(), 64); !errors.Is(err, ErrMetricsTooLarge) {
			t.Fatalf("expected ErrMetricsTooLarge, got %v", err)
		}
		for _, bad := range []string{
			"ndx_ipd_generation NaN\n",
			"ndx_ipd_generation +Inf\n",
			"ndx_ipd_generation 1\nndx_ipd_generation 2\n",
			`ndx_relay_forwarding_drops_total{reason="unterminated} 1` + "\n",
		} {
			if _, err := ParseMetrics(strings.NewReader(bad), DefaultMetricsAllowlist(), MaxMetricsBytes); !errors.Is(err, ErrMetricsInvalid) {
				t.Fatalf("expected ErrMetricsInvalid for %q, got %v", bad, err)
			}
		}
	})

	t.Run("counter-rates-and-non-negative-reset", func(t *testing.T) {
		t0 := time.Unix(1800000000, 0)
		s1, err := ParseMetrics(strings.NewReader("ndx_ipd_auth_failures_total 10\nndx_ipd_generation 5000\n"), DirectoryMetricsAllowlist(), MaxMetricsBytes)
		must(t, err)
		s1.ObservedAt = t0

		s2, err := ParseMetrics(strings.NewReader("ndx_ipd_auth_failures_total 35\nndx_ipd_generation 5001\n"), DirectoryMetricsAllowlist(), MaxMetricsBytes)
		must(t, err)
		s2.ObservedAt = t0.Add(10 * time.Second)

		rates := ComputeCounterRates(s1, s2)
		r, ok := rates["ndx_ipd_auth_failures_total"]
		if !ok || r.Reset || r.Delta != 25 || r.RatePerSec != 2.5 {
			t.Fatalf("unexpected counter rate: ok=%v rate=%+v", ok, r)
		}
		if _, hasGauge := rates["ndx_ipd_generation"]; hasGauge {
			t.Fatal("gauges must not produce counter rates")
		}

		// Daemon restart counter reset (35 -> 4) must clamp cleanly to non-negative zero with Reset=true.
		s3, err := ParseMetrics(strings.NewReader("ndx_ipd_auth_failures_total 4\nndx_ipd_generation 5001\n"), DirectoryMetricsAllowlist(), MaxMetricsBytes)
		must(t, err)
		s3.ObservedAt = t0.Add(20 * time.Second)
		resetRates := ComputeCounterRates(s2, s3)
		rr, ok := resetRates["ndx_ipd_auth_failures_total"]
		if !ok || !rr.Reset || rr.Delta != 0 || rr.RatePerSec != 0 {
			t.Fatalf("counter reset must yield non-negative zero delta with Reset=true: ok=%v rate=%+v", ok, rr)
		}
	})

	t.Run("metrics-client-loopback-and-history-bounds", func(t *testing.T) {
		// Known-bad: non-loopback node metrics endpoints must be rejected.
		for _, bad := range []string{
			"http://203.0.113.10:9100/metrics",
			"http://metrics.example.com:9100/metrics",
			"http://0.0.0.0:9100/metrics",
		} {
			if _, err := NewMetricsClient(MetricsConfig{Source: MetricsSourceNode, Endpoint: bad}); err == nil {
				t.Fatalf("expected non-loopback node endpoint %q to be rejected", bad)
			}
		}

		var counter atomic.Uint64
		var return403 atomic.Bool
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if return403.Load() {
				rw.WriteHeader(http.StatusForbidden)
				return
			}
			n := counter.Add(5)
			fmt.Fprintf(rw, "# TYPE ndx_netd_generation gauge\nndx_netd_generation 5004\n# TYPE ndx_netd_renewal_failures_total counter\nndx_netd_renewal_failures_total %d\nunknown_metric 1\n", n)
		}))
		defer srv.Close()

		mc, err := NewMetricsClient(MetricsConfig{
			Source:     MetricsSourceNode,
			Endpoint:   srv.URL + "/metrics",
			Client:     srv.Client(),
			MaxHistory: 2,
		})
		must(t, err)

		for i := 0; i < 3; i++ {
			time.Sleep(2 * time.Millisecond)
			snap, err := mc.Scrape(t.Context())
			must(t, err)
			if snap.FilteredCount != 1 {
				t.Fatalf("expected 1 filtered unknown metric, got %d", snap.FilteredCount)
			}
			if i > 0 {
				rate, ok := snap.Rates["ndx_netd_renewal_failures_total"]
				if !ok || rate.Delta != 5 || rate.RatePerSec <= 0 {
					t.Fatalf("expected positive rate delta=5 on scrape %d, got ok=%v rate=%+v", i, ok, rate)
				}
			}
		}
		if got := len(mc.History()); got != 2 {
			t.Fatalf("expected bounded history of 2, got %d", got)
		}

		return403.Store(true)
		if _, err := mc.Scrape(t.Context()); !errors.Is(err, ErrMetricsUnauthorized) {
			t.Fatalf("expected ErrMetricsUnauthorized on 403, got %v", err)
		}
	})
}

func TestP09ContractFixturesIntegrity(t *testing.T) {
	base := filepath.Join("..", "..", "contracts", "testdata")

	// 1. ndx-ip 842faee fixtures decode through production decoders.
	ndxDir := filepath.Join(base, "ndxip", "842faee")
	dirDiagRaw, err := os.ReadFile(filepath.Join(ndxDir, "directory-diagnostics.json"))
	must(t, err)
	dirDiag, err := DecodeDirectoryDiagnostics(bytes.NewReader(dirDiagRaw))
	must(t, err)
	if dirDiag.Mode != 2 || dirDiag.Generation != 5004 || dirDiag.RaftID != 1 || dirDiag.RaftLeader != 1 || dirDiag.AdminCount != 2 || dirDiag.ViewerCount != 6 || dirDiag.CertNotAfterUnix <= 0 {
		t.Fatalf("unexpected directory-diagnostics fixture decode: %+v", dirDiag)
	}
	// Field-corruption anti-drift check.
	corruptedDir := bytes.Replace(dirDiagRaw, []byte(`"raft_leader"`), []byte(`"leader_id"`), 1)
	if _, err := DecodeDirectoryDiagnostics(bytes.NewReader(corruptedDir)); err == nil {
		t.Fatal("corrupted directory-diagnostics field must fail strict decode")
	}

	relayDiagRaw, err := os.ReadFile(filepath.Join(ndxDir, "relay-diagnostics.json"))
	must(t, err)
	relayDiag, err := DecodeRelayDiagnostics(bytes.NewReader(relayDiagRaw))
	must(t, err)
	if relayDiag.ActiveSessions != 4 || relayDiag.ActiveConnections != 5 || relayDiag.TrustRevision != 12 || relayDiag.Draining || relayDiag.CertNotAfterUnix <= 0 {
		t.Fatalf("unexpected relay-diagnostics fixture decode: %+v", relayDiag)
	}
	corruptedRelay := bytes.Replace(relayDiagRaw, []byte(`"trust_revision"`), []byte(`"revision"`), 1)
	if _, err := DecodeRelayDiagnostics(bytes.NewReader(corruptedRelay)); err == nil {
		t.Fatal("corrupted relay-diagnostics field must fail strict decode")
	}

	for _, tc := range []struct {
		file      string
		allowlist map[string]MetricKind
		wantCount int
	}{
		{"directory-metrics.prom", DirectoryMetricsAllowlist(), 10},
		{"relay-metrics.prom", RelayMetricsAllowlist(), 13},
		{"node-metrics.prom", NodeMetricsAllowlist(), 12},
	} {
		raw, err := os.ReadFile(filepath.Join(ndxDir, tc.file))
		must(t, err)
		snap, err := ParseMetrics(bytes.NewReader(raw), tc.allowlist, MaxMetricsBytes)
		must(t, err)
		if snap.FilteredCount != 0 || len(snap.Samples) != tc.wantCount {
			t.Fatalf("%s: got samples=%d filtered=%d want samples=%d filtered=0", tc.file, len(snap.Samples), snap.FilteredCount, tc.wantCount)
		}
	}

	// 2. Sentinel 7dfb59f fixtures JSON validity and key producer-shape invariants.
	snDir := filepath.Join(base, "sentinel", "7dfb59f")
	snFiles := []string{
		"companion-identity.json", "companion-capabilities.json", "companion-diagnostics.json",
		"companion-kits.json", "companion-flows.json", "server-identity.json",
		"server-capabilities.json", "server-kits.json", "server-flows.json",
		"executions-page.json", "execution-detail.json", "execution-logs.json",
		"proposals-client.json", "operator-proposals.json", "mesh-health.json",
		"mesh-inventory.json", "mesh-flows.json", "error-envelope.json", "manifest.json",
	}
	for _, name := range snFiles {
		raw, err := os.ReadFile(filepath.Join(snDir, name))
		must(t, err)
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("invalid JSON in %s: %v", name, err)
		}
	}

	// Verify operator-proposals.json and mesh-flows.json are bare JSON arrays.
	for _, bareArray := range []string{"operator-proposals.json", "mesh-flows.json"} {
		raw, err := os.ReadFile(filepath.Join(snDir, bareArray))
		must(t, err)
		var items []map[string]any
		if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
			t.Fatalf("%s must be a non-empty bare JSON array: err=%v len=%d", bareArray, err, len(items))
		}
	}
	// Verify mesh-health.json identity parses as a real ndi: DeviceID.
	mhRaw, err := os.ReadFile(filepath.Join(snDir, "mesh-health.json"))
	must(t, err)
	var mh struct {
		Identity   string `json:"identity"`
		Generation uint64 `json:"generation"`
	}
	must(t, json.Unmarshal(mhRaw, &mh))
	if _, err := identity.ParseDeviceID(mh.Identity); err != nil {
		t.Fatalf("mesh-health.json identity %q is not a valid ndi: device ID: %v", mh.Identity, err)
	}
	// Verify capabilities fixtures use dotted keys, not obsolete Features[].
	for _, capFile := range []string{"companion-capabilities.json", "server-capabilities.json"} {
		raw, err := os.ReadFile(filepath.Join(snDir, capFile))
		must(t, err)
		var doc map[string]any
		must(t, json.Unmarshal(raw, &doc))
		if _, ok := doc["execution.history.durable"]; !ok {
			t.Fatalf("%s missing dotted capability key execution.history.durable", capFile)
		}
		if _, obsolete := doc["Features"]; obsolete {
			t.Fatalf("%s must not contain obsolete Features field", capFile)
		}
	}

	// 3. Pulse v1 fixtures JSON validity and schema markers.
	pulseDir := filepath.Join(base, "pulse", "v1")
	for file, wantSchema := range map[string]string{
		"kit-observation.json":     "ndx.kit-pulse.v1",
		"migration-candidate.json": "ndx.migration-candidate.v1",
	} {
		raw, err := os.ReadFile(filepath.Join(pulseDir, file))
		must(t, err)
		var doc map[string]any
		must(t, json.Unmarshal(raw, &doc))
		if doc["schema"] != wantSchema {
			t.Fatalf("%s schema = %v, want %q", file, doc["schema"], wantSchema)
		}
	}
}

// TestP09LiveBinariesOptional exercises real ndx-relay and ndx-ipd binaries when
// NDX_LIVE_BIN_DIR is provided (or binaries exist on PATH). It skips cleanly when
// binaries are absent so standard unit-test environments remain self-contained.
func TestP09LiveBinariesOptional(t *testing.T) {
	binDir := os.Getenv("NDX_LIVE_BIN_DIR")
	findBin := func(name string) string {
		if binDir != "" {
			p := filepath.Join(binDir, name)
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				return p
			}
		}
		p, err := exec.LookPath(name)
		if err != nil {
			return ""
		}
		return p
	}
	relayBin := findBin("ndx-relay")
	ipdBin := findBin("ndx-ipd")
	if relayBin == "" && ipdBin == "" {
		t.Skip("live ndx-relay / ndx-ipd binaries not configured (set NDX_LIVE_BIN_DIR to enable)")
	}

	tmp := t.TempDir()
	caCert, caKey, caPEM := generateTestCA(t)
	caPath := filepath.Join(tmp, "ca.pem")
	must(t, os.WriteFile(caPath, caPEM, 0600))
	roots := x509.NewCertPool()
	roots.AddCert(caCert)

	srvCertPath, srvKeyPath, srvSPKI := generateTestLeaf(t, tmp, "server", caCert, caKey, x509.ExtKeyUsageServerAuth)
	okCertPath, okKeyPath, okSPKI := generateTestLeaf(t, tmp, "viewer", caCert, caKey, x509.ExtKeyUsageClientAuth)
	badCertPath, badKeyPath, _ := generateTestLeaf(t, tmp, "unauth", caCert, caKey, x509.ExtKeyUsageClientAuth)

	if relayBin != "" {
		t.Run("live-ndx-relay", func(t *testing.T) {
			at := uint64(time.Now().Unix() - 5)
			n, err := enrollment.Init(at)
			must(t, err)
			trustRaw, err := json.Marshal(struct {
				Pin  any
				Root []byte
			}{Pin: n.Pin.Authority, Root: n.Root})
			must(t, err)
			trustPath := filepath.Join(tmp, "relay-trust.json")
			must(t, os.WriteFile(trustPath, trustRaw, 0600))

			addr := freeLoopbackAddr(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			cmd := exec.CommandContext(ctx, relayBin, "serve",
				"--listen", addr,
				"--tls-cert", srvCertPath,
				"--tls-key", srvKeyPath,
				"--pin", hex.EncodeToString(srvSPKI[:]),
				"--network", hex.EncodeToString(n.Pin.Network[:]),
				"--trust", trustPath,
				"--diagnostics-spki", hex.EncodeToString(okSPKI[:]),
				"--diagnostics-ca", caPath,
			)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			must(t, cmd.Start())
			defer func() {
				cancel()
				_ = cmd.Wait()
			}()

			rc, err := NewRelayClient(RelayConfig{
				Endpoint:  "https://" + addr,
				Cert:      okCertPath,
				Key:       okKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   2 * time.Second,
			})
			must(t, err)

			var rep RelayReport
			deadline := time.Now().Add(5 * time.Second)
			for {
				rep, err = rc.Diagnostics(t.Context())
				if err == nil && rep.Authorized {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("live ndx-relay diagnostics did not become ready: err=%v rep=%+v stderr=%s", err, rep, stderr.String())
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !rep.Reachable || !rep.Authorized || rep.TrustRevision < 1 || rep.Draining || rep.CertNotAfterUnix <= 0 {
				t.Fatalf("unexpected live ndx-relay report: %+v", rep)
			}

			// Scrape live /metrics via MetricsClient.
			mc, err := NewMetricsClient(MetricsConfig{
				Source:    MetricsSourceRelay,
				Endpoint:  "https://" + addr + "/metrics",
				Cert:      okCertPath,
				Key:       okKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   2 * time.Second,
			})
			must(t, err)
			snap, err := mc.Scrape(t.Context())
			must(t, err)
			if v, ok := snap.Value("ndx_relay_trust_revision"); !ok || v < 1 {
				t.Fatalf("missing ndx_relay_trust_revision in live scrape: %+v", snap)
			}

			// Known-bad control: unauthorized client cert gets 403 from live ndx-relay.
			unauthRC, err := NewRelayClient(RelayConfig{
				Endpoint:  "https://" + addr,
				Cert:      badCertPath,
				Key:       badKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   2 * time.Second,
			})
			must(t, err)
			badRep, err := unauthRC.Diagnostics(t.Context())
			if !errors.Is(err, ErrRelayUnauthorized) || badRep.Authorized || badRep.StatusCode != 403 {
				t.Fatalf("expected 403 ErrRelayUnauthorized from live ndx-relay, got err=%v rep=%+v", err, badRep)
			}
		})
	}

	if ipdBin != "" {
		t.Run("live-ndx-ipd", func(t *testing.T) {
			at := uint64(time.Now().Unix() - 5)
			n, err := enrollment.InitProfile(at, w.ProfilePQStrict)
			must(t, err)
			reader, err := n.Enroll("default", "reader", at)
			must(t, err)
			_, err = n.Enroll("default", "provider", at)
			must(t, err)
			must(t, n.Grant("reader", "provider", at))
			n.Pin.OnlineMode = 1
			records, err := n.OnlineRecords(1, 1, w.ID{}, nil, at)
			must(t, err)

			boot := map[string]any{
				"Pin":           n.Pin,
				"DirectorySeed": n.Offline,
				"CA":            string(caPEM),
				"Admins":        []string{hex.EncodeToString(okSPKI[:])},
				"Viewers":       map[string]string{hex.EncodeToString(okSPKI[:]): identity.DeviceID(reader).String()},
				"Records":       records,
			}
			bootRaw, err := json.Marshal(boot)
			must(t, err)
			bootPath := filepath.Join(tmp, "ipd-bootstrap.json")
			must(t, os.WriteFile(bootPath, bootRaw, 0600))
			dataDir := filepath.Join(tmp, "ipd-data")
			must(t, os.MkdirAll(dataDir, 0700))

			addr := freeLoopbackAddr(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			cmd := exec.CommandContext(ctx, ipdBin, "serve",
				"--mode", "1",
				"--listen", addr,
				"--data-dir", dataDir,
				"--bootstrap", bootPath,
				"--tls-cert", srvCertPath,
				"--tls-key", srvKeyPath,
			)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			must(t, cmd.Start())
			defer func() {
				cancel()
				_ = cmd.Wait()
			}()

			// Authorized Collector + ProbeDirectory + MetricsClient against live ndx-ipd.
			p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "live-ipd", InstanceID: "reader", Generation: 1}
			col, err := NewCollector(Config{
				ProfileID: p.ProfileID,
				Pin:       n.Pin,
				Viewer:    w.ID(reader),
				Store:     profiles.PinStore{Target: p, Path: filepath.Join(tmp, "live-pins")},
				Streams:   []string{"https://" + addr + "/v3/stream"},
				Cert:      okCertPath,
				Key:       okKeyPath,
				Roots:     roots,
			})
			must(t, err)

			deadline := time.Now().Add(5 * time.Second)
			var report DirectoryReport
			for {
				report = ProbeDirectory(t.Context(), col.cfg.Client, "https://"+addr+"/v3/stream")
				if report.Authorized {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("live ndx-ipd /v3/diagnostics did not become ready: rep=%+v stderr=%s", report, stderr.String())
				}
				time.Sleep(50 * time.Millisecond)
			}
			if report.Mode != 1 || report.Generation != 1 || report.AdminCount != 1 || report.ViewerCount < 1 || report.CertNotAfterUnix <= 0 {
				t.Fatalf("unexpected live ndx-ipd report: %+v", report)
			}

			// Known-bad control: unauthorized client cert gets 403 from live ndx-ipd.
			unauthCol, err := NewCollector(Config{
				ProfileID: p.ProfileID,
				Pin:       n.Pin,
				Viewer:    w.ID(reader),
				Store:     profiles.PinStore{Target: p, Path: filepath.Join(tmp, "unauth-pins")},
				Streams:   []string{"https://" + addr + "/v3/stream"},
				Cert:      badCertPath,
				Key:       badKeyPath,
				Roots:     roots,
			})
			must(t, err)
			badReport := ProbeDirectory(t.Context(), unauthCol.cfg.Client, "https://"+addr+"/v3/stream")
			if !badReport.Reachable || badReport.Authorized || badReport.StatusCode != 403 {
				t.Fatalf("expected 403 unauthorized from live ndx-ipd, got %+v", badReport)
			}

			// Scrape live /v3/metrics via MetricsClient.
			mc, err := NewMetricsClient(MetricsConfig{
				Source:   MetricsSourceDirectory,
				Endpoint: "https://" + addr + "/v3/metrics",
				Cert:     okCertPath,
				Key:      okKeyPath,
				Roots:    roots,
				Timeout:  2 * time.Second,
			})
			must(t, err)
			snap, err := mc.Scrape(t.Context())
			must(t, err)
			if v, ok := snap.Value("ndx_ipd_generation"); !ok || v != 1 {
				t.Fatalf("missing ndx_ipd_generation in live scrape: %+v", snap)
			}
			if v, ok := snap.Value("ndx_ipd_auth_failures_total"); !ok || v < 1 {
				t.Fatalf("expected ndx_ipd_auth_failures_total >= 1 after 403 probe, got ok=%v v=%v", ok, v)
			}
		})
	}
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	must(t, err)
	addr := ln.Addr().String()
	must(t, ln.Close())
	return addr
}

func generateTestCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ndx-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	must(t, err)
	cert, err := x509.ParseCertificate(der)
	must(t, err)
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, pemBytes
}

func generateTestLeaf(t *testing.T, dir, name string, ca *x509.Certificate, caKey *ecdsa.PrivateKey, eku x509.ExtKeyUsage) (certPath, keyPath string, spki [32]byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	must(t, err)
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	must(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: name},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(24 * time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{eku},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca, &key.PublicKey, caKey)
	must(t, err)
	leaf, err := x509.ParseCertificate(der)
	must(t, err)
	spki = sha256.Sum256(leaf.RawSubjectPublicKeyInfo)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	must(t, err)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	certPath = filepath.Join(dir, name+".pem")
	keyPath = filepath.Join(dir, name+".key")
	must(t, os.WriteFile(certPath, certPEM, 0600))
	must(t, os.WriteFile(keyPath, keyPEM, 0600))
	return certPath, keyPath, spki
}

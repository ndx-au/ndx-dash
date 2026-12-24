package web

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

func clusterBundleFixture(t *testing.T, id, name string, peers ...string) app.Cluster {
	t.Helper()
	at := uint64(time.Now().Unix() - 2)
	n, err := enrollment.Init(at)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range peers {
		if _, err := n.Enroll("default", wire.Token(p), at); err != nil {
			t.Fatal(err)
		}
	}
	if len(peers) >= 2 {
		if err := n.Grant(wire.Token(peers[0]), wire.Token(peers[1]), at); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "bundle-"+id+".ndx")
	pinPath := filepath.Join(dir, "pin.json")
	data, err := n.Build(at)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := json.Marshal(n.Pin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bundlePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pinPath, pin, 0600); err != nil {
		t.Fatal(err)
	}
	return app.Cluster{
		ID:         id,
		Name:       name,
		Kind:       "offline",
		BundlePath: bundlePath,
		PinPath:    pinPath,
		Provenance: model.Provenance{
			SourceKind: model.SourceOffline,
			ProfileID:  id,
			InstanceID: name,
			Generation: 1,
		},
	}
}

func TestMultiClusterSwitchingAndEventHistory(t *testing.T) {
	clusterA := clusterBundleFixture(t, "cluster-a", "Alpha", "alpha-client", "alpha-api")
	clusterB := clusterBundleFixture(t, "cluster-b", "Beta", "beta-client", "beta-api")

	histDir := filepath.Join(t.TempDir(), "history")
	histPath := filepath.Join(histDir, "events.jsonl")
	hist, err := events.OpenHistory(histPath)
	if err != nil {
		t.Fatal(err)
	}

	s := &server{
		config:   config{clusters: []app.Cluster{clusterA, clusterB}},
		host:     "localhost",
		store:    preferences.Store{Path: filepath.Join(t.TempDir(), "prefs"), Principal: "local"},
		history:  hist,
		sessions: map[string]*session{},
	}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/", nil))
	if w.Code != 200 {
		t.Fatalf("GET / failed: %d %s", w.Code, w.Body.String())
	}
	html := w.Body.String()
	if !strings.Contains(html, `id="cluster-select"`) || !strings.Contains(html, "Alpha") || !strings.Contains(html, "Beta") {
		t.Fatalf("expected cluster selector in HTML")
	}
	cookie := w.Result().Cookies()[0]
	b := &browser{t, s, s.sessions[cookie.Value], cookie}

	// GET /api/clusters lists both clusters with cluster-a active.
	var listResp struct {
		Active     string        `json:"active"`
		Generation uint64        `json:"generation"`
		Clusters   []app.Cluster `json:"clusters"`
	}
	if err := json.Unmarshal([]byte(b.call("/api/clusters", "")), &listResp); err != nil {
		t.Fatal(err)
	}
	if listResp.Active != "cluster-a" || len(listResp.Clusters) != 2 || listResp.Generation == 0 {
		t.Fatalf("unexpected /api/clusters: %+v", listResp)
	}

	// Topology shows Alpha peers only, and B09 pin/snapshot cache is populated for cluster-a.
	topoA := b.call("/api/topology", "")
	if !strings.Contains(topoA, "alpha-client") || strings.Contains(topoA, "beta-client") {
		t.Fatalf("expected cluster-a topology only, got %s", topoA)
	}
	pinA, okPinA := b.clusters.Pin()
	if !okPinA || pinA == "" {
		t.Fatal("expected isolated pin cache for cluster-a")
	}

	// CSRF protection on POST /api/clusters/switch.
	badCSRF := b.request("/api/clusters/switch", fmt.Sprintf(`{"cluster_id":"cluster-b","generation":%d}`, b.target.Generation))
	badCSRF.Header.Del("X-CSRF-Token")
	b.check(badCSRF, 403)

	// B07: Omitted or zero generation on POST /api/clusters/switch MUST fail closed with 409 Conflict.
	b.check(b.request("/api/clusters/switch", `{"cluster_id":"cluster-b"}`), 409)
	b.check(b.request("/api/clusters/switch", `{"cluster_id":"cluster-b","generation":0}`), 409)

	// N06: Real streaming SSE regression test — active SSE client on Cluster A must be cancelled immediately on switch with zero cross-cluster events.
	ts := httptest.NewServer(b.server)
	defer ts.Close()
	sseReq, err := http.NewRequest("GET", ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	sseReq.Host = b.host
	sseReq.AddCookie(b.cookie)
	sseClient := &http.Client{Timeout: 3 * time.Second}
	sseResp, err := sseClient.Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()
	reader := bufio.NewReader(sseResp.Body)
	// Read initial cluster-a event from SSE stream.
	for _, prefix := range []string{"id: 1", "event: cluster", "data: {", "\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, prefix) {
			t.Fatalf("unexpected SSE line %q err=%v", line, err)
		}
	}

	// Record Cluster A provenance before switching.
	provA := b.target

	// Switch to Cluster B with explicit current generation.
	b.call("/api/clusters/switch", fmt.Sprintf(`{"cluster_id":"cluster-b","generation":%d}`, provA.Generation))

	// Active SSE stream from Cluster A must terminate cleanly with zero Cluster B events leaked.
	rest, err := io.ReadAll(reader)
	if err != nil || len(rest) != 0 {
		t.Fatalf("expected active SSE stream to close with zero cross-cluster events, got %q err=%v", string(rest), err)
	}

	// Generation must have incremented and topology + pin cache isolated to Cluster B.
	if b.target.Generation <= provA.Generation || b.target.ProfileID != "cluster-b" {
		t.Fatalf("expected generation bump and cluster-b provenance, got %+v (was %+v)", b.target, provA)
	}
	topoB := b.call("/api/topology", "")
	if !strings.Contains(topoB, "beta-client") || strings.Contains(topoB, "alpha-client") {
		t.Fatalf("expected cluster-b topology only, got %s", topoB)
	}
	pinB, okPinB := b.clusters.Pin()
	if !okPinB || pinB == "" || pinB == pinA {
		t.Fatal("expected distinct isolated pin cache for cluster-b")
	}

	// B09: Switch back to Cluster A and verify isolated snapshot/pin round-trip.
	b.call("/api/clusters/switch", fmt.Sprintf(`{"cluster_id":"cluster-a","generation":%d}`, b.target.Generation))
	topoA2 := b.call("/api/topology", "")
	if !strings.Contains(topoA2, "alpha-client") || strings.Contains(topoA2, "beta-client") {
		t.Fatalf("expected cluster-a topology after round-trip, got %s", topoA2)
	}
	pinA2, _ := b.clusters.Pin()
	if pinA2 != pinA {
		t.Fatal("expected cluster-a pin cache restored without leakage")
	}

	// Late event from Cluster A's earlier generation must be rejected with events.ErrSource.
	if err := b.bus.Publish(events.Event{
		Provenance: provA,
		Topic:      "snapshot",
		Payload:    "late-alpha",
		Timestamp:  time.Now().UTC(),
	}); !errors.Is(err, events.ErrSource) {
		t.Fatalf("expected ErrSource for late cluster-a event, got %v", err)
	}

	// Stale generation POST from earlier generation must return 409.
	staleReq := b.request("/api/clusters/switch", fmt.Sprintf(`{"cluster_id":"cluster-b","generation":%d}`, provA.Generation))
	b.check(staleReq, 409)

	// Durable event history must persist across reload with 0600 perms and isolate by ProfileID.
	st, err := os.Stat(histPath)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 history file, got %v %v", st, err)
	}
	reloaded, err := events.OpenHistory(histPath)
	if err != nil {
		t.Fatal(err)
	}
	evA, err := reloaded.Load("cluster-a", 10)
	if err != nil || len(evA) != 2 {
		t.Fatalf("expected 2 isolated events for cluster-a, got %+v %v", evA, err)
	}
	evB, err := reloaded.Load("cluster-b", 10)
	if err != nil || len(evB) != 1 {
		t.Fatalf("expected 1 isolated event for cluster-b, got %+v %v", evB, err)
	}

	// B08: Failed durable history write must surface loudly as HTTP 500 rather than being silently ignored.
	if err := os.Chmod(histPath, 0644); err != nil {
		t.Fatal(err)
	}
	b.check(b.request("/api/clusters/switch", fmt.Sprintf(`{"cluster_id":"cluster-b","generation":%d}`, b.target.Generation)), 500)

	// --event-log must be rejected when --demo is set.
	if err := Run([]string{"--demo", "--event-log", histPath}); err == nil {
		t.Fatal("expected --event-log with --demo to fail")
	}
}

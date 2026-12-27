package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/pulse"
)

func TestPulseCLIPublishDryRunAndSend(t *testing.T) {
	companionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/hl/kt":
			_, _ = w.Write([]byte(`{"ok":true,"kits":[{"namespace":"agent","kit_name":"invoice_sync","version":"1.0.0"}]}`))
		case "/fl":
			_, _ = w.Write([]byte(`{"ok":true,"flows":[{"id":"agent-invoice_sync:run","name":"run","kit":"agent.invoice_sync","ver":"1.0.0"}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(companionSrv.Close)

	storeDir := filepath.Join(t.TempDir(), "store")
	store, err := pulse.OpenStore(pulse.StoreConfig{DataDir: storeDir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })

	const tok = "cli-test-publisher-auth"
	if err := store.EnrollPublisher(pulse.PublisherRecord{
		PublisherID: "workstation-cli",
		TokenSHA256: pulse.HashToken(tok),
	}); err != nil {
		t.Fatal(err)
	}
	rec, err := pulse.NewReceiver(pulse.ReceiverConfig{Store: store})
	if err != nil {
		t.Fatal(err)
	}
	recSrv := httptest.NewServer(rec.Handler())
	t.Cleanup(recSrv.Close)

	profDirPath := filepath.Join(t.TempDir(), "profiles")
	profDir, err := privatefile.Open(profDirPath)
	if err != nil {
		t.Fatal(err)
	}
	defer profDir.Close()

	stateDir := filepath.Join(t.TempDir(), "state")
	profBytes, _ := json.Marshal(pulse.PublisherProfile{
		PublisherID:     "workstation-cli",
		ReceiverURL:     recSrv.URL,
		ReceiverToken:   tok,
		CompanionURL:    companionSrv.URL,
		CompanionBearer: "cmp-tok",
		StateDir:        stateDir,
		AllowedKits:     []string{"agent.invoice_sync"},
	})
	if err := profDir.Write("pub.json", profBytes); err != nil {
		t.Fatal(err)
	}
	profPath := filepath.Join(profDirPath, "pub.json")

	// 1. --dry-run preview (human output) does not send or store anything.
	var stdout, stderr bytes.Buffer
	code := runPulse([]string{"publish", "--profile", profPath, "--dry-run"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("dry-run failed: code=%d stderr=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[dry-run]") || !strings.Contains(stdout.String(), "usage=unknown (omitted)") {
		t.Fatalf("unexpected dry-run stdout: %s", stdout.String())
	}
	active, err := store.ListActive(time.Now())
	if err != nil || len(active) != 0 {
		t.Fatalf("dry-run must not publish; active=%d err=%v", len(active), err)
	}

	// 2. Real publish with --json delivers observation to Receiver.
	stdout.Reset()
	stderr.Reset()
	code = runPulse([]string{"publish", "--profile", profPath, "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("publish --json failed: code=%d stderr=%s", code, stderr.String())
	}
	var out struct {
		DryRun  bool                  `json:"dry_run"`
		Results []pulse.PublishResult `json:"results"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode publish --json: %v\n%s", err, stdout.String())
	}
	if out.DryRun || len(out.Results) != 1 || out.Results[0].Sequence != 1 || out.Results[0].StatusCode != http.StatusAccepted {
		t.Fatalf("unexpected publish JSON output: %+v", out)
	}
	active, err = store.ListActive(time.Now())
	if err != nil || len(active) != 1 || active[0].KitID != "agent.invoice_sync" {
		t.Fatalf("expected 1 stored observation after publish, got %+v (err=%v)", active, err)
	}
}

func TestPulseCLIInbox(t *testing.T) {
	repoDir := t.TempDir()
	nomDir := filepath.Join(repoDir, ".ops-base", "nominations")
	if err := os.MkdirAll(nomDir, 0700); err != nil {
		t.Fatal(err)
	}
	cand := pulse.CandidateDoc{
		Schema:          pulse.SchemaMigrationCandidateV1,
		ID:              "MC-2026-0501",
		Kit:             "agent.invoice_sync",
		KitRevision:     "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Stage:           "nominated",
		SourcePublisher: "workstation-alice",
		TargetServer:    "ops-server-eu",
		NominatedUnix:   1800001500,
		Rationale:       "Approved for shared ops server.",
	}
	raw, _ := json.Marshal(cand)
	if err := os.WriteFile(filepath.Join(nomDir, "MC-2026-0501.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := runPulse([]string{"inbox", "--repo", repoDir, "--publisher", "workstation-alice", "--json"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("inbox failed: code=%d stderr=%s", code, stderr.String())
	}
	var out struct {
		PublisherID string               `json:"publisher_id"`
		Nominations []pulse.CandidateDoc `json:"nominations"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		t.Fatalf("decode inbox json: %v", err)
	}
	if out.PublisherID != "workstation-alice" || len(out.Nominations) != 1 || out.Nominations[0].ID != "MC-2026-0501" {
		t.Fatalf("unexpected inbox json output: %+v", out)
	}

	// Different publisher sees zero nominations.
	stdout.Reset()
	stderr.Reset()
	code = runPulse([]string{"inbox", "--repo", repoDir, "--publisher", "workstation-other"}, &stdout, &stderr)
	if code != 0 || !strings.Contains(stdout.String(), "No migration nominations") {
		t.Fatalf("other publisher inbox: code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
	}
}

func TestPulseCLIServeRejectsNonLoopbackWithoutTLS(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "pulse-data")
	for _, addr := range []string{"0.0.0.0:8443", "[::]:8443", "198.51.100.5:8443"} {
		var stdout, stderr bytes.Buffer
		code := runPulse([]string{"serve", "--pulse-listen", addr, "--data-dir", dataDir}, &stdout, &stderr)
		if code == 0 {
			t.Fatalf("expected non-zero exit for non-loopback %s without TLS", addr)
		}
		if !strings.Contains(stderr.String(), "TLS") {
			t.Fatalf("expected TLS error message on stderr for %s, got %q", addr, stderr.String())
		}
	}

	// Loopback serve starts and stops cleanly on context cancel.
	ctx, cancel := context.WithCancel(context.Background())
	var stdout, stderr bytes.Buffer
	done := make(chan int, 1)
	go func() {
		done <- runPulseContext(ctx, []string{"serve", "--pulse-listen", "127.0.0.1:0", "--data-dir", dataDir}, &stdout, &stderr)
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("loopback serve exited with %d, stderr=%s", code, stderr.String())
	}
}

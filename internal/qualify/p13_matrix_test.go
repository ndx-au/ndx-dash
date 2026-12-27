package qualify

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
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
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/boundaries"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
	"github.com/ndx-au/ndx-dash/internal/pulse"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

const defaultLiveBinDir = "/mnt/build/job.h67xSVPd/bin"

func resolveLiveBinary(name string) string {
	dirs := []string{}
	if env := strings.TrimSpace(os.Getenv("NDX_LIVE_BIN_DIR")); env != "" {
		dirs = append(dirs, env)
	}
	dirs = append(dirs, defaultLiveBinDir)
	for _, dir := range dirs {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	return ""
}

// shortPrivateDir returns a private 0700 workspace rooted in t.TempDir() when
// the path fits safely under the Unix sun_path limit, or falls back to a short
// os.MkdirTemp directory inside os.TempDir() (which honors TMPDIR).
func shortPrivateDir(t *testing.T, prefix string) string {
	t.Helper()
	td := t.TempDir()
	if len(td)+36 < 104 {
		if err := os.Chmod(td, 0700); err != nil {
			t.Fatal(err)
		}
		return td
	}
	dir, err := os.MkdirTemp("", prefix)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		_ = os.RemoveAll(dir)
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func stopProcessOnCleanup(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	t.Cleanup(func() {
		if cmd == nil || cmd.Process == nil {
			return
		}
		_ = cmd.Process.Signal(syscall.SIGTERM)
		done := make(chan error, 1)
		go func() { done <- cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
}

func freeTCPAddr(t *testing.T) (string, int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen loopback: %v", err)
	}
	addr := ln.Addr().String()
	port := ln.Addr().(*net.TCPAddr).Port
	if err := ln.Close(); err != nil {
		t.Fatalf("close temp listener: %v", err)
	}
	return addr, port
}

func TestP13LiveProducerMatrix(t *testing.T) {
	t.Run("live-snlitedev-full-yinyang", func(t *testing.T) {
		bin := resolveLiveBinary("snlitedev")
		if bin == "" {
			t.Skip("snlitedev binary not present (set NDX_LIVE_BIN_DIR to enable)")
		}

		projDir := shortPrivateDir(t, "p13sn-")
		runSnlite := func(stdin string, args ...string) string {
			t.Helper()
			cmd := exec.Command(bin, args...)
			cmd.Env = os.Environ()
			if stdin != "" {
				cmd.Stdin = strings.NewReader(stdin)
			}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("snlitedev %v failed: %v\n%s", args, err, string(out))
			}
			return strings.TrimSpace(string(out))
		}

		// 1. Initialize disposable Companion SRE with consented + non-consented kits, operator, and client token.
		runSnlite("", "-p", projDir, "sre", "init")
		runSnlite("", "-p", projDir, "sre", "kit", "new", "acme.demo")
		runSnlite("", "-p", projDir, "sre", "flow", "new", "--kit", "acme.demo", "ping")
		runSnlite("", "-p", projDir, "sre", "kit", "new", "personal.scratch")

		const opPassphrase = "p13-matrix-operator-passphrase"
		runSnlite(opPassphrase+"\n"+opPassphrase+"\n", "-p", projDir, "operator", "init", "--operator", "alice")

		clientToken := runSnlite("", "-p", projDir, "client", "add", "p13-client", "--harness", "ndx-dash")
		if clientToken == "" {
			t.Fatal("expected non-empty companion client token")
		}

		controlSock := filepath.Join(projDir, ".sentinel", "control.sock")
		operatorSock := filepath.Join(projDir, ".sentinel", "operator.sock")

		var logs bytes.Buffer
		daemon := exec.Command(bin, "-p", projDir, "--socket", controlSock, "harness", "start")
		daemon.Env = os.Environ()
		daemon.Stdout = &logs
		daemon.Stderr = &logs
		if err := daemon.Start(); err != nil {
			t.Fatalf("start snlitedev: %v", err)
		}
		stopProcessOnCleanup(t, daemon)

		ctrl, err := control.New(control.Config{
			Transport: control.TransportCompanionLocal,
			Socket:    controlSock,
			Bearer:    clientToken,
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatalf("control.New: %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		ready := false
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if _, err := os.Lstat(operatorSock); err == nil {
				if h, err := ctrl.HealthReady(ctx); err == nil && h.OK {
					ready = true
					break
				}
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !ready {
			t.Fatalf("snlitedev sockets did not become ready:\n%s", logs.String())
		}

		// 2. Verify real control.Client (/v2/identity, dotted /v2/capabilities, /v2/health/ready, /v2/diagnostics, /v2/executions?blobs=0).
		id, err := ctrl.Identity(ctx)
		if err != nil || !id.OK || id.Edition != "companion" || id.Product != "companion" || id.Principal != "p13-client" || id.Harness != "ndx-dash" {
			t.Fatalf("unexpected companion identity: %+v err=%v", id, err)
		}

		caps, err := ctrl.Capabilities(ctx)
		if err != nil || !caps.OK || caps.Edition != "companion" || caps.APIVersion != "2" ||
			!caps.Has("execution.history.durable") || !caps.Has("transport.unix") || !caps.Has("proposal.durable") {
			t.Fatalf("unexpected companion dotted capabilities: %+v err=%v", caps, err)
		}

		healthReady, err := ctrl.HealthReady(ctx)
		if err != nil || !healthReady.OK {
			t.Fatalf("companion /v2/health/ready failed: %+v err=%v", healthReady, err)
		}

		diag, err := ctrl.Diagnostics(ctx)
		if err != nil || !diag.OK || !diag.Ledger {
			t.Fatalf("companion /v2/diagnostics failed: %+v err=%v", diag, err)
		}

		execPage, err := ctrl.ListExecutions(ctx, 20, 0, false)
		if err != nil || !execPage.OK || execPage.Executions == nil {
			t.Fatalf("companion /v2/executions?blobs=0 failed: %+v err=%v", execPage, err)
		}

		// 3. Verify real catalog.Client (/hl/kt, /fl).
		cat, err := catalog.New(ctrl)
		if err != nil {
			t.Fatalf("catalog.New: %v", err)
		}
		kits, err := cat.ListKits(ctx)
		if err != nil || len(kits) != 2 {
			t.Fatalf("companion /hl/kt failed: len=%d kits=%+v err=%v", len(kits), kits, err)
		}
		flows, err := cat.ListFlows(ctx)
		if err != nil || len(flows) != 1 || flows[0].ID != "acme-demo:ping" || flows[0].Kit != "acme.demo" {
			t.Fatalf("companion /fl failed: flows=%+v err=%v", flows, err)
		}

		// 4. Verify real operator.Client P23 multi-file C3 proposal approval (Approval != Dispatch).
		rawControlHTTP := &http.Client{
			Timeout: 10 * time.Second,
			Transport: &http.Transport{
				DisableKeepAlives: true,
				DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return privatefile.DialSocket(ctx, controlSock)
				},
			},
		}
		propPayload, err := json.Marshal(map[string]any{
			"operation_id": "op-p13-matrix-c3",
			"operation":    "source.create",
			"kit":          "acme.demo",
			"files": []map[string]any{
				{
					"path":    "fl/sync.lua",
					"absent":  true,
					"content": "local url = 'https://api.example.invalid/v1/sync'\nlocal ref = sn.secret.ref('demo.api_token')\nreturn function(ctx) return { ok = true, url = url, has = ref ~= nil } end\n",
				},
				{
					"path":    "lib/helper.lua",
					"absent":  true,
					"content": "return { version = 1 }\n",
				},
			},
			"args": map[string]any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v2/proposals", bytes.NewReader(propPayload))
		if err != nil {
			t.Fatal(err)
		}
		postReq.Header.Set("Authorization", "Bearer "+clientToken)
		postReq.Header.Set("Content-Type", "application/json")
		postResp, err := rawControlHTTP.Do(postReq)
		if err != nil {
			t.Fatalf("POST /v2/proposals: %v", err)
		}
		postBody, _ := io.ReadAll(postResp.Body)
		postResp.Body.Close()
		if postResp.StatusCode != http.StatusOK && postResp.StatusCode != http.StatusCreated {
			t.Fatalf("POST /v2/proposals status=%d body=%s", postResp.StatusCode, string(postBody))
		}
		createdProp, err := control.DecodeProposal(postBody)
		if err != nil || createdProp.ProposalID == "" || createdProp.Consequence != "C3" || createdProp.Status != "pending_review" {
			t.Fatalf("unexpected created C3 proposal: %+v err=%v", createdProp, err)
		}

		opClient, err := operator.New(operator.Config{
			Socket:   operatorSock,
			TargetID: "companion-p13",
			Channel:  operator.ChannelOperatorUI,
			Timeout:  10 * time.Second,
		})
		if err != nil {
			t.Fatalf("operator.New: %v", err)
		}
		listRes, err := opClient.ListProposals(ctx)
		if err != nil || len(listRes.Proposals) != 1 || listRes.Proposals[0].ProposalID != createdProp.ProposalID {
			t.Fatalf("operator.ListProposals failed: %+v err=%v", listRes, err)
		}
		detail, err := opClient.GetProposal(ctx, createdProp.ProposalID)
		if err != nil || len(detail.Files) != 2 || !strings.Contains(detail.DiffText, "fl/sync.lua") || !strings.Contains(detail.DiffText, "lib/helper.lua") {
			t.Fatalf("operator.GetProposal multi-file detail failed: files=%d err=%v", len(detail.Files), err)
		}

		// Known-bad control: wrong passphrase rejected with 403.
		chBad, err := opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
		if err != nil {
			t.Fatalf("BeginChallenge (wrong pass): %v", err)
		}
		_, err = opClient.Decide(ctx, createdProp.ProposalID, "approve", operator.Decision{
			ChallengeID:  chBad.ChallengeID,
			IntentDigest: chBad.IntentDigest,
			Passphrase:   "wrong-passphrase",
			Reason:       "negative check",
		})
		var apiErr *control.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for wrong passphrase, got %v", err)
		}

		// Positive approval via BeginChallenge + Decide.
		chGood, err := opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
		if err != nil {
			t.Fatalf("BeginChallenge (approve): %v", err)
		}
		approved, err := opClient.Decide(ctx, createdProp.ProposalID, "approve", operator.Decision{
			ChallengeID:  chGood.ChallengeID,
			IntentDigest: chGood.IntentDigest,
			Passphrase:   opPassphrase,
			Reason:       "P13 matrix verified multi-file C3 diff",
		})
		if err != nil || approved.Status != "approved" || approved.Approver != "alice" || approved.ExecutionID != "" {
			t.Fatalf("operator.Decide failed: %+v err=%v", approved, err)
		}

		// Strict Approval != Dispatch: approved files MUST NOT be written to disk until client /apply.
		for _, rel := range []string{"fl/sync.lua", "lib/helper.lua"} {
			if _, err := os.Stat(filepath.Join(projDir, "acme.demo", rel)); !os.IsNotExist(err) {
				t.Fatalf("Approval != Dispatch violated: %s exists on disk (err=%v)", rel, err)
			}
		}

		// 5. Verify real Pulse -> Receiver -> Store -> opsbase.Correlate -> NominationStore.Flag -> PublishToGitRepo -> PollInbox closed loop.
		now := time.Now().UTC().Truncate(time.Second)
		pulseWorkDir := t.TempDir()
		pulseStore, err := pulse.OpenStore(pulse.StoreConfig{
			DataDir: filepath.Join(pulseWorkDir, "pulse-store"),
		})
		if err != nil {
			t.Fatalf("pulse.OpenStore: %v", err)
		}
		t.Cleanup(func() { _ = pulseStore.Close() })

		const pulseToken = "p13-enrolled-publisher-token"
		if err := pulseStore.EnrollPublisher(pulse.PublisherRecord{
			PublisherID: "workstation-p13",
			TokenSHA256: pulse.HashToken(pulseToken),
			Label:       "P13 Live Workstation",
		}); err != nil {
			t.Fatalf("EnrollPublisher: %v", err)
		}

		receiver, err := pulse.NewReceiver(pulse.ReceiverConfig{
			Store: pulseStore,
			Now:   func() time.Time { return now },
		})
		if err != nil {
			t.Fatalf("pulse.NewReceiver: %v", err)
		}
		recSrv := httptest.NewServer(receiver.Handler())
		t.Cleanup(recSrv.Close)

		pub, err := pulse.NewPublisher(pulse.PublisherProfile{
			PublisherID:     "workstation-p13",
			ReceiverURL:     recSrv.URL,
			ReceiverToken:   pulseToken,
			CompanionSocket: controlSock,
			CompanionBearer: clientToken,
			StateDir:        filepath.Join(pulseWorkDir, "pub-state"),
			AllowedKits:     []string{"acme.demo"},
		}, pulse.WithNow(func() time.Time { return now }))
		if err != nil {
			t.Fatalf("pulse.NewPublisher: %v", err)
		}

		pubResults, err := pub.Publish(ctx)
		if err != nil {
			t.Fatalf("pulse.Publish: %v", err)
		}
		if len(pubResults) != 1 || pubResults[0].KitID != "acme.demo" || pubResults[0].Sequence != 1 || !strings.HasPrefix(pubResults[0].Revision, "sha256:") {
			t.Fatalf("unexpected live pulse publish results (only consented acme.demo allowed): %+v", pubResults)
		}

		activePulses, err := pulseStore.ListActive(now)
		if err != nil || len(activePulses) != 1 {
			t.Fatalf("pulseStore.ListActive: len=%d err=%v", len(activePulses), err)
		}
		modelPulses := make([]m.KitPulse, 0, len(activePulses))
		for _, row := range activePulses {
			mp := pulse.ToModelPulse(row.Observation)
			if mp.UsageKnown {
				t.Fatalf("live Companion pulse must not fabricate usage counts: %+v", mp)
			}
			modelPulses = append(modelPulses, mp)
		}

		correlated := opsbase.Correlate(opsbase.CorrelateInput{
			Pulses: modelPulses,
		})
		if len(correlated) != 1 || correlated[0].ID != "acme.demo" || correlated[0].Stage != m.StagePersonal || correlated[0].Demand != m.DemandUnknown {
			t.Fatalf("unexpected opsbase.Correlate output: %+v", correlated)
		}

		nomStore := opsbase.NewNominationStore(filepath.Join(pulseWorkDir, "nom-priv"))
		nomStore.Clock = func() time.Time { return now }
		draft, err := nomStore.Flag(opsbase.FlagRequest{
			ID:                "MC-2026-P1301",
			PublisherID:       "workstation-p13",
			KitID:             correlated[0].ID,
			KitName:           correlated[0].Name,
			Revision:          correlated[0].Revision,
			DestinationTarget: "ops-server-p13",
			Reason:            "Ready for team review after P13 live matrix verification.",
		})
		if err != nil || !draft.DraftOnly || draft.State != m.MigrationDraft {
			t.Fatalf("nomStore.Flag failed: %+v err=%v", draft, err)
		}

		repoDir := filepath.Join(pulseWorkDir, "ops-base-repo")
		if err := os.MkdirAll(repoDir, 0700); err != nil {
			t.Fatal(err)
		}
		published, relPath, err := nomStore.PublishToGitRepo(repoDir, draft.ID, &opsbase.CandidateAssessment{
			Demand:    correlated[0].Demand,
			Readiness: correlated[0].Readiness,
			Risk:      correlated[0].Risk,
		}, nil)
		if err != nil || published.DraftOnly || relPath != ".ops-base/nominations/MC-2026-P1301.json" {
			t.Fatalf("nomStore.PublishToGitRepo failed: published=%+v relPath=%q err=%v", published, relPath, err)
		}

		inbox, err := pulse.PollInbox(repoDir, "workstation-p13", []string{"acme.demo"})
		if err != nil {
			t.Fatalf("pulse.PollInbox failed: %v", err)
		}
		if len(inbox) != 1 || inbox[0].ID != "MC-2026-P1301" || inbox[0].KitRevision != pubResults[0].Revision || inbox[0].SourcePublisher != "workstation-p13" {
			t.Fatalf("unexpected PollInbox closed-loop result: %+v", inbox)
		}
	})

	t.Run("live-sndev-server-http", func(t *testing.T) {
		bin := resolveLiveBinary("sndev")
		if bin == "" {
			t.Skip("sndev binary not present (set NDX_LIVE_BIN_DIR to enable)")
		}

		projDir := t.TempDir()
		runSndev := func(args ...string) string {
			t.Helper()
			cmd := exec.Command(bin, args...)
			cmd.Dir = projDir
			cmd.Env = os.Environ()
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("sndev %v failed: %v\n%s", args, err, string(out))
			}
			return strings.TrimSpace(string(out))
		}

		runSndev("sre", "init", "--minimal", "--no-input")
		runSndev("sre", "kit", "new", "acme.demo", "-p", projDir, "--no-input")
		runSndev("sre", "flow", "new", "ping", "--kit", "acme.demo", "-p", projDir, "--no-input")

		addr, port := freeTCPAddr(t)
		const serverToken = "p13-server-edition-bearer-token-0123456789"

		cfgPath := filepath.Join(projDir, ".sentinel", "config.json")
		rawCfg, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatalf("read server config.json: %v", err)
		}
		var cfgDoc map[string]any
		if err := json.Unmarshal(rawCfg, &cfgDoc); err != nil {
			t.Fatalf("parse server config.json: %v", err)
		}
		apiCfg := cfgDoc["api"].(map[string]any)
		apiCfg["debug_mode"] = false
		apiCfg["bind"] = "127.0.0.1"
		apiCfg["port"] = port
		apiCfg["tokens"] = []string{serverToken}
		if mp, ok := cfgDoc["marketplace"].(map[string]any); ok {
			mp["registration_enabled"] = false
			mp["telemetry_enabled"] = false
		}
		updatedCfg, err := json.MarshalIndent(cfgDoc, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, updatedCfg, 0600); err != nil {
			t.Fatal(err)
		}

		var logs bytes.Buffer
		daemon := exec.Command(bin, "harness", "start", "-p", projDir, "--bind", "127.0.0.1", "--port", fmt.Sprintf("%d", port))
		daemon.Dir = projDir
		daemon.Env = os.Environ()
		daemon.Stdout = &logs
		daemon.Stderr = &logs
		if err := daemon.Start(); err != nil {
			t.Fatalf("start sndev harness: %v", err)
		}
		stopProcessOnCleanup(t, daemon)

		serverURL := "http://" + addr
		ctrl, err := control.New(control.Config{
			Transport: control.TransportServerHTTP,
			URL:       serverURL,
			Bearer:    serverToken,
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatalf("control.New(server): %v", err)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()

		ready := false
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if h, err := ctrl.HealthReady(ctx); err == nil && h.OK {
				ready = true
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if !ready {
			t.Fatalf("sndev server harness on %s did not become ready:\n%s", serverURL, logs.String())
		}

		id, err := ctrl.Identity(ctx)
		if err != nil || !id.OK || id.Edition != "server" || id.Product != "server" {
			t.Fatalf("unexpected server identity: %+v err=%v", id, err)
		}

		caps, err := ctrl.Capabilities(ctx)
		if err != nil || !caps.OK || caps.Edition != "server" || caps.APIVersion != "2" ||
			!caps.Has("execution.history.durable") || !caps.Has("triggers.dynamic") ||
			!caps.Has("outbound.http") || !caps.Has("outbound.secrets") || caps.Has("transport.unix") {
			t.Fatalf("unexpected server capabilities: %+v err=%v", caps, err)
		}

		diag, err := ctrl.Diagnostics(ctx)
		if err != nil || !diag.OK || !diag.Ledger {
			t.Fatalf("server /v2/diagnostics failed: %+v err=%v", diag, err)
		}

		execPage, err := ctrl.ListExecutions(ctx, 20, 0, false)
		if err != nil || !execPage.OK || execPage.Executions == nil {
			t.Fatalf("server /v2/executions?blobs=0 failed: %+v err=%v", execPage, err)
		}

		cat, err := catalog.New(ctrl)
		if err != nil {
			t.Fatalf("catalog.New(server): %v", err)
		}
		kits, err := cat.ListKits(ctx)
		if err != nil || len(kits) != 1 || kits[0].Namespace != "acme" || kits[0].KitName != "demo" || !kits[0].IsEnabled() {
			t.Fatalf("server /hl/kt failed: kits=%+v err=%v", kits, err)
		}
		flows, err := cat.ListFlows(ctx)
		if err != nil || len(flows) != 1 || flows[0].ID != "acme-demo:ping" || flows[0].Kit != "acme.demo" {
			t.Fatalf("server /fl failed: flows=%+v err=%v", flows, err)
		}

		// Known-bad control: wrong bearer token fails closed with typed APIError.
		badCtrl, err := control.New(control.Config{
			Transport: control.TransportServerHTTP,
			URL:       serverURL,
			Bearer:    "wrong-bearer-token",
			Timeout:   5 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		_, err = badCtrl.Identity(ctx)
		var apiErr *control.APIError
		if !errors.As(err, &apiErr) || apiErr.Code == "" {
			t.Fatalf("expected typed APIError for wrong bearer against live sndev, got %v", err)
		}
	})

	t.Run("live-ndxip-dir-and-relay", func(t *testing.T) {
		ipdBin := resolveLiveBinary("ndx-ipd")
		relayBin := resolveLiveBinary("ndx-relay")
		if ipdBin == "" && relayBin == "" {
			t.Skip("ndx-ipd and ndx-relay binaries not present (set NDX_LIVE_BIN_DIR to enable)")
		}

		tmp := t.TempDir()
		caCert, caKey, caPEM := generateP13TestCA(t)
		caPath := filepath.Join(tmp, "ca.pem")
		if err := os.WriteFile(caPath, caPEM, 0600); err != nil {
			t.Fatal(err)
		}
		roots := x509.NewCertPool()
		roots.AddCert(caCert)

		srvCertPath, srvKeyPath, srvSPKI := generateP13TestLeaf(t, tmp, "server", caCert, caKey, x509.ExtKeyUsageServerAuth)
		okCertPath, okKeyPath, okSPKI := generateP13TestLeaf(t, tmp, "viewer", caCert, caKey, x509.ExtKeyUsageClientAuth)
		badCertPath, badKeyPath, _ := generateP13TestLeaf(t, tmp, "unauth", caCert, caKey, x509.ExtKeyUsageClientAuth)

		makeMTLSClient := func(certFile, keyFile string) *http.Client {
			t.Helper()
			pair, err := tls.LoadX509KeyPair(certFile, keyFile)
			if err != nil {
				t.Fatal(err)
			}
			return &http.Client{
				Timeout: 5 * time.Second,
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						RootCAs:      roots,
						Certificates: []tls.Certificate{pair},
						MinVersion:   tls.VersionTLS13,
					},
					ForceAttemptHTTP2: true,
				},
			}
		}

		if ipdBin != "" {
			at := uint64(time.Now().Unix() - 5)
			n, err := enrollment.InitProfile(at, w.ProfilePQStrict)
			if err != nil {
				t.Fatal(err)
			}
			reader, err := n.Enroll("default", "reader", at)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := n.Enroll("default", "provider", at); err != nil {
				t.Fatal(err)
			}
			if err := n.Grant("reader", "provider", at); err != nil {
				t.Fatal(err)
			}
			n.Pin.OnlineMode = 1
			records, err := n.OnlineRecords(1, 1, w.ID{}, nil, at)
			if err != nil {
				t.Fatal(err)
			}
			bootRaw, err := json.Marshal(map[string]any{
				"Pin":           n.Pin,
				"DirectorySeed": n.Offline,
				"CA":            string(caPEM),
				"Admins":        []string{hex.EncodeToString(okSPKI[:])},
				"Viewers":       map[string]string{hex.EncodeToString(okSPKI[:]): identity.DeviceID(reader).String()},
				"Records":       records,
			})
			if err != nil {
				t.Fatal(err)
			}
			bootPath := filepath.Join(tmp, "ipd-boot.json")
			if err := os.WriteFile(bootPath, bootRaw, 0600); err != nil {
				t.Fatal(err)
			}
			dataDir := filepath.Join(tmp, "ipd-data")
			if err := os.MkdirAll(dataDir, 0700); err != nil {
				t.Fatal(err)
			}

			addr, _ := freeTCPAddr(t)
			var stderr bytes.Buffer
			cmd := exec.Command(ipdBin, "serve",
				"--mode", "1",
				"--listen", addr,
				"--data-dir", dataDir,
				"--bootstrap", bootPath,
				"--tls-cert", srvCertPath,
				"--tls-key", srvKeyPath,
			)
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("start ndx-ipd: %v", err)
			}
			stopProcessOnCleanup(t, cmd)

			okHTTP := makeMTLSClient(okCertPath, okKeyPath)
			badHTTP := makeMTLSClient(badCertPath, badKeyPath)

			deadline := time.Now().Add(8 * time.Second)
			var rep ndxip.DirectoryReport
			for {
				rep = ndxip.ProbeDirectory(t.Context(), okHTTP, "https://"+addr+"/v3/stream")
				if rep.Authorized {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("live ndx-ipd /v3/diagnostics not ready: rep=%+v stderr=%s", rep, stderr.String())
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !rep.Reachable || !rep.Authorized || rep.StatusCode != 200 || rep.Mode != 1 || rep.Generation != 1 || rep.CertNotAfterUnix <= 0 {
				t.Fatalf("unexpected live ndx-ipd 200 report: %+v", rep)
			}

			// Known-bad control: unauthorized cert gets 403.
			badRep := ndxip.ProbeDirectory(t.Context(), badHTTP, "https://"+addr+"/v3/stream")
			if !badRep.Reachable || badRep.Authorized || badRep.StatusCode != 403 {
				t.Fatalf("expected 403 unauthorized from live ndx-ipd, got %+v", badRep)
			}

			// MetricsClient /v3/metrics scrape.
			mc, err := ndxip.NewMetricsClient(ndxip.MetricsConfig{
				Source:   ndxip.MetricsSourceDirectory,
				Endpoint: "https://" + addr + "/v3/metrics",
				Cert:     okCertPath,
				Key:      okKeyPath,
				Roots:    roots,
				Timeout:  3 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			snap, err := mc.Scrape(t.Context())
			if err != nil {
				t.Fatalf("live ndx-ipd /v3/metrics scrape failed: %v", err)
			}
			if v, ok := snap.Value("ndx_ipd_generation"); !ok || v != 1 {
				t.Fatalf("unexpected ndx_ipd_generation: ok=%v v=%v", ok, v)
			}
			if v, ok := snap.Value("ndx_ipd_auth_failures_total"); !ok || v < 1 {
				t.Fatalf("expected ndx_ipd_auth_failures_total >= 1 after 403 probe, got ok=%v v=%v", ok, v)
			}
		}

		if relayBin != "" {
			at := uint64(time.Now().Unix() - 5)
			n, err := enrollment.Init(at)
			if err != nil {
				t.Fatal(err)
			}
			trustRaw, err := json.Marshal(struct {
				Pin  any
				Root []byte
			}{Pin: n.Pin.Authority, Root: n.Root})
			if err != nil {
				t.Fatal(err)
			}
			trustPath := filepath.Join(tmp, "relay-trust.json")
			if err := os.WriteFile(trustPath, trustRaw, 0600); err != nil {
				t.Fatal(err)
			}

			addr, _ := freeTCPAddr(t)
			var stderr bytes.Buffer
			cmd := exec.Command(relayBin, "serve",
				"--listen", addr,
				"--tls-cert", srvCertPath,
				"--tls-key", srvKeyPath,
				"--pin", hex.EncodeToString(srvSPKI[:]),
				"--network", hex.EncodeToString(n.Pin.Network[:]),
				"--trust", trustPath,
				"--diagnostics-spki", hex.EncodeToString(okSPKI[:]),
				"--diagnostics-ca", caPath,
			)
			cmd.Stderr = &stderr
			if err := cmd.Start(); err != nil {
				t.Fatalf("start ndx-relay: %v", err)
			}
			stopProcessOnCleanup(t, cmd)

			rc, err := ndxip.NewRelayClient(ndxip.RelayConfig{
				Endpoint:  "https://" + addr,
				Cert:      okCertPath,
				Key:       okKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   3 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			deadline := time.Now().Add(8 * time.Second)
			var rep ndxip.RelayReport
			for {
				rep, err = rc.Diagnostics(t.Context())
				if err == nil && rep.Authorized {
					break
				}
				if time.Now().After(deadline) {
					t.Fatalf("live ndx-relay /diagnostics not ready: err=%v rep=%+v stderr=%s", err, rep, stderr.String())
				}
				time.Sleep(50 * time.Millisecond)
			}
			if !rep.Reachable || !rep.Authorized || rep.TrustRevision < 1 || rep.CertNotAfterUnix <= 0 {
				t.Fatalf("unexpected live ndx-relay diagnostics: %+v", rep)
			}

			// Known-bad control: unauthorized cert gets ErrRelayUnauthorized (403).
			badRC, err := ndxip.NewRelayClient(ndxip.RelayConfig{
				Endpoint:  "https://" + addr,
				Cert:      badCertPath,
				Key:       badKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   3 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			badRep, err := badRC.Diagnostics(t.Context())
			if !errors.Is(err, ndxip.ErrRelayUnauthorized) || badRep.Authorized || badRep.StatusCode != 403 {
				t.Fatalf("expected ErrRelayUnauthorized 403 from live ndx-relay, got err=%v rep=%+v", err, badRep)
			}

			// MetricsClient /metrics scrape.
			mc, err := ndxip.NewMetricsClient(ndxip.MetricsConfig{
				Source:    ndxip.MetricsSourceRelay,
				Endpoint:  "https://" + addr + "/metrics",
				Cert:      okCertPath,
				Key:       okKeyPath,
				Roots:     roots,
				ServerPin: w.ID(srvSPKI),
				Timeout:   3 * time.Second,
			})
			if err != nil {
				t.Fatal(err)
			}
			snap, err := mc.Scrape(t.Context())
			if err != nil {
				t.Fatalf("live ndx-relay /metrics scrape failed: %v", err)
			}
			if v, ok := snap.Value("ndx_relay_trust_revision"); !ok || v < 1 {
				t.Fatalf("missing ndx_relay_trust_revision in live relay scrape: ok=%v v=%v", ok, v)
			}
		}
	})
}

func TestP13ModifiedClientCommercialEnforcementNegative(t *testing.T) {
	// 1. Static guard: v3 Sentinel provider subpackages contain zero client-side license gates.
	for _, dir := range []string{
		"../providers/sentinel/control",
		"../providers/sentinel/catalog",
		"../providers/sentinel/mesh",
		"../providers/sentinel/operator",
	} {
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("glob %s failed: %v", dir, err)
		}
		for _, path := range matches {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			for _, gate := range []string{"LICENSE.REQUIRED", "LICENSE.EXPIRED"} {
				if strings.Contains(string(b), gate) {
					t.Fatalf("provider %s must not enforce commercial license gate %q client-side", path, gate)
				}
			}
		}
	}

	// 2. Authoritative license-enforcing server endpoint (verifying real control.SignRequest Ed25519 signatures).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var licenseState atomic.Value
	licenseState.Store("unlicensed")

	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if !verifySentinelV2Sig(r, pub) {
			rw.Header().Set("Content-Type", "application/json")
			rw.WriteHeader(http.StatusUnauthorized)
			_, _ = rw.Write([]byte(`{"ok":false,"code":"AUTH.INVALID_SIGNATURE","msg":"invalid signature"}`))
			return
		}
		state := licenseState.Load().(string)
		rw.Header().Set("Content-Type", "application/json")
		switch state {
		case "unlicensed":
			rw.WriteHeader(http.StatusPaymentRequired)
			_, _ = rw.Write([]byte(`{"ok":false,"code":"LICENSE.REQUIRED","msg":"valid commercial server license required"}`))
			return
		case "expired":
			rw.WriteHeader(http.StatusForbidden)
			_, _ = rw.Write([]byte(`{"ok":false,"code":"LICENSE.EXPIRED","msg":"server commercial license expired"}`))
			return
		case "active":
			switch r.URL.Path {
			case "/v2/executions":
				_, _ = rw.Write([]byte(`{"ok":true,"executions":[]}`))
			case "/hl/kt":
				_, _ = rw.Write([]byte(`{"ok":true,"kits":[{"namespace":"acme","kit_name":"demo","name":"acme.demo","version":"1.0.0","on":true}]}`))
			default:
				rw.WriteHeader(http.StatusNotFound)
			}
		default:
			rw.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	// Forked/modified client helper: strips all UI/client license checks and sends raw signed invocations
	// with forged override headers directly against the server.
	rawForkedCall := func(path string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := control.SignRequest(req, priv); err != nil {
			t.Fatalf("control.SignRequest: %v", err)
		}
		req.Header.Set("X-License-Override", "active")
		req.Header.Set("X-NDX-Tier", "Enterprise")
		req.Header.Set("X-Skip-License-Check", "true")
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("forked request %s: %v", path, err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}

	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	ctrl, err := control.New(control.Config{
		Transport: control.TransportServerHTTP,
		URL:       srv.URL,
		Key:       priv,
		RootCAs:   roots,
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}
	cat, err := catalog.New(ctrl)
	if err != nil {
		t.Fatalf("catalog.New: %v", err)
	}

	// Unlicensed state -> HTTP 402 LICENSE.REQUIRED both for modified raw client AND control.Client / catalog.Client.
	licenseState.Store("unlicensed")
	if code, body := rawForkedCall("/v2/executions?blobs=0"); code != http.StatusPaymentRequired || !strings.Contains(body, "LICENSE.REQUIRED") {
		t.Fatalf("modified client bypassed unlicensed 402 gate: code=%d body=%s", code, body)
	}
	_, err = ctrl.ListExecutions(t.Context(), 10, 0, false)
	var apiErr *control.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPaymentRequired || apiErr.Code != "LICENSE.REQUIRED" {
		t.Fatalf("control.Client must surface 402 LICENSE.REQUIRED cleanly, got %v", err)
	}
	_, err = cat.ListKits(t.Context())
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusPaymentRequired || apiErr.Code != "LICENSE.REQUIRED" {
		t.Fatalf("catalog.Client must surface 402 LICENSE.REQUIRED cleanly, got %v", err)
	}

	// Expired state -> HTTP 403 LICENSE.EXPIRED both for modified raw client AND control.Client.
	licenseState.Store("expired")
	if code, body := rawForkedCall("/v2/executions?blobs=0"); code != http.StatusForbidden || !strings.Contains(body, "LICENSE.EXPIRED") {
		t.Fatalf("modified client bypassed expired 403 gate: code=%d body=%s", code, body)
	}
	_, err = ctrl.ListExecutions(t.Context(), 10, 0, false)
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden || apiErr.Code != "LICENSE.EXPIRED" {
		t.Fatalf("control.Client must surface 403 LICENSE.EXPIRED cleanly, got %v", err)
	}

	// Active licensed state -> succeeds cleanly through control.Client and catalog.Client.
	licenseState.Store("active")
	page, err := ctrl.ListExecutions(t.Context(), 10, 0, false)
	if err != nil || !page.OK {
		t.Fatalf("licensed control.Client call failed: %+v err=%v", page, err)
	}
	kits, err := cat.ListKits(t.Context())
	if err != nil || len(kits) != 1 || kits[0].FullName() != "acme.demo" {
		t.Fatalf("licensed catalog.Client call failed: %+v err=%v", kits, err)
	}
}

func TestP13PublicBoundaryAndZeroSQLite(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	if err := boundaries.Check(os.DirFS(repoRoot)); err != nil {
		t.Fatalf("public-repo boundary guard failed: %v", err)
	}

	goModBytes, err := os.ReadFile(filepath.Join(repoRoot, "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	goModLower := strings.ToLower(string(goModBytes))
	if strings.Contains(goModLower, "sqlite") {
		t.Fatalf("go.mod must contain zero SQLite dependencies:\n%s", string(goModBytes))
	}

	// Confirm go.mod contains zero local replace directives or private module dependencies.
	for _, line := range strings.Split(string(goModBytes), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "replace ") {
			t.Fatalf("go.mod must not contain local replace directives: %q", trimmed)
		}
	}
}

func generateP13TestCA(t *testing.T) (*x509.Certificate, *ecdsa.PrivateKey, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "ndx-p13-test-ca"},
		NotBefore:             now.Add(-time.Hour),
		NotAfter:              now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	return cert, key, pemBytes
}

func generateP13TestLeaf(t *testing.T, dir, name string, ca *x509.Certificate, caKey *ecdsa.PrivateKey, eku x509.ExtKeyUsage) (certPath, keyPath string, spki [32]byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	if err != nil {
		t.Fatal(err)
	}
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
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	spki = sha256.Sum256(leaf.RawSubjectPublicKeyInfo)

	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	certPath = filepath.Join(dir, name+".pem")
	keyPath = filepath.Join(dir, name+".key")
	if err := os.WriteFile(certPath, certPEM, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, keyPEM, 0600); err != nil {
		t.Fatal(err)
	}
	return certPath, keyPath, spki
}

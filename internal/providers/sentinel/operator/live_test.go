package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

func resolveSnliteDevBinary(t *testing.T) string {
	t.Helper()
	if env := strings.TrimSpace(os.Getenv("SNLITEDEV_BIN")); env != "" {
		if st, err := os.Stat(env); err == nil && !st.IsDir() {
			return env
		}
		t.Fatalf("SNLITEDEV_BIN=%q is not a regular executable", env)
	}
	const defaultBin = "/mnt/build/job.h67xSVPd/bin/snlitedev"
	if st, err := os.Stat(defaultBin); err == nil && !st.IsDir() {
		return defaultBin
	}
	t.Skipf("snlitedev binary not present at %s (set SNLITEDEV_BIN to run live P23 test)", defaultBin)
	return ""
}

func runSnliteCmd(t *testing.T, bin string, stdin string, args ...string) string {
	t.Helper()
	cmd := exec.Command(bin, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("snlitedev %v failed: %v\noutput:\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func TestLiveP23OperatorReview(t *testing.T) {
	bin := resolveSnliteDevBinary(t)

	// Keep the project path short so Unix socket paths stay well under the 108-byte sun_path limit.
	projDir, err := os.MkdirTemp("", "p11-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(projDir) })
	if err := os.Chmod(projDir, 0700); err != nil {
		t.Fatal(err)
	}

	// 1. Initialize a disposable Companion project, create a kit, configure operator, and mint a client token.
	runSnliteCmd(t, bin, "", "-p", projDir, "sre", "init")
	runSnliteCmd(t, bin, "", "-p", projDir, "sre", "kit", "new", "acme.demo")

	const opPassphrase = "correct-horse-battery-staple"
	runSnliteCmd(t, bin, opPassphrase+"\n"+opPassphrase+"\n", "-p", projDir, "operator", "init", "--operator", "alice")

	clientToken := runSnliteCmd(t, bin, "", "-p", projDir, "client", "add", "agent-demo", "--harness", "dash-live-p23")
	if clientToken == "" {
		t.Fatal("expected non-empty client bearer token from snlitedev client add")
	}

	controlSock := filepath.Join(projDir, ".sentinel", "control.sock")
	operatorSock := filepath.Join(projDir, ".sentinel", "operator.sock")

	// 2. Start snlitedev harness serving both control.sock and .sentinel/operator.sock.
	var harnessLogs bytes.Buffer
	harness := exec.Command(bin, "-p", projDir, "--socket", controlSock, "harness", "start")
	harness.Stdout = &harnessLogs
	harness.Stderr = &harnessLogs
	if err := harness.Start(); err != nil {
		t.Fatalf("start snlitedev harness: %v", err)
	}
	t.Cleanup(func() {
		if harness.Process != nil {
			_ = harness.Process.Signal(syscall.SIGTERM)
			done := make(chan error, 1)
			go func() { done <- harness.Wait() }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				_ = harness.Process.Kill()
				<-done
			}
		}
	})

	ctrlClient, err := control.New(control.Config{
		Transport: control.TransportCompanionLocal,
		Socket:    controlSock,
		Bearer:    clientToken,
		Timeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("control.New: %v", err)
	}

	// Wait until both sockets are live and Companion reports ready.
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ready := false
	for time.Now().Before(time.Now().Add(15 * time.Second)) {
		if ctx.Err() != nil {
			break
		}
		_, opErr := os.Lstat(operatorSock)
		if opErr == nil {
			if h, err := ctrlClient.HealthReady(ctx); err == nil && h.OK {
				ready = true
				break
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !ready {
		t.Fatalf("snlitedev harness did not become ready; logs:\n%s", harnessLogs.String())
	}

	// 3. Submit a real C3 multi-file source.create proposal via POST /v2/proposals on control.sock.
	proposalReq := map[string]any{
		"operation_id": "op-live-p23-01",
		"operation":    "source.create",
		"kit":          "acme.demo",
		"files": []map[string]any{
			{
				"path":    "fl/sync.lua",
				"absent":  true,
				"content": "local url = 'https://api.example.invalid/v1/sync'\nlocal tok = sn.secret.ref('demo.api_token')\nreturn function(ctx) return { ok = true, url = url, has = tok ~= nil } end\n",
			},
			{
				"path":    "lib/helper.lua",
				"absent":  true,
				"content": "return { version = 1 }\n",
			},
		},
		"args": map[string]any{},
	}
	reqBytes, err := json.Marshal(proposalReq)
	if err != nil {
		t.Fatal(err)
	}
	rawControlHTTP := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return privatefile.DialSocket(ctx, controlSock)
			},
		},
	}
	postReq, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://localhost/v2/proposals", bytes.NewReader(reqBytes))
	if err != nil {
		t.Fatal(err)
	}
	postReq.Header.Set("Authorization", "Bearer "+clientToken)
	postReq.Header.Set("Content-Type", "application/json")
	postResp, err := rawControlHTTP.Do(postReq)
	if err != nil {
		t.Fatalf("POST /v2/proposals: %v", err)
	}
	postBody, err := io.ReadAll(postResp.Body)
	postResp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if postResp.StatusCode != http.StatusOK && postResp.StatusCode != http.StatusCreated {
		t.Fatalf("POST /v2/proposals status %d: %s", postResp.StatusCode, string(postBody))
	}
	createdProp, err := control.DecodeProposal(postBody)
	if err != nil {
		t.Fatalf("DecodeProposal(POST response): %v (body=%s)", err, string(postBody))
	}
	if createdProp.ProposalID == "" || createdProp.Consequence != "C3" || createdProp.Status != "pending_review" {
		t.Fatalf("unexpected created proposal: %+v", createdProp)
	}

	// Confirm read-only control.Client sees the proposal cleanly as well.
	ctrlProps, err := ctrlClient.ListProposals(ctx, 20)
	if err != nil || len(ctrlProps) != 1 || ctrlProps[0].ProposalID != createdProp.ProposalID {
		t.Fatalf("control.Client.ListProposals: %+v err=%v", ctrlProps, err)
	}

	// 4. Inspect via operator.Client on .sentinel/operator.sock.
	opClient, err := New(Config{
		Socket:   operatorSock,
		TargetID: "companion-live",
		Channel:  ChannelOperatorUI,
		Timeout:  10 * time.Second,
	})
	if err != nil {
		t.Fatalf("operator.New: %v", err)
	}

	listRes, err := opClient.ListProposals(ctx)
	if err != nil {
		t.Fatalf("operator.ListProposals: %v", err)
	}
	if listRes.Truncated || len(listRes.Proposals) != 1 || listRes.Proposals[0].ProposalID != createdProp.ProposalID {
		t.Fatalf("unexpected operator list: %+v", listRes)
	}
	detailDoc, err := opClient.GetProposal(ctx, createdProp.ProposalID)
	if err != nil {
		t.Fatalf("operator.GetProposal: %v", err)
	}
	if len(detailDoc.Files) != 2 || !strings.Contains(detailDoc.DiffText, "fl/sync.lua") || !strings.Contains(detailDoc.DiffText, "lib/helper.lua") {
		t.Fatalf("expected 2 files in multi-file proposal diff, got files=%d diff=%q", len(detailDoc.Files), detailDoc.DiffText)
	}

	items := ToModelProposals("companion-live", []control.ProposalDoc{detailDoc})
	if len(items) != 1 || items[0].Authority != AuthorityCompanion || len(items[0].Effects) != 2 {
		t.Fatalf("unexpected ToModelProposals output: %+v", items)
	}

	// 5. Known-bad control #1: sending client Authorization header to operator.sock MUST return 403.
	rawOpHTTP := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return privatefile.DialSocket(ctx, operatorSock)
			},
		},
	}
	badAuthReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://operator/v2/operator/proposals", nil)
	badAuthReq.Header.Set("Authorization", "Bearer "+clientToken)
	badAuthResp, err := rawOpHTTP.Do(badAuthReq)
	if err != nil {
		t.Fatalf("raw operator auth probe: %v", err)
	}
	badAuthResp.Body.Close()
	if badAuthResp.StatusCode != http.StatusForbidden {
		t.Fatalf("known-bad control failed: expected 403 when Authorization header sent to operator.sock, got %d", badAuthResp.StatusCode)
	}

	// 6. Known-bad control #2: wrong intent_digest rejected with 403, AND replaying that challenge_id rejected with 403.
	chBad, err := opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
	if err != nil {
		t.Fatalf("BeginChallenge (known-bad): %v", err)
	}
	_, err = opClient.Decide(ctx, createdProp.ProposalID, "approve", Decision{
		ChallengeID:  chBad.ChallengeID,
		IntentDigest: strings.Repeat("0", 64),
		Passphrase:   opPassphrase,
		Reason:       "wrong digest control",
	})
	var apiErr *control.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("known-bad wrong intent_digest: expected 403 *control.APIError, got %v", err)
	}
	// Replay the burned challenge_id with the real intent_digest — MUST still return 403.
	_, err = opClient.Decide(ctx, createdProp.ProposalID, "approve", Decision{
		ChallengeID:  chBad.ChallengeID,
		IntentDigest: chBad.IntentDigest,
		Passphrase:   opPassphrase,
		Reason:       "replayed challenge control",
	})
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("known-bad replayed challenge_id: expected 403 *control.APIError, got %v", err)
	}

	// 7. Known-bad control #3: wrong operator passphrase rejected with 403.
	chWrongPass, err := opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
	if err != nil {
		t.Fatalf("BeginChallenge (wrong pass): %v", err)
	}
	_, err = opClient.Decide(ctx, createdProp.ProposalID, "approve", Decision{
		ChallengeID:  chWrongPass.ChallengeID,
		IntentDigest: chWrongPass.IntentDigest,
		Passphrase:   "wrong-passphrase-value",
		Reason:       "wrong passphrase control",
	})
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
		t.Fatalf("known-bad wrong passphrase: expected 403 *control.APIError, got %v", err)
	}

	// 8. Positive approval via BeginChallenge + Decide.
	chGood, err := opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
	if err != nil {
		t.Fatalf("BeginChallenge (approve): %v", err)
	}
	approvedDoc, err := opClient.Decide(ctx, createdProp.ProposalID, "approve", Decision{
		ChallengeID:  chGood.ChallengeID,
		IntentDigest: chGood.IntentDigest,
		Passphrase:   opPassphrase,
		Reason:       "verified multi-file diff and declared effects",
	})
	if err != nil {
		t.Fatalf("Decide (approve): %v", err)
	}
	if approvedDoc.Status != "approved" || approvedDoc.Approver != "alice" || approvedDoc.ApprovalChannel != ChannelOperatorUI || approvedDoc.ExecutionID != "" {
		t.Fatalf("unexpected approved proposal: %+v", approvedDoc)
	}

	// 9. Assert Approval != Dispatch: target files on disk MUST STILL BE ABSENT!
	for _, rel := range []string{"fl/sync.lua", "lib/helper.lua"} {
		targetPath := filepath.Join(projDir, "acme.demo", rel)
		if _, err := os.Stat(targetPath); !os.IsNotExist(err) {
			t.Fatalf("Approval != Dispatch violated: %s exists on disk before client /apply (err=%v)", targetPath, err)
		}
	}

	// 10. Confirm a second challenge on an already-approved proposal is rejected with 409.
	_, err = opClient.BeginChallenge(ctx, createdProp.ProposalID, "approve")
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 for already-approved proposal challenge, got %v", err)
	}
}

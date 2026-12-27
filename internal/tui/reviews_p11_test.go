package tui

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
)

func startMockTUIOperatorSocket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tuiop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "operator.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0600); err != nil {
		ln.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestRenderOperatorReviewRowsAndSanitization(t *testing.T) {
	now := time.Unix(1800001500, 0).UTC()
	res := operator.ListResult{
		Truncated: true,
		Proposals: []control.ProposalDoc{
			{
				ProposalID:   "prop-1",
				Principal:    "client:demo",
				Harness:      "harness-tui",
				Scope:        "companion",
				OperationID:  "op-1",
				Operation:    "source.create",
				Kit:          "acme.demo",
				Consequence:  "C3",
				IntentDigest: "digest-1",
				Files: []control.ProposalFileDoc{
					{Path: "fl/sync.lua", Absent: true},
					{Path: "lib/help.lua", Absent: false, ExpectedETag: "etag-1"},
				},
				Effects:     json.RawMessage(`{"outbound.origins":["https://api.example.invalid"],"sn.secret.ref":["crm.tok"]}`),
				DiffText:    "--- a/fl/sync.lua\n+++ b/fl/sync.lua\n+\x1b[31minjected\x1b[0m\n",
				Status:      "pending_review",
				ExpiresUnix: now.Add(5 * time.Minute).Unix(),
			},
			{
				ProposalID:   "prop-2",
				OperationID:  "op-2",
				Operation:    "kit.reload",
				Kit:          "acme.demo",
				Consequence:  "C3",
				IntentDigest: "digest-2",
				Status:       "unknown_outcome",
				ExecutionID:  "exec-77",
				ErrorCode:    "EXEC.UNCERTAIN",
				ErrorMessage: "restarted mid-apply",
			},
		},
	}

	header, rows, footer := RenderOperatorReviewRows(res, "companion-local", now)
	if !strings.Contains(header, "RECOVERY ALERT: 1 unknown_outcome") {
		t.Fatalf("header missing unknown_outcome alert: %s", header)
	}
	if !strings.Contains(header, "TRUNCATED WINDOW") {
		t.Fatalf("header missing truncation banner: %s", header)
	}
	if !strings.Contains(footer, "interactive passphrase") {
		t.Fatalf("unexpected footer: %s", footer)
	}
	if len(rows) != 2 {
		t.Fatalf("expected 2 rows, got %d", len(rows))
	}
	if !strings.Contains(rows[0].Detail, "fl/sync.lua") || !strings.Contains(rows[0].Detail, "lib/help.lua") {
		t.Fatalf("detail missing multi-file listing: %s", rows[0].Detail)
	}
	if !strings.Contains(rows[0].Detail, "outbound.origins: https://api.example.invalid") || !strings.Contains(rows[0].Detail, "sn.secret.ref: crm.tok") {
		t.Fatalf("detail missing declared effects: %s", rows[0].Detail)
	}
	if strings.Contains(rows[0].Detail, "\x1b") {
		t.Fatalf("terminal escape sequence was not sanitized: %q", rows[0].Detail)
	}
	if !strings.Contains(rows[1].Detail, "RECOVERY REQUIRED") || !strings.Contains(rows[1].Detail, "exec-77") {
		t.Fatalf("unknown_outcome detail missing recovery guidance: %s", rows[1].Detail)
	}
}

func TestExecuteOperatorDecisionAndLoadCmd(t *testing.T) {
	now := time.Now().Unix()
	prop := control.ProposalDoc{
		ProposalID:   "prop-tui-1",
		Operation:    "source.create",
		Kit:          "acme.demo",
		Consequence:  "C3",
		IntentDigest: "digest-tui-1",
		Status:       "pending_review",
		ExpiresUnix:  now + 300,
	}

	sock := startMockTUIOperatorSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/operator/proposals":
			_ = json.NewEncoder(w).Encode([]control.ProposalDoc{prop})
		case "POST /v2/operator/proposals/prop-tui-1/challenge":
			_ = json.NewEncoder(w).Encode(operator.Challenge{
				ChallengeID:  "ch-tui-1",
				ProposalID:   "prop-tui-1",
				IntentDigest: "digest-tui-1",
				Action:       "deny",
				ExpiresUnix:  now + 120,
			})
		case "POST /v2/operator/proposals/prop-tui-1/deny":
			var d operator.Decision
			if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if d.Passphrase != "tui-secret-pass" || d.ChallengeID != "ch-tui-1" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			out := prop
			out.Status = "denied"
			out.Approver = "alice"
			out.DecisionReason = d.Reason
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))

	client, err := operator.New(operator.Config{Socket: sock, TargetID: "companion-tui"})
	if err != nil {
		t.Fatalf("operator.New: %v", err)
	}

	msg := LoadOperatorReviewsCmd(client)()
	loaded, ok := msg.(OperatorReviewsMsg)
	if !ok || loaded.Err != nil || len(loaded.Items) != 1 || loaded.Items[0].ProposalID != "prop-tui-1" {
		t.Fatalf("unexpected LoadOperatorReviewsCmd msg: %#v", msg)
	}

	receipt, err := ExecuteOperatorDecision(context.Background(), client, "prop-tui-1", "deny", "tui-secret-pass", "too risky")
	if err != nil {
		t.Fatalf("ExecuteOperatorDecision: %v", err)
	}
	if receipt.Decision != "denied" || receipt.Dispatched || strings.Contains(receipt.Message, "tui-secret-pass") {
		t.Fatalf("unexpected decision receipt: %+v", receipt)
	}
}

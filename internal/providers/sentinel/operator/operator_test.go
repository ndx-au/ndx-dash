package operator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

func startMockOperatorSocket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "op-")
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

func TestConfigValidation(t *testing.T) {
	for _, cfg := range []Config{
		{},
		{Socket: "relative/operator.sock"},
		{Socket: "/var/run/../operator.sock"},
		{Socket: "/var/run/operator.sock", Channel: "bad_channel"},
	} {
		if _, err := New(cfg); !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("New(%+v) = %v, want ErrInvalidConfig", cfg, err)
		}
	}

	c, err := New(Config{Socket: "/var/run/operator.sock", TargetID: "cmp-1"})
	if err != nil {
		t.Fatalf("New valid config: %v", err)
	}
	if c.Channel() != ChannelOperatorUI || c.TargetID() != "cmp-1" {
		t.Fatalf("unexpected defaults: channel=%q target=%q", c.Channel(), c.TargetID())
	}
}

func TestDecisionStringRedactsPassphrase(t *testing.T) {
	d := Decision{
		ChallengeID:  "ch-1",
		IntentDigest: "abc123",
		Passphrase:   "super-secret-passphrase",
		Reason:       "checked diff",
	}
	if strings.Contains(d.String(), "super-secret-passphrase") {
		t.Fatalf("Decision.String leaked passphrase: %s", d.String())
	}
}

func TestDecodeOperatorProposalListFixtureAndShapes(t *testing.T) {
	fixturePath := filepath.Join("..", "..", "..", "contracts", "testdata", "sentinel", "7dfb59f", "operator-proposals.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read operator-proposals fixture: %v", err)
	}
	res, err := DecodeOperatorProposalList(raw)
	if err != nil {
		t.Fatalf("DecodeOperatorProposalList(fixture): %v", err)
	}
	if res.Truncated || res.NextCursor != "" || len(res.Proposals) != 2 {
		t.Fatalf("unexpected list result: len=%d truncated=%v cursor=%q", len(res.Proposals), res.Truncated, res.NextCursor)
	}

	items := ToModelProposals("companion-local", res.Proposals)
	if len(items) != 2 {
		t.Fatalf("expected 2 model proposals, got %d", len(items))
	}
	if items[0].Authority != AuthorityCompanion || items[0].LegacyHermes {
		t.Fatalf("unexpected authority metadata: %+v", items[0])
	}
	if items[0].Status != "pending_review" || items[0].Consequence != "C3" || items[0].ExpiresAt.IsZero() {
		t.Fatalf("unexpected first item: %+v", items[0])
	}
	if len(items[0].Effects) != 2 {
		t.Fatalf("expected 2 effects on first item, got %+v", items[0].Effects)
	}
	if items[0].Effects[0].Kind != "outbound.origins" || items[0].Effects[0].Value != "https://api.crm.example.com" {
		t.Fatalf("unexpected first effect: %+v", items[0].Effects[0])
	}
	if items[0].Effects[1].Kind != "sn.secret.ref" || items[0].Effects[1].Value != "crm.api_token" {
		t.Fatalf("unexpected second effect: %+v", items[0].Effects[1])
	}
	if !IsUnknownOutcome(items[1].Status) || items[1].ExecutionID == "" || items[1].ErrorCode != "EXEC.UNCERTAIN" {
		t.Fatalf("expected unknown_outcome recovery item, got %+v", items[1])
	}

	// 100-item raw array MUST flag Truncated=true so older proposals are never silently hidden.
	hundred := make([]control.ProposalDoc, MaxOperatorListWindow)
	for i := range hundred {
		hundred[i] = control.ProposalDoc{
			ProposalID: fmt.Sprintf("prop-%03d", i),
			Operation:  "source.write",
			Kit:        "acme.demo",
			Status:     "pending_review",
		}
	}
	raw100, _ := json.Marshal(hundred)
	res100, err := DecodeOperatorProposalList(raw100)
	if err != nil {
		t.Fatalf("DecodeOperatorProposalList(100): %v", err)
	}
	if !res100.Truncated || len(res100.Proposals) != MaxOperatorListWindow {
		t.Fatalf("expected Truncated=true for 100-item list, got %+v", res100)
	}

	// Future paginated envelope with string cursor.
	envRaw := []byte(`{"ok":true,"proposals":[{"proposal_id":"prop-1","operation":"source.write","kit":"acme.demo","status":"pending_review"}],"next_cursor":"cursor-2"}`)
	envRes, err := DecodeOperatorProposalList(envRaw)
	if err != nil {
		t.Fatalf("DecodeOperatorProposalList(envelope): %v", err)
	}
	if !envRes.Truncated || envRes.NextCursor != "cursor-2" || len(envRes.Proposals) != 1 {
		t.Fatalf("unexpected envelope result: %+v", envRes)
	}

	// Future paginated envelope with integer cursor.
	intEnvRaw := []byte(`{"ok":true,"proposals":[{"proposal_id":"prop-1","operation":"source.write","kit":"acme.demo","status":"pending_review"}],"next_cursor":42}`)
	intRes, err := DecodeOperatorProposalList(intEnvRaw)
	if err != nil || !intRes.Truncated || intRes.NextCursor != "42" {
		t.Fatalf("unexpected int cursor result: %+v err=%v", intRes, err)
	}

	// Error envelope must decode as *control.APIError.
	_, err = DecodeOperatorProposalList([]byte(`{"ok":false,"code":"AUTH.FORBIDDEN","msg":"denied"}`))
	var apiErr *control.APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "AUTH.FORBIDDEN" {
		t.Fatalf("expected *control.APIError, got %v", err)
	}
}

func TestOperatorClientFlowAndGuards(t *testing.T) {
	prop := control.ProposalDoc{
		ProposalID:   "prop-multi-1",
		Principal:    "client:demo",
		Harness:      "harness-1",
		Scope:        "companion",
		OperationID:  "op-1",
		Operation:    "source.create",
		Kit:          "acme.demo",
		Consequence:  "C3",
		IntentDigest: "digest-abc",
		Files: []control.ProposalFileDoc{
			{Path: "fl/a.lua", Absent: true, Content: "local x = sn.secret.ref('tok')"},
			{Path: "lib/b.lua", Absent: true, Content: "return 'https://api.example.invalid'"},
		},
		DiffText:    "--- /dev/null\n+++ b/fl/a.lua\n@@ -0,0 +1 @@\n+local x = sn.secret.ref('tok')\n",
		Effects:     json.RawMessage(`{"outbound.origins":["https://api.example.invalid"],"sn.secret.ref":["tok"]}`),
		Status:      "pending_review",
		CreatedUnix: time.Now().Unix(),
		ExpiresUnix: time.Now().Add(10 * time.Minute).Unix(),
	}

	var unexpectedDispatch bool
	var mismatchChallenge bool
	var forceRedirect bool
	sock := startMockOperatorSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if forceRedirect {
			http.Redirect(w, r, "http://operator/other", http.StatusFound)
			return
		}
		if r.Header.Values("Authorization") != nil || r.Header.Values("Proxy-Authorization") != nil || r.Header.Values("X-Approver") != nil {
			http.Error(w, "client credentials forbidden", http.StatusForbidden)
			return
		}
		if r.Header.Get("X-Operator-Channel") != ChannelOperatorUI {
			http.Error(w, "missing channel", http.StatusBadRequest)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/operator/proposals":
			_ = json.NewEncoder(w).Encode([]control.ProposalDoc{prop})
		case "GET /v2/operator/proposals/prop-multi-1":
			_ = json.NewEncoder(w).Encode(prop)
		case "POST /v2/operator/proposals/prop-multi-1/challenge":
			var req struct {
				Action string `json:"action"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			ch := Challenge{
				ChallengeID:  "chal-1",
				ProposalID:   prop.ProposalID,
				IntentDigest: prop.IntentDigest,
				Action:       req.Action,
				ExpiresUnix:  time.Now().Add(2 * time.Minute).Unix(),
			}
			if mismatchChallenge {
				ch.ProposalID = "prop-other"
			}
			_ = json.NewEncoder(w).Encode(ch)
		case "POST /v2/operator/proposals/prop-multi-1/approve":
			var d Decision
			if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if d.ChallengeID != "chal-1" || d.IntentDigest != prop.IntentDigest || d.Passphrase != "operator-pass-123" {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			out := prop
			out.Status = "approved"
			out.Approver = "alice"
			out.ApprovalChannel = r.Header.Get("X-Operator-Channel")
			out.DecisionReason = d.Reason
			if unexpectedDispatch {
				out.ExecutionID = "exec-bad"
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))

	client, err := New(Config{Socket: sock, TargetID: "cmp-mock"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ctx := context.Background()

	list, err := client.ListProposals(ctx)
	if err != nil || len(list.Proposals) != 1 || list.Truncated {
		t.Fatalf("ListProposals: %+v err=%v", list, err)
	}
	got, err := client.GetProposal(ctx, "prop-multi-1")
	if err != nil || len(got.Files) != 2 {
		t.Fatalf("GetProposal: %+v err=%v", got, err)
	}

	// Known-bad: invalid action and missing decision fields.
	if _, err := client.BeginChallenge(ctx, "prop-multi-1", "apply"); !errors.Is(err, ErrInvalidAction) {
		t.Fatalf("expected ErrInvalidAction, got %v", err)
	}
	if _, err := client.Decide(ctx, "prop-multi-1", "approve", Decision{ChallengeID: "chal-1", IntentDigest: "digest-abc"}); !errors.Is(err, ErrInvalidDecision) {
		t.Fatalf("expected ErrInvalidDecision for empty passphrase, got %v", err)
	}

	// Known-bad: mismatched challenge proposal_id rejected.
	mismatchChallenge = true
	if _, err := client.BeginChallenge(ctx, "prop-multi-1", "approve"); !errors.Is(err, ErrChallengeMismatch) {
		t.Fatalf("expected ErrChallengeMismatch, got %v", err)
	}
	mismatchChallenge = false

	// Known-bad: redirect blocked.
	forceRedirect = true
	if _, err := client.ListProposals(ctx); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}
	forceRedirect = false

	// Known-bad: approval that unexpectedly reports execution_id rejected.
	ch, err := client.BeginChallenge(ctx, "prop-multi-1", "approve")
	if err != nil {
		t.Fatalf("BeginChallenge: %v", err)
	}
	unexpectedDispatch = true
	if _, err := client.Decide(ctx, "prop-multi-1", "approve", Decision{
		ChallengeID:  ch.ChallengeID,
		IntentDigest: ch.IntentDigest,
		Passphrase:   "operator-pass-123",
		Reason:       "ok",
	}); !errors.Is(err, ErrUnexpectedDispatch) {
		t.Fatalf("expected ErrUnexpectedDispatch, got %v", err)
	}
	unexpectedDispatch = false

	// Positive flow: approve returns approved with empty execution_id.
	decided, err := client.Decide(ctx, "prop-multi-1", "approve", Decision{
		ChallengeID:  ch.ChallengeID,
		IntentDigest: ch.IntentDigest,
		Passphrase:   "operator-pass-123",
		Reason:       "looks good",
	})
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if decided.Status != "approved" || decided.Approver != "alice" || decided.ExecutionID != "" {
		t.Fatalf("unexpected decided doc: %+v", decided)
	}

	// Known-bad: insecure socket permissions (0644) must be refused by privatefile.DialSocket.
	if err := os.Chmod(sock, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := client.ListProposals(ctx); err == nil {
		t.Fatalf("expected error dialing 0644 socket, got nil")
	}
}

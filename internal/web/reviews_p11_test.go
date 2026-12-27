package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
)

func startMockWebOperatorSocket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "webop-")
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

func newTestLiveSession() *session {
	return &session{
		csrf: auth.Token(),
		target: m.Provenance{
			SourceKind: m.SourceLive,
			ProfileID:  "companion-local",
			InstanceID: "snlite-1",
			Generation: 7,
		},
	}
}

func TestHandleNativeReviewsGuardsAndFlow(t *testing.T) {
	now := time.Now().Unix()
	pending := control.ProposalDoc{
		ProposalID:   "prop-p1",
		Principal:    "client:local",
		Harness:      "harness-a",
		Scope:        "companion",
		OperationID:  "op-1",
		Operation:    "source.create",
		Kit:          "acme.crm",
		Consequence:  "C3",
		IntentDigest: "digest-p1",
		Files: []control.ProposalFileDoc{
			{Path: "fl/sync.lua", Absent: true, Content: "sn.secret.ref('crm.key')"},
			{Path: "lib/util.lua", Absent: true, Content: "return true"},
		},
		DiffText:    "--- /dev/null\n+++ b/fl/sync.lua\n@@ -0,0 +1 @@\n+sn.secret.ref('crm.key')\n",
		Effects:     json.RawMessage(`{"outbound.origins":["https://api.crm.example.invalid"],"sn.secret.ref":["crm.key"]}`),
		Status:      "pending_review",
		CreatedUnix: now,
		ExpiresUnix: now + 600,
	}
	recovery := control.ProposalDoc{
		ProposalID:   "prop-rec",
		OperationID:  "op-2",
		Operation:    "kit.reload",
		Kit:          "acme.crm",
		Consequence:  "C3",
		IntentDigest: "digest-rec",
		Status:       "unknown_outcome",
		ExecutionID:  "exec-99",
		ErrorCode:    "EXEC.UNCERTAIN",
		ErrorMessage: "interrupted during apply",
		CreatedUnix:  now - 60,
		ExpiresUnix:  now + 600,
	}
	history := control.ProposalDoc{
		ProposalID:  "prop-old",
		Operation:   "source.write",
		Kit:         "acme.crm",
		Consequence: "C3",
		Status:      "denied",
		Approver:    "alice",
		CreatedUnix: now - 300,
		ExpiresUnix: now + 300,
	}

	var returnHundred bool
	var lastPassphraseSeen string
	sock := startMockWebOperatorSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Values("Authorization") != nil || r.Header.Values("X-Approver") != nil {
			http.Error(w, "client credentials forbidden", http.StatusForbidden)
			return
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /v2/operator/proposals":
			if returnHundred {
				many := make([]control.ProposalDoc, operator.MaxOperatorListWindow)
				for i := range many {
					many[i] = control.ProposalDoc{
						ProposalID: fmt.Sprintf("prop-%03d", i),
						Operation:  "source.write",
						Kit:        "acme.crm",
						Status:     "pending_review",
					}
				}
				_ = json.NewEncoder(w).Encode(many)
				return
			}
			_ = json.NewEncoder(w).Encode([]control.ProposalDoc{pending, recovery, history})
		case "GET /v2/operator/proposals/prop-p1":
			_ = json.NewEncoder(w).Encode(pending)
		case "GET /v2/operator/proposals/prop-rec":
			_ = json.NewEncoder(w).Encode(recovery)
		case "POST /v2/operator/proposals/prop-p1/challenge":
			_ = json.NewEncoder(w).Encode(operator.Challenge{
				ChallengeID:  "ch-web-1",
				ProposalID:   "prop-p1",
				IntentDigest: "digest-p1",
				Action:       "approve",
				ExpiresUnix:  now + 120,
			})
		case "POST /v2/operator/proposals/prop-p1/approve":
			var d operator.Decision
			if err := json.NewDecoder(r.Body).Decode(&d); err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			lastPassphraseSeen = d.Passphrase
			if d.Passphrase != "interactive-passphrase-99" {
				http.Error(w, "authentication failed", http.StatusForbidden)
				return
			}
			out := pending
			out.Status = "approved"
			out.Approver = "alice"
			out.ApprovalChannel = r.Header.Get("X-Operator-Channel")
			out.DecisionReason = d.Reason
			_ = json.NewEncoder(w).Encode(out)
		default:
			http.NotFound(w, r)
		}
	}))

	opClient, err := operator.New(operator.Config{Socket: sock, TargetID: "companion-1"})
	if err != nil {
		t.Fatalf("operator.New: %v", err)
	}
	sess := newTestLiveSession()

	newReq := func(method, path, body, remoteAddr string) *http.Request {
		r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
		r.RemoteAddr = remoteAddr
		r.Header.Set("X-CSRF-Token", sess.csrf)
		r.Header.Set("X-Generation", "7")
		return r
	}

	// 1. Non-loopback remote caller MUST receive 403.
	w := httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals", "", "198.51.100.10:54321"), sess, opClient, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback caller, got %d (%s)", w.Code, w.Body.String())
	}

	// 2. Missing/invalid CSRF token MUST receive 403.
	w = httptest.NewRecorder()
	r := newReq("GET", "/api/reviews/proposals", "", "127.0.0.1:43210")
	r.Header.Set("X-CSRF-Token", "wrong")
	HandleNativeReviews(w, r, sess, opClient, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for bad CSRF, got %d", w.Code)
	}

	// 3. Stale generation MUST receive 409.
	w = httptest.NewRecorder()
	r = newReq("GET", "/api/reviews/proposals", "", "127.0.0.1:43210")
	r.Header.Set("X-Generation", "6")
	HandleNativeReviews(w, r, sess, opClient, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for stale generation, got %d", w.Code)
	}

	// 4. Demo session MUST receive 409 (never mixes Demo with live operator socket).
	demoSess := &session{csrf: sess.csrf, target: m.Provenance{SourceKind: m.SourceDemo, Generation: 7}}
	demoSess.source.Demo = demo.New(7, nil)
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals", "", "127.0.0.1:43210"), demoSess, opClient, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 for demo session, got %d", w.Code)
	}

	// 5. GET /api/reviews/proposals partitions pending, recovery, and history cleanly.
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals", "", "127.0.0.1:43210"), sess, opClient, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /api/reviews/proposals status %d: %s", w.Code, w.Body.String())
	}
	var listResp ReviewsListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &listResp); err != nil {
		t.Fatal(err)
	}
	if len(listResp.Pending) != 1 || len(listResp.Recovery) != 1 || len(listResp.History) != 1 {
		t.Fatalf("unexpected list partitions: pending=%d recovery=%d history=%d", len(listResp.Pending), len(listResp.Recovery), len(listResp.History))
	}
	if listResp.Authority != operator.AuthorityCompanion || listResp.Coverage != m.CoverageComplete || listResp.Truncated || !listResp.NativeAvailable {
		t.Fatalf("unexpected list metadata: %+v", listResp)
	}

	// 6. Truncated 100-item list sets Truncated=true, Coverage=partial, and TruncationNotice.
	returnHundred = true
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals", "", "[::1]:43210"), sess, opClient, nil)
	returnHundred = false
	if w.Code != http.StatusOK {
		t.Fatalf("GET truncated status %d: %s", w.Code, w.Body.String())
	}
	var truncResp ReviewsListResponse
	if err := json.Unmarshal(w.Body.Bytes(), &truncResp); err != nil {
		t.Fatal(err)
	}
	if !truncResp.Truncated || truncResp.Coverage != m.CoveragePartial || truncResp.TruncationNotice == "" {
		t.Fatalf("expected truncation warning, got %+v", truncResp)
	}

	// 7. GET /api/reviews/proposals/{id} returns full multi-file diff & effects, and recovery flag for unknown_outcome.
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals/prop-p1", "", "127.0.0.1:43210"), sess, opClient, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET detail status %d: %s", w.Code, w.Body.String())
	}
	var detailResp ReviewDetailResponse
	if err := json.Unmarshal(w.Body.Bytes(), &detailResp); err != nil {
		t.Fatal(err)
	}
	if len(detailResp.Proposal.Files) != 2 || len(detailResp.Proposal.Effects) != 2 || detailResp.NeedsRecovery {
		t.Fatalf("unexpected detail response: %+v", detailResp)
	}

	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals/prop-rec", "", "127.0.0.1:43210"), sess, opClient, nil)
	var recResp ReviewDetailResponse
	if err := json.Unmarshal(w.Body.Bytes(), &recResp); err != nil {
		t.Fatal(err)
	}
	if !recResp.NeedsRecovery || recResp.RecoveryNotice == "" {
		t.Fatalf("expected recovery notice for unknown_outcome, got %+v", recResp)
	}

	// 8. POST /challenge + POST /decide forwards interactive passphrase and returns Dispatched=false receipt.
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("POST", "/api/reviews/proposals/prop-p1/challenge", `{"action":"approve","generation":7}`, "127.0.0.1:43210"), sess, opClient, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST challenge status %d: %s", w.Code, w.Body.String())
	}
	var ch operator.Challenge
	if err := json.Unmarshal(w.Body.Bytes(), &ch); err != nil {
		t.Fatal(err)
	}
	if ch.ChallengeID != "ch-web-1" {
		t.Fatalf("unexpected challenge: %+v", ch)
	}

	w = httptest.NewRecorder()
	decideBody := fmt.Sprintf(`{"action":"approve","challenge_id":%q,"intent_digest":%q,"passphrase":"interactive-passphrase-99","reason":"approved in web","generation":7}`, ch.ChallengeID, ch.IntentDigest)
	HandleNativeReviews(w, newReq("POST", "/api/reviews/proposals/prop-p1/decide", decideBody, "127.0.0.1:43210"), sess, opClient, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("POST decide status %d: %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "interactive-passphrase-99") {
		t.Fatalf("response leaked interactive passphrase: %s", w.Body.String())
	}
	if lastPassphraseSeen != "interactive-passphrase-99" {
		t.Fatalf("operator socket did not receive interactive passphrase")
	}
	var receipt ReviewDecisionReceipt
	if err := json.Unmarshal(w.Body.Bytes(), &receipt); err != nil {
		t.Fatal(err)
	}
	if receipt.Decision != "approved" || receipt.Dispatched || receipt.Authority != operator.AuthorityCompanion {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}

	// 9. Disabled legacy Hermes adapter MUST NOT silently substitute when opClient is nil.
	disabledLegacy := hermes.NewLegacyAdapter(nil, false)
	w = httptest.NewRecorder()
	HandleNativeReviews(w, newReq("GET", "/api/reviews/proposals", "", "127.0.0.1:43210"), sess, nil, disabledLegacy)
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 when opClient==nil and legacy disabled, got %d", w.Code)
	}
}

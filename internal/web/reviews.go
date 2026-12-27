package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
)

// ReviewsListResponse is the JSON payload returned by GET /api/reviews/proposals.
type ReviewsListResponse struct {
	Pending          []m.ProposalItem `json:"pending"`
	Recovery         []m.ProposalItem `json:"recovery"`
	History          []m.ProposalItem `json:"history"`
	Truncated        bool             `json:"truncated"`
	TruncationNotice string           `json:"truncation_notice,omitempty"`
	NextCursor       string           `json:"next_cursor,omitempty"`
	Authority        string           `json:"authority"`
	Coverage         m.Coverage       `json:"coverage"`
	NativeAvailable  bool             `json:"native_available"`
	LegacyOptIn      bool             `json:"legacy_opt_in"`
	LegacyItems      []m.ProposalItem `json:"legacy_items,omitempty"`
	Banner           string           `json:"banner,omitempty"`
	Generation       uint64           `json:"generation"`
}

// ReviewDetailResponse is the JSON payload returned by GET /api/reviews/proposals/{id}.
type ReviewDetailResponse struct {
	Proposal       m.ProposalItem `json:"proposal"`
	NeedsRecovery  bool           `json:"needs_recovery"`
	RecoveryNotice string         `json:"recovery_notice,omitempty"`
	Authority      string         `json:"authority"`
	Generation     uint64         `json:"generation"`
}

// ReviewDecisionReceipt is the JSON payload returned by POST /api/reviews/proposals/{id}/decide.
type ReviewDecisionReceipt struct {
	Proposal   m.ProposalItem `json:"proposal"`
	Decision   string         `json:"decision"`
	Dispatched bool           `json:"dispatched"`
	Message    string         `json:"message"`
	Authority  string         `json:"authority"`
	Generation uint64         `json:"generation"`
}

type reviewChallengeRequest struct {
	Action     string `json:"action"`
	Generation uint64 `json:"generation,omitempty"`
}

type reviewDecideRequest struct {
	Action       string `json:"action"`
	ChallengeID  string `json:"challenge_id"`
	IntentDigest string `json:"intent_digest"`
	Passphrase   string `json:"passphrase"`
	Reason       string `json:"reason"`
	Generation   uint64 `json:"generation,omitempty"`
}

// handleOperatorReviews delegates mounted /api/reviews/... routes on *server to HandleNativeReviews.
func (s *server) handleOperatorReviews(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, legacyClient *hermes.LegacyAdapter) {
	HandleNativeReviews(w, r, a, opClient, legacyClient)
}

// HandleNativeReviews serves Sentinel Companion native P23 operator review routes:
//   - GET  /api/reviews/proposals
//   - GET  /api/reviews/proposals/{id}
//   - POST /api/reviews/proposals/{id}/challenge
//   - POST /api/reviews/proposals/{id}/decide
//
// It enforces CSRF, generation checks, and loopback-only Companion access (403
// for any non-loopback remote caller). Interactive passphrases are forwarded
// directly to operator.Client.Decide and never cached or logged.
func HandleNativeReviews(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, legacyClient *hermes.LegacyAdapter) {
	w.Header().Set("Cache-Control", "no-store")
	if a == nil {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if !auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token")) {
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if sentinel.ValidateCompanionAccess(r.RemoteAddr) != nil {
		http.Error(w, "Companion operator review requires local loopback access", http.StatusForbidden)
		return
	}
	if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Review target generation changed", http.StatusConflict)
		return
	}
	if a.source.Demo != nil || a.target.SourceKind == m.SourceDemo {
		http.Error(w, "Live operator review is disabled in Demo Mode", http.StatusConflict)
		return
	}

	const prefix = "/api/reviews/proposals"
	if r.URL.Path != prefix && !strings.HasPrefix(r.URL.Path, prefix+"/") {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)

	switch {
	case r.Method == http.MethodGet && rest == "":
		handleNativeReviewsList(w, r, a, opClient, legacyClient)
	case r.Method == http.MethodGet && strings.HasPrefix(rest, "/"):
		id := strings.TrimPrefix(rest, "/")
		if id == "" || strings.Contains(id, "/") {
			http.NotFound(w, r)
			return
		}
		handleNativeReviewDetail(w, r, a, opClient, id)
	case r.Method == http.MethodPost && strings.HasPrefix(rest, "/"):
		id, verb, ok := strings.Cut(strings.TrimPrefix(rest, "/"), "/")
		if !ok || id == "" || strings.Contains(verb, "/") {
			http.NotFound(w, r)
			return
		}
		switch verb {
		case "challenge":
			handleNativeReviewChallenge(w, r, a, opClient, id)
		case "decide":
			handleNativeReviewDecide(w, r, a, opClient, id)
		default:
			http.NotFound(w, r)
		}
	default:
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
	}
}

func handleNativeReviewsList(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, legacyClient *hermes.LegacyAdapter) {
	resp := ReviewsListResponse{
		Pending:    []m.ProposalItem{},
		Recovery:   []m.ProposalItem{},
		History:    []m.ProposalItem{},
		Banner:     a.target.Banner(),
		Generation: a.target.Generation,
	}

	if opClient == nil {
		if legacyClient != nil && legacyClient.Enabled() {
			items, err := legacyClient.ListProposalItems()
			if err != nil {
				http.Error(w, "Legacy review service unavailable", http.StatusBadGateway)
				return
			}
			for _, item := range items {
				if item.Status == "pending_review" {
					resp.Pending = append(resp.Pending, item)
				} else {
					resp.History = append(resp.History, item)
				}
			}
			resp.Authority = hermes.AuthorityLegacyHermes
			resp.Coverage = m.CoverageComplete
			resp.NativeAvailable = false
			resp.LegacyOptIn = true
			resp.LegacyItems = items
			writeReviewJSON(w, http.StatusOK, resp)
			return
		}
		http.Error(w, "Sentinel Companion operator review target unavailable", http.StatusConflict)
		return
	}

	res, err := opClient.ListProposals(r.Context())
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	targetID := opClient.TargetID()
	if targetID == "" {
		targetID = a.target.InstanceID
	}
	items := operator.ToModelProposals(targetID, res.Proposals)
	for _, item := range items {
		switch {
		case operator.IsUnknownOutcome(item.Status):
			resp.Recovery = append(resp.Recovery, item)
		case item.Status == "pending_review":
			resp.Pending = append(resp.Pending, item)
		default:
			resp.History = append(resp.History, item)
		}
	}
	resp.Truncated = res.Truncated
	resp.NextCursor = res.NextCursor
	resp.Authority = operator.AuthorityCompanion
	resp.NativeAvailable = true
	if res.Truncated {
		resp.Coverage = m.CoveragePartial
		resp.TruncationNotice = fmt.Sprintf("Showing first %d operator proposals without full pagination; older pending or recovery items may not be listed.", operator.MaxOperatorListWindow)
	} else {
		resp.Coverage = m.CoverageComplete
	}
	// Optional explicitly opted-in legacy Hermes items are appended separately, never substituting for native P23.
	if legacyClient != nil && legacyClient.Enabled() {
		resp.LegacyOptIn = true
		if legacyItems, legacyErr := legacyClient.ListProposalItems(); legacyErr == nil {
			resp.LegacyItems = legacyItems
		}
	}
	writeReviewJSON(w, http.StatusOK, resp)
}

func handleNativeReviewDetail(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, id string) {
	if opClient == nil {
		http.Error(w, "Sentinel Companion operator review target unavailable", http.StatusConflict)
		return
	}
	doc, err := opClient.GetProposal(r.Context(), id)
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	targetID := opClient.TargetID()
	if targetID == "" {
		targetID = a.target.InstanceID
	}
	item := operator.ToModelProposal(targetID, doc)
	resp := ReviewDetailResponse{
		Proposal:      item,
		NeedsRecovery: operator.IsUnknownOutcome(item.Status),
		Authority:     operator.AuthorityCompanion,
		Generation:    a.target.Generation,
	}
	if resp.NeedsRecovery {
		resp.RecoveryNotice = "Proposal outcome is unknown_outcome. Do not blindly resubmit; verify operation_id, execution_id, and intent_digest on the Companion target before retrying."
	}
	writeReviewJSON(w, http.StatusOK, resp)
}

func handleNativeReviewChallenge(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, id string) {
	if opClient == nil {
		http.Error(w, "Sentinel Companion operator review target unavailable", http.StatusConflict)
		return
	}
	var req reviewChallengeRequest
	if err := decodeStrictReviewBody(w, r, 8<<10, &req); err != nil {
		http.Error(w, "Invalid challenge request", http.StatusBadRequest)
		return
	}
	if req.Generation != 0 && req.Generation != a.target.Generation {
		http.Error(w, "Review target generation changed", http.StatusConflict)
		return
	}
	ch, err := opClient.BeginChallenge(r.Context(), id, req.Action)
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	writeReviewJSON(w, http.StatusOK, ch)
}

func handleNativeReviewDecide(w http.ResponseWriter, r *http.Request, a *session, opClient *operator.Client, id string) {
	if opClient == nil {
		http.Error(w, "Sentinel Companion operator review target unavailable", http.StatusConflict)
		return
	}
	var req reviewDecideRequest
	if err := decodeStrictReviewBody(w, r, 16<<10, &req); err != nil {
		http.Error(w, "Invalid decision request", http.StatusBadRequest)
		return
	}
	if req.Generation != 0 && req.Generation != a.target.Generation {
		http.Error(w, "Review target generation changed", http.StatusConflict)
		return
	}
	if (req.Action != "approve" && req.Action != "deny") ||
		strings.TrimSpace(req.ChallengeID) == "" ||
		strings.TrimSpace(req.IntentDigest) == "" ||
		req.Passphrase == "" || len(req.Passphrase) > 4096 {
		http.Error(w, "Action, challenge_id, intent_digest, and interactive passphrase are required", http.StatusBadRequest)
		return
	}

	decision := operator.Decision{
		ChallengeID:  req.ChallengeID,
		IntentDigest: req.IntentDigest,
		Passphrase:   req.Passphrase,
		Reason:       req.Reason,
	}
	// Never retain the interactive passphrase in session or server state.
	req.Passphrase = ""

	doc, err := opClient.Decide(r.Context(), id, req.Action, decision)
	decision.Passphrase = ""
	if err != nil {
		writeOperatorError(w, err)
		return
	}
	targetID := opClient.TargetID()
	if targetID == "" {
		targetID = a.target.InstanceID
	}
	item := operator.ToModelProposal(targetID, doc)
	msg := "Denial recorded by " + operator.AuthorityCompanion + ". Execution has not started."
	if req.Action == "approve" {
		msg = "Approval recorded by " + operator.AuthorityCompanion + ". Execution has not started; the client must separately apply the approved proposal."
	}
	writeReviewJSON(w, http.StatusOK, ReviewDecisionReceipt{
		Proposal:   item,
		Decision:   doc.Status,
		Dispatched: false,
		Message:    msg,
		Authority:  operator.AuthorityCompanion,
		Generation: a.target.Generation,
	})
}

func decodeStrictReviewBody(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func writeReviewJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeOperatorError(w http.ResponseWriter, err error) {
	var apiErr *control.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests:
			http.Error(w, apiErr.Message, apiErr.StatusCode)
			return
		}
	}
	switch {
	case errors.Is(err, operator.ErrInvalidAction), errors.Is(err, operator.ErrInvalidDecision):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, operator.ErrChallengeMismatch), errors.Is(err, operator.ErrUnexpectedDispatch):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		http.Error(w, "Sentinel Companion operator socket unavailable", http.StatusBadGateway)
	}
}

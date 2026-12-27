// Package operator implements a wire-exact client for the Sentinel Companion
// private operator review socket (P23 /v2/operator/proposals).
package operator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

const (
	// ProposalsPath is the canonical Sentinel Companion operator review route prefix.
	ProposalsPath = "/v2/operator/proposals"
	// MaxOperatorListWindow is Sentinel Companion's committed list window size.
	MaxOperatorListWindow = 100
	// AuthorityCompanion identifies Sentinel Companion as the native review authority.
	AuthorityCompanion = "Sentinel Companion Edition"
	// ChannelOperatorUI identifies interactive dashboard operator decisions.
	ChannelOperatorUI = "operator_ui"
	// ChannelOperatorCLI identifies CLI operator decisions.
	ChannelOperatorCLI = "operator_cli"

	defaultTimeout = 15 * time.Second
)

var (
	// ErrInvalidConfig indicates an invalid or unsafe operator socket configuration.
	ErrInvalidConfig = errors.New("sentinel operator: invalid configuration")
	// ErrInvalidAction indicates a decision action other than "approve" or "deny".
	ErrInvalidAction = errors.New("sentinel operator: action must be approve or deny")
	// ErrInvalidDecision indicates missing required fields in an operator decision.
	ErrInvalidDecision = errors.New("sentinel operator: challenge_id, intent_digest, and passphrase are required")
	// ErrChallengeMismatch indicates the returned challenge did not bind the requested proposal and action.
	ErrChallengeMismatch = errors.New("sentinel operator: challenge binding mismatch")
	// ErrUnexpectedDispatch indicates the proposal response unexpectedly reported execution dispatch.
	ErrUnexpectedDispatch = errors.New("sentinel operator: approval must not auto-dispatch execution")
	// ErrRedirectBlocked indicates the operator socket returned an unexpected HTTP redirect.
	ErrRedirectBlocked = errors.New("sentinel operator: redirects are not allowed")
	// ErrBodyTooLarge indicates a response body exceeded control.MaxBodyBytes.
	ErrBodyTooLarge = errors.New("sentinel operator: response body exceeds limit")
)

// Config configures a Sentinel Companion private operator socket client.
// By design it carries no HTTP URL, no bearer token, and no operator passphrase.
type Config struct {
	Socket   string
	TargetID string
	Channel  string
	Timeout  time.Duration
}

// Client communicates exclusively with a local Companion operator.sock Unix socket.
// It never stores operator passphrases or client credentials.
type Client struct {
	socket   string
	targetID string
	channel  string
	http     *http.Client
}

// Challenge matches Sentinel Companion's DecisionChallenge wire document.
type Challenge struct {
	ChallengeID  string `json:"challenge_id"`
	ProposalID   string `json:"proposal_id"`
	IntentDigest string `json:"intent_digest"`
	Action       string `json:"action"`
	ExpiresUnix  int64  `json:"expires_unix"`
}

// Decision matches Sentinel Companion's operator Decision wire payload.
type Decision struct {
	ChallengeID  string `json:"challenge_id"`
	IntentDigest string `json:"intent_digest"`
	Passphrase   string `json:"passphrase"`
	Reason       string `json:"reason"`
}

// String redacts the operator passphrase if a Decision is ever formatted for logging.
func (d Decision) String() string {
	return fmt.Sprintf("Decision{ChallengeID:%q IntentDigest:%q Passphrase:[redacted] Reason:%q}", d.ChallengeID, d.IntentDigest, d.Reason)
}

// ListResult wraps operator proposals along with truncation and cursor metadata.
type ListResult struct {
	Proposals  []control.ProposalDoc `json:"proposals"`
	Truncated  bool                  `json:"truncated"`
	NextCursor string                `json:"next_cursor,omitempty"`
}

// New creates a validated private-socket operator review client.
func New(cfg Config) (*Client, error) {
	if cfg.Socket == "" || !filepath.IsAbs(cfg.Socket) || filepath.Clean(cfg.Socket) != cfg.Socket {
		return nil, ErrInvalidConfig
	}
	channel := strings.TrimSpace(cfg.Channel)
	if channel == "" {
		channel = ChannelOperatorUI
	}
	if channel != ChannelOperatorUI && channel != ChannelOperatorCLI {
		return nil, ErrInvalidConfig
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	sock := cfg.Socket
	tr := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return privatefile.DialSocket(ctx, sock)
		},
	}
	return &Client{
		socket:   sock,
		targetID: strings.TrimSpace(cfg.TargetID),
		channel:  channel,
		http: &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// Socket returns the configured private operator Unix socket path.
func (c *Client) Socket() string { return c.socket }

// TargetID returns the logical Companion target identifier associated with this client.
func (c *Client) TargetID() string { return c.targetID }

// Channel returns the configured X-Operator-Channel header value.
func (c *Client) Channel() string { return c.channel }

// ListProposals fetches GET /v2/operator/proposals over the private operator socket.
func (c *Client) ListProposals(ctx context.Context) (ListResult, error) {
	raw, status, err := c.do(ctx, http.MethodGet, ProposalsPath, nil)
	if err != nil {
		return ListResult{}, err
	}
	if status != http.StatusOK {
		return ListResult{}, control.ParseHTTPError(status, raw)
	}
	return DecodeOperatorProposalList(raw)
}

// GetProposal fetches GET /v2/operator/proposals/{id} over the private operator socket.
func (c *Client) GetProposal(ctx context.Context, id string) (control.ProposalDoc, error) {
	if err := validateProposalID(id); err != nil {
		return control.ProposalDoc{}, err
	}
	raw, status, err := c.do(ctx, http.MethodGet, ProposalsPath+"/"+url.PathEscape(id), nil)
	if err != nil {
		return control.ProposalDoc{}, err
	}
	if status != http.StatusOK {
		return control.ProposalDoc{}, control.ParseHTTPError(status, raw)
	}
	doc, err := DecodeOperatorProposal(raw)
	if err != nil {
		return control.ProposalDoc{}, err
	}
	if doc.ProposalID != id {
		return control.ProposalDoc{}, fmt.Errorf("sentinel operator: response proposal_id %q does not match requested %q", doc.ProposalID, id)
	}
	return doc, nil
}

// BeginChallenge issues a single-use operator review challenge via
// POST /v2/operator/proposals/{id}/challenge.
func (c *Client) BeginChallenge(ctx context.Context, id, action string) (Challenge, error) {
	if err := validateProposalID(id); err != nil {
		return Challenge{}, err
	}
	if err := validateAction(action); err != nil {
		return Challenge{}, err
	}
	payload, err := json.Marshal(struct {
		Action string `json:"action"`
	}{Action: action})
	if err != nil {
		return Challenge{}, err
	}
	raw, status, err := c.do(ctx, http.MethodPost, ProposalsPath+"/"+url.PathEscape(id)+"/challenge", payload)
	if err != nil {
		return Challenge{}, err
	}
	if status != http.StatusOK {
		return Challenge{}, control.ParseHTTPError(status, raw)
	}
	ch, err := DecodeChallenge(raw)
	if err != nil {
		return Challenge{}, err
	}
	if ch.ProposalID != id || ch.Action != action || ch.ChallengeID == "" || ch.IntentDigest == "" || ch.ExpiresUnix <= 0 {
		return Challenge{}, ErrChallengeMismatch
	}
	return ch, nil
}

// Decide submits a challenge-bound operator approval or denial via
// POST /v2/operator/proposals/{id}/approve or /deny.
// Passphrase is forwarded directly for this call only and never stored or logged.
func (c *Client) Decide(ctx context.Context, id, action string, decision Decision) (control.ProposalDoc, error) {
	if err := validateProposalID(id); err != nil {
		return control.ProposalDoc{}, err
	}
	if err := validateAction(action); err != nil {
		return control.ProposalDoc{}, err
	}
	if strings.TrimSpace(decision.ChallengeID) == "" ||
		strings.TrimSpace(decision.IntentDigest) == "" ||
		decision.Passphrase == "" {
		return control.ProposalDoc{}, ErrInvalidDecision
	}
	payload, err := json.Marshal(decision)
	if err != nil {
		return control.ProposalDoc{}, err
	}
	defer clear(payload)

	raw, status, err := c.do(ctx, http.MethodPost, ProposalsPath+"/"+url.PathEscape(id)+"/"+action, payload)
	if err != nil {
		return control.ProposalDoc{}, err
	}
	if status != http.StatusOK {
		return control.ProposalDoc{}, control.ParseHTTPError(status, raw)
	}
	doc, err := DecodeOperatorProposal(raw)
	if err != nil {
		return control.ProposalDoc{}, err
	}
	if doc.ProposalID != id {
		return control.ProposalDoc{}, fmt.Errorf("sentinel operator: decided proposal_id %q does not match requested %q", doc.ProposalID, id)
	}
	wantStatus := "denied"
	if action == "approve" {
		wantStatus = "approved"
	}
	if doc.Status != wantStatus {
		return control.ProposalDoc{}, fmt.Errorf("sentinel operator: unexpected proposal status %q after %s (want %q)", doc.Status, action, wantStatus)
	}
	if doc.ExecutionID != "" {
		return control.ProposalDoc{}, ErrUnexpectedDispatch
	}
	return doc, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) ([]byte, int, error) {
	var bodyReader io.Reader
	if len(body) > 0 {
		bodyReader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://operator"+path, bodyReader)
	if err != nil {
		return nil, 0, err
	}
	// Strictly forbid client authentication or spoofing headers on the operator socket.
	req.Header.Del("Authorization")
	req.Header.Del("Proxy-Authorization")
	req.Header.Del("X-Approver")
	if c.channel != "" {
		req.Header.Set("X-Operator-Channel", c.channel)
	}
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}

	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, res.StatusCode, ErrRedirectBlocked
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, control.MaxBodyBytes+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if int64(len(data)) > control.MaxBodyBytes {
		return nil, res.StatusCode, ErrBodyTooLarge
	}
	return data, res.StatusCode, nil
}

// DecodeOperatorProposalList decodes GET /v2/operator/proposals responses.
// It supports both the committed raw JSON array ([]control.ProposalDoc) and the
// future paginated envelope ({"ok":true,"proposals":[...],"next_cursor":...}).
// When a raw array (or envelope without cursor) hits the 100-item window cap,
// Truncated is set to true so Dash never silently hides older pending proposals.
func DecodeOperatorProposalList(raw []byte) (ListResult, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return ListResult{}, errors.New("sentinel operator: empty proposal list response")
	}
	switch trimmed[0] {
	case '[':
		var proposals []control.ProposalDoc
		if err := decodeStrict(trimmed, &proposals); err != nil {
			return ListResult{}, fmt.Errorf("sentinel operator: decode proposal array: %w", err)
		}
		if proposals == nil {
			proposals = []control.ProposalDoc{}
		}
		for i, p := range proposals {
			if p.ProposalID == "" {
				return ListResult{}, fmt.Errorf("sentinel operator: proposal[%d] missing proposal_id", i)
			}
		}
		return ListResult{
			Proposals: proposals,
			Truncated: len(proposals) >= MaxOperatorListWindow,
		}, nil

	case '{':
		var obj map[string]json.RawMessage
		if err := decodeStrict(trimmed, &obj); err != nil {
			return ListResult{}, fmt.Errorf("sentinel operator: decode proposal envelope: %w", err)
		}
		if err := requireOKEnvelope(obj); err != nil {
			return ListResult{}, err
		}
		propRaw, ok := obj["proposals"]
		if !ok || bytes.Equal(bytes.TrimSpace(propRaw), []byte("null")) {
			return ListResult{}, errors.New("sentinel operator: proposal envelope missing proposals array")
		}
		var proposals []control.ProposalDoc
		if err := decodeStrict(propRaw, &proposals); err != nil {
			return ListResult{}, fmt.Errorf("sentinel operator: decode envelope proposals: %w", err)
		}
		if proposals == nil {
			proposals = []control.ProposalDoc{}
		}
		for i, p := range proposals {
			if p.ProposalID == "" {
				return ListResult{}, fmt.Errorf("sentinel operator: proposal[%d] missing proposal_id", i)
			}
		}
		nextCursor, err := decodeCursorField(obj["next_cursor"])
		if err != nil {
			return ListResult{}, err
		}
		truncated := nextCursor != ""
		if truncRaw, exists := obj["truncated"]; exists && !bytes.Equal(bytes.TrimSpace(truncRaw), []byte("null")) {
			var explicit bool
			if err := json.Unmarshal(truncRaw, &explicit); err != nil {
				return ListResult{}, fmt.Errorf("sentinel operator: invalid truncated field: %w", err)
			}
			truncated = truncated || explicit
		}
		if !truncated && nextCursor == "" && len(proposals) >= MaxOperatorListWindow {
			truncated = true
		}
		return ListResult{
			Proposals:  proposals,
			Truncated:  truncated,
			NextCursor: nextCursor,
		}, nil

	default:
		return ListResult{}, errors.New("sentinel operator: expected JSON array or envelope object")
	}
}

// DecodeOperatorProposal decodes a single ProposalDoc returned by the operator socket.
func DecodeOperatorProposal(raw []byte) (control.ProposalDoc, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return control.ProposalDoc{}, errors.New("sentinel operator: expected proposal JSON object")
	}
	var obj map[string]json.RawMessage
	if err := decodeStrict(trimmed, &obj); err != nil {
		return control.ProposalDoc{}, fmt.Errorf("sentinel operator: decode proposal: %w", err)
	}
	if _, hasOK := obj["ok"]; hasOK {
		if err := requireOKEnvelope(obj); err != nil {
			return control.ProposalDoc{}, err
		}
		if propRaw, hasWrapped := obj["proposal"]; hasWrapped && !bytes.Equal(bytes.TrimSpace(propRaw), []byte("null")) {
			trimmed = propRaw
		}
	}
	var doc control.ProposalDoc
	if err := decodeStrict(trimmed, &doc); err != nil {
		return control.ProposalDoc{}, fmt.Errorf("sentinel operator: decode proposal: %w", err)
	}
	if doc.ProposalID == "" {
		return control.ProposalDoc{}, errors.New("sentinel operator: proposal missing proposal_id")
	}
	return doc, nil
}

// DecodeChallenge decodes a POST /v2/operator/proposals/{id}/challenge response.
func DecodeChallenge(raw []byte) (Challenge, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Challenge{}, errors.New("sentinel operator: expected challenge JSON object")
	}
	var ch Challenge
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ch); err != nil {
		return Challenge{}, fmt.Errorf("sentinel operator: decode challenge: %w", err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return Challenge{}, errors.New("sentinel operator: trailing data in challenge response")
	}
	return ch, nil
}

// IsUnknownOutcome reports whether a proposal status requires operator recovery
// verification rather than blind resubmission.
func IsUnknownOutcome(status string) bool {
	return strings.EqualFold(strings.TrimSpace(status), "unknown_outcome")
}

// ToModelProposal converts one wire control.ProposalDoc into a normalized model.ProposalItem.
func ToModelProposal(targetID string, doc control.ProposalDoc) model.ProposalItem {
	item := model.ProposalItem{
		ProposalID:      doc.ProposalID,
		TargetID:        targetID,
		Principal:       doc.Principal,
		Harness:         doc.Harness,
		Scope:           doc.Scope,
		OperationID:     doc.OperationID,
		Operation:       doc.Operation,
		Kit:             doc.Kit,
		Revision:        doc.Revision,
		Consequence:     doc.Consequence,
		IntentDigest:    doc.IntentDigest,
		DiffText:        doc.DiffText,
		Effects:         ParseEffects(doc.Effects),
		Status:          doc.Status,
		Approver:        doc.Approver,
		ApprovalChannel: doc.ApprovalChannel,
		DecisionReason:  doc.DecisionReason,
		ExecutionID:     doc.ExecutionID,
		ErrorCode:       doc.ErrorCode,
		ErrorMessage:    doc.ErrorMessage,
		Authority:       AuthorityCompanion,
		LegacyHermes:    false,
	}
	if len(doc.Files) > 0 {
		item.Files = make([]model.ProposalFile, 0, len(doc.Files))
		for _, f := range doc.Files {
			item.Files = append(item.Files, model.ProposalFile{
				Path:         f.Path,
				Absent:       f.Absent,
				ExpectedETag: f.ExpectedETag,
				Content:      f.Content,
			})
		}
	}
	if doc.ApprovedUnix > 0 {
		item.ApprovedAt = time.Unix(doc.ApprovedUnix, 0).UTC()
	}
	if doc.CreatedUnix > 0 {
		item.CreatedAt = time.Unix(doc.CreatedUnix, 0).UTC()
	}
	if doc.UpdatedUnix > 0 {
		item.UpdatedAt = time.Unix(doc.UpdatedUnix, 0).UTC()
	}
	if doc.ExpiresUnix > 0 {
		item.ExpiresAt = time.Unix(doc.ExpiresUnix, 0).UTC()
	}
	return item
}

// ToModelProposals converts a slice of wire control.ProposalDoc entries into
// normalized model.ProposalItem records with Sentinel Companion authority metadata.
func ToModelProposals(targetID string, docs []control.ProposalDoc) []model.ProposalItem {
	out := make([]model.ProposalItem, 0, len(docs))
	for _, doc := range docs {
		out = append(out, ToModelProposal(targetID, doc))
	}
	return out
}

// ParseEffects decodes Sentinel's declared effects map (such as outbound.origins
// and sn.secret.ref) into deterministically ordered model.ProposalEffect items.
func ParseEffects(raw json.RawMessage) []model.ProposalEffect {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	var m map[string][]string
	if err := json.Unmarshal(trimmed, &m); err != nil || len(m) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []model.ProposalEffect
	for _, k := range keys {
		vals := slices.Clone(m[k])
		slices.Sort(vals)
		vals = slices.Compact(vals)
		for _, v := range vals {
			if strings.TrimSpace(v) == "" {
				continue
			}
			out = append(out, model.ProposalEffect{Kind: k, Value: v})
		}
	}
	return out
}

func validateProposalID(id string) error {
	if id == "" || id == "." || id == ".." || len(id) > 256 || strings.ContainsAny(id, "/\\?#\r\n\t\x00 ") {
		return fmt.Errorf("sentinel operator: invalid proposal_id %q", id)
	}
	return nil
}

func validateAction(action string) error {
	if action != "approve" && action != "deny" {
		return ErrInvalidAction
	}
	return nil
}

func decodeStrict(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func requireOKEnvelope(obj map[string]json.RawMessage) error {
	okRaw, exists := obj["ok"]
	if !exists {
		return errors.New("sentinel operator: missing ok field in envelope")
	}
	var okVal bool
	if err := json.Unmarshal(okRaw, &okVal); err != nil {
		return fmt.Errorf("sentinel operator: invalid ok field: %w", err)
	}
	if !okVal {
		code := firstString(obj, "code", "err")
		msg := firstString(obj, "msg", "message", "error")
		if msg == "" {
			msg = code
		}
		return &control.APIError{
			StatusCode: http.StatusOK,
			Code:       code,
			Message:    msg,
		}
	}
	return nil
}

func decodeCursorField(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return strings.TrimSpace(s), nil
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err == nil {
		if n < 0 {
			return "", errors.New("sentinel operator: negative next_cursor")
		}
		if n == 0 {
			return "", nil
		}
		return strconv.FormatInt(n, 10), nil
	}
	return "", errors.New("sentinel operator: invalid next_cursor field")
}

func firstString(obj map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		raw, exists := obj[k]
		if !exists {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

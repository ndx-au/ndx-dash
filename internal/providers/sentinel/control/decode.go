package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// IdentityDoc matches GET /v2/identity.
type IdentityDoc struct {
	OK        bool   `json:"ok"`
	Edition   string `json:"edition"`
	Product   string `json:"product"`
	Version   string `json:"version"`
	Build     string `json:"build"`
	Principal string `json:"principal"`
	Harness   string `json:"harness,omitempty"`
}

// CapabilityDoc matches GET /v2/capabilities (flat dotted booleans with api_version:"2").
type CapabilityDoc struct {
	OK         bool            `json:"ok"`
	Edition    string          `json:"edition"`
	APIVersion string          `json:"api_version"`
	Flags      map[string]bool `json:"-"`
}

// Has reports whether the named dotted capability flag is enabled.
func (d CapabilityDoc) Has(flag string) bool {
	return d.Flags[flag]
}

// HealthDoc matches GET /v2/health/live and GET /v2/health/ready.
type HealthDoc struct {
	OK bool `json:"ok"`
}

// DiagnosticsDoc matches GET /v2/diagnostics.
type DiagnosticsDoc struct {
	OK      bool            `json:"ok"`
	Mesh    json.RawMessage `json:"mesh"`
	Ledger  bool            `json:"ledger"`
	Metrics json.RawMessage `json:"metrics,omitempty"`
}

// ExecutionDoc matches Control v2 execution ledger records.
type ExecutionDoc struct {
	Principal    string          `json:"principal"`
	Scope        string          `json:"scope"`
	OperationID  string          `json:"operation_id"`
	Kit          string          `json:"kit"`
	Flow         string          `json:"flow"`
	Revision     string          `json:"revision"`
	CausationID  string          `json:"causation_id"`
	IntentDigest string          `json:"intent_digest"`
	ExecutionID  string          `json:"execution_id"`
	AttemptID    string          `json:"attempt_id"`
	Status       string          `json:"status"`
	Result       json.RawMessage `json:"result,omitempty"`
	Logs         json.RawMessage `json:"logs,omitempty"`
	ErrorCode    string          `json:"error_code"`
	ErrorMessage string          `json:"error_message"`
	CreatedUnix  int64           `json:"created_unix"`
	UpdatedUnix  int64           `json:"updated_unix"`
}

// ExecutionPage matches GET /v2/executions.
type ExecutionPage struct {
	OK         bool           `json:"ok"`
	Executions []ExecutionDoc `json:"executions"`
	NextCursor int64          `json:"next_cursor,omitempty"`
}

// LogEntry matches entries returned by GET /v2/executions/{id}/logs.
type LogEntry struct {
	Level   string `json:"level"`
	Message string `json:"msg"`
}

// ProposalFileDoc matches control.ProposalFile.
type ProposalFileDoc struct {
	Path         string `json:"path"`
	Absent       bool   `json:"absent"`
	ExpectedETag string `json:"expected_etag"`
	Content      string `json:"content"`
}

// ProposalDoc matches control.Proposal.
type ProposalDoc struct {
	ProposalID      string            `json:"proposal_id"`
	Principal       string            `json:"principal"`
	Harness         string            `json:"harness"`
	Scope           string            `json:"scope"`
	OperationID     string            `json:"operation_id"`
	Operation       string            `json:"operation"`
	Kit             string            `json:"kit"`
	Revision        string            `json:"revision"`
	Consequence     string            `json:"consequence"`
	IntentDigest    string            `json:"intent_digest"`
	Args            json.RawMessage   `json:"args,omitempty"`
	DiffText        string            `json:"diff_text"`
	Effects         json.RawMessage   `json:"effects,omitempty"`
	Files           []ProposalFileDoc `json:"files,omitempty"`
	Status          string            `json:"status"`
	Approver        string            `json:"approver"`
	ApprovalChannel string            `json:"approval_channel"`
	ApprovedUnix    int64             `json:"approved_unix"`
	DecisionReason  string            `json:"decision_reason"`
	ExecutionID     string            `json:"execution_id"`
	Receipt         json.RawMessage   `json:"receipt,omitempty"`
	ErrorCode       string            `json:"error_code"`
	ErrorMessage    string            `json:"error_message"`
	CreatedUnix     int64             `json:"created_unix"`
	UpdatedUnix     int64             `json:"updated_unix"`
	ExpiresUnix     int64             `json:"expires_unix"`
}

// Identity fetches GET /v2/identity.
func (c *Client) Identity(ctx context.Context) (IdentityDoc, error) {
	raw, status, err := c.Get(ctx, "/v2/identity")
	if err != nil {
		return IdentityDoc{}, err
	}
	if status != http.StatusOK {
		return IdentityDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeIdentity(raw)
}

// Capabilities fetches GET /v2/capabilities.
func (c *Client) Capabilities(ctx context.Context) (CapabilityDoc, error) {
	raw, status, err := c.Get(ctx, "/v2/capabilities")
	if err != nil {
		return CapabilityDoc{}, err
	}
	if status != http.StatusOK {
		return CapabilityDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeCapabilities(raw)
}

// HealthLive fetches GET /v2/health/live.
func (c *Client) HealthLive(ctx context.Context) (HealthDoc, error) {
	raw, status, err := c.Get(ctx, "/v2/health/live")
	if err != nil {
		return HealthDoc{}, err
	}
	if status != http.StatusOK {
		return HealthDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeHealth(raw)
}

// HealthReady fetches GET /v2/health/ready.
func (c *Client) HealthReady(ctx context.Context) (HealthDoc, error) {
	raw, status, err := c.Get(ctx, "/v2/health/ready")
	if err != nil {
		return HealthDoc{}, err
	}
	if status != http.StatusOK {
		return HealthDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeHealth(raw)
}

// Diagnostics fetches GET /v2/diagnostics.
func (c *Client) Diagnostics(ctx context.Context) (DiagnosticsDoc, error) {
	raw, status, err := c.Get(ctx, "/v2/diagnostics")
	if err != nil {
		return DiagnosticsDoc{}, err
	}
	if status != http.StatusOK {
		return DiagnosticsDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeDiagnostics(raw)
}

// ListExecutions fetches GET /v2/executions with optional limit, cursor, and blobs parameters.
func (c *Client) ListExecutions(ctx context.Context, limit int, cursor int64, includeBlobs bool) (ExecutionPage, error) {
	if limit < 0 || cursor < 0 {
		return ExecutionPage{}, errors.New("sentinel control: negative limit or cursor")
	}
	q := url.Values{}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	if cursor > 0 {
		q.Set("cursor", strconv.FormatInt(cursor, 10))
	}
	if includeBlobs {
		q.Set("blobs", "1")
	} else {
		q.Set("blobs", "0")
	}
	path := "/v2/executions?" + q.Encode()
	raw, status, err := c.Get(ctx, path)
	if err != nil {
		return ExecutionPage{}, err
	}
	if status != http.StatusOK {
		return ExecutionPage{}, ParseHTTPError(status, raw)
	}
	page, err := DecodeExecutionPage(raw)
	if err != nil {
		return ExecutionPage{}, err
	}
	if cursor > 0 && page.NextCursor != 0 && page.NextCursor == cursor {
		return ExecutionPage{}, ErrCursorLoop
	}
	return page, nil
}

// ListAllExecutions paginates through GET /v2/executions, guarding against repeated-cursor loops.
func (c *Client) ListAllExecutions(ctx context.Context, pageSize, maxPages int, includeBlobs bool) ([]ExecutionDoc, error) {
	if pageSize <= 0 {
		pageSize = 100
	}
	if maxPages <= 0 {
		maxPages = 50
	}
	out := []ExecutionDoc{}
	seen := map[int64]bool{}
	var cursor int64
	for pageNum := 0; pageNum < maxPages; pageNum++ {
		page, err := c.ListExecutions(ctx, pageSize, cursor, includeBlobs)
		if err != nil {
			return nil, err
		}
		out = append(out, page.Executions...)
		if page.NextCursor == 0 {
			return out, nil
		}
		if page.NextCursor == cursor || seen[page.NextCursor] {
			return nil, ErrCursorLoop
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	return out, nil
}

// GetExecution fetches GET /v2/executions/{id}.
func (c *Client) GetExecution(ctx context.Context, executionID string) (ExecutionDoc, error) {
	if err := validatePathSegment(executionID); err != nil {
		return ExecutionDoc{}, err
	}
	raw, status, err := c.Get(ctx, "/v2/executions/"+url.PathEscape(executionID))
	if err != nil {
		return ExecutionDoc{}, err
	}
	if status != http.StatusOK {
		// Control v2 reply() may emit a non-200 status (e.g. 503/504/409) when returning
		// a stored failed execution whose error_code maps to an HTTP error status.
		if doc, ok := tryDecodeStoredExecution(raw); ok {
			return doc, nil
		}
		return ExecutionDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeExecution(raw)
}

// GetExecutionLogs fetches GET /v2/executions/{id}/logs and redacts sensitive log messages.
func (c *Client) GetExecutionLogs(ctx context.Context, executionID string) ([]LogEntry, error) {
	if err := validatePathSegment(executionID); err != nil {
		return nil, err
	}
	raw, status, err := c.Get(ctx, "/v2/executions/"+url.PathEscape(executionID)+"/logs")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ParseHTTPError(status, raw)
	}
	return DecodeExecutionLogs(raw, c.cfg.Bearer)
}

// ListProposals fetches GET /v2/proposals.
func (c *Client) ListProposals(ctx context.Context, limit int) ([]ProposalDoc, error) {
	if limit < 0 {
		return nil, errors.New("sentinel control: negative limit")
	}
	path := "/v2/proposals"
	if limit > 0 {
		path += "?limit=" + strconv.Itoa(limit)
	}
	raw, status, err := c.Get(ctx, path)
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, ParseHTTPError(status, raw)
	}
	return DecodeProposalList(raw)
}

// GetProposal fetches GET /v2/proposals/{id}.
func (c *Client) GetProposal(ctx context.Context, proposalID string) (ProposalDoc, error) {
	if err := validatePathSegment(proposalID); err != nil {
		return ProposalDoc{}, err
	}
	raw, status, err := c.Get(ctx, "/v2/proposals/"+url.PathEscape(proposalID))
	if err != nil {
		return ProposalDoc{}, err
	}
	if status != http.StatusOK {
		return ProposalDoc{}, ParseHTTPError(status, raw)
	}
	return DecodeProposal(raw)
}

// DecodeIdentity decodes a GET /v2/identity response body.
func DecodeIdentity(raw []byte) (IdentityDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return IdentityDoc{}, fmt.Errorf("sentinel control: decode identity: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return IdentityDoc{}, err
	}
	var doc IdentityDoc
	if err := decodeStrictValue(raw, &doc); err != nil {
		return IdentityDoc{}, fmt.Errorf("sentinel control: decode identity: %w", err)
	}
	if doc.Edition == "" || doc.Product == "" || doc.Principal == "" {
		return IdentityDoc{}, errors.New("sentinel control: identity missing required fields")
	}
	return doc, nil
}

// DecodeCapabilities decodes a GET /v2/capabilities response body.
// It requires ok:true and api_version:"2", preserves flat dotted booleans,
// and rejects legacy Features[]-only capability shapes.
func DecodeCapabilities(raw []byte) (CapabilityDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return CapabilityDoc{}, fmt.Errorf("sentinel control: decode capabilities: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return CapabilityDoc{}, err
	}
	if _, hasLegacyFeatures := obj["features"]; hasLegacyFeatures {
		return CapabilityDoc{}, errors.New("sentinel control: legacy features[] capability shape rejected")
	}
	apiVer, ok := decodeStringField(obj, "api_version")
	if !ok || apiVer != "2" {
		return CapabilityDoc{}, errors.New("sentinel control: capabilities require api_version \"2\"")
	}
	edition, ok := decodeStringField(obj, "edition")
	if !ok || edition == "" {
		return CapabilityDoc{}, errors.New("sentinel control: capabilities missing edition")
	}

	flags := make(map[string]bool, len(obj))
	for k, v := range obj {
		switch k {
		case "ok", "edition", "api_version":
			continue
		default:
			var b bool
			if err := json.Unmarshal(v, &b); err != nil {
				return CapabilityDoc{}, fmt.Errorf("sentinel control: capability %q is not a boolean", k)
			}
			flags[k] = b
		}
	}
	return CapabilityDoc{
		OK:         true,
		Edition:    edition,
		APIVersion: apiVer,
		Flags:      flags,
	}, nil
}

// DecodeHealth decodes GET /v2/health/live and GET /v2/health/ready response bodies.
// A {"ok":false} response with an error code/message returns *APIError; a bare
// {"ok":false} (e.g. database readiness ping failure) returns HealthDoc{OK:false}, nil.
func DecodeHealth(raw []byte) (HealthDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return HealthDoc{}, fmt.Errorf("sentinel control: decode health: %w", err)
	}
	okRaw, exists := obj["ok"]
	if !exists {
		return HealthDoc{}, errors.New("sentinel control: health missing ok field")
	}
	var okVal bool
	if err := json.Unmarshal(okRaw, &okVal); err != nil {
		return HealthDoc{}, fmt.Errorf("sentinel control: health invalid ok field: %w", err)
	}
	if !okVal {
		code := firstString(obj, "code", "err")
		msg := firstString(obj, "msg", "message", "error")
		if code != "" || msg != "" {
			if msg == "" {
				msg = code
			}
			return HealthDoc{}, &APIError{StatusCode: http.StatusOK, Code: code, Message: msg}
		}
	}
	return HealthDoc{OK: okVal}, nil
}

// DecodeDiagnostics decodes a GET /v2/diagnostics response body.
func DecodeDiagnostics(raw []byte) (DiagnosticsDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return DiagnosticsDoc{}, fmt.Errorf("sentinel control: decode diagnostics: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return DiagnosticsDoc{}, err
	}
	if _, exists := obj["ledger"]; !exists {
		return DiagnosticsDoc{}, errors.New("sentinel control: diagnostics missing ledger field")
	}
	var doc DiagnosticsDoc
	if err := decodeStrictValue(raw, &doc); err != nil {
		return DiagnosticsDoc{}, fmt.Errorf("sentinel control: decode diagnostics: %w", err)
	}
	return doc, nil
}

// DecodeExecutionPage decodes a GET /v2/executions response body.
func DecodeExecutionPage(raw []byte) (ExecutionPage, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return ExecutionPage{}, fmt.Errorf("sentinel control: decode executions: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return ExecutionPage{}, err
	}
	execRaw, exists := obj["executions"]
	if !exists || bytes.Equal(bytes.TrimSpace(execRaw), []byte("null")) {
		return ExecutionPage{}, errors.New("sentinel control: executions missing array")
	}
	var page ExecutionPage
	if err := decodeStrictValue(raw, &page); err != nil {
		return ExecutionPage{}, fmt.Errorf("sentinel control: decode executions: %w", err)
	}
	if page.NextCursor < 0 {
		return ExecutionPage{}, errors.New("sentinel control: negative next_cursor")
	}
	if page.Executions == nil {
		page.Executions = []ExecutionDoc{}
	}
	return page, nil
}

// DecodeExecution decodes a GET /v2/executions/{id} response body.
func DecodeExecution(raw []byte) (ExecutionDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return ExecutionDoc{}, fmt.Errorf("sentinel control: decode execution: %w", err)
	}
	if doc, ok := extractExecutionFromObject(obj); ok {
		return doc, nil
	}
	if err := requireOKTrue(obj); err != nil {
		return ExecutionDoc{}, err
	}
	return ExecutionDoc{}, errors.New("sentinel control: response missing execution object")
}

func tryDecodeStoredExecution(raw []byte) (ExecutionDoc, bool) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return ExecutionDoc{}, false
	}
	return extractExecutionFromObject(obj)
}

func extractExecutionFromObject(obj map[string]json.RawMessage) (ExecutionDoc, bool) {
	execRaw, exists := obj["execution"]
	if !exists || bytes.Equal(bytes.TrimSpace(execRaw), []byte("null")) {
		return ExecutionDoc{}, false
	}
	var doc ExecutionDoc
	if err := decodeStrictValue(execRaw, &doc); err != nil || doc.ExecutionID == "" {
		return ExecutionDoc{}, false
	}
	return doc, true
}

// DecodeExecutionLogs decodes GET /v2/executions/{id}/logs and redacts sensitive log messages.
func DecodeExecutionLogs(raw []byte, extraSecrets ...string) ([]LogEntry, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return nil, fmt.Errorf("sentinel control: decode execution logs: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return nil, err
	}
	logsRaw, exists := obj["logs"]
	if !exists {
		return nil, errors.New("sentinel control: execution logs missing logs field")
	}
	if bytes.Equal(bytes.TrimSpace(logsRaw), []byte("null")) {
		return []LogEntry{}, nil
	}
	var logs []LogEntry
	if err := decodeStrictValue(logsRaw, &logs); err != nil {
		return nil, fmt.Errorf("sentinel control: decode execution logs: %w", err)
	}
	if logs == nil {
		logs = []LogEntry{}
	}
	for i := range logs {
		logs[i].Message = RedactLogMessage(logs[i].Message, extraSecrets...)
	}
	return logs, nil
}

// DecodeProposalList decodes a GET /v2/proposals response body.
func DecodeProposalList(raw []byte) ([]ProposalDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return nil, fmt.Errorf("sentinel control: decode proposals: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return nil, err
	}
	propRaw, exists := obj["proposals"]
	if !exists || bytes.Equal(bytes.TrimSpace(propRaw), []byte("null")) {
		return nil, errors.New("sentinel control: proposals missing array")
	}
	var proposals []ProposalDoc
	if err := decodeStrictValue(propRaw, &proposals); err != nil {
		return nil, fmt.Errorf("sentinel control: decode proposals: %w", err)
	}
	if proposals == nil {
		proposals = []ProposalDoc{}
	}
	return proposals, nil
}

// DecodeProposal decodes a GET /v2/proposals/{id} response body.
func DecodeProposal(raw []byte) (ProposalDoc, error) {
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err != nil {
		return ProposalDoc{}, fmt.Errorf("sentinel control: decode proposal: %w", err)
	}
	if err := requireOKTrue(obj); err != nil {
		return ProposalDoc{}, err
	}
	propRaw, exists := obj["proposal"]
	if !exists || bytes.Equal(bytes.TrimSpace(propRaw), []byte("null")) {
		return ProposalDoc{}, errors.New("sentinel control: response missing proposal object")
	}
	var prop ProposalDoc
	if err := decodeStrictValue(propRaw, &prop); err != nil {
		return ProposalDoc{}, fmt.Errorf("sentinel control: decode proposal: %w", err)
	}
	if prop.ProposalID == "" {
		return ProposalDoc{}, errors.New("sentinel control: proposal missing proposal_id")
	}
	return prop, nil
}

func decodeStrictObject(raw []byte, out *map[string]json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("expected JSON object")
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(out); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	if *out == nil {
		return errors.New("expected JSON object")
	}
	return nil
}

func decodeStrictValue(raw []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(bytes.TrimSpace(raw)))
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}
	return nil
}

func requireOKTrue(obj map[string]json.RawMessage) error {
	okRaw, exists := obj["ok"]
	if !exists {
		return errors.New("sentinel control: missing ok field")
	}
	var okVal bool
	if err := json.Unmarshal(okRaw, &okVal); err != nil {
		return fmt.Errorf("sentinel control: invalid ok field: %w", err)
	}
	if !okVal {
		code := firstString(obj, "code", "err")
		msg := firstString(obj, "msg", "message", "error")
		if msg == "" {
			msg = code
		}
		return &APIError{
			StatusCode: http.StatusOK,
			Code:       code,
			Message:    msg,
		}
	}
	return nil
}

func decodeStringField(obj map[string]json.RawMessage, key string) (string, bool) {
	raw, exists := obj[key]
	if !exists {
		return "", false
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", false
	}
	return s, true
}

func firstString(obj map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		if s, ok := decodeStringField(obj, k); ok && s != "" {
			return s
		}
	}
	return ""
}

func validatePathSegment(s string) error {
	if s == "" || s == "." || s == ".." || len(s) > 256 || strings.ContainsAny(s, "/\\?#\r\n\t\x00 ") {
		return fmt.Errorf("sentinel control: invalid identifier %q", s)
	}
	return nil
}

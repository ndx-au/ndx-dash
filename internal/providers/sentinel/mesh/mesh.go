// Package mesh implements a wire-exact read-only adapter for Sentinel Mesh /ops/v1/*
// over the private ndx-netd Unix broker socket with zero HTTP fallback.
package mesh

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

// MaxBodyBytes caps broker responses at 4 MiB.
const MaxBodyBytes int64 = 4 << 20

const (
	brokerRoot     = "http://broker/broker/v1/"
	nonceHeader    = "Ndx-Request-Id"
	defaultTimeout = 12 * time.Second
)

var (
	// ErrInvalidConfig indicates an invalid broker socket or peer target configuration.
	ErrInvalidConfig = errors.New("sentinel mesh: invalid configuration")
	// ErrBodyTooLarge indicates a broker response exceeded MaxBodyBytes.
	ErrBodyTooLarge = errors.New("sentinel mesh: response body exceeds 4 MiB limit")
	// ErrRedirectBlocked indicates an unexpected redirect from the broker socket.
	ErrRedirectBlocked = errors.New("sentinel mesh: redirects are not allowed")

	labelPattern = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.:-]{0,127}$`)
)

// OpsError represents a non-200 status returned by the remote Sentinel Mesh /ops/v1/* peer.
type OpsError struct {
	StatusCode int
	Message    string
}

func (e *OpsError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return fmt.Sprintf("sentinel mesh ops error (status %d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("sentinel mesh ops error (status %d)", e.StatusCode)
}

// Config configures a Sentinel Mesh broker client. It intentionally accepts no HTTP URL.
type Config struct {
	Socket  string
	Target  string
	Timeout time.Duration
}

// Client invokes Sentinel Mesh /ops/v1/* read routes exclusively over the ndx-netd Unix broker.
type Client struct {
	target string
	http   *http.Client
}

// New constructs a validated Sentinel Mesh broker client.
func New(cfg Config) (*Client, error) {
	if cfg.Socket == "" || !filepath.IsAbs(cfg.Socket) || filepath.Clean(cfg.Socket) != cfg.Socket {
		return nil, ErrInvalidConfig
	}
	if cfg.Target == "" || !labelPattern.MatchString(cfg.Target) {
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
		target: cfg.Target,
		http: &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

// HealthDoc matches GET /ops/v1/health.
type HealthDoc struct {
	Identity   string `json:"identity"`
	Generation uint64 `json:"generation"`
}

// FlowExport matches exported flow entries in GET /ops/v1/inventory and GET /ops/v1/flows.
type FlowExport struct {
	Name        string `json:"name"`
	Flow        string `json:"flow"`
	Capability  string `json:"capability"`
	Consequence string `json:"consequence"`
	Timeout     string `json:"timeout"`
}

// InventoryDoc matches GET /ops/v1/inventory.
type InventoryDoc struct {
	Identity   string       `json:"identity"`
	Generation uint64       `json:"generation"`
	Name       string       `json:"name"`
	Kits       []string     `json:"kits"`
	Flows      []FlowExport `json:"flows"`
}

// ExecutionDoc matches GET /ops/v1/executions/{id}.
type ExecutionDoc struct {
	ExecutionID string `json:"execution_id"`
	Status      string `json:"status,omitempty"`
}

type brokerCall struct {
	TargetDeviceID string `json:"target_device_id,omitempty"`
	Name           string `json:"name,omitempty"`
	ServiceName    string `json:"service_name"`
	Action         string `json:"action"`
	Consequence    int    `json:"consequence"`
	Method         string `json:"method"`
	Path           string `json:"path"`
}

type brokerResponse struct {
	Status  int         `json:"status"`
	Headers http.Header `json:"headers,omitempty"`
	Body    []byte      `json:"body"`
}

// Health calls service_name="health-read" GET /ops/v1/health.
func (c *Client) Health(ctx context.Context) (HealthDoc, error) {
	body, err := c.call(ctx, "health-read", "/ops/v1/health")
	if err != nil {
		return HealthDoc{}, err
	}
	return DecodeHealth(body)
}

// Inventory calls service_name="inventory-read" GET /ops/v1/inventory.
func (c *Client) Inventory(ctx context.Context) (InventoryDoc, error) {
	body, err := c.call(ctx, "inventory-read", "/ops/v1/inventory")
	if err != nil {
		return InventoryDoc{}, err
	}
	return DecodeInventory(body)
}

// Flows calls service_name="flow-list" GET /ops/v1/flows.
func (c *Client) Flows(ctx context.Context) ([]FlowExport, error) {
	body, err := c.call(ctx, "flow-list", "/ops/v1/flows")
	if err != nil {
		return nil, err
	}
	return DecodeFlows(body)
}

// GetExecution calls service_name="execution-read" GET /ops/v1/executions/{id}.
func (c *Client) GetExecution(ctx context.Context, id string) (ExecutionDoc, error) {
	if !labelPattern.MatchString(id) {
		return ExecutionDoc{}, fmt.Errorf("sentinel mesh: invalid execution id %q", id)
	}
	body, err := c.call(ctx, "execution-read", "/ops/v1/executions/"+id)
	if err != nil {
		return ExecutionDoc{}, err
	}
	return DecodeExecution(body)
}

func (c *Client) call(ctx context.Context, serviceName, path string) ([]byte, error) {
	idReq, err := http.NewRequestWithContext(ctx, http.MethodGet, brokerRoot+"identity", nil)
	if err != nil {
		return nil, err
	}
	idRes, err := c.http.Do(idReq)
	if err != nil {
		return nil, err
	}
	defer idRes.Body.Close()
	if idRes.StatusCode >= 300 && idRes.StatusCode < 400 {
		return nil, ErrRedirectBlocked
	}
	idBody, err := readBounded(idRes.Body)
	if err != nil {
		return nil, err
	}
	nonce := idRes.Header.Get(nonceHeader)
	if idRes.StatusCode != http.StatusOK || nonce == "" || !json.Valid(idBody) {
		return nil, fmt.Errorf("sentinel mesh: broker identity handshake failed (status %d)", idRes.StatusCode)
	}

	op := brokerCall{
		ServiceName: serviceName,
		Action:      "read",
		Consequence: 1,
		Method:      http.MethodGet,
		Path:        path,
	}
	if strings.HasPrefix(c.target, "ndi:") {
		op.TargetDeviceID = c.target
	} else {
		op.Name = c.target
	}
	rawReq, err := json.Marshal(op)
	if err != nil {
		return nil, err
	}
	callReq, err := http.NewRequestWithContext(ctx, http.MethodPost, brokerRoot+"call", bytes.NewReader(rawReq))
	if err != nil {
		return nil, err
	}
	callReq.Header.Set(nonceHeader, nonce)
	callReq.Header.Set("Content-Type", "application/json")
	callRes, err := c.http.Do(callReq)
	if err != nil {
		return nil, err
	}
	defer callRes.Body.Close()
	if callRes.StatusCode >= 300 && callRes.StatusCode < 400 {
		return nil, ErrRedirectBlocked
	}
	rawResp, err := readBounded(callRes.Body)
	if err != nil {
		return nil, err
	}
	if callRes.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("sentinel mesh: broker call failed (status %d)", callRes.StatusCode)
	}
	var resp brokerResponse
	if err := decodeStrictValue(rawResp, &resp); err != nil {
		return nil, fmt.Errorf("sentinel mesh: invalid broker response: %w", err)
	}
	if resp.Status != http.StatusOK {
		return nil, &OpsError{
			StatusCode: resp.Status,
			Message:    strings.TrimSpace(string(resp.Body)),
		}
	}
	return resp.Body, nil
}

// DecodeHealth decodes a GET /ops/v1/health response payload.
func DecodeHealth(raw []byte) (HealthDoc, error) {
	if err := requireObject(raw); err != nil {
		return HealthDoc{}, fmt.Errorf("sentinel mesh: decode health: %w", err)
	}
	var doc HealthDoc
	if err := decodeStrictValue(raw, &doc); err != nil {
		return HealthDoc{}, fmt.Errorf("sentinel mesh: decode health: %w", err)
	}
	if doc.Identity == "" {
		return HealthDoc{}, errors.New("sentinel mesh: health missing identity")
	}
	return doc, nil
}

// DecodeInventory decodes a GET /ops/v1/inventory response payload.
func DecodeInventory(raw []byte) (InventoryDoc, error) {
	if err := requireObject(raw); err != nil {
		return InventoryDoc{}, fmt.Errorf("sentinel mesh: decode inventory: %w", err)
	}
	var doc InventoryDoc
	if err := decodeStrictValue(raw, &doc); err != nil {
		return InventoryDoc{}, fmt.Errorf("sentinel mesh: decode inventory: %w", err)
	}
	if doc.Identity == "" || doc.Name == "" {
		return InventoryDoc{}, errors.New("sentinel mesh: inventory missing identity or name")
	}
	if doc.Kits == nil {
		doc.Kits = []string{}
	}
	if doc.Flows == nil {
		doc.Flows = []FlowExport{}
	}
	return doc, nil
}

// DecodeFlows decodes a GET /ops/v1/flows response payload.
func DecodeFlows(raw []byte) ([]FlowExport, error) {
	trimmed := bytes.TrimSpace(raw)
	if bytes.Equal(trimmed, []byte("null")) {
		return []FlowExport{}, nil
	}
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil, errors.New("sentinel mesh: decode flows: expected JSON array")
	}
	var flows []FlowExport
	if err := decodeStrictValue(trimmed, &flows); err != nil {
		return nil, fmt.Errorf("sentinel mesh: decode flows: %w", err)
	}
	if flows == nil {
		flows = []FlowExport{}
	}
	for i, f := range flows {
		if f.Name == "" || f.Flow == "" {
			return nil, fmt.Errorf("sentinel mesh: flow export %d missing name or flow", i)
		}
	}
	return flows, nil
}

// DecodeExecution decodes a GET /ops/v1/executions/{id} response payload.
func DecodeExecution(raw []byte) (ExecutionDoc, error) {
	if err := requireObject(raw); err != nil {
		return ExecutionDoc{}, fmt.Errorf("sentinel mesh: decode execution: %w", err)
	}
	var doc ExecutionDoc
	if err := decodeStrictValue(raw, &doc); err != nil {
		return ExecutionDoc{}, fmt.Errorf("sentinel mesh: decode execution: %w", err)
	}
	if doc.ExecutionID == "" {
		return ExecutionDoc{}, errors.New("sentinel mesh: execution missing execution_id")
	}
	return doc, nil
}

func requireObject(raw []byte) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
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

func readBounded(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > MaxBodyBytes {
		return nil, ErrBodyTooLarge
	}
	return data, nil
}

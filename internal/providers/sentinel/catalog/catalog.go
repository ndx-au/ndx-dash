// Package catalog implements wire-exact edition catalog adapters for Sentinel (/hl/kt and /fl).
package catalog

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

// Getter is the authenticated HTTP/Unix GET transport implemented by *control.Client.
type Getter interface {
	Get(ctx context.Context, path string) ([]byte, int, error)
}

var _ Getter = (*control.Client)(nil)

// Client fetches Sentinel kit and flow catalogs over an authenticated Control transport.
type Client struct {
	getter Getter
}

// New constructs a catalog client backed by an authenticated transport.
func New(getter Getter) (*Client, error) {
	if getter == nil {
		return nil, errors.New("sentinel catalog: nil transport")
	}
	return &Client{getter: getter}, nil
}

// KitDoc represents a kit row returned by GET /hl/kt on either Companion or Server,
// including Server load-error rows.
type KitDoc struct {
	Namespace   string `json:"namespace,omitempty"`
	KitName     string `json:"kit_name,omitempty"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Version     string `json:"version,omitempty"`
	Public      bool   `json:"public,omitempty"`
	Protected   bool   `json:"protected,omitempty"`
	HasUI       bool   `json:"has_ui,omitempty"`
	PageCount   int    `json:"page_count,omitempty"`
	FormCount   int    `json:"form_count,omitempty"`
	On          *bool  `json:"on,omitempty"`
	DirName     string `json:"dir_name,omitempty"`
	LoadError   string `json:"load_error,omitempty"`
}

// IsEnabled reports whether the kit is enabled and free of load errors.
// Companion kit rows omit "on" and are enabled when LoadError is empty.
func (k KitDoc) IsEnabled() bool {
	if k.LoadError != "" {
		return false
	}
	if k.On != nil {
		return *k.On
	}
	return true
}

// FullName returns "namespace.kit_name" for loaded kits, or DirName for load-error rows.
func (k KitDoc) FullName() string {
	if k.Namespace != "" && k.KitName != "" {
		return k.Namespace + "." + k.KitName
	}
	return k.DirName
}

// FlowStatsDoc matches Server FlowStats in GET /fl.
type FlowStatsDoc struct {
	LastRun  *time.Time `json:"last_run,omitempty"`
	RunCount int        `json:"run_count"`
}

// FlowDoc represents a flow row returned by GET /fl on either Companion or Server.
type FlowDoc struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Desc     string            `json:"desc,omitempty"`
	Ver      string            `json:"ver,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	Kit      string            `json:"kit,omitempty"`
	Src      string            `json:"src,omitempty"`
	Triggers []string          `json:"triggers,omitempty"`
	Stats    *FlowStatsDoc     `json:"stats,omitempty"`
}

// ListKits fetches GET /hl/kt and returns deterministically sorted kits.
func (c *Client) ListKits(ctx context.Context) ([]KitDoc, error) {
	raw, status, err := c.getter.Get(ctx, "/hl/kt")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, control.ParseHTTPError(status, raw)
	}
	return DecodeKits(raw)
}

// ListFlows fetches GET /fl and returns deterministically sorted flows.
func (c *Client) ListFlows(ctx context.Context) ([]FlowDoc, error) {
	raw, status, err := c.getter.Get(ctx, "/fl")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, control.ParseHTTPError(status, raw)
	}
	return DecodeFlows(raw)
}

// DecodeKits decodes a GET /hl/kt response body from either Companion or Server,
// preserving load-error rows and sorting deterministically by (namespace, kit_name, dir_name).
func DecodeKits(raw []byte) ([]KitDoc, error) {
	obj, err := decodeStrictObject(raw)
	if err != nil {
		return nil, fmt.Errorf("sentinel catalog: decode kits: %w", err)
	}
	if err := checkOKField(obj, true); err != nil {
		return nil, err
	}
	kitsRaw, exists := obj["kits"]
	if !exists || bytes.Equal(bytes.TrimSpace(kitsRaw), []byte("null")) {
		return nil, errors.New("sentinel catalog: kits response missing kits array")
	}
	var kits []KitDoc
	if err := decodeStrictValue(kitsRaw, &kits); err != nil {
		return nil, fmt.Errorf("sentinel catalog: decode kits: %w", err)
	}
	if kits == nil {
		kits = []KitDoc{}
	}
	for i, k := range kits {
		hasIdentity := k.Namespace != "" && k.KitName != ""
		hasLoadErr := k.LoadError != "" && k.DirName != ""
		if !hasIdentity && !hasLoadErr {
			return nil, fmt.Errorf("sentinel catalog: kit row %d missing namespace/kit_name or dir_name/load_error", i)
		}
	}
	slices.SortStableFunc(kits, func(a, b KitDoc) int {
		if c := cmp.Compare(a.Namespace, b.Namespace); c != 0 {
			return c
		}
		if c := cmp.Compare(a.KitName, b.KitName); c != 0 {
			return c
		}
		return cmp.Compare(a.DirName, b.DirName)
	})
	return kits, nil
}

// DecodeFlows decodes a GET /fl response body from either Companion ({"ok":true,"flows":[...]})
// or Server ({"flows":[...]}), sorting deterministically by (kit, id).
func DecodeFlows(raw []byte) ([]FlowDoc, error) {
	obj, err := decodeStrictObject(raw)
	if err != nil {
		return nil, fmt.Errorf("sentinel catalog: decode flows: %w", err)
	}
	if err := checkOKField(obj, false); err != nil {
		return nil, err
	}
	flowsRaw, exists := obj["flows"]
	if !exists || bytes.Equal(bytes.TrimSpace(flowsRaw), []byte("null")) {
		return nil, errors.New("sentinel catalog: flows response missing flows array")
	}
	var flows []FlowDoc
	if err := decodeStrictValue(flowsRaw, &flows); err != nil {
		return nil, fmt.Errorf("sentinel catalog: decode flows: %w", err)
	}
	if flows == nil {
		flows = []FlowDoc{}
	}
	for i, f := range flows {
		if f.ID == "" || f.Name == "" {
			return nil, fmt.Errorf("sentinel catalog: flow row %d missing id or name", i)
		}
	}
	slices.SortStableFunc(flows, func(a, b FlowDoc) int {
		if c := cmp.Compare(a.Kit, b.Kit); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return flows, nil
}

func decodeStrictObject(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, errors.New("expected JSON object")
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON data")
	}
	if obj == nil {
		return nil, errors.New("expected JSON object")
	}
	return obj, nil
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

func checkOKField(obj map[string]json.RawMessage, required bool) error {
	okRaw, exists := obj["ok"]
	if !exists {
		if required {
			return errors.New("sentinel catalog: missing ok field")
		}
		return nil
	}
	var okVal bool
	if err := json.Unmarshal(okRaw, &okVal); err != nil {
		return fmt.Errorf("sentinel catalog: invalid ok field: %w", err)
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

func firstString(obj map[string]json.RawMessage, keys ...string) string {
	for _, k := range keys {
		raw, ok := obj[k]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && s != "" {
			return s
		}
	}
	return ""
}

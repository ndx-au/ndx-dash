package sentinel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/capabilities"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

type Reader interface {
	capabilities.ExecutionReader
	capabilities.LogStreamer
	capabilities.LicenseStatusReader
}

var _ Reader = (*Client)(nil)

// Load an explicitly selected private JSON profile. Never consult ambient credentials.
func Load(path string) (*Client, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, invalid
	}
	d, err := privatefile.Open(filepath.Dir(path))
	if err != nil {
		return nil, invalid
	}
	defer d.Close()
	raw, err := d.Read(filepath.Base(path))
	var cfg Config
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		return nil, invalid
	}
	cfg.Generation = 1
	return New(cfg)
}
func (c *Client) WithGeneration(n uint64) *Client {
	copy := *c
	copy.source.Generation = n
	return &copy
}

var id = regexp.MustCompile(`^[a-zA-Z0-9_-][a-zA-Z0-9_.@/-]{0,127}$`)
var label = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._/@()-]{0,79}$`)
var ref = regexp.MustCompile(`^sn\.secret\.ref:[a-zA-Z0-9_.-]{1,96}$`)

func safeID(s string) bool { return id.MatchString(s) && !strings.Contains(s, "/") }
func observed[T any](c *Client, v T, ok bool) m.Observation[T] {
	o := m.Observe(c.source, time.Now(), v)
	if !ok {
		var zero T
		o.Value = zero
		o.Verification = m.Failed
		o.Detail = invalid.Error()
		return o
	}
	o.Freshness = m.Fresh
	if c.Companion() && c.cfg.Socket != "" || c.cfg.Transport == TransportMesh || strings.HasPrefix(c.cfg.URL, "https://") {
		o.Verification = m.Verified
	}
	return o
}

// Accept a single summary, a collection, or a named collection envelope.
func read[T any](c *Client, path, collection string, prefer ...func(T) bool) (T, int) {
	var v T
	body, status, err := c.open(context.Background(), path)
	if err != nil {
		return v, status
	}
	data, err := bounded(body)
	if err != nil {
		return v, 0
	}
	data = bytes.TrimSpace(data)
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) == nil {
		if string(fields["ok"]) == "false" || string(fields["stale"]) == "true" || fields["error"] != nil {
			return v, 0
		}
		if collection != "" && fields[collection] != nil {
			data = fields[collection]
		}
	}
	if collection != "" && bytes.HasPrefix(data, []byte("[")) {
		var rows []json.RawMessage
		if json.Unmarshal(data, &rows) != nil || len(rows) == 0 {
			return v, 0
		}
		data = rows[0]
		if len(prefer) > 0 {
			for _, row := range rows {
				var candidate T
				if json.Unmarshal(row, &candidate) != nil {
					return v, 0
				}
				if prefer[0](candidate) {
					data = row
					break
				}
			}
		}
	}
	if json.Unmarshal(data, &v) != nil {
		return v, 0
	}
	return v, 200
}

func (c *Client) Identity() m.Observation[m.SentinelIdentity] {
	v, s := read[m.SentinelIdentity](c, "/v2/identity", "")
	return observed(c, v, s == 200 && v.ID == c.source.InstanceID && c.product(v.Product))
}
func (c *Client) product(p string) bool {
	return p == "server" && !c.Companion() || p == "companion" && c.Companion()
}
func (c *Client) Capabilities() m.Observation[m.SentinelCapabilities] {
	v, s := read[struct {
		m.SentinelCapabilities
		Product    string
		InstanceID string `json:"instance_id"`
	}](c, "/v2/capabilities", "")
	if v.Identity.Product == "" {
		v.Identity = m.SentinelIdentity{Product: v.Product, ID: v.InstanceID}
	}
	if v.Identity.ID == "" {
		v.Identity.ID = c.source.InstanceID
	}
	if len(v.Features) == 0 {
		v.Features = v.Operations
	}
	return observed(c, v.SentinelCapabilities, s == 200 && c.product(v.Identity.Product) && v.Identity.ID == c.source.InstanceID && len(v.Features) > 0 && labels(v.Features) && labels(v.Operations))
}
func labels(xs []string) bool {
	for _, x := range xs {
		if !label.MatchString(x) {
			return false
		}
	}
	return true
}
func (c *Client) Operations() m.Observation[[]string] {
	v, s := read[struct{ Operations []string }](c, "/v2/operations", "")
	return observed(c, v.Operations, s == 200 && v.Operations != nil && labels(v.Operations))
}
func (c *Client) Diagnostics() m.Observation[string] {
	v, s := read[struct{ Status string }](c, "/v2/diagnostics", "")
	return observed(c, v.Status, s == 200 && label.MatchString(v.Status))
}

func (c *Client) Catalog() (m.Observation[m.KitSummary], m.Observation[m.FlowSummary]) {
	type kitRow struct {
		m.KitSummary
		Flows []m.FlowSummary
	}
	customer := func(k kitRow) bool { return k.Name == "Customer Sync" }
	row, s := read(c, "/v2/kits", "kits", customer)
	compat := s == 404
	flowPath := "/v2/flows"
	if compat {
		row, s = read(c, "/hl/kt", "kits", customer)
		flowPath = "/fl"
	}
	k := row.KitSummary
	valid := s == 200 && labels(k.Triggers) && labels(k.Stores) && label.MatchString(k.Name) && (k.Revision == "" || label.MatchString(k.Revision))
	if !ref.MatchString(k.SecretRef) {
		k.SecretRef = ""
	}
	for _, origin := range k.Origins {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Path != "" || origin != "https://"+u.Host {
			valid = false
		}
	}
	kit := observed(c, k, valid)
	var f m.FlowSummary
	if valid && !compat && len(row.Flows) > 0 {
		f = row.Flows[0]
		if f.Kit == "" {
			f.Kit = k.Name
		}
	} else if valid {
		f, s = read(c, flowPath, "flows", func(f m.FlowSummary) bool { return f.Kit == k.Name })
	}
	flow := observed(c, f, valid && s == 200 && label.MatchString(f.Name) && f.Kit == k.Name)
	kit.CompatMode = compat
	flow.CompatMode = compat
	return kit, flow
}
func (c *Client) Kit() m.Observation[m.KitSummary]   { k, _ := c.Catalog(); return k }
func (c *Client) Flow() m.Observation[m.FlowSummary] { _, f := c.Catalog(); return f }
func (c *Client) Execution() m.Observation[m.ExecutionSummary] {
	v, s := read[m.ExecutionSummary](c, "/v2/executions", "executions")
	return observed(c, v, s == 200 && safeID(v.ID) && label.MatchString(v.Flow) && label.MatchString(v.Status))
}
func (c *Client) License() m.Observation[m.LicenseStatus] {
	v, s := read[m.LicenseStatus](c, "/v2/license", "")
	for _, x := range []string{v.Product, v.Edition, v.Tier, v.Status} {
		if x != "" && (!label.MatchString(x) || len(x) > 32 || sensitive.MatchString(x) || c.cfg.Bearer != "" && strings.Contains(x, c.cfg.Bearer)) {
			s = 0
		}
	}
	return observed(c, v, s == 200 && v.Status != "" && (v.Product == "" || c.product(v.Product)))
}

var sensitive = regexp.MustCompile(`(?i)(bearer|password|authorization|credential|secret|token|lease|private.key|api.key|[A-Za-z0-9_/-]{32,}|[[:cntrl:]])`)

func (c *Client) Logs(ctx context.Context) <-chan m.Observation[m.LogEntry] {
	return c.LogsFor(ctx, c.Execution().Value.ID)
}
func (c *Client) LogsFor(ctx context.Context, run string) <-chan m.Observation[m.LogEntry] {
	ch := make(chan m.Observation[m.LogEntry])
	go func() {
		defer close(ch)
		if !safeID(run) {
			return
		}
		body, _, err := c.open(ctx, "/v2/executions/"+run+"/logs")
		if err != nil {
			return
		}
		defer body.Close()
		scanner := bufio.NewScanner(body)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") || strings.HasPrefix(line, "id:") {
				continue
			}
			var row struct {
				m.LogEntry
				Run string `json:"execution_id"`
			}
			if json.Unmarshal([]byte(strings.TrimPrefix(line, "data:")), &row) != nil || row.Message == "" || row.Run != "" && row.Run != run || row.ExecutionID != "" && row.ExecutionID != run {
				return
			}
			row.ExecutionID = run
			if sensitive.MatchString(row.Message) || c.cfg.Bearer != "" && strings.Contains(row.Message, c.cfg.Bearer) {
				row.Message = "[redacted]"
			}
			select {
			case ch <- observed(c, row.LogEntry, true):
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch
}

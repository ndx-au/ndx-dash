package ndxip

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/consensus"
)

// MetricsSource identifies which ndx-ip component exposes a Prometheus metrics surface.
type MetricsSource string

const (
	MetricsSourceDirectory MetricsSource = "directory"
	MetricsSourceRelay     MetricsSource = "relay"
	MetricsSourceNode      MetricsSource = "node"
)

// MetricKind distinguishes gauges from monotonic counters.
type MetricKind string

const (
	MetricGauge   MetricKind = "gauge"
	MetricCounter MetricKind = "counter"
)

const (
	MaxMetricsBytes       int64 = 256 << 10
	MaxMetricsLines             = 2048
	MaxMetricsSamples           = 512
	MaxMetricLabels             = 8
	DefaultMetricsHistory       = 64
	MaxMetricsHistory           = 256
)

var (
	ErrMetricsTooLarge     = errors.New("metrics response exceeds maximum size")
	ErrMetricsUnauthorized = errors.New("metrics endpoint authorization rejected")
	ErrMetricsInvalid      = errors.New("invalid prometheus metrics payload")

	promMetricNameRe = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	promLabelNameRe  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// MetricLabel is a single Prometheus sample label pair.
type MetricLabel struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// MetricSample is one allowlisted Prometheus observation.
type MetricSample struct {
	Name   string        `json:"name"`
	Kind   MetricKind    `json:"kind"`
	Labels []MetricLabel `json:"labels,omitempty"`
	Key    string        `json:"key"`
	Value  float64       `json:"value"`
}

// CounterRate reports a non-negative counter delta and per-second rate between two scrapes.
type CounterRate struct {
	Delta      float64 `json:"delta"`
	RatePerSec float64 `json:"rate_per_sec"`
	Reset      bool    `json:"reset,omitempty"`
}

// MetricsSnapshot holds one bounded, allowlisted scrape result.
type MetricsSnapshot struct {
	Source        MetricsSource          `json:"source,omitempty"`
	Endpoint      string                 `json:"endpoint,omitempty"`
	ObservedAt    time.Time              `json:"observed_at"`
	Latency       time.Duration          `json:"latency,omitempty"`
	Samples       []MetricSample         `json:"samples"`
	Rates         map[string]CounterRate `json:"rates,omitempty"`
	FilteredCount int                    `json:"filtered_count,omitempty"`
}

// Value looks up a sample by canonical series key (e.g. "ndx_ipd_generation" or
// `ndx_relay_forwarding_drops_total{reason="rate_limit"}`).
func (s MetricsSnapshot) Value(key string) (float64, bool) {
	for _, sample := range s.Samples {
		if sample.Key == key {
			return sample.Value, true
		}
	}
	return 0, false
}

// DirectoryMetricsAllowlist returns the exact ndx-ipd /v3/metrics family allowlist.
func DirectoryMetricsAllowlist() map[string]MetricKind {
	return map[string]MetricKind{
		"ndx_ipd_mode":                     MetricGauge,
		"ndx_ipd_generation":               MetricGauge,
		"ndx_ipd_raft_leader_id":           MetricGauge,
		"ndx_ipd_raft_is_leader":           MetricGauge,
		"ndx_ipd_raft_applied_index":       MetricGauge,
		"ndx_ipd_viewers":                  MetricGauge,
		"ndx_ipd_admins":                   MetricGauge,
		"ndx_ipd_cert_not_after_unix":      MetricGauge,
		"ndx_ipd_auth_failures_total":      MetricCounter,
		"ndx_ipd_submissions_failed_total": MetricCounter,
	}
}

// RelayMetricsAllowlist returns the exact ndx-relay /metrics family allowlist.
func RelayMetricsAllowlist() map[string]MetricKind {
	return map[string]MetricKind{
		"ndx_relay_active_sessions":          MetricGauge,
		"ndx_relay_active_connections":       MetricGauge,
		"ndx_relay_trust_revision":           MetricGauge,
		"ndx_relay_draining":                 MetricGauge,
		"ndx_relay_cert_not_after_unix":      MetricGauge,
		"ndx_relay_last_reload_unix":         MetricGauge,
		"ndx_relay_reload_errors_total":      MetricCounter,
		"ndx_relay_handshake_failures_total": MetricCounter,
		"ndx_relay_forwarding_drops_total":   MetricCounter,
	}
}

// NodeMetricsAllowlist returns the exact ndx-netd /metrics family allowlist.
func NodeMetricsAllowlist() map[string]MetricKind {
	return map[string]MetricKind{
		"ndx_netd_generation":               MetricGauge,
		"ndx_netd_stale":                    MetricGauge,
		"ndx_netd_peers":                    MetricGauge,
		"ndx_netd_relay_connected":          MetricGauge,
		"ndx_netd_cert_not_after_unix":      MetricGauge,
		"ndx_netd_relay_grant_expires_unix": MetricGauge,
		"ndx_netd_handshake_failures_total": MetricCounter,
		"ndx_netd_renewal_failures_total":   MetricCounter,
		"ndx_netd_broker_requests_total":    MetricCounter,
	}
}

// DefaultMetricsAllowlist returns the combined allowlist across directory, relay, and node metrics.
func DefaultMetricsAllowlist() map[string]MetricKind {
	out := DirectoryMetricsAllowlist()
	maps.Copy(out, RelayMetricsAllowlist())
	maps.Copy(out, NodeMetricsAllowlist())
	return out
}

// AllowlistForSource returns a fresh allowlist copy for the named metrics source.
func AllowlistForSource(src MetricsSource) map[string]MetricKind {
	switch src {
	case MetricsSourceDirectory:
		return DirectoryMetricsAllowlist()
	case MetricsSourceRelay:
		return RelayMetricsAllowlist()
	case MetricsSourceNode:
		return NodeMetricsAllowlist()
	default:
		return DefaultMetricsAllowlist()
	}
}

// ParseMetrics parses Prometheus 0.0.4 text exposition format with strict size,
// line, sample, and metric-name allowlist enforcement. Non-allowlisted metric
// names are filtered out (counted in FilteredCount) and never stored in Samples.
func ParseMetrics(r io.Reader, allowlist map[string]MetricKind, maxBytes int64) (MetricsSnapshot, error) {
	if r == nil {
		return MetricsSnapshot{}, ErrMetricsInvalid
	}
	if allowlist == nil {
		allowlist = DefaultMetricsAllowlist()
	}
	if maxBytes <= 0 {
		maxBytes = MaxMetricsBytes
	}
	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return MetricsSnapshot{}, err
	}
	if int64(len(raw)) > maxBytes {
		return MetricsSnapshot{}, ErrMetricsTooLarge
	}

	snap := MetricsSnapshot{
		ObservedAt: time.Now(),
	}
	seenSeries := make(map[string]bool)
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), int(min(maxBytes+1, 1<<20)))
	lineCount := 0
	for scanner.Scan() {
		lineCount++
		if lineCount > MaxMetricsLines {
			return MetricsSnapshot{}, fmt.Errorf("%w: too many lines", ErrMetricsInvalid)
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			if err := validatePromComment(line); err != nil {
				return MetricsSnapshot{}, err
			}
			continue
		}
		name, labels, val, err := parsePromSampleLine(line)
		if err != nil {
			return MetricsSnapshot{}, err
		}
		kind, allowed := allowlist[name]
		if !allowed {
			snap.FilteredCount++
			continue
		}
		if len(snap.Samples) >= MaxMetricsSamples {
			return MetricsSnapshot{}, fmt.Errorf("%w: too many samples", ErrMetricsInvalid)
		}
		key := canonicalSeriesKey(name, labels)
		if seenSeries[key] {
			return MetricsSnapshot{}, fmt.Errorf("%w: duplicate series %s", ErrMetricsInvalid, key)
		}
		seenSeries[key] = true
		snap.Samples = append(snap.Samples, MetricSample{
			Name:   name,
			Kind:   kind,
			Labels: labels,
			Key:    key,
			Value:  val,
		})
	}
	if err := scanner.Err(); err != nil {
		return MetricsSnapshot{}, err
	}
	return snap, nil
}

func validatePromComment(line string) error {
	if !strings.HasPrefix(line, "# TYPE ") {
		return nil
	}
	fields := strings.Fields(line)
	if len(fields) != 4 || !promMetricNameRe.MatchString(fields[2]) {
		return fmt.Errorf("%w: malformed TYPE line", ErrMetricsInvalid)
	}
	switch fields[3] {
	case "counter", "gauge", "histogram", "summary", "untyped":
		return nil
	default:
		return fmt.Errorf("%w: unsupported metric type %q", ErrMetricsInvalid, fields[3])
	}
}

func parsePromSampleLine(line string) (string, []MetricLabel, float64, error) {
	i := 0
	for i < len(line) && line[i] != '{' && line[i] != ' ' && line[i] != '\t' {
		i++
	}
	name := line[:i]
	if !promMetricNameRe.MatchString(name) {
		return "", nil, 0, fmt.Errorf("%w: invalid metric name %q", ErrMetricsInvalid, name)
	}
	rest := line[i:]
	var labels []MetricLabel
	if strings.HasPrefix(rest, "{") {
		var err error
		labels, rest, err = parsePromLabels(rest[1:])
		if err != nil {
			return "", nil, 0, err
		}
	}
	if len(rest) == 0 || (rest[0] != ' ' && rest[0] != '\t') {
		return "", nil, 0, fmt.Errorf("%w: missing value separator", ErrMetricsInvalid)
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 || len(fields) > 2 {
		return "", nil, 0, fmt.Errorf("%w: invalid value fields", ErrMetricsInvalid)
	}
	val, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) {
		return "", nil, 0, fmt.Errorf("%w: invalid sample value %q", ErrMetricsInvalid, fields[0])
	}
	if len(fields) == 2 {
		if _, err := strconv.ParseInt(fields[1], 10, 64); err != nil {
			return "", nil, 0, fmt.Errorf("%w: invalid sample timestamp", ErrMetricsInvalid)
		}
	}
	return name, labels, val, nil
}

func parsePromLabels(s string) ([]MetricLabel, string, error) {
	var labels []MetricLabel
	seen := make(map[string]bool)
	i := 0
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return nil, "", fmt.Errorf("%w: unterminated labels", ErrMetricsInvalid)
		}
		if s[i] == '}' {
			slices.SortFunc(labels, func(a, b MetricLabel) int { return strings.Compare(a.Name, b.Name) })
			return labels, s[i+1:], nil
		}
		if len(labels) >= MaxMetricLabels {
			return nil, "", fmt.Errorf("%w: too many labels", ErrMetricsInvalid)
		}
		start := i
		for i < len(s) && s[i] != '=' && s[i] != ' ' && s[i] != '\t' && s[i] != '}' {
			i++
		}
		lblName := s[start:i]
		if !promLabelNameRe.MatchString(lblName) || strings.HasPrefix(lblName, "__") || seen[lblName] {
			return nil, "", fmt.Errorf("%w: invalid or duplicate label %q", ErrMetricsInvalid, lblName)
		}
		seen[lblName] = true
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '=' {
			return nil, "", fmt.Errorf("%w: expected '=' after label %q", ErrMetricsInvalid, lblName)
		}
		i++
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) || s[i] != '"' {
			return nil, "", fmt.Errorf("%w: expected quoted label value for %q", ErrMetricsInvalid, lblName)
		}
		i++
		var val strings.Builder
		closed := false
		for i < len(s) {
			ch := s[i]
			i++
			if ch == '"' {
				closed = true
				break
			}
			if ch == '\\' {
				if i >= len(s) {
					return nil, "", fmt.Errorf("%w: incomplete escape in label %q", ErrMetricsInvalid, lblName)
				}
				esc := s[i]
				i++
				switch esc {
				case '\\':
					val.WriteByte('\\')
				case '"':
					val.WriteByte('"')
				case 'n':
					val.WriteByte('\n')
				default:
					return nil, "", fmt.Errorf("%w: invalid escape \\%c", ErrMetricsInvalid, esc)
				}
				continue
			}
			val.WriteByte(ch)
		}
		if !closed {
			return nil, "", fmt.Errorf("%w: unterminated quoted value for %q", ErrMetricsInvalid, lblName)
		}
		labels = append(labels, MetricLabel{Name: lblName, Value: val.String()})
		for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
			i++
		}
		if i >= len(s) {
			return nil, "", fmt.Errorf("%w: unterminated label set", ErrMetricsInvalid)
		}
		if s[i] == ',' {
			i++
			continue
		}
		if s[i] == '}' {
			slices.SortFunc(labels, func(a, b MetricLabel) int { return strings.Compare(a.Name, b.Name) })
			return labels, s[i+1:], nil
		}
		return nil, "", fmt.Errorf("%w: unexpected token in labels", ErrMetricsInvalid)
	}
}

func canonicalSeriesKey(name string, labels []MetricLabel) string {
	if len(labels) == 0 {
		return name
	}
	var b strings.Builder
	b.WriteString(name)
	b.WriteByte('{')
	for i, lbl := range labels {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(lbl.Name)
		b.WriteString(`="`)
		for _, r := range lbl.Value {
			switch r {
			case '\\':
				b.WriteString(`\\`)
			case '"':
				b.WriteString(`\"`)
			case '\n':
				b.WriteString(`\n`)
			default:
				b.WriteRune(r)
			}
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

// ComputeCounterRates calculates non-negative counter deltas and rates per second
// between two consecutive scrapes. Counter resets (curr < prev) clamp cleanly to
// zero delta/rate with Reset=true rather than emitting negative rates.
func ComputeCounterRates(prev, curr MetricsSnapshot) map[string]CounterRate {
	dt := curr.ObservedAt.Sub(prev.ObservedAt).Seconds()
	if dt <= 0 {
		return nil
	}
	prevVals := make(map[string]float64, len(prev.Samples))
	for _, s := range prev.Samples {
		if s.Kind == MetricCounter {
			prevVals[s.Key] = s.Value
		}
	}
	rates := make(map[string]CounterRate)
	for _, s := range curr.Samples {
		if s.Kind != MetricCounter {
			continue
		}
		before, ok := prevVals[s.Key]
		if !ok {
			continue
		}
		if s.Value < before {
			rates[s.Key] = CounterRate{Delta: 0, RatePerSec: 0, Reset: true}
			continue
		}
		delta := s.Value - before
		rates[s.Key] = CounterRate{
			Delta:      delta,
			RatePerSec: delta / dt,
		}
	}
	if len(rates) == 0 {
		return nil
	}
	return rates
}

// MetricsConfig configures a read-only bounded Prometheus metrics client.
type MetricsConfig struct {
	Source     MetricsSource
	Endpoint   string
	Cert, Key  string
	Roots      *x509.CertPool
	ServerPin  w.ID
	Client     *http.Client
	Allowlist  map[string]MetricKind
	MaxBytes   int64
	MaxHistory int
	Timeout    time.Duration
}

// MetricsClient scrapes allowlisted Prometheus metrics from ndx-ipd, ndx-relay,
// or loopback-only ndx-netd and maintains bounded in-memory sample history.
type MetricsClient struct {
	source     MetricsSource
	targetURL  string
	host       string
	client     *http.Client
	allowlist  map[string]MetricKind
	maxBytes   int64
	maxHistory int
	timeout    time.Duration

	mu      sync.RWMutex
	history []MetricsSnapshot
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(h)
	return err == nil && addr.IsLoopback()
}

// NewMetricsClient validates transport security rules (including loopback-only
// enforcement for ndx-netd /metrics) and returns a bounded MetricsClient.
func NewMetricsClient(cfg MetricsConfig) (*MetricsClient, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid metrics endpoint")
	}

	var targetURL string
	switch cfg.Source {
	case MetricsSourceDirectory:
		if u.Scheme != "https" {
			return nil, errors.New("directory metrics requires https")
		}
		switch u.Path {
		case "", "/", "/v3/metrics":
			targetURL = "https://" + u.Host + "/v3/metrics"
		default:
			return nil, errors.New("unsupported directory metrics path")
		}
	case MetricsSourceRelay:
		if u.Scheme != "https" {
			return nil, errors.New("relay metrics requires https")
		}
		switch u.Path {
		case "", "/", "/metrics":
			targetURL = "https://" + u.Host + "/metrics"
		default:
			return nil, errors.New("unsupported relay metrics path")
		}
	case MetricsSourceNode:
		if u.Scheme != "http" && u.Scheme != "https" {
			return nil, errors.New("node metrics requires http or https")
		}
		if !isLoopbackHost(u.Hostname()) {
			return nil, errors.New("node metrics endpoint must be loopback-only")
		}
		switch u.Path {
		case "", "/", "/metrics":
			targetURL = u.Scheme + "://" + u.Host + "/metrics"
		case "/broker/v1/metrics":
			targetURL = u.Scheme + "://" + u.Host + "/broker/v1/metrics"
		default:
			return nil, errors.New("unsupported node metrics path")
		}
	default:
		return nil, errors.New("unknown metrics source")
	}

	client := cfg.Client
	if client == nil {
		switch cfg.Source {
		case MetricsSourceDirectory:
			tlsCfg, _, err := consensus.ReloadingTLS(cfg.Cert, cfg.Key, cfg.Roots)
			if err != nil {
				return nil, err
			}
			client = &http.Client{
				Transport:     &http.Transport{TLSClientConfig: tlsCfg, ForceAttemptHTTP2: true},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		case MetricsSourceRelay:
			client, err = buildRelayHTTPClient(cfg.Cert, cfg.Key, cfg.Roots, cfg.ServerPin)
			if err != nil {
				return nil, err
			}
		case MetricsSourceNode:
			client = &http.Client{
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
		}
	} else {
		cloned := *client
		cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &cloned
	}

	allowlist := AllowlistForSource(cfg.Source)
	if cfg.Allowlist != nil {
		allowlist = maps.Clone(cfg.Allowlist)
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxMetricsBytes
	}
	maxHistory := cfg.MaxHistory
	if maxHistory <= 0 {
		maxHistory = DefaultMetricsHistory
	}
	if maxHistory > MaxMetricsHistory {
		maxHistory = MaxMetricsHistory
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	return &MetricsClient{
		source:     cfg.Source,
		targetURL:  targetURL,
		host:       u.Host,
		client:     client,
		allowlist:  allowlist,
		maxBytes:   maxBytes,
		maxHistory: maxHistory,
		timeout:    timeout,
	}, nil
}

// Scrape performs one read-only GET against the configured metrics endpoint,
// validates transport security and allowlist rules, stores the snapshot in
// bounded history, and computes non-negative counter rate deltas.
func (c *MetricsClient) Scrape(ctx context.Context) (MetricsSnapshot, error) {
	scrapeCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		scrapeCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	start := time.Now()
	req, err := http.NewRequestWithContext(scrapeCtx, http.MethodGet, c.targetURL, nil)
	if err != nil {
		return MetricsSnapshot{}, err
	}
	resp, err := c.client.Do(req)
	latency := time.Since(start)
	if err != nil {
		return MetricsSnapshot{}, err
	}
	defer resp.Body.Close()

	switch c.source {
	case MetricsSourceDirectory:
		if resp.TLS == nil || consensus.Hybrid(*resp.TLS) != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, c.maxBytes))
			return MetricsSnapshot{}, errors.New("authenticated hybrid HTTP/2 required for directory metrics")
		}
	case MetricsSourceRelay:
		if resp.TLS == nil || verifyRelayHybridTLS(*resp.TLS) != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, c.maxBytes))
			return MetricsSnapshot{}, errors.New("hybrid TLS 1.3 required for relay metrics")
		}
	}

	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, c.maxBytes))
		return MetricsSnapshot{}, fmt.Errorf("%w (HTTP %d)", ErrMetricsUnauthorized, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, c.maxBytes))
		return MetricsSnapshot{}, fmt.Errorf("metrics endpoint HTTP %d", resp.StatusCode)
	}

	snap, err := ParseMetrics(resp.Body, c.allowlist, c.maxBytes)
	if err != nil {
		return MetricsSnapshot{}, err
	}
	snap.Source = c.source
	snap.Endpoint = c.host
	snap.Latency = latency

	c.mu.Lock()
	if len(c.history) > 0 {
		prev := c.history[len(c.history)-1]
		snap.Rates = ComputeCounterRates(prev, snap)
	}
	c.history = append(c.history, cloneSnapshot(snap))
	if len(c.history) > c.maxHistory {
		c.history = slices.Clone(c.history[len(c.history)-c.maxHistory:])
	}
	c.mu.Unlock()
	return snap, nil
}

// History returns a defensive copy of the bounded in-memory scrape history.
func (c *MetricsClient) History() []MetricsSnapshot {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]MetricsSnapshot, len(c.history))
	for i, s := range c.history {
		out[i] = cloneSnapshot(s)
	}
	return out
}

// Latest returns the most recent stored metrics snapshot, if any.
func (c *MetricsClient) Latest() (MetricsSnapshot, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if len(c.history) == 0 {
		return MetricsSnapshot{}, false
	}
	return cloneSnapshot(c.history[len(c.history)-1]), true
}

func cloneSnapshot(s MetricsSnapshot) MetricsSnapshot {
	out := s
	if s.Samples != nil {
		out.Samples = make([]MetricSample, len(s.Samples))
		for i, sample := range s.Samples {
			sample.Labels = slices.Clone(sample.Labels)
			out.Samples[i] = sample
		}
	}
	if s.Rates != nil {
		out.Rates = maps.Clone(s.Rates)
	}
	return out
}

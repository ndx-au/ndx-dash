package ndxip

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/consensus"
)

// RelayConfig configures a read-only ndx-relay diagnostics client.
type RelayConfig struct {
	Endpoint  string
	Cert, Key string
	Roots     *x509.CertPool
	ServerPin w.ID
	Client    *http.Client
	Timeout   time.Duration
}

// RelayDiagnostics mirrors relay.ServerDiagnostics from ndx-relay GET /diagnostics.
type RelayDiagnostics struct {
	ActiveSessions    int    `json:"active_sessions"`
	ActiveConnections int    `json:"active_connections"`
	TrustRevision     uint64 `json:"trust_revision"`
	Draining          bool   `json:"draining"`
	CertNotAfterUnix  int64  `json:"cert_not_after_unix"`
	LastReloadError   string `json:"last_reload_error"`
	LastReloadUnix    int64  `json:"last_reload_unix"`
}

// RelayReport holds one read-only ndx-relay diagnostics observation.
type RelayReport struct {
	Endpoint          string        `json:"endpoint"`
	PathUsed          string        `json:"path_used,omitempty"`
	Reachable         bool          `json:"reachable"`
	Authorized        bool          `json:"authorized"`
	StatusCode        int           `json:"status_code"`
	Latency           time.Duration `json:"latency"`
	ObservedAt        time.Time     `json:"observed_at"`
	Error             string        `json:"error,omitempty"`
	ActiveSessions    int           `json:"active_sessions"`
	ActiveConnections int           `json:"active_connections"`
	TrustRevision     uint64        `json:"trust_revision"`
	Draining          bool          `json:"draining"`
	CertNotAfterUnix  int64         `json:"cert_not_after_unix"`
	LastReloadError   string        `json:"last_reload_error"`
	LastReloadUnix    int64         `json:"last_reload_unix"`
}

// ErrRelayUnauthorized indicates the relay endpoint rejected diagnostics credentials.
var ErrRelayUnauthorized = errors.New("relay diagnostics authorization rejected")

// DecodeRelayDiagnostics strictly decodes a bounded ndx-relay diagnostics payload.
func DecodeRelayDiagnostics(r io.Reader) (RelayDiagnostics, error) {
	var d RelayDiagnostics
	if err := decodeStrictBoundedJSON(r, maxDiagnosticsBytes, &d); err != nil {
		return RelayDiagnostics{}, err
	}
	return d, nil
}

func spkiDigest(cs tls.ConnectionState) w.ID {
	if len(cs.PeerCertificates) == 0 {
		return w.ID{}
	}
	return sha256.Sum256(cs.PeerCertificates[0].RawSubjectPublicKeyInfo)
}

func verifyRelayHybridTLS(cs tls.ConnectionState) error {
	if cs.Version != tls.VersionTLS13 || cs.DidResume || (cs.CurveID != tls.X25519MLKEM768 && cs.CurveID != tls.SecP384r1MLKEM1024) {
		return errors.New("hybrid TLS 1.3 required for relay diagnostics")
	}
	return nil
}

func buildRelayHTTPClient(cert, key string, roots *x509.CertPool, serverPin w.ID) (*http.Client, error) {
	if cert == "" || key == "" {
		return nil, errors.New("relay diagnostics requires client certificate and key")
	}
	if roots == nil && serverPin == (w.ID{}) {
		return nil, errors.New("relay diagnostics requires CA roots or server SPKI pin")
	}
	tlsCfg, _, err := consensus.ReloadingTLS(cert, key, roots)
	if err != nil {
		return nil, err
	}
	// ndx-relay speaks HTTP/1.1 with mandatory hybrid TLS 1.3 (relay.TLSConfig).
	tlsCfg.MinVersion = tls.VersionTLS13
	tlsCfg.MaxVersion = tls.VersionTLS13
	tlsCfg.CurvePreferences = []tls.CurveID{tls.X25519MLKEM768, tls.SecP384r1MLKEM1024}
	tlsCfg.SessionTicketsDisabled = true
	tlsCfg.NextProtos = []string{"http/1.1"}
	tlsCfg.RootCAs = roots
	if roots == nil && serverPin != (w.ID{}) {
		// Provisioned relay server SPKI is the trust anchor.
		tlsCfg.InsecureSkipVerify = true
	}
	tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
		if err := verifyRelayHybridTLS(cs); err != nil {
			return err
		}
		if len(cs.PeerCertificates) == 0 {
			return errors.New("missing relay server certificate")
		}
		leaf := cs.PeerCertificates[0]
		now := time.Now()
		if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
			return errors.New("relay server certificate expired or not yet valid")
		}
		if roots != nil && len(cs.VerifiedChains) == 0 {
			return errors.New("relay server certificate chain unverified")
		}
		if serverPin != (w.ID{}) && spkiDigest(cs) != serverPin {
			return errors.New("relay server SPKI pin mismatch")
		}
		return nil
	}
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:   tlsCfg,
			ForceAttemptHTTP2: false,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// RelayClient reads public-only diagnostics from ndx-relay over hybrid TLS.
// It is strictly read-only and never opens relay data-plane tunnels.
type RelayClient struct {
	baseURL string
	host    string
	client  *http.Client
	timeout time.Duration
}

// NewRelayClient validates configuration and returns a read-only RelayClient.
func NewRelayClient(cfg RelayConfig) (*RelayClient, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return nil, errors.New("invalid relay endpoint")
	}
	switch u.Path {
	case "", "/", "/diagnostics", "/v1/diagnostics":
	default:
		return nil, errors.New("unsupported relay diagnostics path")
	}
	client := cfg.Client
	if client == nil {
		client, err = buildRelayHTTPClient(cfg.Cert, cfg.Key, cfg.Roots, cfg.ServerPin)
		if err != nil {
			return nil, err
		}
	} else {
		cloned := *client
		cloned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &cloned
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &RelayClient{
		baseURL: "https://" + u.Host,
		host:    u.Host,
		client:  client,
		timeout: timeout,
	}, nil
}

// Endpoint returns the normalized host:port of the relay target.
func (c *RelayClient) Endpoint() string { return c.host }

// Diagnostics fetches GET /diagnostics, falling back to GET /v1/diagnostics only on HTTP 404.
func (c *RelayClient) Diagnostics(ctx context.Context) (RelayReport, error) {
	probeCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		probeCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	report, status, err := c.fetch(probeCtx, "/diagnostics")
	if status == http.StatusNotFound {
		report, _, err = c.fetch(probeCtx, "/v1/diagnostics")
	}
	return report, err
}

func (c *RelayClient) fetch(ctx context.Context, path string) (RelayReport, int, error) {
	start := time.Now()
	report := RelayReport{
		Endpoint:   c.host,
		PathUsed:   path,
		ObservedAt: start,
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		report.Latency = time.Since(start)
		report.Error = err.Error()
		return report, 0, err
	}
	resp, err := c.client.Do(req)
	report.Latency = time.Since(start)
	report.ObservedAt = time.Now()
	if err != nil {
		report.Error = err.Error()
		return report, 0, err
	}
	defer resp.Body.Close()

	report.Reachable = true
	report.StatusCode = resp.StatusCode

	if resp.TLS == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		err = errors.New("TLS required for relay diagnostics")
		report.Error = err.Error()
		return report, resp.StatusCode, err
	}
	if err := verifyRelayHybridTLS(*resp.TLS); err != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		report.Error = err.Error()
		return report, resp.StatusCode, err
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		err = fmt.Errorf("%w (HTTP %d)", ErrRelayUnauthorized, resp.StatusCode)
		report.Error = err.Error()
		return report, resp.StatusCode, err
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		err = fmt.Errorf("relay diagnostics HTTP %d", resp.StatusCode)
		report.Error = err.Error()
		return report, resp.StatusCode, err
	}

	d, err := DecodeRelayDiagnostics(resp.Body)
	if err != nil {
		report.Error = "invalid relay diagnostics: " + err.Error()
		return report, resp.StatusCode, err
	}
	report.Authorized = true
	report.ActiveSessions = d.ActiveSessions
	report.ActiveConnections = d.ActiveConnections
	report.TrustRevision = d.TrustRevision
	report.Draining = d.Draining
	report.CertNotAfterUnix = d.CertNotAfterUnix
	report.LastReloadError = d.LastReloadError
	report.LastReloadUnix = d.LastReloadUnix
	return report, resp.StatusCode, nil
}

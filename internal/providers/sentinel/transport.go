// Package sentinel provides read-only NDX Sentinel supervision.
package sentinel

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

type Transport string

const (
	TransportServerHTTP     Transport = "server"
	TransportCompanionLocal Transport = "companion"
	TransportMesh           Transport = "mesh"
)

type Config struct {
	RootCAs                                    *x509.CertPool `json:"-"`
	Transport                                  Transport
	URL, Socket, Bearer, ProfileID, InstanceID string
	Key                                        ed25519.PrivateKey
	Generation                                 uint64
	// Scope declares the intended credential access scope. The legacy adapter
	// only speaks global endpoints, so a kit-scoped credential is refused.
	Scope m.CredentialScope `json:"scope,omitempty"`
}
type Client struct {
	cfg    Config
	http   *http.Client
	source m.Provenance
}

var invalid = errors.New("NDX Sentinel target unavailable or invalid")

func ValidateCompanionAccess(remoteAddr string) error {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if !net.ParseIP(host).IsLoopback() {
		return invalid
	}
	return nil
}
func (c *Client) Companion() bool      { return c.cfg.Transport == TransportCompanionLocal }
func (c *Client) Source() m.Provenance { return c.source }

// Scope returns the configured credential access scope.
func (c *Client) Scope() m.CredentialScope { return c.cfg.Scope }

func New(cfg Config) (*Client, error) {
	if !cfg.Scope.Valid() || cfg.Scope == m.CredentialScopeKitScoped {
		// The legacy adapter only speaks global endpoints; a kit-scoped
		// credential must use the Control v2 scoped routes instead.
		return nil, invalid
	}
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: cfg.ProfileID, InstanceID: cfg.InstanceID, Generation: cfg.Generation}
	if !p.Valid() || !safeID(cfg.ProfileID) || !safeID(cfg.InstanceID) {
		return nil, invalid
	}
	tr := &http.Transport{DisableKeepAlives: true}
	u, err := url.Parse(cfg.URL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Path != "" && u.Path != "/" {
		return nil, invalid
	}
	cfg.URL = strings.TrimSuffix(cfg.URL, "/")
	if cfg.Transport != TransportServerHTTP && (cfg.Bearer != "" || len(cfg.Key) > 0) {
		return nil, invalid
	}
	switch cfg.Transport {
	case TransportServerHTTP:
		tr.TLSClientConfig = &tls.Config{RootCAs: cfg.RootCAs, MinVersion: tls.VersionTLS12}
		if cfg.Socket != "" || u.Hostname() == "" || u.Scheme != "https" && u.Scheme != "http" || (cfg.Bearer == "") == (len(cfg.Key) == 0) || len(cfg.Key) > 0 && len(cfg.Key) != ed25519.PrivateKeySize {
			return nil, invalid
		}
	case TransportCompanionLocal:
		if cfg.Socket == "" {
			if (u.Scheme != "http" && u.Scheme != "https") || (u.Hostname() != "127.0.0.1" && u.Hostname() != "::1") {
				return nil, invalid
			}
		} else {
			if cfg.URL != "" || !filepath.IsAbs(cfg.Socket) {
				return nil, invalid
			}
			cfg.URL = "http://localhost"
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return privatefile.DialSocket(ctx, cfg.Socket)
			}
		}
	case TransportMesh:
		if cfg.URL != "" || !filepath.IsAbs(cfg.Socket) {
			return nil, invalid
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return privatefile.DialSocket(ctx, cfg.Socket)
		}
	default:
		return nil, invalid
	}
	return &Client{cfg: cfg, source: p, http: &http.Client{Transport: tr, Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// Sign the Control v2 GET envelope, including the four empty content/session fields.
func sign(r *http.Request, key ed25519.PrivateKey) error {
	hash := sha256.Sum256(key.Public().(ed25519.PublicKey))
	fp := base64.StdEncoding.EncodeToString(hash[:])
	nonce := make([]byte, 16)
	rand.Read(nonce)
	n := base64.RawURLEncoding.EncodeToString(nonce)
	ts := strconv.FormatInt(time.Now().UnixNano(), 10)
	digest := fmt.Sprintf("%x", sha256.Sum256(nil))
	data, _ := json.Marshal([]string{"sentinel-request-v2", fp, n, ts, r.Method, strings.ToLower(r.Host), r.URL.RequestURI(), "", "", "", "", digest})
	sig, err := auth.Sign(key, data)
	if err != nil {
		return err
	}
	r.Header.Set("X-Sn-Time", ts)
	r.Header.Set("X-Sn-Sig", strings.Join([]string{"v2", fp, n, digest, base64.StdEncoding.EncodeToString(sig)}, ":"))
	return nil
}

func (c *Client) open(ctx context.Context, path string) (io.ReadCloser, int, error) {
	if c.cfg.Transport == TransportMesh {
		if !strings.HasPrefix(path, "/v2/") {
			return nil, 0, invalid
		}
		op := brokerRead{Name: c.source.InstanceID, Action: "read", Consequence: 1, Method: "GET", Path: "/ops/v1/" + path[4:], ServiceName: "inventory-read"}
		switch strings.Split(path, "/")[2] {
		case "executions":
			op.ServiceName = "execution-read"
		case "flows":
			op.ServiceName = "flow-list"
		case "diagnostics":
			op.ServiceName = "health-read"
		}
		res, err := c.call(ctx, op)
		if err != nil || res.Status != 200 {
			return nil, 0, invalid
		}
		return io.NopCloser(bytes.NewReader(res.Body)), 200, nil
	}
	r, err := http.NewRequestWithContext(ctx, "GET", c.cfg.URL+path, nil)
	if err != nil {
		return nil, 0, invalid
	}
	if c.cfg.Bearer != "" {
		r.Header.Set("Authorization", "Bearer "+c.cfg.Bearer)
	} else if len(c.cfg.Key) > 0 {
		if sign(r, c.cfg.Key) != nil {
			return nil, 0, invalid
		}
	}
	res, err := c.http.Do(r)
	if err != nil {
		return nil, 0, invalid
	}
	if res.StatusCode != 200 {
		res.Body.Close()
		return nil, res.StatusCode, invalid
	}
	return res.Body, 200, nil
}

type brokerRead struct {
	Name        string `json:"name"`
	ServiceName string `json:"service_name"`
	Action      string `json:"action"`
	Consequence int    `json:"consequence"`
	Method      string `json:"method"`
	Path        string `json:"path"`
}
type brokerResponse struct {
	Status int
	Body   []byte
}

func (c *Client) call(ctx context.Context, op brokerRead) (out brokerResponse, err error) {
	const root = "http://broker/broker/v1/"
	const nonce = "Ndx-Request-Id"
	r, _ := http.NewRequestWithContext(ctx, "GET", root+"identity", nil)
	res, err := c.http.Do(r)
	if err != nil {
		return out, invalid
	}
	id := res.Header.Get(nonce)
	data, err := bounded(res.Body)
	if err != nil || !json.Valid(data) || res.StatusCode != 200 || id == "" {
		return out, invalid
	}
	raw, _ := json.Marshal(op)
	r, _ = http.NewRequestWithContext(ctx, "POST", root+"call", bytes.NewReader(raw))
	r.Header.Set(nonce, id)
	r.Header.Set("Content-Type", "application/json")
	res, err = c.http.Do(r)
	if err != nil {
		return out, invalid
	}
	data, err = bounded(res.Body)
	if err != nil || res.StatusCode != 200 || json.Unmarshal(data, &out) != nil {
		return out, invalid
	}
	return out, nil
}
func bounded(body io.ReadCloser) ([]byte, error) {
	defer body.Close()
	const limit = 4 << 20
	data, err := io.ReadAll(io.LimitReader(body, limit+1))
	if err != nil || len(data) > limit {
		return nil, invalid
	}
	return data, nil
}

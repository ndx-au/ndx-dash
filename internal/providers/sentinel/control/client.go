// Package control implements a wire-exact read-only client for the Sentinel Control v2 API.
package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

// Transport identifies how the Control v2 client connects to Sentinel.
type Transport string

const (
	TransportServerHTTP     Transport = "server"
	TransportCompanionLocal Transport = "companion"
)

// MaxBodyBytes caps any Control v2 response body read at 4 MiB.
const MaxBodyBytes int64 = 4 << 20

const (
	signatureHeader = "X-Sn-Sig"
	timestampHeader = "X-Sn-Time"
	defaultTimeout  = 12 * time.Second
)

var (
	// ErrInvalidConfig indicates an invalid or unsafe client configuration.
	ErrInvalidConfig = errors.New("sentinel control: invalid configuration")
	// ErrRemoteCompanion indicates a non-loopback caller or target for Companion access.
	ErrRemoteCompanion = errors.New("sentinel control: companion access requires loopback")
	// ErrRedirectBlocked indicates an HTTP redirect response was refused.
	ErrRedirectBlocked = errors.New("sentinel control: redirects are not allowed")
	// ErrBodyTooLarge indicates a response body exceeded MaxBodyBytes.
	ErrBodyTooLarge = errors.New("sentinel control: response body exceeds 4 MiB limit")
	// ErrCursorLoop indicates pagination returned a repeated cursor.
	ErrCursorLoop = errors.New("sentinel control: repeated pagination cursor detected")
)

// APIError represents an application-level or HTTP-status error returned by Sentinel.
// It distinguishes Sentinel error envelopes (including HTTP 200 {"ok":false,...})
// from empty healthy collections and transport or schema decode errors.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	switch {
	case e.Code != "" && e.Message != "" && e.Message != e.Code:
		return fmt.Sprintf("sentinel api error (status %d, code %s): %s", e.StatusCode, e.Code, e.Message)
	case e.Code != "":
		return fmt.Sprintf("sentinel api error (status %d, code %s)", e.StatusCode, e.Code)
	case e.Message != "":
		return fmt.Sprintf("sentinel api error (status %d): %s", e.StatusCode, e.Message)
	default:
		return fmt.Sprintf("sentinel api error (status %d)", e.StatusCode)
	}
}

// Config configures a Control v2 client.
type Config struct {
	Transport         Transport
	URL               string
	Socket            string
	Bearer            string
	Key               ed25519.PrivateKey
	RootCAs           *x509.CertPool
	Timeout           time.Duration
	AllowInsecureHTTP bool
	// Scope declares the intended credential access scope. A kit-scoped
	// credential is refused client-side on global observation endpoints and
	// never falls back to a broader credential.
	Scope model.CredentialScope
}

// Client is a read-only Sentinel Control v2 HTTP/Unix client.
type Client struct {
	cfg     Config
	baseURL string
	http    *http.Client
	scope   model.CredentialScope
}

// ValidateCompanionAccess rejects any non-loopback caller address (BFF guard).
func ValidateCompanionAccess(remoteAddr string) error {
	addr := strings.TrimSpace(remoteAddr)
	if addr == "" {
		return ErrRemoteCompanion
	}
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return ErrRemoteCompanion
	}
	return nil
}

// New constructs a validated Control v2 client.
func New(cfg Config) (*Client, error) {
	if !cfg.Scope.Valid() {
		return nil, ErrInvalidConfig
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	tr := &http.Transport{
		DisableKeepAlives: true,
	}

	var baseURL string
	switch cfg.Transport {
	case TransportServerHTTP:
		if cfg.Socket != "" || cfg.URL == "" {
			return nil, ErrInvalidConfig
		}
		u, err := parseBaseURL(cfg.URL)
		if err != nil {
			return nil, ErrInvalidConfig
		}
		switch u.Scheme {
		case "https":
		case "http":
			host := u.Hostname()
			if !cfg.AllowInsecureHTTP && host != "127.0.0.1" && host != "::1" {
				return nil, ErrInvalidConfig
			}
		default:
			return nil, ErrInvalidConfig
		}
		hasBearer := cfg.Bearer != ""
		hasKey := len(cfg.Key) > 0
		if hasBearer == hasKey {
			return nil, ErrInvalidConfig
		}
		if hasKey && len(cfg.Key) != ed25519.PrivateKeySize {
			return nil, ErrInvalidConfig
		}
		tr.TLSClientConfig = &tls.Config{
			RootCAs:    cfg.RootCAs,
			MinVersion: tls.VersionTLS12,
		}
		baseURL = strings.TrimSuffix(u.String(), "/")

	case TransportCompanionLocal:
		if len(cfg.Key) > 0 {
			return nil, ErrInvalidConfig
		}
		if cfg.Socket != "" {
			if cfg.URL != "" || !filepath.IsAbs(cfg.Socket) || filepath.Clean(cfg.Socket) != cfg.Socket {
				return nil, ErrInvalidConfig
			}
			sock := cfg.Socket
			baseURL = "http://localhost"
			tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
				return privatefile.DialSocket(ctx, sock)
			}
		} else {
			if cfg.URL == "" {
				return nil, ErrInvalidConfig
			}
			u, err := parseBaseURL(cfg.URL)
			if err != nil {
				return nil, ErrInvalidConfig
			}
			if u.Scheme != "http" && u.Scheme != "https" {
				return nil, ErrInvalidConfig
			}
			host := u.Hostname()
			if host != "127.0.0.1" && host != "::1" {
				return nil, ErrRemoteCompanion
			}
			if u.Scheme == "https" {
				tr.TLSClientConfig = &tls.Config{
					RootCAs:    cfg.RootCAs,
					MinVersion: tls.VersionTLS12,
				}
			}
			baseURL = strings.TrimSuffix(u.String(), "/")
		}

	default:
		return nil, ErrInvalidConfig
	}

	return &Client{
		cfg:     cfg,
		baseURL: baseURL,
		scope:   cfg.Scope,
		http: &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func parseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, err
	}
	if u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || (u.Path != "" && u.Path != "/") {
		return nil, ErrInvalidConfig
	}
	return u, nil
}

// Transport returns the configured transport mode.
func (c *Client) Transport() Transport { return c.cfg.Transport }

// Scope returns the configured credential access scope.
func (c *Client) Scope() model.CredentialScope { return c.scope }

// Get performs an authenticated bounded GET request against the configured target.
// It never follows redirects and caps response reads at MaxBodyBytes.
func (c *Client) Get(ctx context.Context, path string) ([]byte, int, error) {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\r\n\x00") {
		return nil, 0, fmt.Errorf("sentinel control: invalid request path %q", path)
	}
	if c.scope == model.CredentialScopeKitScoped && IsGlobalObservationPath(path) {
		return nil, http.StatusForbidden, scopeDenied(path)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
	if err != nil {
		return nil, 0, err
	}
	if c.cfg.Bearer != "" {
		req.Header.Set("Authorization", "Bearer "+c.cfg.Bearer)
	} else if len(c.cfg.Key) > 0 {
		if err := SignRequest(req, c.cfg.Key); err != nil {
			return nil, 0, err
		}
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer res.Body.Close()

	if res.StatusCode >= 300 && res.StatusCode < 400 {
		return nil, res.StatusCode, ErrRedirectBlocked
	}
	data, err := readBounded(res.Body)
	if err != nil {
		return nil, res.StatusCode, err
	}
	return data, res.StatusCode, nil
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

// FingerprintPublicKey computes the Sentinel v2 public key fingerprint
// (standard base64 of SHA-256 of the raw 32-byte Ed25519 public key).
func FingerprintPublicKey(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base64.StdEncoding.EncodeToString(sum[:])
}

// SignRequest signs an HTTP request using the Sentinel v2 canonical envelope
// ("sentinel-request-v2") matching Sentinel's Ed25519 request verifier.
func SignRequest(r *http.Request, key ed25519.PrivateKey) error {
	return signRequestAt(r, key, time.Now())
}

func signRequestAt(r *http.Request, key ed25519.PrivateKey, now time.Time) error {
	if r == nil || r.URL == nil {
		return errors.New("sentinel control: nil request")
	}
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	// Never leave stale auth headers on signing failure.
	r.Header.Del("Authorization")
	r.Header.Del(signatureHeader)
	r.Header.Del(timestampHeader)

	if len(key) != ed25519.PrivateKeySize {
		return errors.New("sentinel control: invalid ed25519 private key")
	}
	if r.URL.Opaque != "" || r.URL.User != nil || r.URL.Fragment != "" || len(r.Trailer) != 0 {
		return errors.New("sentinel control: invalid request url for signing")
	}
	authority := r.Host
	if authority == "" {
		authority = r.URL.Host
	}
	for _, ch := range authority {
		if ch > 127 {
			return errors.New("sentinel control: non-ascii host")
		}
	}
	authority = strings.ToLower(authority)
	if authority == "" || len(authority) > 512 || (r.URL.Host != "" && !strings.EqualFold(r.URL.Host, authority)) {
		return errors.New("sentinel control: invalid authority")
	}
	target := r.URL.RequestURI()
	if len(target) > 16<<10 || len(r.Method) == 0 || len(r.Method) > 32 {
		return errors.New("sentinel control: invalid method or target")
	}

	var body []byte
	if r.Body != nil && r.Body != http.NoBody {
		var err error
		body, err = readBounded(r.Body)
		_ = r.Body.Close()
		if err != nil {
			return err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(body)), nil }
	}
	digest := sha256.Sum256(body)
	digestHex := hex.EncodeToString(digest[:])

	var nonceBytes [16]byte
	if _, err := io.ReadFull(rand.Reader, nonceBytes[:]); err != nil {
		return fmt.Errorf("sentinel control: generate nonce: %w", err)
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes[:])
	ts := strconv.FormatInt(now.UnixNano(), 10)
	pub := key.Public().(ed25519.PublicKey)
	fp := FingerprintPublicKey(pub)

	components := []string{
		"sentinel-request-v2",
		fp,
		nonce,
		ts,
		r.Method,
		authority,
		target,
	}
	for _, name := range []string{"Content-Type", "Content-Encoding", "Mcp-Session-Id", "Mcp-Protocol-Version"} {
		if len(r.Header.Values(name)) > 1 || len(r.Header.Get(name)) > 4096 {
			return errors.New("sentinel control: invalid signed header")
		}
		components = append(components, strings.Trim(r.Header.Get(name), " \t"))
	}
	for _, comp := range components {
		if !utf8.ValidString(comp) || strings.ContainsAny(comp, "\r\n\x00") {
			return errors.New("sentinel control: invalid canonical component")
		}
	}
	components = append(components, digestHex)

	canonical, err := json.Marshal(components)
	if err != nil {
		return err
	}
	sig, err := auth.Sign(key, canonical)
	if err != nil {
		return err
	}
	r.Header.Set(timestampHeader, ts)
	r.Header.Set(signatureHeader, "v2:"+fp+":"+nonce+":"+digestHex+":"+base64.StdEncoding.EncodeToString(sig))
	return nil
}

// ParseHTTPError converts a non-200 HTTP response into a typed *APIError.
func ParseHTTPError(status int, raw []byte) *APIError {
	apiErr := &APIError{StatusCode: status}
	var obj map[string]json.RawMessage
	if err := decodeStrictObject(raw, &obj); err == nil {
		apiErr.Code = firstString(obj, "code", "err")
		apiErr.Message = firstString(obj, "msg", "message", "error")
	}
	if apiErr.Message == "" {
		if apiErr.Code != "" {
			apiErr.Message = apiErr.Code
		} else if text := strings.TrimSpace(string(raw)); text != "" && len(text) <= 256 && utf8.ValidString(text) {
			apiErr.Message = text
		} else {
			apiErr.Message = http.StatusText(status)
		}
	}
	return apiErr
}

var sensitiveLogPattern = regexp.MustCompile(`(?i)(bearer|password|passwd|authorization|credential|secret|token|lease|private[._ -]?key|api[._ -]?key|access[._ -]?key|eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}|[A-Za-z0-9+/_-]{40,}|[\x00-\x08\x0b\x0c\x0e-\x1f\x7f])`)

// RedactLogMessage replaces log messages containing sensitive material or explicit secret values.
func RedactLogMessage(msg string, extraSecrets ...string) string {
	for _, secret := range extraSecrets {
		if secret != "" && strings.Contains(msg, secret) {
			return "[redacted]"
		}
	}
	if sensitiveLogPattern.MatchString(msg) {
		return "[redacted]"
	}
	return msg
}

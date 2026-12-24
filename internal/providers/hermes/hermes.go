// Package hermes implements the out-of-band review API. No execution capability is exposed.
package hermes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/capabilities"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

var (
	ErrReplay          = errors.New("ErrReplay")
	ErrExpired         = errors.New("ErrExpired")
	ErrIntentMismatch  = errors.New("ErrIntentMismatch")
	ErrProfileMismatch = errors.New("ErrProfileMismatch")
	ErrSourceMismatch  = errors.New("ErrSourceMismatch")
	invalid            = errors.New("Hermes review unavailable or invalid")
	id                 = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)
	label              = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 @._:/-]{0,127}$`)
)

var _ capabilities.ApprovalReviewer = (*Client)(nil)

// Only bound input fields go on the wire. Local presentation and receipt
// fields must never be interpreted as authority by the review service.
type submission struct {
	RequestID, ProfileID, IntentDigest, Decision, Nonce string
	Provenance                                          m.Provenance
}

type Config struct{ URL, Socket, Bearer, ProfileID, InstanceID string }
type Client struct {
	cfg    Config
	http   *http.Client
	source m.Provenance
	state  *ledger
}
type ledger struct {
	sync.Mutex
	used map[string]bool
}

func Load(path string) (*Client, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, invalid
	}
	dir, e := privatefile.Open(filepath.Dir(path))
	if e != nil {
		return nil, invalid
	}
	defer dir.Close()
	b, e := dir.Read(filepath.Base(path))
	var cfg Config
	if e != nil || json.Unmarshal(b, &cfg) != nil {
		return nil, invalid
	}
	return New(cfg)
}

func New(cfg Config) (*Client, error) {
	if !id.MatchString(cfg.ProfileID) || !id.MatchString(cfg.InstanceID) || cfg.Bearer == "" {
		return nil, invalid
	}
	tr := &http.Transport{DisableKeepAlives: true}
	if cfg.Socket != "" {
		if cfg.URL != "" || !filepath.IsAbs(cfg.Socket) {
			return nil, invalid
		}
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return privatefile.DialSocket(ctx, cfg.Socket)
		}
		cfg.URL = "http://localhost"
	} else {
		u, e := url.Parse(cfg.URL)
		if e != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Scheme != "https" && !(u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback()) {
			return nil, invalid
		}
	}
	return &Client{cfg: cfg, http: &http.Client{Transport: tr, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, source: m.Provenance{SourceKind: m.SourceLive, ProfileID: cfg.ProfileID, InstanceID: cfg.InstanceID, Generation: 1}, state: &ledger{used: map[string]bool{}}}, nil
}

func (c *Client) Source() m.Provenance           { return c.source }
func (c Client) WithGeneration(n uint64) *Client { c.source.Generation = n; return &c }
func (c *Client) call(method, path string, body []byte) ([]byte, error) {
	req, e := http.NewRequest(method, c.cfg.URL+"/v1/approvals"+path, bytes.NewReader(body))
	if e != nil {
		return nil, invalid
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Bearer)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, e := c.http.Do(req)
	if e != nil {
		return nil, invalid
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 409:
		return nil, ErrReplay
	case 410:
		return nil, ErrExpired
	case 200, 204:
	default:
		return nil, invalid
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if e != nil || len(b) >= 1<<20 {
		return nil, invalid
	}
	return b, nil
}

func (c *Client) List() ([]m.ApprovalRequest, error) {
	b, e := c.call("GET", "", nil)
	if e != nil {
		return nil, e
	}
	var rows []m.ApprovalRequest
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&rows) != nil || dec.Decode(new(any)) != io.EOF || rows == nil {
		return nil, invalid
	}
	seen := map[string]bool{}
	for i, r := range rows {
		if r.ProfileID != c.source.ProfileID {
			return nil, ErrProfileMismatch
		}
		if r.Provenance.SourceKind != m.SourceLive || r.Provenance.ProfileID != r.ProfileID || r.Provenance.InstanceID != c.source.InstanceID || strings.HasPrefix(r.ID, "demo-") {
			return nil, ErrSourceMismatch
		}
		u, e := url.Parse(r.AllowedOrigin)
		if e != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || r.AllowedOrigin != "https://"+u.Host {
			return nil, invalid
		}
		if !id.MatchString(r.ID) || seen[r.ID] || !id.MatchString(r.Nonce) || r.Class != m.C3 || r.Issuer != "Hermes" || r.Expires.IsZero() {
			return nil, invalid
		}
		for _, field := range []string{r.Requester, r.Target, r.Operation, r.KitRevision} {
			if !label.MatchString(field) {
				return nil, invalid
			}
		}
		ref, ok := strings.CutPrefix(r.SecretRef, "sn.secret.ref:")
		if !ok || !id.MatchString(ref) {
			return nil, invalid
		}
		if r.IntentDigest != r.Digest() {
			return nil, ErrIntentMismatch
		}
		seen[r.ID] = true
		rows[i].Intent = r.IntentDigest
		rows[i].Provenance = c.source
	}
	return rows, nil
}

func (c *Client) Request() m.Observation[m.ApprovalRequest] {
	rows, e := c.List()
	o := m.Observe(c.source, time.Now(), m.ApprovalRequest{})
	if e == nil {
		o.Freshness = m.Fresh
		for _, r := range rows {
			if r.Pending {
				o.Value = r
				break
			}
		}
	}
	return o
}

func (c *Client) Decide(d m.ApprovalDecision) (m.Observation[m.ApprovalDecision], error) {
	o := m.Observe(c.source, time.Now(), m.ApprovalDecision{})
	if d.Provenance.SourceKind != m.SourceLive {
		return o, ErrSourceMismatch
	}
	if d.ProfileID != c.source.ProfileID || d.Provenance.ProfileID != c.source.ProfileID {
		return o, ErrProfileMismatch
	}
	if d.Provenance != c.source {
		return o, ErrSourceMismatch
	}
	c.state.Lock()
	defer c.state.Unlock()
	if c.state.used[d.Nonce] {
		return o, ErrReplay
	}
	rows, e := c.List()
	if e != nil {
		return o, e
	}
	for _, r := range rows {
		if r.ID != d.ID {
			continue
		}
		if !r.Pending {
			return o, ErrReplay
		}
		if !time.Now().Before(r.Expires) {
			return o, ErrExpired
		}
		if d != r.Vote(d.Approve) {
			return o, ErrIntentMismatch
		}
		b, _ := json.Marshal(submission{
			RequestID: d.ID, ProfileID: d.ProfileID, IntentDigest: d.IntentDigest,
			Decision: d.Decision, Nonce: d.Nonce, Provenance: d.Provenance,
		})
		// A lost response may still mean the decision was recorded. Never retry it.
		c.state.used[d.Nonce] = true
		receipt, err := c.call("POST", "/"+r.ID+"/decide", b)
		if err != nil {
			return o, err
		}
		if len(receipt) > 0 {
			var ack struct {
				Dispatched          *bool
				Decision, RequestID string
			}
			if json.Unmarshal(receipt, &ack) != nil || ack.Dispatched == nil || *ack.Dispatched || ack.Decision != d.Decision || ack.RequestID != d.ID {
				return o, invalid
			}
		}
		o.Value = d
		o.Value.Dispatched = false
		o.Freshness = m.Fresh
		return o, nil
	}
	return o, ErrIntentMismatch
}

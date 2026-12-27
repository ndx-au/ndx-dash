package ndxip

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/consensus"
	"github.com/ndx-au/ndx-ip/directory/snapshot"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"golang.org/x/sys/unix"
)

type Config struct {
	Streams      []string
	ProfileID    string
	Viewer       w.ID
	Pin          enrollment.Pin
	Store        profiles.PinStore
	Cert, Key    string
	Roots        *x509.CertPool
	Client       *http.Client
	StallTimeout time.Duration
	Bus          *events.Bus
}
type Collector struct {
	cfg         Config
	supervisor  snapshot.Supervisor
	mu          sync.RWMutex
	current     Observation
	records     records
	table       *admission.Table
	reachable   bool
	certs       []m.ExpiryItem
	directories []DirectoryReport
	status      CollectorStatus
	rev         uint64
	started     bool
	// Only the supervisor goroutine advances this floor.
	floor *enrollment.Pin
}

var _ capabilities.TopologyReader = (*Collector)(nil)

func NewCollector(cfg Config) (*Collector, error) {
	p := cfg.Store.Target
	if !p.Valid() || p.SourceKind != m.SourceLive || cfg.ProfileID != p.ProfileID || cfg.Viewer == (w.ID{}) || cfg.Pin.OnlineMode < 1 || cfg.Pin.OnlineMode > 2 || len(cfg.Streams) == 0 || cfg.StallTimeout < 0 {
		return nil, errors.New("invalid live profile or streams")
	}
	seen := map[string]bool{}
	for _, s := range cfg.Streams {
		u, err := url.Parse(s)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Path != "/v3/stream" {
			return nil, errors.New("invalid directory stream")
		}
		host := strings.TrimSuffix(strings.ToLower(u.Host), ":443")
		if seen[host] {
			return nil, errors.New("duplicate stream")
		}
		seen[host] = true
	}
	cfg.Streams = slices.Clone(cfg.Streams)
	if cfg.Client == nil {
		tls, _, err := consensus.ReloadingTLS(cfg.Cert, cfg.Key, cfg.Roots)
		if err != nil {
			return nil, err
		}
		cfg.Client = &http.Client{Transport: &http.Transport{TLSClientConfig: tls, ForceAttemptHTTP2: true}}
	}
	client := *cfg.Client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.Client = &client
	return &Collector{cfg: cfg, current: m.Observe(p, time.Now(), m.Topology{}), supervisor: snapshot.Supervisor{Streams: cfg.Streams, StallTimeout: cfg.StallTimeout}}, nil
}

func (c *Collector) Topology() Observation {
	c.mu.RLock()
	defer c.mu.RUnlock()
	o := c.current
	v := &o.Value
	v.Peers = slices.Clone(v.Peers)
	v.Sites = slices.Clone(v.Sites)
	v.Services = slices.Clone(v.Services)
	v.Edges = slices.Clone(v.Edges)
	v.DNS = slices.Clone(v.DNS)
	v.Admission.Checks = slices.Clone(v.Admission.Checks)
	v.Expiry = append(slices.Clone(v.Expiry), c.certs...)
	status := c.supervisor.Diagnostics()
	v.Quorum.Reachable = c.reachable || status.ActiveStream != ""
	if o.Verification == m.Verified {
		o.SnapshotAge += time.Since(o.ObservedAt)
		if status.Stale || status.ActiveStream == "" {
			o.Freshness = m.Stale
			o.Detail = "Stream interrupted or snapshot expired"
			v.Admission = m.Evidence{Freshness: m.Stale}.Explain()
		}
	}
	return o
}

// Directories returns a copy of the latest per-directory /v3/diagnostics reports.
func (c *Collector) Directories() []DirectoryReport {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Clone(c.directories)
}

// CollectorStatus returns post-P13 stream metadata (security profile, checkpoint,
// view sequence, observation revision) together with per-directory reports.
func (c *Collector) CollectorStatus() CollectorStatus {
	c.mu.RLock()
	st := c.status
	dirs := slices.Clone(c.directories)
	c.mu.RUnlock()

	if st.SecurityProfile == "" {
		st.SecurityProfile = SecurityProfileUnknown
	}
	if st.PeerRuntimeReadiness == "" {
		st.PeerRuntimeReadiness = PeerReadinessUnknown
	}
	diag := c.supervisor.Diagnostics()
	st.ActiveStream = diag.ActiveStream
	st.Stale = diag.Stale || diag.ActiveStream == ""
	st.Failovers = diag.Failovers
	st.Directories = dirs
	return st
}
func (c *Collector) Why(src w.ID, ref service.ServiceRef, now time.Time) m.AdmissionExplain {
	c.mu.RLock()
	defer c.mu.RUnlock()
	f := c.current.Freshness
	if s := c.supervisor.Diagnostics(); f == m.Fresh && (s.Stale || s.ActiveStream == "") {
		f = m.Stale
	}
	dns := slices.ContainsFunc(c.current.Value.DNS, func(r m.DNSRecord) bool { return r.Target == device(ref.Provider) })
	return Why(c.table, src, ref, dns, f, now)
}

// Explain resolves a named directional query against the latest verified live view.
func (c *Collector) Explain(q m.Query, now time.Time) Observation {
	o := c.Topology()
	c.mu.RLock()
	rs := c.records
	table := c.table
	c.mu.RUnlock()
	if len(rs) == 0 || table == nil {
		o.Value.Admission = m.Evidence{Freshness: o.Freshness}.Explain()
		return o
	}
	src, ref, ok := resolve(rs, q)
	if !ok {
		o.Value.Admission = m.Evidence{Freshness: o.Freshness}.Explain()
		return o
	}
	dns := slices.ContainsFunc(o.Value.DNS, func(r m.DNSRecord) bool { return r.Target == device(ref.Provider) })
	o.Value.Admission = Why(table, src, ref, dns, o.Freshness, now)
	return o
}

type checkpoint struct {
	Viewer w.ID
	Pin    enrollment.Pin
}

func (c *Collector) restore() (enrollment.Pin, error) {
	cfg := c.cfg
	raw, err := cfg.Store.Get()
	if errors.Is(err, os.ErrNotExist) {
		if c.floor != nil {
			return enrollment.Pin{}, w.Fail(w.ROLLBACK, "collector pin disappeared")
		}
		return cfg.Pin, nil
	}
	if err != nil {
		return enrollment.Pin{}, err
	}
	var saved checkpoint
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return enrollment.Pin{}, errors.New("invalid collector pin")
	}
	p, b := saved.Pin, cfg.Pin
	if c.floor != nil {
		b = *c.floor
	}
	if saved.Viewer != cfg.Viewer || p.Network != b.Network || p.Authority != b.Authority || p.Directory != b.Directory || p.Prefix != b.Prefix || p.OnlineMode != b.OnlineMode || p.Quarantined {
		return p, w.Fail(w.TRUST, "collector pin mismatch")
	}
	if b.Profile == w.ProfilePQStrict && p.Profile != w.ProfilePQStrict {
		return p, w.Fail(w.POLICY, "collector profile downgrade")
	}
	if p.Generation < b.Generation || p.Manifest < b.Manifest || p.ViewSequence < b.ViewSequence || p.VerifiedAt < b.VerifiedAt {
		return p, w.Fail(w.ROLLBACK, "collector pin floor")
	}
	if (p.Manifest == b.Manifest && b.ManifestID != (w.ID{}) && p.ManifestID != b.ManifestID) ||
		(p.Generation == b.Generation && b.Checkpoint != (w.ID{}) && p.Checkpoint != b.Checkpoint) ||
		(p.ViewSequence == b.ViewSequence && b.ViewSequence != 0 && p.Last != b.Last) {
		return p, w.Fail(w.EQUIVOCATION, "collector snapshot")
	}
	c.floor = &p
	return p, nil
}

func (c *Collector) apply(raw [][]byte) error {
	// Serialize read/advance/write across collectors sharing the private directory.
	dir, err := privatefile.Open(c.cfg.Store.Path)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return err
	}
	pin, err := c.restore()
	if err != nil {
		return err
	}
	now := time.Now()
	at := uint64(now.Unix())
	next := pin
	rs, err := enrollment.VerifyView(&next, raw, c.cfg.Viewer, at)
	if err != nil {
		return err
	}
	t, err := admission.CompileView(&pin, raw, c.cfg.Viewer, at)
	if err != nil {
		return err
	}
	p := c.cfg.Store.Target
	o := normalize(rs, next, p, now)
	viewerID := device(c.cfg.Viewer)
	viewerLabel := m.ShortDeviceID(viewerID)
	for _, peer := range o.Value.Peers {
		if peer.ID == viewerID && peer.Name != "" {
			viewerLabel = peer.Name + " (" + peer.ShortID() + ")"
			break
		}
	}
	o.Value.Viewer = viewerLabel
	for _, s := range c.cfg.Streams {
		if u, err := url.Parse(s); err == nil && u.Host != "" {
			o.Value.DirectoryEndpoints = append(o.Value.DirectoryEndpoints, u.Host)
		}
	}
	for _, r := range ordered(rs) {
		if g, ok := r.Body.Fields.(w.ServiceGrant); ok {
			o.Value.Admission = explainGrant(t, g, rs, o.Freshness, now)
			break
		}
	}
	b, err := json.Marshal(checkpoint{c.cfg.Viewer, next})
	if err != nil {
		return err
	}
	if err = c.cfg.Store.Put(m.Observation[string]{Value: string(b), Provenance: p, Verification: m.Verified, Freshness: m.Fresh, ObservedAt: now}); err != nil {
		return err
	}
	meta := extractMetadata(rs, next)
	c.mu.Lock()
	c.rev++
	rev := c.rev
	meta.ObservationRevision = rev
	c.floor = &next
	c.current = o
	c.records = rs
	c.table = t
	c.status = meta
	c.mu.Unlock()
	if c.cfg.Bus != nil {
		payload := fmt.Sprintf("%d:%d:%d", next.Generation, next.ViewSequence, rev)
		_ = c.cfg.Bus.Publish(events.Event{Provenance: p, Topic: "topology", Payload: payload, Timestamp: now})
	}
	return nil
}

// Run owns one supervisor lifetime. A terminal rejection clears all peers.
func (c *Collector) Run(ctx context.Context) (err error) {
	c.mu.Lock()
	if c.started {
		c.mu.Unlock()
		return errors.New("collector already started")
	}
	c.started = true
	c.mu.Unlock()
	defer func() {
		if err != nil {
			c.mu.Lock()
			defer c.mu.Unlock()
			c.table = nil
			c.current = m.Observe(c.cfg.Store.Target, time.Now(), m.Topology{})
			c.current.Verification = m.Failed
			c.current.Detail = "Directory verification failed"
		}
	}()
	pin, err := c.restore()
	if err != nil {
		return err
	}

	c.supervisor.MinimumGeneration = pin.Generation
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			c.poll(ctx)
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	defer func() { cancel(); <-done }()
	return c.supervisor.Run(ctx, c.cfg.Client, c.apply)
}

func (c *Collector) poll(ctx context.Context) {
	reachable := false
	var items []m.ExpiryItem
	reports := make([]DirectoryReport, 0, len(c.cfg.Streams))
	for _, s := range c.cfg.Streams {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		report := ProbeDirectory(probe, c.cfg.Client, s)
		cancel()
		reports = append(reports, report)
		if report.Reachable {
			reachable = true
		}
		// raft_leader is a local report, not a verified quorum certificate.
		// Only authorized (HTTP 200) responses contribute certificate expiry items.
		if report.Authorized && report.CertNotAfterUnix > 0 {
			items = append(items, m.ExpiryItem{Name: "Directory certificate " + report.Endpoint, Subject: report.Endpoint, Authority: "Directory TLS certificate", Expires: time.Unix(report.CertNotAfterUnix, 0)})
		}
	}
	c.mu.Lock()
	c.reachable = reachable
	c.certs = items
	c.directories = reports
	c.mu.Unlock()
}

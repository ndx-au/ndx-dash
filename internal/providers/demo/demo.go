// Package demo models synthetic scenarios without any transport or persistence.
package demo

import (
	"context"
	"errors"
	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"strconv"
	"sync"
	"time"
)

type Clock struct{ now time.Time }

func (c Clock) Now() time.Time { return c.now }

type Provider struct {
	mu                                         sync.Mutex
	source                                     m.Provenance
	clock                                      Clock
	expires                                    time.Time
	stale, quorum, revoked, companion, decided bool
	stage                                      int
	stageTimes                                 [len(stages)]time.Time
	epoch                                      uint64
	bus                                        *events.Bus
}

func New(generation uint64, b *events.Bus) *Provider {
	p := &Provider{source: m.Provenance{SourceKind: m.SourceDemo, ProfileID: "practice", InstanceID: "sandbox", Generation: generation}, bus: b}
	p.Reset()
	return p
}
func (p *Provider) Registry() capabilities.Registry {
	return capabilities.Registry{TopologyReader: p, ExecutionReader: p, LogStreamer: p, ApprovalReviewer: p, LicenseStatusReader: p}
}
func (p *Provider) Source() m.Provenance { return p.source }
func (p *Provider) emit(topic, payload string) {
	if p.bus != nil {
		p.bus.Publish(events.Event{Provenance: p.source, Topic: topic, Payload: payload, Timestamp: p.clock.Now()})
	}
}

var epochStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func (p *Provider) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.clock.now = epochStart
	p.expires = p.clock.now.Add(time.Minute)
	p.quorum = true
	p.revoked = false
	p.stale = false
	p.decided = false
	p.stage = 0
	p.stageTimes[0] = p.clock.Now()
	p.companion = false
	p.epoch++
	p.emit("reset", "ready")
}
func (p *Provider) Advance(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if d > 0 {
		p.clock.now = p.clock.now.Add(d)
		p.emit("clock", d.String())
	}
}
func (p *Provider) Renew() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.expires = p.clock.now.Add(time.Minute)
	p.emit("relay", "renewed")
}
func (p *Provider) SetQuorum(ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.quorum = ok
	p.emit("quorum", "changed")
}
func (p *Provider) Revoke() {
	p.SetRevoked(true)
}
func (p *Provider) SetRevoked(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.revoked = on
	if on {
		p.emit("grant", "revoked")
	} else {
		p.emit("grant", "restored")
	}
}
func (p *Provider) Companion(on bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.companion = on
	p.emit("product", "changed")
}
func observe[T any](p *Provider, v T) m.Observation[T] {
	o := m.Observe(p.source, p.clock.Now(), v)
	o.Freshness = m.Fresh
	o.Verification = m.NotApplicable
	return o
}
func (p *Provider) Topology() m.Observation[m.Topology] {
	p.mu.Lock()
	defer p.mu.Unlock()
	q := m.QuorumStatus{Reachable: true}
	if p.quorum {
		q.Verification = m.Verified
	}
	o := observe(p, m.Topology{
		Generation:         p.source.Generation,
		Authority:          "Synthetic demo network root (isolated sandbox)",
		Viewer:             "laptop (Office HQ)",
		DirectoryEndpoints: []string{"demo-directory (isolated sandbox)"},
		Sites:              []m.Site{{ID: "hq", Name: "Office HQ"}},
		Peers:              []m.Peer{{ID: "laptop", Name: "laptop", SiteID: "hq"}, {ID: "crm", Name: "crm", SiteID: "hq"}},
		Edges:              []m.GrantEdge{{From: "laptop", FromName: "laptop", To: "crm", ToName: "crm", Service: "https", Revoked: p.revoked}},
		DNS:                []m.DNSRecord{{Name: "crm.example", Target: "crm", TargetName: "crm"}},
		Expiry: []m.ExpiryItem{
			{Name: "RelayGrant", Subject: "laptop → relay · 60s forwarding lease", Authority: "Demo network authority", Expires: p.expires},
			{Name: "ServiceGrant", Subject: "laptop → crm · https", Authority: "Demo network authority", Expires: epochStart.Add(24 * time.Hour)},
			{Name: "SiteAuthorityCert", Subject: "Site Office HQ (hq) authority", Authority: "Demo network root", Expires: epochStart.Add(30 * 24 * time.Hour)},
			{Name: "Trust anchor", Subject: "Demo network root key (pin.json)", Authority: "Offline root key", Expires: epochStart.Add(365 * 24 * time.Hour)},
		},
		Quorum:   q,
		Services: []m.Service{{Provider: "crm", Name: "https", Port: 443}},
	})
	o.SnapshotAge = p.clock.now.Sub(epochStart)
	if p.stale {
		o.Freshness = m.Stale
	}
	f := o.Freshness
	if !p.quorum && f == m.Fresh {
		f = m.Unknown
	}
	o.Value.Admission = m.Evidence{Freshness: f, Peer: true, DNS: true, Grant: !p.revoked, Capability: !p.revoked, Revoked: p.revoked, Authorized: p.clock.now.Before(p.expires)}.Explain()
	if o.Value.Admission.Verdict == "Denied" {
		o.Value.Admission.Reason = "RelayGrant expired."
	}
	return o
}
func (p *Provider) SetStale(v bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.stale = v
	p.emit("snapshot", "freshness changed")
}
func (p *Provider) Capabilities() m.Observation[m.SentinelCapabilities] {
	p.mu.Lock()
	defer p.mu.Unlock()
	product := "server"
	if p.companion {
		product = "companion"
	}
	return observe(p, m.SentinelCapabilities{Identity: m.SentinelIdentity{ID: p.source.InstanceID, Product: product}, DurableLedger: true, DynamicTriggers: !p.companion, Operations: []string{"kits", "flows", "executions", "logs", "license"}, Features: []string{"kits", "flows", "logs"}})
}
func (p *Provider) Kit() m.Observation[m.KitSummary] {
	p.mu.Lock()
	defer p.mu.Unlock()
	return observe(p, m.KitSummary{Triggers: []string{"manual"}, Stores: []string{"customers"}, Name: "Customer Sync", Revision: "crm-sync@3", Origins: []string{"https://crm.example.invalid"}, SecretRef: "sn.secret.ref:demo-crm"})
}
func (p *Provider) Flow() m.Observation[m.FlowSummary] {
	p.mu.Lock()
	defer p.mu.Unlock()
	return observe(p, m.FlowSummary{Kit: "Customer Sync", Name: "sync"})
}

var stages = [...]string{"Read customer records", "Validate customer details", "Synchronize CRM", "Record completion"}

func (p *Provider) AdvanceExecution() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stage == len(stages)-1 {
		return
	}
	p.stage++
	p.stageTimes[p.stage] = p.clock.Now()
	p.emit("execution", stages[p.stage])
}
func (p *Provider) Execution() m.Observation[m.ExecutionSummary] {
	p.mu.Lock()
	defer p.mu.Unlock()
	return observe(p, m.ExecutionSummary{ID: "run-1", Flow: "sync", Durable: true, Status: stages[p.stage]})
}
func (p *Provider) Logs(ctx context.Context) <-chan m.Observation[m.LogEntry] {
	p.mu.Lock()
	defer p.mu.Unlock()
	ch := make(chan m.Observation[m.LogEntry], p.stage+1)
	for i, s := range stages[:p.stage+1] {
		if ctx.Err() != nil {
			break
		}
		ch <- observe(p, m.LogEntry{ExecutionID: "run-1", Message: s, Time: p.stageTimes[i]})
	}
	close(ch)
	return ch
}
func (p *Provider) License() m.Observation[m.LicenseStatus] {
	p.mu.Lock()
	defer p.mu.Unlock()
	return observe(p, m.LicenseStatus{Status: "active", Tier: "Community", Edition: "Demo", Product: map[bool]string{true: "companion", false: "server"}[p.companion], Expires: p.clock.Now().AddDate(1, 0, 0)})
}
func (p *Provider) request() m.ApprovalRequest {
	id := "demo-review-" + strconv.FormatUint(p.epoch, 10)
	r := m.ApprovalRequest{ID: id, Nonce: id, Issuer: "Hermes", Class: m.C3, Pending: !p.decided, Provenance: p.source, ProfileID: p.source.ProfileID, Requester: "Demo sales assistant", Target: "CRM Companion", Operation: "Update customer email", KitRevision: "crm-sync@3", AllowedOrigin: "https://crm.example.invalid", SecretRef: "sn.secret.ref:demo-crm", Expires: epochStart.Add(10 * time.Minute)}
	r.IntentDigest = r.Digest()
	r.Intent = r.IntentDigest
	return r
}
func (p *Provider) Request() m.Observation[m.ApprovalRequest] {
	p.mu.Lock()
	defer p.mu.Unlock()
	return observe(p, p.request())
}

var ErrReplay = errors.New("decision already recorded")

func (p *Provider) Decide(d m.ApprovalDecision) (m.Observation[m.ApprovalDecision], error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := p.request()
	reject := observe(p, m.ApprovalDecision{Provenance: p.source, Banner: m.DemoBanner})
	if d.Provenance != p.source || d.ID != r.ID || d.Intent != r.Intent {
		return reject, errors.New("approval intent or source mismatch")
	}
	if p.decided {
		return reject, ErrReplay
	}
	if !p.clock.Now().Before(r.Expires) {
		return reject, errors.New("ErrExpired")
	}
	legacy := m.ApprovalDecision{ID: r.ID, Intent: r.Intent, Approve: d.Approve, Provenance: p.source}
	if d != legacy && d != r.Vote(d.Approve) {
		return reject, errors.New("invalid decision")
	}
	d = r.Vote(d.Approve)
	p.decided = true
	d.Banner = m.DemoBanner
	p.emit("decision", d.ID)
	return observe(p, d), nil
}

// Explain uses the same synthetic grant and clock as Topology.
func (p *Provider) Explain(q m.Query) m.Observation[m.Topology] {
	o := p.Topology()
	if q.From == "laptop" && q.To == "crm" && q.Service == "https" && (q.Action == "" || q.Action == "read") && q.Class <= 1 {
		return o
	}
	known := func(id string) bool { return id == "laptop" || id == "crm" }
	o.Value.Admission = m.Evidence{Peer: known(q.From) && known(q.To), DNS: q.To == "crm", Freshness: o.Freshness}.Explain()
	return o
}

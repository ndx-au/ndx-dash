package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/hints"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
)

type request struct {
	m.Query
	Step, Source string
	ClusterID    string `json:"cluster_id"`
	Enabled      bool
	Generation   uint64
}
type dashboard struct {
	Review           bool
	FleetSteps       [4]string
	FleetProgress    preferences.Progress
	Sentinel         bool
	SentinelSteps    [4]string
	SentinelProgress preferences.Progress
	console.Report
	Topology                           m.Topology
	CSRF                               string
	Cursor                             uint64
	Demo, Connected, HasBundle, Strict bool
	RealTarget                         string
	ActionFeedback                     string
	DemoSummary                        string
	DirectoryLabel                     string
	SentinelEdition                    string
	SentinelInstance                   string
	SentinelSource                     string
	Clusters                           []app.Cluster
	ActiveCluster                      string
	Hints                              map[string]hints.Hint
	Steps                              [4]string
	States                             map[string]onboarding.State
	Progress                           preferences.Progress
	Timeline                           []string
	Countdown                          []string
	UrgentExpiry                       []string `json:"-"`
	Infrastructure                     MeshInfrastructure
	Attention                          []AttentionItem
	FleetCount                         int
	OpsBaseReady                       bool
}

// Trust describes the available verification evidence, independently of reachability.
func (d dashboard) Trust() string {
	if d.Demo {
		return d.VerifiedQuorum
	}
	if d.Source == "OFFLINE" || d.Verification != "Verified" {
		return d.Verification
	}
	return d.VerifiedQuorum
}

func (d dashboard) Contact() string {
	if d.Source == "OFFLINE" {
		return "Not probed"
	}
	if d.DirectoryReachable {
		return "Online"
	}
	return "Unreachable"
}

func (s *server) realTargetLabel() string {
	switch {
	case s.live != nil:
		return "Live mesh (" + s.liveProfileName + ")"
	case len(s.clusters) > 0:
		return "Cluster (" + s.clusters[0].Name + ")"
	case s.bundle != "":
		return "Offline bundle (" + filepath.Base(s.bundle) + ")"
	case s.targetClient != nil || len(s.fleet) > 0:
		return "Live NDX Sentinel"
	case s.review != nil:
		return "Live Hermes approvals"
	default:
		return ""
	}
}

func (s *server) view(a *session, o ndxip.Observation, v preferences.Settings) dashboard {
	hasSentinel := s.targetClient != nil || len(s.fleet) > 0
	d := dashboard{
		Review: a.source.Reviewer != nil, FleetSteps: onboarding.Steps("yinyang"), FleetProgress: v.Tutorials["yinyang"],
		Report: console.Status(o), Topology: o.Value, CSRF: a.csrf,
		Demo: a.source.Demo != nil, Connected: a.source.Demo != nil || a.source.Bundle != "" || a.source.Live != nil, HasBundle: a.source.Bundle != "",
		RealTarget: s.realTargetLabel(), ActionFeedback: a.feedback,
		Steps: onboarding.Steps("mesh"), States: a.states, Progress: v.Tutorials["mesh"],
		Sentinel:      a.source.Demo != nil || hasSentinel,
		SentinelSteps: onboarding.Steps("sentinel"), SentinelProgress: v.Tutorials["sentinel"],
		OpsBaseReady: a.source.Demo != nil,
	}
	if a.source.Demo != nil {
		caps := a.source.Demo.Capabilities().Value
		d.SentinelEdition = m.EditionLabel(caps.Identity.Product)
		d.SentinelInstance = caps.Identity.ID
		d.SentinelSource = "DEMO · Synthetic data"
		d.FleetCount = 3
	} else if s.targetClient != nil {
		product := "server"
		if s.targetClient.Companion() {
			product = "companion"
		}
		d.SentinelEdition = m.EditionLabel(product)
		d.SentinelInstance = s.targetClient.Source().InstanceID
		d.SentinelSource = "LIVE · " + s.targetClient.Source().ProfileID
		d.FleetCount = len(s.configuredFleet())
	} else if len(s.fleet) > 0 {
		d.SentinelEdition = m.EditionLabel(s.fleet[0].Edition)
		d.SentinelInstance = s.fleet[0].Name
		d.SentinelSource = "LIVE · " + s.fleet[0].ID
		d.FleetCount = len(s.fleet)
	}
	switch {
	case d.Demo:
		d.DirectoryLabel = "Synthetic demo directory (isolated sandbox)"
	case a.source.Live != nil && len(d.DirectoryEndpoints) > 0:
		d.DirectoryLabel = fmt.Sprintf("%d directory voter(s): %s", len(d.DirectoryEndpoints), strings.Join(d.DirectoryEndpoints, ", "))
	case a.source.Bundle != "":
		d.DirectoryLabel = "Offline bundle file (directory not contacted)"
	default:
		d.DirectoryLabel = "No directory configured"
	}
	if batch, err := a.bus.Replay(a.target, 0); err == nil && len(batch) > 0 {
		d.Cursor = batch[len(batch)-1].ID
	}
	if a.clusters != nil {
		d.Clusters = a.clusters.List()
		d.ActiveCluster = a.activeCluster
	}
	if !d.Connected && !d.Sentinel && !d.Review {
		d.Source = "No target"
	}
	if d.Demo {
		d.Source = m.DemoBanner
		grantState := "Active"
		if len(o.Value.Edges) > 0 && o.Value.Edges[0].Revoked {
			grantState = "Revoked"
		}
		relayLeft := "n/a"
		for _, e := range o.Value.Expiry {
			if e.Name == "RelayGrant" {
				rem := e.Remaining(o.ObservedAt).Round(time.Second)
				if rem <= 0 {
					relayLeft = "EXPIRED"
				} else {
					relayLeft = rem.String()
				}
				break
			}
		}
		d.DemoSummary = fmt.Sprintf("Clock +%s · Quorum %s · laptop → crm %s · RelayGrant %s · Snapshot %s",
			o.SnapshotAge.Round(time.Second), d.VerifiedQuorum, grantState, relayLeft, d.Freshness)
	}
	if d.Freshness == "Stale" {
		d.Warnings = append(d.Warnings, "Stale · Snapshot has expired.")
	}
	for _, g := range o.Value.Edges {
		if g.Revoked {
			d.Warnings = append(d.Warnings, "Revoked · "+g.FromDisplay()+" → "+g.ToDisplay()+" / "+g.Service)
		}
	}
	if v.HintsEnabled {
		d.Hints = map[string]hints.Hint{}
		for _, h := range hints.Catalog() {
			if strings.HasPrefix(h.ID, "sentinel.") || strings.HasPrefix(h.ID, "mesh.") {
				d.Hints[h.ID] = h
			}
		}
	}
	for _, e := range d.Expiry {
		left := e.Remaining(o.ObservedAt).Round(time.Second)
		label := left.String()
		if left <= 0 {
			label = "Expired"
			d.UrgentExpiry = append(d.UrgentExpiry, e.Name+" expired")
		} else if left <= time.Minute {
			d.UrgentExpiry = append(d.UrgentExpiry, fmt.Sprintf("%s expires in %ds", e.Name, int(left.Seconds())))
		}
		d.Countdown = append(d.Countdown, label)
	}
	if d.Connected {
		sample := fmt.Sprintf("Reachable %t · Quorum %s", d.DirectoryReachable, d.VerifiedQuorum)
		if !d.Demo && a.source.Live == nil {
			sample = "Not probed · Quorum " + d.VerifiedQuorum
		}
		if len(a.timeline) == 0 || a.timeline[len(a.timeline)-1] != sample {
			a.timeline = append(a.timeline, sample)
			if len(a.timeline) > 8 {
				a.timeline = a.timeline[1:]
			}
		}
		d.Timeline = a.timeline
	}
	d.Infrastructure = s.buildMeshInfrastructure(context.Background(), a, o)
	for _, w := range d.Warnings {
		href := "#mesh/overview"
		if strings.HasPrefix(w, "Revoked") {
			href = "#mesh/topology"
		}
		d.Attention = append(d.Attention, AttentionItem{
			Pillar:   "Mesh",
			Severity: "warn",
			Title:    w,
			Href:     href,
		})
	}
	for _, u := range d.UrgentExpiry {
		d.Attention = append(d.Attention, AttentionItem{
			Pillar:   "Mesh",
			Severity: "warn",
			Title:    u,
			Href:     "#mesh/trust",
		})
	}
	for _, dir := range d.Infrastructure.Directories {
		if dir.Reachable && !dir.Authorized {
			d.Attention = append(d.Attention, AttentionItem{
				Pillar:   "Mesh",
				Severity: "warn",
				Title:    fmt.Sprintf("Directory %s rejected access (HTTP %d)", dir.Endpoint, dir.StatusCode),
				Href:     "#mesh/infrastructure",
			})
		} else if !dir.Reachable {
			d.Attention = append(d.Attention, AttentionItem{
				Pillar:   "Mesh",
				Severity: "error",
				Title:    fmt.Sprintf("Directory %s unreachable", dir.Endpoint),
				Href:     "#mesh/infrastructure",
			})
		}
	}
	for _, rel := range d.Infrastructure.Relays {
		if rel.Draining {
			d.Attention = append(d.Attention, AttentionItem{
				Pillar:   "Mesh",
				Severity: "warn",
				Title:    fmt.Sprintf("Relay %s is draining (%d active sessions)", rel.Endpoint, rel.ActiveSessions),
				Href:     "#mesh/infrastructure",
			})
		}
	}
	if d.Demo {
		d.Attention = append(d.Attention, AttentionItem{
			Pillar:   "Fleet",
			Severity: "warn",
			Title:    "Finance Automation has 1 kit load error (broken-export)",
			Href:     "#fleet",
		})
	}
	return d
}

func (a *session) record(step string, o ndxip.Observation, v *preferences.Settings) {
	evidence := project(o, onboarding.Evidence{Interaction: step, Topology: &o.Value})

	a.states[step] = a.engine.Evaluate("mesh", step, evidence).State
	a.engine.Record(v)
}

func (a *session) action(action string) error {
	p := a.source.Demo
	if p == nil {
		return errors.New("Start Demo Mode first")
	}
	switch action {
	case "execution":
		p.AdvanceExecution()
		a.feedback = "Advanced simulated Sentinel workflow run to next stage: " + p.Execution().Value.Status + "."
	case "companion", "server":
		p.Companion(action == "companion")
		ed := m.EditionLabel(p.Capabilities().Value.Identity.Product)
		a.feedback = "Switched simulated Sentinel target to " + ed + ". Click Inspect capabilities below to view its capabilities."
	case "reset":
		p.Reset()
		a.reviewed = nil
		a.last = m.ApprovalDecision{}
		a.flaggedKits = nil
		a.feedback = "Sample data reset (clock +0s, quorum Verified, laptop → crm Allowed, RelayGrant 1m0s). You are still in Demo Mode."
	case "advance":
		p.Advance(30 * time.Second)
		o := p.Topology()
		rem := o.Value.Expiry[0].Remaining(o.ObservedAt).Round(time.Second)
		if rem <= 0 {
			a.feedback = fmt.Sprintf("Demo clock advanced by 30s (now %s elapsed). RelayGrant is now EXPIRED — laptop → crm is Denied (open Topology → Why or DNS & Expiry to inspect).", o.SnapshotAge.Round(time.Second))
		} else {
			a.feedback = fmt.Sprintf("Demo clock advanced by 30s (now %s elapsed). RelayGrant has %s remaining (check DNS & Expiry to watch it count down).", o.SnapshotAge.Round(time.Second), rem)
		}
	case "renew":
		p.Renew()
		a.feedback = "RelayGrant renewed for another 60s. laptop → crm access is restored if it was expired (check DNS & Expiry or Topology → Why)."
	case "quorum":
		next := p.Topology().Value.Quorum.Verification != m.Verified
		p.SetQuorum(next)
		if next {
			a.feedback = "Verified quorum restored to Verified. Directory voters agree on the current snapshot."
		} else {
			a.feedback = "Verified quorum switched to Unverified. Admission verdicts now report Unknown / Out of Scope until quorum is verified."
		}
	case "revoke":
		p.Revoke()
		a.feedback = "Revoked laptop → crm access. Notice crm.example still appears in DNS below, even though service access is Revoked."
	case "stale":
		p.SetStale(true)
		a.feedback = "Snapshot marked Stale. Current admission verdicts now fail closed as Stale until you click Reset sample data."
	default:
		return errors.New("Unknown scenario")
	}
	return nil
}

func (s *server) handle(w http.ResponseWriter, r *http.Request, a *session) {
	if r.URL.Path == "/api/reviews/proposals" || strings.HasPrefix(r.URL.Path, "/api/reviews/proposals/") {
		a.mu.Lock()
		defer a.mu.Unlock()
		s.handleOperatorReviews(w, r, a, s.operatorClient, s.legacyHermes)
		return
	}
	if r.URL.Path == "/api/approvals" || strings.HasPrefix(r.URL.Path, "/api/approvals/") {
		a.mu.Lock()
		defer a.mu.Unlock()
		s.approvals(w, r, a)
		return
	}
	if r.URL.Path == "/api/opsbase" || r.URL.Path == "/api/opsbase/flag" || r.URL.Path == "/api/opsbase/preflight" || r.URL.Path == "/api/opsbase/publish" {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.source.Demo == nil && s.opsBase != nil {
			if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
				http.Error(w, "Target changed", 409)
				return
			}
			if r.Method == http.MethodPost && !auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token")) {
				http.Error(w, "Forbidden", 403)
				return
			}
			s.opsBase.HandleOpsBaseAPI(w, r)
			return
		}
		if r.URL.Path == "/api/opsbase/publish" && a.source.Demo != nil {
			http.Error(w, "Cannot publish Git nominations in Demo Mode", 403)
			return
		}
		s.handleOpsBase(w, r, a)
		return
	}
	if r.Method == "GET" && (r.URL.Path == "/api/fleet" || strings.HasPrefix(r.URL.Path, "/api/fleet/")) {
		a.mu.Lock()
		defer a.mu.Unlock()
		s.handleFleet(w, r, a)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/mesh/infrastructure" {
		a.mu.Lock()
		defer a.mu.Unlock()
		s.handleMeshInfrastructure(w, r, a)
		return
	}
	var in request
	route := r.Method + " " + r.URL.Path
	if r.Method == "POST" && route != "POST /api/inspect" {
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "Expected JSON", 400)
			return
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if in.Generation != 0 && in.Generation != a.target.Generation {
		http.Error(w, "Target changed", 409)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	send := func(v any) { json.NewEncoder(w).Encode(v) }
	if r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/sentinel/") {
		s.supervise(w, r, a)
		return
	}
	if route == "POST /api/inspect" {
		o, err := s.inspect(r, a)
		if err != nil {
			http.Error(w, "Use public bundle-*.ndx and independent pin.json outside Demo Mode. Never submit state.json or private keys.", 400)
			return
		}
		send(struct {
			ndxip.Observation
			Status console.Report
		}{o, console.Status(o)})
		return
	}
	var q *m.Query
	switch route {
	case "GET /api/clusters":
		var list []app.Cluster
		if a.clusters != nil {
			list = a.clusters.List()
		}
		send(struct {
			Active     string        `json:"active"`
			Generation uint64        `json:"generation"`
			Clusters   []app.Cluster `json:"clusters"`
		}{a.activeCluster, a.target.Generation, list})
		return
	case "POST /api/clusters/switch":
		if in.Generation == 0 || in.Generation != a.target.Generation {
			http.Error(w, "Target changed", 409)
			return
		}
		if in.ClusterID == "" {
			http.Error(w, "Missing cluster_id", 400)
			return
		}
		if err := s.switchCluster(a, in.ClusterID); err != nil {
			switch {
			case s.demo:
				http.Error(w, err.Error(), 403)
			case errors.Is(err, app.ErrClusterNotFound):
				http.Error(w, err.Error(), 404)
			case errors.Is(err, errHistoryPersist):
				http.Error(w, err.Error(), 500)
			default:
				http.Error(w, err.Error(), 400)
			}
			return
		}
	case "POST /api/source/switch":
		if in.Source != "demo" && in.Source != "real" {
			http.Error(w, "Unknown source", 400)
			return
		}
		if err := s.switchTo(a, in.Source == "demo"); err != nil {
			if errors.Is(err, errHistoryPersist) {
				http.Error(w, err.Error(), 500)
				return
			}
			http.Error(w, err.Error(), 403)
			return
		}
	case "POST /api/demo/action":
		if err := a.action(in.Action); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	case "POST /api/why":
		if in.From == "" || in.To == "" || in.Service == "" || in.Class < 0 || in.Class > 3 {
			http.Error(w, "Invalid direction or class", 400)
			return
		}
		q = &in.Query
	}
	o, err := a.read(q)
	if err != nil {
		http.Error(w, "Target changed or unavailable", 409)
		return
	}
	s.prefsMu.Lock()
	v, err := s.store.Load()
	if err != nil {
		s.prefsMu.Unlock()
		http.Error(w, "Preferences unavailable", 500)
		return
	}
	dirty := false
	switch route {
	case "POST /api/preferences/hints":
		v.HintsEnabled = in.Enabled
		dirty = true
	case "POST /api/onboarding/step":
		if in.Step != "source" && !(in.Step == "expiry" && a.source.Demo == nil) {
			s.prefsMu.Unlock()
			http.Error(w, "Use the dashboard controls to complete this step", 400)
			return
		}
		a.record(in.Step, o, &v)
		dirty = true
	case "POST /api/why":
		for _, g := range o.Value.Edges {
			if g.From == q.From && g.To == q.To && g.Service == q.Service {
				a.record("grant", o, &v)
				a.record("why", o, &v)
				dirty = true
				break
			}
		}
	case "POST /api/demo/action":
		if in.Action == "revoke" && o.Value.Admission.Verdict == "Revoked" && slices.ContainsFunc(o.Value.DNS, func(d m.DNSRecord) bool { return d.Target == "crm" }) {
			a.record("expiry", o, &v)
			dirty = true
		}
	}
	if dirty {
		err = s.store.Save(v)
	}
	s.prefsMu.Unlock()
	if err != nil {
		http.Error(w, "Cannot save preferences", 500)
		return
	}
	d := s.view(a, o, v)
	d.Strict = s.demo
	switch route {
	case "GET /":
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		page.Execute(w, d)
	case "GET /api/overview", "GET /api/onboarding", "POST /api/onboarding/step", "POST /api/source/switch", "POST /api/clusters/switch", "POST /api/preferences/hints", "POST /api/demo/action":
		send(d)
	case "GET /api/topology":
		send(o)
	case "GET /api/dns":
		send(project(o, o.Value.DNS))
	case "GET /api/expiry":
		send(project(o, o.Value.Expiry))
	case "POST /api/why":
		fromName, toName := m.ShortDeviceID(q.From), m.ShortDeviceID(q.To)
		for _, p := range o.Value.Peers {
			if p.ID == q.From || p.Name == q.From {
				fromName = p.DisplayName()
			}
			if p.ID == q.To || p.Name == q.To {
				toName = p.DisplayName()
			}
		}
		type checkDetail struct {
			Name    string
			Passed  bool
			HintID  string
			Summary string
		}
		details := make([]checkDetail, 0, len(o.Value.Admission.Checks))
		for _, c := range o.Value.Admission.Checks {
			details = append(details, checkDetail{Name: c.Name, Passed: c.Passed, HintID: c.HintID, Summary: m.CheckSummary(c.Name, c.Passed)})
		}
		send(struct {
			m.AdmissionExplain
			FromName, ToName, FromID, ToID, Service string
			PlainEnglish                            string
			CheckDetails                            []checkDetail
			Provenance                              m.Provenance
			Banner                                  string
		}{
			AdmissionExplain: o.Value.Admission,
			FromName:         fromName,
			ToName:           toName,
			FromID:           q.From,
			ToID:             q.To,
			Service:          q.Service,
			PlainEnglish:     o.Value.Admission.PlainEnglish(fromName, toName, q.Service),
			CheckDetails:     details,
			Provenance:       o.Provenance,
			Banner:           o.Banner,
		})
	default:
		http.NotFound(w, r)
	}
}

func project[T any](o ndxip.Observation, v T) m.Observation[T] {
	result := m.Observe(o.Provenance, o.ObservedAt, v)
	result.Freshness, result.Verification, result.SnapshotAge = o.Freshness, o.Verification, o.SnapshotAge
	return result
}

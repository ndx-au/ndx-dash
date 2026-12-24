package onboarding

import (
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"strings"
	"sync"
)

type State string

const (
	Ready          State = "ready"
	InProgress     State = "in_progress"
	Completed      State = "completed"
	Unavailable    State = "unavailable"
	NeedsFreshData State = "needs_fresh_data"
	Skipped        State = "skipped"
)

var tracks = map[string][4]string{
	"mesh":     {"source", "grant", "why", "expiry"},
	"sentinel": {"capabilities", "kit", "execution", "license"},
	"yinyang":  {"companion", "origins", "review", "decision"},
}

func Steps(track string) [4]string { return tracks[track] }

type Result struct {
	Provenance  m.Provenance
	Track, Step string
	State       State
}

// Evidence is assembled by the server from viewed records, never decoded from client claims.
type Evidence struct {
	Interaction                string
	Topology                   *m.Topology
	Capabilities               *m.SentinelCapabilities
	Kit                        *m.KitSummary
	Flow                       *m.FlowSummary
	Execution                  *m.ExecutionSummary
	Log                        *m.LogEntry
	License                    *m.LicenseStatus
	Request                    *m.ApprovalRequest
	Decision                   *m.ApprovalDecision
	ReplayRejected, Dispatched bool
}
type Engine struct {
	mu      sync.Mutex
	target  m.Provenance
	states  map[string]State
	pending m.ApprovalRequest
	flow    string
}

func New(p m.Provenance) *Engine { return &Engine{target: p, states: map[string]State{}} }
func (e *Engine) Evaluate(track, step string, o m.Observation[Evidence]) Result {
	e.mu.Lock()
	defer e.mu.Unlock()
	r := Result{e.target, track, step, Unavailable}
	if !e.target.Valid() || o.Provenance != e.target || step == "" {
		return r
	}
	steps, ok := tracks[track]
	if !ok {
		return r
	}
	for i, s := range steps {
		if s != step {
			continue
		}
		if i > 0 && e.states[steps[i-1]] != Completed && e.states[steps[i-1]] != Skipped {
			return r
		}
		r.State = e.states[s]
		if r.State == Completed || r.State == Skipped {
			return r
		}
		switch {
		case o.Value.Interaction == "skip":
			r.State = Skipped
		case o.Freshness != m.Fresh:
			r.State = NeedsFreshData
		case o.Verification == m.Failed || e.target.SourceKind != m.SourceDemo && o.Verification != m.Verified:
			r.State = Unavailable
		case o.Value.Interaction == "":
			r.State = Ready
		case o.Value.Interaction == step && e.matches(step, o.Value):
			r.State = Completed
		default:
			r.State = InProgress
		}
		e.states[s] = r.State
		return r
	}
	return r
}
func (e *Engine) matches(step string, v Evidence) bool {
	t := v.Topology
	switch step {
	case "source":
		return t != nil && len(t.Peers) > 0
	case "grant":
		if t != nil {
			for _, g := range t.Edges {
				if g.From != "" && g.To != "" && g.From != g.To && g.Service != "" {
					return true
				}
			}
		}
	case "why":
		return t != nil && t.Admission.Reason != ""
	case "expiry":
		return t != nil && len(t.Expiry) > 0 && len(t.Edges) > 0
	case "capabilities", "companion":
		product := "server"
		if step == "companion" {
			product = "companion"
		}
		return v.Capabilities != nil && v.Capabilities.Identity.Product == product && len(v.Capabilities.Features) > 0
	case "kit":
		if v.Kit == nil || v.Flow == nil || v.Kit.Name != "Customer Sync" || v.Flow.Kit != v.Kit.Name || v.Flow.Name == "" || v.Kit.Revision == "" || len(v.Kit.Origins) == 0 || !strings.HasPrefix(v.Kit.Origins[0], "https://") || !strings.HasPrefix(v.Kit.SecretRef, "sn.secret.ref:") {
			return false
		}
		e.flow = v.Flow.Name
		return true
	case "execution":
		return v.Execution != nil && v.Execution.Flow == e.flow && v.Execution.Durable && v.Log != nil && v.Log.ExecutionID == v.Execution.ID && v.Log.Message != ""
	case "license":
		return v.License != nil && v.License.Status != ""
	case "origins":
		return v.Kit != nil && len(v.Kit.Origins) > 0 && strings.HasPrefix(v.Kit.Origins[0], "https://") && strings.HasPrefix(v.Kit.SecretRef, "sn.secret.ref:")
	case "review":
		if v.Request != nil && v.Request.Pending && v.Request.Class == m.C3 && v.Request.Issuer == "Hermes" && v.Request.ID != "" && v.Request.Intent != "" {
			e.pending = *v.Request
			return true
		}
	case "decision":
		if e.target.SourceKind != m.SourceDemo || v.Decision == nil || !v.ReplayRejected || v.Dispatched || e.pending.ID == "" {
			return false
		}
		expected := e.pending.Vote(v.Decision.Approve)
		expected.Banner = m.DemoBanner
		return *v.Decision == expected && expected.Provenance == e.target
	}
	return false
}

// Record copies only completed steps to the corresponding practice or verification bucket.
func (e *Engine) Record(s *preferences.Settings) {
	e.mu.Lock()
	defer e.mu.Unlock()
	for track, steps := range tracks {
		p := s.Tutorials[track]
		if p.DemoCompleted == nil {
			p.DemoCompleted = map[string]bool{}
		}
		if p.RealVerified == nil {
			p.RealVerified = map[string]bool{}
		}
		for _, step := range steps {
			if e.states[step] == Completed {
				if e.target.SourceKind == m.SourceDemo {
					p.DemoCompleted[step] = true
				} else {
					p.RealVerified[step] = true
				}
			}
		}
		s.Tutorials[track] = p
	}
}

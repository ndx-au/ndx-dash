package onboarding

import (
	"context"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"testing"
)

func TestTracks(t *testing.T) {
	d := demo.New(1, nil)
	e := New(d.Source())
	top := d.Topology()
	cap := d.Capabilities().Value
	kit, flow := d.Kit().Value, d.Flow().Value
	run := d.Execution().Value
	log := (<-d.Logs(context.Background())).Value
	lic := d.License().Value
	o := m.Observe(d.Source(), top.ObservedAt, Evidence{Topology: &top.Value, Capabilities: &cap, Kit: &kit, Flow: &flow, Execution: &run, Log: &log, License: &lic})
	o.Verification = m.Verified
	o.Freshness = m.Fresh
	real := d.Source()
	real.SourceKind = m.SourceLive
	live := New(real)
	o.Value.Interaction = "source"
	if live.Evaluate("mesh", "source", o).State != Unavailable {
		t.Fatal("demo accepted on live")
	}
	o.Value.Interaction = ""
	if e.Evaluate("mesh", "source", o).State != Ready {
		t.Fatal()
	}
	o.Freshness = m.Stale
	if e.Evaluate("mesh", "source", o).State != NeedsFreshData {
		t.Fatal()
	}
	o.Freshness = m.Fresh
	o.Value.Interaction = "grant"
	if e.Evaluate("mesh", "source", o).State != InProgress {
		t.Fatal()
	}
	for _, track := range []string{"mesh", "sentinel", "yinyang"} {
		for _, step := range Steps(track) {
			o.Value.Interaction = step
			switch step {
			case "companion":
				d.Companion(true)
				cap = d.Capabilities().Value
			case "review":
				req := d.Request().Value
				o.Value.Request = &req
			case "decision":
				req := o.Value.Request
				decision, err := d.Decide(m.ApprovalDecision{Provenance: d.Source(), ID: req.ID, Intent: req.Intent, Approve: true})
				if err != nil {
					t.Fatal(err)
				}
				o.Value.Decision = &decision.Value
				if e.Evaluate(track, step, o).State != InProgress {
					t.Fatal("missing replay evidence")
				}
				_, err = d.Decide(decision.Value)
				o.Value.ReplayRejected = err == demo.ErrReplay
			}
			if r := e.Evaluate(track, step, o); r.State != Completed || r.Provenance != d.Source() {
				t.Fatal(r)
			}
		}
	}
	v := preferences.Settings{Tutorials: map[string]preferences.Progress{}}
	e.Record(&v)
	for _, p := range v.Tutorials {
		if len(p.DemoCompleted) != 4 || len(p.RealVerified) != 0 {
			t.Fatal(p)
		}
	}
	o.Provenance = real
	o.Value = Evidence{Interaction: "source", Topology: &m.Topology{Peers: []m.Peer{{ID: "test"}}}}
	if live.Evaluate("mesh", "source", o).State != Completed {
		t.Fatal()
	}
	o.Value.Interaction = "skip"
	if live.Evaluate("mesh", "grant", o).State != Skipped {
		t.Fatal()
	}
	live.Record(&v)
	if len(v.Tutorials["mesh"].RealVerified) != 1 {
		t.Fatal(v)
	}
}

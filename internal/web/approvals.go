package web

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
)

type inbox struct {
	Requests        []m.ApprovalRequest
	Banner, Message string
	Now             time.Time
	States          map[string]onboarding.State
}

func (s *server) approvals(w http.ResponseWriter, r *http.Request, a *session) {
	if !auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token")) {
		http.Error(w, "Forbidden", 403)
		return
	}
	if a.source.Reviewer == nil || r.Header.Get("X-Generation") != "" && r.Header.Get("X-Generation") != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Review target unavailable", 409)
		return
	}
	p := a.source.Demo
	out := inbox{Banner: a.target.Banner(), Now: time.Now(), States: a.states}
	var step m.Observation[onboarding.Evidence]
	path := strings.TrimPrefix(r.URL.Path, "/api/approvals")
	switch {
	case r.Method == "GET" && path == "":
		if p != nil {
			o := p.Request()
			out.Now = o.ObservedAt
			out.Requests = []m.ApprovalRequest{o.Value}
			step = evidence(o, onboarding.Evidence{Interaction: "review", Request: &o.Value})
			if a.last.ID == o.Value.ID {
				out.Message = a.last.Receipt()
			}
		} else {
			client, ok := a.source.Reviewer.(*hermes.Client)
			if !ok || client.Source() != a.target {
				http.Error(w, "Invalid source", 409)
				return
			}
			rows, err := client.List()
			if err != nil {
				http.Error(w, err.Error(), 502)
				return
			}
			for _, row := range rows {
				if row.Pending {
					out.Requests = append(out.Requests, row)
				}
			}
		}
		// A badge read must neither grant review credit nor bind a vote.
		if r.URL.Query().Get("count") == "1" {
			count := 0
			for _, row := range out.Requests {
				if row.Pending && row.Expires.After(out.Now) {
					count++
				}
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]int{"pending": count})
			return
		}
		a.reviewed = map[string]m.ApprovalRequest{}
		for _, row := range out.Requests {
			a.reviewed[row.ID] = row
		}
	case r.Method == "POST" && p != nil && (path == "/companion" || path == "/origins"):
		var in request
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.Generation != a.target.Generation {
			http.Error(w, "Target changed", 409)
			return
		}
		if path == "/companion" {
			p.Companion(true)
			o := p.Capabilities()
			step = evidence(o, onboarding.Evidence{Interaction: "companion", Capabilities: &o.Value})
			out.Message = "Sentinel Companion Edition (local snlite · instance " + o.Value.Identity.ID + " · DEMO simulated) · Local-only access · Dynamic triggers disabled · Capabilities: " + strings.Join(o.Value.Features, ", ")
		} else {
			o := p.Kit()
			step = evidence(o, onboarding.Evidence{Interaction: "origins", Kit: &o.Value})
			out.Message = "Customer Sync kit (" + o.Value.Revision + " · DEMO simulated) · Allowed outbound origin: " + o.Value.Origins[0] + " · Opaque secret handle: " + o.Value.SecretRef + " (raw credentials are never exposed)"
		}
	case r.Method == "POST":
		id, action, ok := strings.Cut(strings.TrimPrefix(path, "/"), "/")
		if !ok || action != "decide" && (action != "replay-test" || p == nil) {
			http.NotFound(w, r)
			return
		}
		var d m.ApprovalDecision
		row, found := a.reviewed[id]
		if !found || json.NewDecoder(r.Body).Decode(&d) != nil || d.Provenance != a.target || d != row.Vote(d.Approve) || (p != nil) != strings.HasPrefix(id, "demo-") {
			http.Error(w, "Approval source or intent mismatch", 409)
			return
		}
		if action == "replay-test" && d != a.last {
			http.Error(w, "Record a decision first", 409)
			return
		}
		o, err := a.source.Reviewer.Decide(d)
		if err == demo.ErrReplay && action == "replay-test" {
			out.Message = "ErrReplay · Decision already recorded. Execution has not started"
			break
		}
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		if o.Provenance != a.target || o.Value.Dispatched {
			http.Error(w, "Invalid receipt", 502)
			return
		}
		a.last = d
		out.Message = o.Value.Receipt()
		step = evidence(o, onboarding.Evidence{Interaction: "decision", Decision: &o.Value})
		// Exercise replay only against the isolated simulator.
		if p != nil {
			_, replay := p.Decide(d)
			step.Value.ReplayRejected = replay == demo.ErrReplay
		}
	default:
		http.NotFound(w, r)
		return
	}
	if p != nil && step.Value.Interaction != "" {
		result := a.engine.Evaluate("yinyang", step.Value.Interaction, step)
		a.states[result.Step] = result.State
		s.prefsMu.Lock()
		defer s.prefsMu.Unlock()
		v, err := s.store.Load()
		if err == nil {
			a.engine.Record(&v)
			err = s.store.Save(v)
		}
		if err != nil {
			out.Message += " · Could not save practice progress"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}

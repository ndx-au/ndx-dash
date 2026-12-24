package web

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
)

// supervise enters and returns with the session lock held. Only explicit,
// CSRF-bound inspections are eligible to update the server-side checklist.
func (s *server) supervise(w http.ResponseWriter, r *http.Request, a *session) {
	var reader sentinel.Reader
	var live *sentinel.Client
	if a.source.Demo != nil {
		reader = a.source.Demo
	} else if s.targetClient != nil && a.target.SourceKind == m.SourceLive {
		live = s.targetClient.WithGeneration(a.target.Generation)
		if live.Companion() && sentinel.ValidateCompanionAccess(r.RemoteAddr) != nil {
			http.Error(w, "Companion requires local access", 403)
			return
		}
		reader = live
	} else {
		http.Error(w, "Select Demo Mode or an NDX Sentinel profile", 409)
		return
	}
	if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Target changed", 409)
		return
	}
	inspect := auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token"))
	if a.source.Demo != nil && a.source.Demo.Capabilities().Value.Identity.Product != "server" {
		inspect = false
	}
	record := func(o m.Observation[onboarding.Evidence]) bool {
		if o.Provenance != a.target || o.Freshness != m.Fresh || o.Verification == m.Failed {
			http.Error(w, "NDX Sentinel read unavailable", 502)
			return false
		}
		if !inspect || o.Value.Interaction == "" {
			return true
		}
		step := o.Value.Interaction
		a.states[step] = a.engine.Evaluate("sentinel", step, o).State
		s.prefsMu.Lock()
		defer s.prefsMu.Unlock()
		v, err := s.store.Load()
		if err == nil {
			a.engine.Record(&v)
			err = s.store.Save(v)
		}
		if err != nil {
			http.Error(w, "Cannot save preferences", 500)
			return false
		}
		return true
	}
	enc := json.NewEncoder(w)
	path := strings.TrimPrefix(r.URL.Path, "/api/sentinel/")
	switch path {
	case "overview":
		o := reader.Capabilities()
		if record(evidence(o, onboarding.Evidence{Interaction: "capabilities", Capabilities: &o.Value})) {
			enc.Encode(o)
		}
	case "kits":
		var k m.Observation[m.KitSummary]
		var f m.Observation[m.FlowSummary]
		if live != nil {
			k, f = live.Catalog()
		} else {
			k, f = reader.Kit(), reader.Flow()
		}
		if !record(evidence(f, onboarding.Evidence{})) {
			return
		}
		if record(evidence(k, onboarding.Evidence{Interaction: "kit", Kit: &k.Value, Flow: &f.Value})) {
			enc.Encode(struct {
				Kit  m.Observation[m.KitSummary]
				Flow m.Observation[m.FlowSummary]
			}{k, f})
		}
	case "license":
		o := reader.License()
		if record(evidence(o, onboarding.Evidence{Interaction: "license", License: &o.Value})) {
			enc.Encode(o)
		}
	case "executions":
		o := reader.Execution()
		if record(evidence(o, onboarding.Evidence{})) {
			enc.Encode(o)
		}
	default:
		if !strings.HasPrefix(path, "executions/") || !strings.HasSuffix(path, "/logs") {
			http.NotFound(w, r)
			return
		}
		run := reader.Execution()
		if !record(evidence(run, onboarding.Evidence{})) {
			return
		}
		if path != "executions/"+run.Value.ID+"/logs" {
			http.NotFound(w, r)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		var logs <-chan m.Observation[m.LogEntry]
		if live != nil {
			logs = live.LogsFor(ctx, run.Value.ID)
		} else {
			logs = reader.Logs(ctx)
		}
		done := a.changed
		a.mu.Unlock()
		defer a.mu.Lock()
		first := true
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case line, ok := <-logs:
				if !ok {
					if first {
						http.Error(w, "No logs available", 502)
					}
					return
				}
				a.mu.Lock()
				if done != a.changed {
					a.mu.Unlock()
					return
				}
				if first {
					if !record(evidence(line, onboarding.Evidence{Interaction: "execution", Execution: &run.Value, Log: &line.Value})) {
						a.mu.Unlock()
						return
					}
					w.Header().Set("Content-Type", "application/x-ndjson")
					first = false
				}
				a.mu.Unlock()
				if enc.Encode(line) != nil {
					return
				}
				http.NewResponseController(w).Flush()
			}
		}
	}
}

func evidence[T any](o m.Observation[T], v onboarding.Evidence) m.Observation[onboarding.Evidence] {
	e := m.Observe(o.Provenance, o.ObservedAt, v)
	e.Freshness = o.Freshness
	e.Verification = o.Verification
	return e
}

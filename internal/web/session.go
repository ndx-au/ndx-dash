package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
)

var errHistoryPersist = errors.New("event history persistence failed")

type session struct {
	reviewed      map[string]m.ApprovalRequest
	last          m.ApprovalDecision
	mu            sync.Mutex
	used          time.Time
	csrf          string
	bus           *events.Bus
	clusters      *app.ClusterRegistry
	activeCluster string
	changed       chan struct{}
	source        console.Source
	target        m.Provenance
	original      m.Provenance
	engine        *onboarding.Engine
	states        map[string]onboarding.State
	timeline      []string
}

func (s *server) start() (*session, error) {
	a := &session{csrf: auth.Token(), bus: events.New(64)}
	if len(s.clusters) > 0 && !s.demo {
		reg, err := app.NewClusterRegistry(a.bus, s.clusters...)
		if err != nil {
			return nil, err
		}
		a.clusters = reg
		return a, s.switchCluster(a, s.clusters[0].ID)
	}
	return a, s.switchTo(a, s.demo)
}

func (s *server) switchCluster(a *session, clusterID string) error {
	if s.demo {
		return errors.New("--demo is isolated. Restart without --demo to switch clusters.")
	}
	if a.clusters == nil {
		return app.ErrClusterNotFound
	}
	var target app.Cluster
	found := false
	for _, c := range a.clusters.List() {
		if c.ID == clusterID {
			target = c
			found = true
			break
		}
	}
	if !found {
		return app.ErrClusterNotFound
	}
	var src console.Source
	var original m.Provenance
	var cachedObs ndxip.Observation
	var pinData string
	if target.BundlePath != "" && target.PinPath != "" {
		src = console.Source{Bundle: target.BundlePath, Pin: target.PinPath}
		o, err := src.Read(nil)
		if err != nil {
			return errors.New("Supply a valid public bundle-*.ndx and independent pin.json. Never use state.json or private keys.")
		}
		rawPin, err := os.ReadFile(target.PinPath)
		if err != nil {
			return err
		}
		original = o.Provenance
		cachedObs = o
		pinData = string(rawPin)
	} else {
		return app.ErrUnsupportedCluster
	}
	a.clusters.SyncGeneration(a.target.Generation)
	c, p, err := a.clusters.Switch(clusterID)
	if err != nil {
		return err
	}
	if a.changed != nil {
		close(a.changed)
	}
	a.changed = make(chan struct{})
	a.source, a.target, a.original = src, p, original
	a.activeCluster = c.ID
	a.engine = onboarding.New(p)
	a.states = map[string]onboarding.State{}
	a.timeline = nil
	a.reviewed = nil
	a.last = m.ApprovalDecision{}
	cachedObs.Provenance = p
	if err := a.clusters.SetSnapshot(p, cachedObs); err != nil {
		return err
	}
	if err := a.clusters.SetPin(p, pinData); err != nil {
		return err
	}
	if s.history != nil && p.SourceKind != m.SourceDemo {
		if err := s.history.Append(events.Event{
			Topic:      "cluster",
			Payload:    c.ID,
			Provenance: p,
			Timestamp:  time.Now().UTC(),
		}); err != nil {
			return fmt.Errorf("%w: %v", errHistoryPersist, err)
		}
	}
	return nil
}

func (s *server) switchTo(a *session, practice bool) error {
	var src console.Source
	var p m.Provenance
	generation := a.target.Generation + 1
	switch {
	case practice:
		src.Demo = demo.New(generation, a.bus)
		src.Reviewer = src.Demo
		p = src.Demo.Source()
	case s.demo:
		return errors.New("--demo is isolated. Restart without --demo to use a real target.")
	case a.clusters != nil && len(s.clusters) > 0:
		id := a.activeCluster
		if id == "" {
			id = s.clusters[0].ID
		}
		return s.switchCluster(a, id)
	case s.review != nil:
		client := s.review.WithGeneration(generation)
		src.Reviewer = client
		p = client.Source()
	case s.targetClient != nil:
		p = s.targetClient.Source()
	case s.bundle != "":
		src = console.Source{Bundle: s.bundle, Pin: s.pin}
		o, err := src.Read(nil)
		if err != nil {
			return errors.New("Supply a valid public bundle-*.ndx and independent pin.json. Never use state.json or private keys.")
		}
		p = o.Provenance
	default:
		p = m.Provenance{SourceKind: m.SourceOffline, ProfileID: "disconnected", InstanceID: "none", Generation: generation}
	}
	original := p
	p.Generation = generation
	if err := a.bus.SwitchSource(p); err != nil {
		return err
	}
	if a.clusters != nil {
		a.clusters.SyncGeneration(p.Generation)
		if practice {
			a.activeCluster = ""
		}
	}
	if a.changed != nil {
		close(a.changed)
	}
	a.changed = make(chan struct{})
	a.source, a.target, a.original = src, p, original
	a.engine = onboarding.New(p)
	a.states = map[string]onboarding.State{}
	a.timeline = nil
	a.reviewed = nil
	a.last = m.ApprovalDecision{}
	ev := events.Event{Topic: "source", Payload: "changed", Provenance: p, Timestamp: time.Now()}
	if s.history != nil && p.SourceKind != m.SourceDemo {
		if err := s.history.Append(ev); err != nil {
			return fmt.Errorf("%w: %v", errHistoryPersist, err)
		}
	}
	return a.bus.Publish(ev)
}

func observationFreshAt(obs ndxip.Observation, now time.Time) bool {
	if obs.Freshness != m.Fresh || obs.ObservedAt.IsZero() || now.Sub(obs.ObservedAt) > time.Second {
		return false
	}
	for _, exp := range obs.Value.Expiry {
		if !exp.Expires.IsZero() && !exp.Expires.After(now) {
			return false
		}
	}
	return true
}

func (a *session) read(q *m.Query) (ndxip.Observation, error) {
	if a.source.Demo == nil && a.source.Bundle == "" {
		return m.Observe(a.target, time.Now(), m.Topology{}), nil
	}
	now := time.Now()
	if q == nil && a.clusters != nil && a.activeCluster != "" {
		if cached, ok := a.clusters.Snapshot(); ok {
			if obs, ok := cached.(ndxip.Observation); ok && obs.Provenance == a.target && observationFreshAt(obs, now) {
				return obs, nil
			}
		}
	}
	o, err := a.source.Read(q)
	if err != nil || o.Provenance != a.original {
		return ndxip.Observation{}, events.ErrSource
	}
	o.Provenance = a.target
	if q == nil && a.clusters != nil && a.activeCluster != "" {
		if err := a.clusters.SetSnapshot(a.target, o); err != nil {
			return ndxip.Observation{}, err
		}
	}
	return o, nil
}

func (a *session) stream(w http.ResponseWriter, r *http.Request) {
	var last uint64
	if id := r.Header.Get("Last-Event-ID"); id != "" {
		var err error
		last, err = strconv.ParseUint(id, 10, 64)
		if err != nil {
			http.Error(w, "Invalid cursor", 400)
			return
		}
	}
	a.mu.Lock()
	p, done := a.target, a.changed
	a.mu.Unlock()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	for {
		batch, err := a.bus.Replay(p, last)
		if err != nil {
			if errors.Is(err, events.ErrGap) {
				fmt.Fprint(w, "event: resync\ndata: {}\n\n")
			}
			return
		}
		for _, e := range batch {
			select {
			case <-done:
				return
			default:
			}
			data, _ := json.Marshal(e)
			rc.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err = fmt.Fprintf(w, "id: %d\nevent: %s\ndata: %s\n\n", e.ID, e.Topic, data); err != nil {
				return
			}
			last = e.ID
		}
		if rc.Flush() != nil {
			return
		}
		rc.SetWriteDeadline(time.Time{})
		select {
		case <-r.Context().Done():
			return
		case <-done:
			return
		case <-tick.C:
		}
	}
}

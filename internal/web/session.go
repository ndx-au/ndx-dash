package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
)

type session struct {
	reviewed map[string]m.ApprovalRequest
	last     m.ApprovalDecision
	mu       sync.Mutex
	used     time.Time
	csrf     string
	bus      *events.Bus
	changed  chan struct{}
	source   console.Source
	target   m.Provenance
	original m.Provenance
	engine   *onboarding.Engine
	states   map[string]onboarding.State
	timeline []string
}

func (s *server) start() (*session, error) {
	a := &session{csrf: auth.Token(), bus: events.New(64)}
	return a, s.switchTo(a, s.demo)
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
	return a.bus.Publish(events.Event{Topic: "source", Payload: "changed", Provenance: p, Timestamp: time.Now()})
}

func (a *session) read(q *m.Query) (ndxip.Observation, error) {
	if a.source.Demo == nil && a.source.Bundle == "" {
		return m.Observe(a.target, time.Now(), m.Topology{}), nil
	}
	o, err := a.source.Read(q)
	if err != nil || o.Provenance != a.original {
		return ndxip.Observation{}, events.ErrSource
	}
	o.Provenance = a.target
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

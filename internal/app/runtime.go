package app

import (
	"errors"
	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/hints"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"sync"
)

type Active struct {
	Source    model.Provenance
	Providers capabilities.Registry
	Demo      *demo.Provider
	Tutorial  *onboarding.Engine
}
type Runtime struct {
	mu          sync.RWMutex
	active      Active
	isolated    bool
	profiles    profiles.Store
	Preferences preferences.Store
	Hints       []hints.Hint
	Events      *events.Bus
}

func New(s profiles.Store, p preferences.Store) *Runtime {
	return &Runtime{profiles: s, Preferences: p, Hints: hints.Catalog(), Events: events.New(128)}
}
func NewDemo() *Runtime {
	r := New(profiles.Store{}, preferences.Store{})
	r.isolated = true
	r.TryDemo()
	return r
}
func (r *Runtime) Current() Active { r.mu.RLock(); defer r.mu.RUnlock(); return r.active }
func (r *Runtime) TryDemo() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d := demo.New(r.active.Source.Generation+1, r.Events)
	return r.activate(d.Source(), d.Registry(), d)
}
func (r *Runtime) SwitchReal(p model.Provenance, providers capabilities.Registry) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.isolated || p.SourceKind == model.SourceDemo {
		return errors.New("invalid real source")
	}
	for _, provider := range []any{providers.TopologyReader, providers.ExecutionReader, providers.LogStreamer, providers.ApprovalReviewer, providers.LicenseStatusReader} {
		if _, ok := provider.(*demo.Provider); ok {
			return errors.New("demo provider in real registry")
		}
	}
	return r.activate(p, providers, nil)
}
func (r *Runtime) activate(p model.Provenance, c capabilities.Registry, d *demo.Provider) error {
	if err := r.Events.SwitchSource(p); err != nil {
		return err
	}
	r.active = Active{p, c, d, onboarding.New(p)}
	return nil
}

// ActiveProfile permits credential access only for the selected live generation.
func (r *Runtime) ActiveProfile(p model.Provenance) (profiles.Metadata, []byte, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.isolated || p.SourceKind != model.SourceLive || p != r.active.Source {
		return profiles.Metadata{}, nil, events.ErrSource
	}
	return r.profiles.Load(p.ProfileID)
}

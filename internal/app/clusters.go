package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

var (
	ErrClusterNotFound    = errors.New("cluster not found")
	ErrClusterInvalid     = errors.New("invalid cluster configuration")
	ErrClusterDuplicate   = errors.New("duplicate cluster id")
	ErrDuplicateProfile   = errors.New("duplicate cluster profile id")
	ErrUnsupportedCluster = errors.New("cluster requires offline bundle and pin")
)

// Cluster describes a configured network/cluster target for multi-cluster switching.
type Cluster struct {
	ID         string           `json:"id"`
	Name       string           `json:"name"`
	Kind       string           `json:"kind"`
	BundlePath string           `json:"bundle_path,omitempty"`
	PinPath    string           `json:"pin_path,omitempty"`
	Streams    []string         `json:"streams,omitempty"`
	Provenance model.Provenance `json:"provenance"`
}

// ClusterRegistry manages isolated multi-cluster switching with generation bumps and subscription cancellation.
type ClusterRegistry struct {
	mu         sync.RWMutex
	order      []string
	clusters   map[string]Cluster
	byProfile  map[string]string
	activeID   string
	activeProv model.Provenance
	generation uint64
	bus        *events.Bus
	changed    chan struct{}
	snapshots  map[string]any
	pins       map[string]string
}

// NewClusterRegistry creates a registry bound to bus and registers initial clusters.
func NewClusterRegistry(bus *events.Bus, initial ...Cluster) (*ClusterRegistry, error) {
	if bus == nil {
		bus = events.New(128)
	}
	r := &ClusterRegistry{
		clusters:  make(map[string]Cluster),
		byProfile: make(map[string]string),
		bus:       bus,
		changed:   make(chan struct{}),
		snapshots: make(map[string]any),
		pins:      make(map[string]string),
	}
	for _, c := range initial {
		if err := r.Add(c); err != nil {
			return nil, err
		}
	}
	return r, nil
}

// LoadClustersFile loads a JSON array of Cluster definitions from a private 0700/0600 file.
func LoadClustersFile(path string) ([]Cluster, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrInvalid
	}
	d, err := privatefile.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	raw, err := d.Read(filepath.Base(path))
	if err != nil {
		return nil, err
	}
	var out []Cluster
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrClusterInvalid
	}
	return out, nil
}

// Add registers a cluster definition.
func (r *ClusterRegistry) Add(c Cluster) error {
	if c.ID == "" {
		return ErrClusterInvalid
	}
	if c.Name == "" {
		c.Name = c.ID
	}
	if c.Kind == "" {
		c.Kind = "ndxip"
	}
	if c.Provenance.SourceKind == 0 {
		c.Provenance.SourceKind = model.SourceOffline
	}
	if c.Provenance.ProfileID == "" {
		c.Provenance.ProfileID = c.ID
	}
	if c.Provenance.InstanceID == "" {
		c.Provenance.InstanceID = c.Name
	}
	if c.Provenance.Generation == 0 {
		c.Provenance.Generation = 1
	}
	if !c.Provenance.Valid() {
		return ErrClusterInvalid
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.clusters[c.ID]; exists {
		return ErrClusterDuplicate
	}
	if _, exists := r.byProfile[c.Provenance.ProfileID]; exists {
		return ErrDuplicateProfile
	}
	r.order = append(r.order, c.ID)
	r.clusters[c.ID] = c
	r.byProfile[c.Provenance.ProfileID] = c.ID
	return nil
}

// List returns all registered clusters in registration order.
func (r *ClusterRegistry) List() []Cluster {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Cluster, 0, len(r.order))
	for _, id := range r.order {
		c := r.clusters[id]
		if id == r.activeID && r.activeProv.Valid() {
			c.Provenance = r.activeProv
		}
		out = append(out, c)
	}
	return out
}

// Count returns the number of registered clusters.
func (r *ClusterRegistry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.order)
}

// Active returns the currently active cluster and its active provenance.
func (r *ClusterRegistry) Active() (Cluster, model.Provenance, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.activeID == "" {
		return Cluster{}, model.Provenance{}, false
	}
	c := r.clusters[r.activeID]
	c.Provenance = r.activeProv
	return c, r.activeProv, true
}

// Subscribe returns the active provenance and a channel closed when the cluster switches.
func (r *ClusterRegistry) Subscribe() (model.Provenance, <-chan struct{}) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.activeProv, r.changed
}

// SyncGeneration ensures the registry's monotonic generation counter is at least gen.
func (r *ClusterRegistry) SyncGeneration(gen uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if gen > r.generation {
		r.generation = gen
	}
}

// Switch activates cluster id, cancelling prior subscriptions and bumping bus generation.
func (r *ClusterRegistry) Switch(id string) (Cluster, model.Provenance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c, ok := r.clusters[id]
	if !ok {
		return Cluster{}, model.Provenance{}, ErrClusterNotFound
	}
	r.generation++
	p := c.Provenance
	p.Generation = r.generation
	if err := r.bus.SwitchSource(p); err != nil {
		return Cluster{}, model.Provenance{}, err
	}
	close(r.changed)
	r.changed = make(chan struct{})
	r.activeID = id
	r.activeProv = p
	c.Provenance = p
	_ = r.bus.Publish(events.Event{
		Provenance: p,
		Topic:      "cluster",
		Payload:    id,
		Timestamp:  time.Now().UTC(),
	})
	return c, p, nil
}

// Next cycles to the next registered cluster in order.
func (r *ClusterRegistry) Next() (Cluster, model.Provenance, error) {
	r.mu.RLock()
	if len(r.order) == 0 {
		r.mu.RUnlock()
		return Cluster{}, model.Provenance{}, ErrClusterNotFound
	}
	nextID := r.order[0]
	for i, id := range r.order {
		if id == r.activeID {
			nextID = r.order[(i+1)%len(r.order)]
			break
		}
	}
	r.mu.RUnlock()
	return r.Switch(nextID)
}

// PublishEvent publishes e through the registry's bus, rejecting late events from previous clusters.
func (r *ClusterRegistry) PublishEvent(e events.Event) error {
	return r.bus.Publish(e)
}

// SetSnapshot stores a cached snapshot strictly isolated under the active cluster's ID.
func (r *ClusterRegistry) SetSnapshot(p model.Provenance, snap any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !p.Valid() || p != r.activeProv || r.activeID == "" {
		return events.ErrSource
	}
	r.snapshots[r.activeID] = snap
	return nil
}

// Snapshot retrieves the isolated cached snapshot for the currently active cluster.
func (r *ClusterRegistry) Snapshot() (any, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.activeID == "" {
		return nil, false
	}
	v, ok := r.snapshots[r.activeID]
	return v, ok
}

// SetPin stores a pin digest isolated per cluster ID, rejecting non-active or demo provenance.
func (r *ClusterRegistry) SetPin(p model.Provenance, pin string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !p.Valid() || p.SourceKind == model.SourceDemo || p != r.activeProv || r.activeID == "" {
		return events.ErrSource
	}
	r.pins[r.activeID] = pin
	return nil
}

// Pin retrieves the isolated pin digest for the active cluster.
func (r *ClusterRegistry) Pin() (string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.activeID == "" {
		return "", false
	}
	v, ok := r.pins[r.activeID]
	return v, ok
}

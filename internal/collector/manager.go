package collector

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
)

const (
	defaultMaxConcurrency = 8
	defaultInterval       = 15 * time.Second
	defaultBaseBackoff    = 1 * time.Second
	defaultMaxBackoff     = 60 * time.Second
)

var (
	// ErrClosed is returned when mutating a closed Manager.
	ErrClosed = errors.New("collector manager is closed")
	// ErrSourceModeMismatch is returned when a target or result violates
	// SourceDemo vs SourceLive isolation.
	ErrSourceModeMismatch = errors.New("source mode mismatch")
)

// CollectResult carries one completed collection attempt's payload and metadata.
type CollectResult struct {
	Value          any
	SourceKind     model.SourceKind
	Verification   model.VerificationState
	Freshness      model.Freshness
	SourceRevision string
	ViewSequence   uint64
	Generation     uint64
}

// CollectFunc executes one bounded collection attempt against target.
type CollectFunc func(ctx context.Context, target model.Target) (CollectResult, error)

// TargetSpec registers a target with its collection loop parameters.
type TargetSpec struct {
	Target   model.Target
	Mode     model.SourceKind
	Interval time.Duration
	Collect  CollectFunc
}

// TargetState holds the independent per-target observation health, version,
// and last-known-good payload.
type TargetState struct {
	Target            model.Target             `json:"target"`
	Mode              model.SourceKind         `json:"mode"`
	Freshness         model.Freshness          `json:"freshness"`
	Verification      model.VerificationState  `json:"verification"`
	LastAttempt       time.Time                `json:"last_attempt,omitempty"`
	LastSuccess       time.Time                `json:"last_success,omitempty"`
	ConsecutiveErrors int                      `json:"consecutive_errors"`
	LastError         string                   `json:"last_error,omitempty"`
	Version           model.ObservationVersion `json:"version"`
	Payload           any                      `json:"-"`
	HasData           bool                     `json:"has_data"`
}

func (s TargetState) clone() TargetState {
	out := s
	out.Target.Tags = slices.Clone(s.Target.Tags)
	return out
}

// JitterFunc computes a deterministic or randomized jitter offset for a given
// consecutive error attempt and base backoff delay.
type JitterFunc func(attempt int, delay time.Duration) time.Duration

// Config configures a bounded multi-target Manager.
type Config struct {
	Mode            model.SourceKind
	MaxConcurrency  int
	DefaultInterval time.Duration
	CollectTimeout  time.Duration
	BaseBackoff     time.Duration
	MaxBackoff      time.Duration
	Jitter          JitterFunc
	Now             func() time.Time
	OnUpdate        func(TargetState)
}

type targetEntry struct {
	spec    TargetSpec
	cancel  context.CancelFunc
	done    chan struct{}
	trigger chan struct{}
	state   TargetState
}

// Manager coordinates bounded concurrent collection across multiple targets
// with strict SourceDemo/SourceLive isolation, per-target backoff, and
// last-known-good stale retention.
type Manager struct {
	mode            model.SourceKind
	maxConcurrency  int
	defaultInterval time.Duration
	collectTimeout  time.Duration
	baseBackoff     time.Duration
	maxBackoff      time.Duration
	jitter          JitterFunc
	now             func() time.Time
	onUpdate        func(TargetState)

	baseCtx    context.Context
	baseCancel context.CancelFunc
	sem        chan struct{}
	wg         sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	entries map[string]*targetEntry
}

// NewManager creates a Manager locked to a single SourceKind (SourceDemo,
// SourceOffline, or SourceLive).
func NewManager(cfg Config) (*Manager, error) {
	if cfg.Mode < model.SourceDemo || cfg.Mode > model.SourceLive {
		return nil, fmt.Errorf("invalid source mode %d", cfg.Mode)
	}
	maxConc := cfg.MaxConcurrency
	if maxConc <= 0 {
		maxConc = defaultMaxConcurrency
	}
	defInterval := cfg.DefaultInterval
	if defInterval <= 0 {
		defInterval = defaultInterval
	}
	baseBackoff := cfg.BaseBackoff
	if baseBackoff <= 0 {
		baseBackoff = defaultBaseBackoff
	}
	maxBackoff := cfg.MaxBackoff
	if maxBackoff <= 0 {
		maxBackoff = defaultMaxBackoff
	}
	if maxBackoff < baseBackoff {
		maxBackoff = baseBackoff
	}
	jitter := cfg.Jitter
	if jitter == nil {
		jitter = defaultJitter
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		mode:            cfg.Mode,
		maxConcurrency:  maxConc,
		defaultInterval: defInterval,
		collectTimeout:  cfg.CollectTimeout,
		baseBackoff:     baseBackoff,
		maxBackoff:      maxBackoff,
		jitter:          jitter,
		now:             nowFn,
		onUpdate:        cfg.OnUpdate,
		baseCtx:         ctx,
		baseCancel:      cancel,
		sem:             make(chan struct{}, maxConc),
		entries:         make(map[string]*targetEntry),
	}, nil
}

func defaultJitter(_ int, delay time.Duration) time.Duration {
	if delay <= 0 {
		return 0
	}
	quarter := delay / 4
	if quarter <= 0 {
		return 0
	}
	return time.Duration(rand.Int64N(int64(quarter)))
}

// Mode returns the SourceKind this manager is strictly isolated to.
func (m *Manager) Mode() model.SourceKind {
	return m.mode
}

// NextBackoff calculates the exponential backoff delay (plus jitter) for a
// given consecutive error count (>= 1).
func (m *Manager) NextBackoff(consecutiveErrors int) time.Duration {
	if consecutiveErrors <= 0 {
		return m.baseBackoff
	}
	delay := m.baseBackoff
	for i := 1; i < consecutiveErrors; i++ {
		if delay >= m.maxBackoff/2 {
			delay = m.maxBackoff
			break
		}
		delay *= 2
	}
	if delay > m.maxBackoff {
		delay = m.maxBackoff
	}
	j := m.jitter(consecutiveErrors, delay)
	total := delay + j
	if total < 0 {
		return delay
	}
	return total
}

// UpsertTarget registers a new target or atomically replaces an existing
// target's configuration, cancelling and draining the old worker before
// starting the new one.
func (m *Manager) UpsertTarget(spec TargetSpec) error {
	if spec.Target.ID == "" {
		return errors.New("missing target ID")
	}
	if spec.Collect == nil {
		return errors.New("missing collect function")
	}
	if spec.Mode != m.mode {
		return fmt.Errorf("%w: manager mode %d rejects target mode %d", ErrSourceModeMismatch, m.mode, spec.Mode)
	}
	if spec.Interval <= 0 {
		spec.Interval = m.defaultInterval
	}
	spec.Target.Tags = slices.Clone(spec.Target.Tags)

	for {
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return ErrClosed
		}
		if old, exists := m.entries[spec.Target.ID]; exists {
			old.cancel()
			delete(m.entries, spec.Target.ID)
			m.mu.Unlock()
			<-old.done
			continue
		}

		workerCtx, cancel := context.WithCancel(m.baseCtx)
		entry := &targetEntry{
			spec:    spec,
			cancel:  cancel,
			done:    make(chan struct{}),
			trigger: make(chan struct{}, 1),
			state: TargetState{
				Target:       spec.Target,
				Mode:         spec.Mode,
				Freshness:    model.Unknown,
				Verification: model.Unverified,
			},
		}
		m.entries[spec.Target.ID] = entry
		m.wg.Add(1)
		go m.runWorker(workerCtx, entry)
		m.mu.Unlock()
		return nil
	}
}

// RemoveTarget cancels the target's worker, waits for it to exit cleanly, and
// removes its state from the manager.
func (m *Manager) RemoveTarget(targetID string) bool {
	m.mu.Lock()
	entry, ok := m.entries[targetID]
	if ok {
		entry.cancel()
		delete(m.entries, targetID)
	}
	m.mu.Unlock()
	if !ok {
		return false
	}
	<-entry.done
	return true
}

// TriggerNow requests an immediate collection cycle for targetID if registered.
func (m *Manager) TriggerNow(targetID string) bool {
	m.mu.Lock()
	entry, ok := m.entries[targetID]
	m.mu.Unlock()
	if !ok {
		return false
	}
	select {
	case entry.trigger <- struct{}{}:
	default:
	}
	return true
}

// State returns a snapshot copy of targetID's current TargetState.
func (m *Manager) State(targetID string) (TargetState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[targetID]
	if !ok {
		return TargetState{}, false
	}
	return entry.state.clone(), true
}

// Snapshot returns a copy of all active targets' states.
func (m *Manager) Snapshot() map[string]TargetState {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]TargetState, len(m.entries))
	for id, entry := range m.entries {
		out[id] = entry.state.clone()
	}
	return out
}

// Close cancels all target workers and blocks until every goroutine exits.
func (m *Manager) Close() error {
	m.mu.Lock()
	alreadyClosed := m.closed
	m.closed = true
	m.mu.Unlock()

	if !alreadyClosed {
		m.baseCancel()
	}
	m.wg.Wait()
	return nil
}

func (m *Manager) runWorker(ctx context.Context, entry *targetEntry) {
	defer func() {
		close(entry.done)
		m.wg.Done()
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		wait := m.collectOnce(ctx, entry)
		if ctx.Err() != nil {
			return
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-entry.trigger:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-timer.C:
		}
	}
}

func (m *Manager) collectOnce(ctx context.Context, entry *targetEntry) time.Duration {
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return 0
	}
	defer func() { <-m.sem }()

	attemptCtx := ctx
	var cancel context.CancelFunc
	if m.collectTimeout > 0 {
		attemptCtx, cancel = context.WithTimeout(ctx, m.collectTimeout)
		defer cancel()
	}

	res, err := entry.spec.Collect(attemptCtx, entry.spec.Target)
	if ctx.Err() != nil {
		// Parent worker context was cancelled (removed or manager closing).
		return 0
	}
	if err == nil && res.SourceKind != 0 && res.SourceKind != m.mode {
		err = fmt.Errorf("%w: result mode %d does not match manager mode %d", ErrSourceModeMismatch, res.SourceKind, m.mode)
	}

	now := m.now()
	var updated TargetState
	var notify bool
	var nextWait time.Duration

	m.mu.Lock()
	if m.entries[entry.spec.Target.ID] == entry {
		entry.state.LastAttempt = now
		if err != nil {
			entry.state.ConsecutiveErrors++
			entry.state.LastError = err.Error()
			if entry.state.HasData {
				// Retain last-known-good payload, version, and LastSuccess; mark Stale.
				entry.state.Freshness = model.Stale
			} else {
				entry.state.Freshness = model.Unknown
			}
			nextWait = m.NextBackoff(entry.state.ConsecutiveErrors)
		} else {
			entry.state.ConsecutiveErrors = 0
			entry.state.LastError = ""
			entry.state.LastSuccess = now
			if res.Freshness != model.Unknown {
				entry.state.Freshness = res.Freshness
			} else {
				entry.state.Freshness = model.Fresh
			}
			entry.state.Verification = res.Verification
			entry.state.Version.CollectionEpoch++
			entry.state.Version.SourceRevision = res.SourceRevision
			entry.state.Version.ViewSequence = res.ViewSequence
			entry.state.Version.Generation = res.Generation
			entry.state.Payload = res.Value
			entry.state.HasData = true
			nextWait = entry.spec.Interval
		}
		updated = entry.state.clone()
		notify = m.onUpdate != nil
	}
	m.mu.Unlock()

	if notify {
		m.onUpdate(updated)
	}
	return nextWait
}

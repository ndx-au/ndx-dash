package collector

import (
	"context"
	"errors"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
)

func waitUntil(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %v", timeout)
}

func TestSlowTargetDoesNotDelayHealthyTargets(t *testing.T) {
	mgr, err := NewManager(Config{
		Mode:           model.SourceLive,
		MaxConcurrency: 2,
		BaseBackoff:    10 * time.Millisecond,
		MaxBackoff:     50 * time.Millisecond,
		Jitter:         func(int, time.Duration) time.Duration { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	slowStarted := make(chan struct{}, 1)
	err = mgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "slow-1", Kind: model.TargetSentinelServer, Name: "Slow"},
		Mode:     model.SourceLive,
		Interval: 20 * time.Millisecond,
		Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
			select {
			case slowStarted <- struct{}{}:
			default:
			}
			// Hang until cancelled by RemoveTarget or Close.
			<-ctx.Done()
			return CollectResult{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait until the slow target is actively holding one slot.
	select {
	case <-slowStarted:
	case <-time.After(time.Second):
		t.Fatal("slow target never started")
	}

	var healthyRuns atomic.Int64
	err = mgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "healthy-1", Kind: model.TargetSentinelServer, Name: "Healthy"},
		Mode:     model.SourceLive,
		Interval: 10 * time.Millisecond,
		Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
			n := healthyRuns.Add(1)
			return CollectResult{
				Value:          n,
				SourceKind:     model.SourceLive,
				Verification:   model.Verified,
				SourceRevision: "rev-1",
				Generation:     uint64(n),
			}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Healthy target must complete multiple cycles while slow target remains hung.
	waitUntil(t, time.Second, func() bool {
		st, ok := mgr.State("healthy-1")
		return ok && st.Freshness == model.Fresh && st.Version.CollectionEpoch >= 3
	})

	st, ok := mgr.State("healthy-1")
	if !ok || st.Verification != model.Verified || !st.HasData || st.ConsecutiveErrors != 0 {
		t.Fatalf("unexpected healthy state: %+v", st)
	}
	slowState, ok := mgr.State("slow-1")
	if !ok || slowState.Freshness != model.Unknown || slowState.HasData {
		t.Fatalf("expected slow target to remain unknown/empty, got %+v", slowState)
	}
}

func TestMaxConcurrencyEnforced(t *testing.T) {
	const limit = 2
	mgr, err := NewManager(Config{
		Mode:           model.SourceLive,
		MaxConcurrency: limit,
		Jitter:         func(int, time.Duration) time.Duration { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	var current, peak atomic.Int32
	for i := 0; i < 6; i++ {
		id := "t-" + string(rune('a'+i))
		err := mgr.UpsertTarget(TargetSpec{
			Target:   model.Target{ID: id, Kind: model.TargetDirectory, Name: id},
			Mode:     model.SourceLive,
			Interval: 15 * time.Millisecond,
			Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
				cur := current.Add(1)
				for {
					p := peak.Load()
					if cur <= p || peak.CompareAndSwap(p, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				current.Add(-1)
				return CollectResult{Value: target.ID, SourceKind: model.SourceLive, Verification: model.Verified}, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	waitUntil(t, 2*time.Second, func() bool {
		snap := mgr.Snapshot()
		if len(snap) != 6 {
			return false
		}
		for _, st := range snap {
			if st.Version.CollectionEpoch < 1 {
				return false
			}
		}
		return true
	})

	if got := peak.Load(); got > limit {
		t.Fatalf("peak concurrency = %d, exceeded MaxConcurrency %d", got, limit)
	}
}

func TestTransientFailureRetainsLastKnownGoodAsStaleAndRecovers(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC).UnixNano())

	mgr, err := NewManager(Config{
		Mode:        model.SourceLive,
		BaseBackoff: 10 * time.Millisecond,
		MaxBackoff:  40 * time.Millisecond,
		Jitter:      func(int, time.Duration) time.Duration { return 0 },
		Now:         func() time.Time { return time.Unix(0, clock.Add(int64(time.Second))).UTC() },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	var phase atomic.Int32 // 0=succeed, 1=fail, 2=recover
	err = mgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "dir-1", Kind: model.TargetDirectory, Name: "Dir 1"},
		Mode:     model.SourceLive,
		Interval: 10 * time.Millisecond,
		Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
			switch phase.Load() {
			case 0:
				return CollectResult{
					Value:          "good-v1",
					SourceKind:     model.SourceLive,
					Verification:   model.Verified,
					SourceRevision: "r1",
					ViewSequence:   10,
					Generation:     100,
				}, nil
			case 1:
				return CollectResult{}, errors.New("dial timeout")
			default:
				return CollectResult{
					Value:          "good-v2",
					SourceKind:     model.SourceLive,
					Verification:   model.Verified,
					SourceRevision: "r2",
					ViewSequence:   11,
					Generation:     101,
				}, nil
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for initial healthy observation.
	waitUntil(t, time.Second, func() bool {
		st, ok := mgr.State("dir-1")
		return ok && st.Freshness == model.Fresh && st.Payload == "good-v1"
	})
	first, _ := mgr.State("dir-1")

	// Induce transient error.
	phase.Store(1)
	mgr.TriggerNow("dir-1")
	waitUntil(t, time.Second, func() bool {
		st, ok := mgr.State("dir-1")
		return ok && st.ConsecutiveErrors >= 1
	})

	stale, _ := mgr.State("dir-1")
	if stale.Freshness != model.Stale {
		t.Fatalf("Freshness = %v, want Stale", stale.Freshness)
	}
	if !stale.HasData || stale.Payload != "good-v1" {
		t.Fatalf("transient failure erased last-known-good payload: %+v", stale)
	}
	if stale.Version.SourceRevision != "r1" || stale.Version.Generation != 100 || stale.Version.ViewSequence != 10 {
		t.Fatalf("transient failure erased last-known-good version: %+v", stale.Version)
	}
	if !stale.LastSuccess.Equal(first.LastSuccess) && stale.LastSuccess.IsZero() {
		t.Fatalf("LastSuccess was lost on transient failure: %+v", stale)
	}
	if stale.LastError != "dial timeout" {
		t.Fatalf("LastError = %q, want %q", stale.LastError, "dial timeout")
	}

	// Recover and confirm Fresh + cleared errors + bumped epoch.
	phase.Store(2)
	mgr.TriggerNow("dir-1")
	waitUntil(t, time.Second, func() bool {
		st, ok := mgr.State("dir-1")
		return ok && st.Freshness == model.Fresh && st.Payload == "good-v2"
	})
	recovered, _ := mgr.State("dir-1")
	if recovered.ConsecutiveErrors != 0 || recovered.LastError != "" {
		t.Fatalf("expected cleared error state after recovery: %+v", recovered)
	}
	if recovered.Version.CollectionEpoch <= stale.Version.CollectionEpoch || recovered.Version.Generation != 101 {
		t.Fatalf("expected bumped epoch/generation after recovery: %+v", recovered.Version)
	}
}

func TestExponentialBackoffWithDeterministicJitter(t *testing.T) {
	mgr, err := NewManager(Config{
		Mode:        model.SourceLive,
		BaseBackoff: 100 * time.Millisecond,
		MaxBackoff:  500 * time.Millisecond,
		Jitter: func(attempt int, delay time.Duration) time.Duration {
			return time.Duration(attempt) * 7 * time.Millisecond
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()

	want := []time.Duration{
		100*time.Millisecond + 7*time.Millisecond,  // attempt 1: 100ms + 7ms
		200*time.Millisecond + 14*time.Millisecond, // attempt 2: 200ms + 14ms
		400*time.Millisecond + 21*time.Millisecond, // attempt 3: 400ms + 21ms
		500*time.Millisecond + 28*time.Millisecond, // attempt 4: capped 500ms + 28ms
		500*time.Millisecond + 35*time.Millisecond, // attempt 5: capped 500ms + 35ms
	}
	for i, w := range want {
		if got := mgr.NextBackoff(i + 1); got != w {
			t.Errorf("NextBackoff(%d) = %v, want %v", i+1, got, w)
		}
	}
}

func TestDemoLiveIsolationFailsClosed(t *testing.T) {
	liveMgr, err := NewManager(Config{Mode: model.SourceLive})
	if err != nil {
		t.Fatal(err)
	}
	defer liveMgr.Close()

	demoMgr, err := NewManager(Config{Mode: model.SourceDemo})
	if err != nil {
		t.Fatal(err)
	}
	defer demoMgr.Close()

	noop := func(context.Context, model.Target) (CollectResult, error) {
		return CollectResult{}, nil
	}

	// Demo target rejected in live manager.
	if err := liveMgr.UpsertTarget(TargetSpec{
		Target:  model.Target{ID: "d1", Kind: model.TargetMesh},
		Mode:    model.SourceDemo,
		Collect: noop,
	}); !errors.Is(err, ErrSourceModeMismatch) {
		t.Fatalf("expected ErrSourceModeMismatch for demo target in live manager, got %v", err)
	}

	// Live target rejected in demo manager.
	if err := demoMgr.UpsertTarget(TargetSpec{
		Target:  model.Target{ID: "l1", Kind: model.TargetMesh},
		Mode:    model.SourceLive,
		Collect: noop,
	}); !errors.Is(err, ErrSourceModeMismatch) {
		t.Fatalf("expected ErrSourceModeMismatch for live target in demo manager, got %v", err)
	}

	// Cross-source result contamination rejected fail-closed at collection time.
	err = liveMgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "contaminated", Kind: model.TargetMesh},
		Mode:     model.SourceLive,
		Interval: 20 * time.Millisecond,
		Collect: func(context.Context, model.Target) (CollectResult, error) {
			return CollectResult{Value: "synthetic", SourceKind: model.SourceDemo, Verification: model.Verified}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	waitUntil(t, time.Second, func() bool {
		st, ok := liveMgr.State("contaminated")
		return ok && st.ConsecutiveErrors >= 1
	})
	st, _ := liveMgr.State("contaminated")
	if st.HasData || st.Payload != nil || st.Freshness != model.Unknown {
		t.Fatalf("contaminated demo result leaked into live manager: %+v", st)
	}

	// Invalid manager mode rejected.
	if _, err := NewManager(Config{Mode: 0}); err == nil {
		t.Fatal("expected invalid SourceKind 0 to be rejected")
	}
}

func TestReconfigureRemoveAndCleanShutdownZeroGoroutineLeak(t *testing.T) {
	// Stabilize baseline goroutine count.
	runtime.GC()
	time.Sleep(15 * time.Millisecond)
	baseline := runtime.NumGoroutine()

	mgr, err := NewManager(Config{
		Mode:           model.SourceDemo,
		MaxConcurrency: 4,
		Jitter:         func(int, time.Duration) time.Duration { return 0 },
	})
	if err != nil {
		t.Fatal(err)
	}

	startedOld := make(chan struct{})
	cancelledOld := make(chan struct{}, 1)
	err = mgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "t1", Kind: model.TargetSentinelServer, Name: "v1"},
		Mode:     model.SourceDemo,
		Interval: time.Hour,
		Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
			close(startedOld)
			<-ctx.Done()
			cancelledOld <- struct{}{}
			return CollectResult{}, ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-startedOld:
	case <-time.After(time.Second):
		t.Fatal("old worker never entered Collect")
	}

	// Reconfiguring t1 must cancel old worker and start new worker cleanly.
	err = mgr.UpsertTarget(TargetSpec{
		Target:   model.Target{ID: "t1", Kind: model.TargetSentinelServer, Name: "v2"},
		Mode:     model.SourceDemo,
		Interval: 20 * time.Millisecond,
		Collect: func(ctx context.Context, target model.Target) (CollectResult, error) {
			return CollectResult{Value: target.Name, SourceKind: model.SourceDemo, Verification: model.Verified}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-cancelledOld:
	default:
		t.Fatal("expected old worker context to have been cancelled before UpsertTarget returned")
	}

	waitUntil(t, time.Second, func() bool {
		st, ok := mgr.State("t1")
		return ok && st.Payload == "v2" && st.Freshness == model.Fresh
	})

	// Add several hanging targets to prove Close cancels and drains all of them.
	for i := 0; i < 4; i++ {
		id := "hang-" + string(rune('a'+i))
		if err := mgr.UpsertTarget(TargetSpec{
			Target:   model.Target{ID: id, Kind: model.TargetRelay},
			Mode:     model.SourceDemo,
			Interval: time.Hour,
			Collect: func(ctx context.Context, _ model.Target) (CollectResult, error) {
				<-ctx.Done()
				return CollectResult{}, ctx.Err()
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	if !mgr.RemoveTarget("t1") {
		t.Fatal("expected RemoveTarget(t1) to return true")
	}
	if mgr.RemoveTarget("t1") {
		t.Fatal("expected second RemoveTarget(t1) to return false")
	}

	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	// Idempotent Close and ErrClosed on post-close Upsert.
	if err := mgr.Close(); err != nil {
		t.Fatal(err)
	}
	if err := mgr.UpsertTarget(TargetSpec{
		Target:  model.Target{ID: "post-close", Kind: model.TargetMesh},
		Mode:    model.SourceDemo,
		Collect: func(context.Context, model.Target) (CollectResult, error) { return CollectResult{}, nil },
	}); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after Close, got %v", err)
	}

	waitUntil(t, time.Second, func() bool {
		runtime.GC()
		return runtime.NumGoroutine() <= baseline
	})
}

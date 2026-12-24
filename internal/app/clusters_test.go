package app

import (
	"errors"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
)

func TestClusterRegistrySwitchingAndIsolation(t *testing.T) {
	bus := events.New(32)
	reg, err := NewClusterRegistry(bus,
		Cluster{
			ID:      "cluster-a",
			Name:    "Alpha",
			Kind:    "ndxip",
			Streams: []string{"https://alpha.example.invalid/v3/stream"},
			Provenance: model.Provenance{
				SourceKind: model.SourceLive,
				ProfileID:  "cluster-a",
				InstanceID: "alpha-1",
				Generation: 1,
			},
		},
		Cluster{
			ID:      "cluster-b",
			Name:    "Beta",
			Kind:    "ndxip",
			Streams: []string{"https://beta.example.invalid/v3/stream"},
			Provenance: model.Provenance{
				SourceKind: model.SourceLive,
				ProfileID:  "cluster-b",
				InstanceID: "beta-1",
				Generation: 1,
			},
		},
	)
	if err != nil {
		t.Fatal(err)
	}

	_, provA, err := reg.Switch("cluster-a")
	if err != nil {
		t.Fatal(err)
	}
	_, subA := reg.Subscribe()

	if err := reg.SetSnapshot(provA, "snap-a"); err != nil {
		t.Fatal(err)
	}
	if err := reg.SetPin(provA, "pin-a"); err != nil {
		t.Fatal(err)
	}

	// Switch to cluster B: cancels subA, bumps generation, isolates snapshot/pin.
	_, provB, err := reg.Switch("cluster-b")
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-subA:
	default:
		t.Fatal("expected cluster A subscription to be cancelled on switch")
	}
	if provB.Generation <= provA.Generation {
		t.Fatalf("expected monotonic generation bump: %d <= %d", provB.Generation, provA.Generation)
	}
	if _, ok := reg.Snapshot(); ok {
		t.Fatal("cluster B must not inherit cluster A snapshot")
	}
	if _, ok := reg.Pin(); ok {
		t.Fatal("cluster B must not inherit cluster A pin")
	}

	// Late event from Cluster A must be rejected with events.ErrSource.
	if err := reg.PublishEvent(events.Event{
		Provenance: provA,
		Topic:      "snapshot",
		Payload:    "late-from-a",
		Timestamp:  time.Now().UTC(),
	}); !errors.Is(err, events.ErrSource) {
		t.Fatalf("expected ErrSource for late cluster A event, got %v", err)
	}

	// Late snapshot/pin mutation from Cluster A must be rejected.
	if err := reg.SetSnapshot(provA, "stale"); !errors.Is(err, events.ErrSource) {
		t.Fatalf("expected ErrSource for late cluster A snapshot, got %v", err)
	}

	// Next cycles back to cluster A with an even higher generation.
	c, provA2, err := reg.Next()
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != "cluster-a" || provA2.Generation <= provB.Generation {
		t.Fatalf("unexpected Next result: %+v %+v", c, provA2)
	}

	// N05: Duplicate ProfileID across distinct cluster IDs must be rejected with ErrDuplicateProfile.
	if err := reg.Add(Cluster{
		ID:         "cluster-c",
		Name:       "Gamma",
		Kind:       "ndxip",
		Provenance: model.Provenance{SourceKind: model.SourceLive, ProfileID: "cluster-a", InstanceID: "gamma-1", Generation: 1},
	}); !errors.Is(err, ErrDuplicateProfile) {
		t.Fatalf("expected ErrDuplicateProfile, got %v", err)
	}
}

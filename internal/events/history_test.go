package events

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
	"golang.org/x/sys/unix"
)

func TestHistoryStorePersistenceAndIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "history")
	logPath := filepath.Join(dir, "events.jsonl")

	store, err := OpenHistory(logPath)
	if err != nil {
		t.Fatal(err)
	}

	provA := model.Provenance{SourceKind: model.SourceLive, ProfileID: "cluster-a", InstanceID: "dir-a", Generation: 1}
	provB := model.Provenance{SourceKind: model.SourceOffline, ProfileID: "cluster-b", InstanceID: "bundle-b", Generation: 2}
	now := time.Date(2026, 12, 24, 11, 0, 0, 0, time.UTC)

	for i := uint64(1); i <= 4; i++ {
		if err := store.Append(Event{ID: i, Provenance: provA, Topic: "snapshot", Payload: "a", Timestamp: now}); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Append(Event{ID: 5, Provenance: provB, Topic: "cluster", Payload: "b", Timestamp: now}); err != nil {
		t.Fatal(err)
	}

	// Verify 0700 dir and 0600 file permissions.
	stDir, err := os.Stat(dir)
	if err != nil || stDir.Mode().Perm() != 0700 {
		t.Fatalf("expected 0700 dir, got %v %v", stDir, err)
	}
	stFile, err := os.Stat(logPath)
	if err != nil || stFile.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 file, got %v %v", stFile, err)
	}

	// Known-bad: SourceDemo event must be rejected with ErrDemoEventForbidden.
	demoProv := model.Provenance{SourceKind: model.SourceDemo, ProfileID: "demo", InstanceID: "sim", Generation: 1}
	if err := store.Append(Event{ID: 99, Provenance: demoProv, Topic: "grant", Payload: "synthetic", Timestamp: now}); !errors.Is(err, ErrDemoEventForbidden) {
		t.Fatalf("expected ErrDemoEventForbidden, got %v", err)
	}

	// Reload from disk in a fresh HistoryStore instance.
	reloaded, err := OpenHistory(logPath)
	if err != nil {
		t.Fatal(err)
	}
	gotA, err := reloaded.Load("cluster-a", 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotA) != 2 || gotA[0].ID != 3 || gotA[1].ID != 4 {
		t.Fatalf("expected last 2 events for cluster-a, got %+v", gotA)
	}
	gotB, err := reloaded.Load("cluster-b", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotB) != 1 || gotB[0].ID != 5 || gotB[0].Provenance.ProfileID != "cluster-b" {
		t.Fatalf("expected isolated event for cluster-b, got %+v", gotB)
	}

	// Known-bad: leaf symlink rejected by O_NOFOLLOW.
	linkPath := filepath.Join(dir, "link.jsonl")
	if err := os.Symlink(logPath, linkPath); err != nil {
		t.Fatal(err)
	}
	linkStore, err := OpenHistory(linkPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := linkStore.Append(Event{ID: 6, Provenance: provA, Topic: "snapshot", Payload: "x", Timestamp: now}); err == nil {
		t.Fatal("expected symlink append to fail")
	}

	// Known-bad (N03): FIFO must fail immediately without blocking due to O_NONBLOCK + mode check.
	fifoPath := filepath.Join(dir, "events.fifo")
	if err := unix.Mkfifo(fifoPath, 0600); err != nil {
		t.Fatal(err)
	}
	fifoStore, err := OpenHistory(fifoPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := fifoStore.Append(Event{ID: 7, Provenance: provA, Topic: "snapshot", Payload: "x", Timestamp: now}); err == nil {
		t.Fatal("expected FIFO append to fail immediately")
	}
}

package events

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

// ErrDemoEventForbidden is returned when synthetic demo events are submitted to durable history.
var ErrDemoEventForbidden = errors.New("demo events cannot be persisted to durable history")

// HistoryStore persists non-demo JSONL events in a private 0700/0600 file using O_NOFOLLOW and fsync.
type HistoryStore struct {
	mu   sync.Mutex
	path string
}

// OpenHistory validates path safety and ensures the parent directory is private (0700).
func OpenHistory(path string) (*HistoryStore, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrInvalid
	}
	base := filepath.Base(path)
	if !filepath.IsLocal(base) || base == "." {
		return nil, os.ErrInvalid
	}
	d, err := privatefile.Open(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	if err := d.Close(); err != nil {
		return nil, err
	}
	return &HistoryStore{path: path}, nil
}

// Path returns the configured absolute event log path.
func (h *HistoryStore) Path() string { return h.path }

// Append atomically appends and fsyncs a single JSONL event record.
// Synthetic SourceDemo events are strictly rejected.
func (h *HistoryStore) Append(e Event) error {
	if e.Provenance.SourceKind == model.SourceDemo {
		return ErrDemoEventForbidden
	}
	if !e.Provenance.Valid() {
		return ErrSource
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	line, err := json.Marshal(e)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	d, err := privatefile.Open(filepath.Dir(h.path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Append(filepath.Base(h.path), line)
}

// Load replays up to limit events belonging strictly to profileID across restarts.
// If limit <= 0, all matching events are returned.
func (h *HistoryStore) Load(profileID string, limit int) ([]Event, error) {
	if profileID == "" {
		return nil, ErrSource
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	d, err := privatefile.Open(filepath.Dir(h.path))
	if err != nil {
		return nil, err
	}
	defer d.Close()
	data, err := d.Read(filepath.Base(h.path))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Event
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		raw := bytes.TrimSpace(scanner.Bytes())
		if len(raw) == 0 {
			continue
		}
		var e Event
		if err := json.Unmarshal(raw, &e); err != nil {
			return nil, err
		}
		if e.Provenance.SourceKind == model.SourceDemo {
			continue
		}
		if e.Provenance.ProfileID == profileID {
			out = append(out, e)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if limit > 0 && len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out, nil
}

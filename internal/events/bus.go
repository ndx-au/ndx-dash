package events

import (
	"errors"
	"github.com/ndx-au/ndx-dash/internal/model"
	"sync"
	"time"
)

type Event struct {
	ID                     uint64
	Provenance             model.Provenance
	Topic, Payload, Banner string
	Timestamp              time.Time
}

var ErrSource = errors.New("invalid source or generation")
var ErrGap = errors.New("event cursor expired")

type Bus struct {
	mu           sync.Mutex
	active       model.Provenance
	ring         []Event
	next, count  int
	id, baseline uint64
}

func New(size int) *Bus {
	if size < 1 {
		panic("invalid event capacity")
	}
	return &Bus{ring: make([]Event, size)}
}
func (b *Bus) SwitchSource(p model.Provenance) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !p.Valid() || p.Generation <= b.active.Generation {
		return ErrSource
	}
	b.baseline = b.id
	b.active = p
	clear(b.ring)
	b.next = 0
	b.count = 0
	return nil
}
func (b *Bus) Publish(e Event) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !e.Provenance.Valid() || e.Provenance != b.active {
		return ErrSource
	}
	b.id++
	e.ID = b.id
	e.Banner = e.Provenance.Banner()
	b.ring[b.next] = e
	b.next = (b.next + 1) % len(b.ring)
	b.count = min(len(b.ring), b.count+1)
	return nil
}

// Replay uses zero for a new subscription. Other cursors must belong to this generation.
func (b *Bus) Replay(p model.Provenance, last uint64) ([]Event, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !p.Valid() || p != b.active {
		return nil, ErrSource
	}
	first := b.id - uint64(b.count)
	if last != 0 && (last > b.id || last < first || last <= b.baseline) {
		return nil, ErrGap
	}
	var out []Event
	for i := 0; i < b.count; i++ {
		e := b.ring[(b.next+len(b.ring)-b.count+i)%len(b.ring)]
		if e.ID > last {
			out = append(out, e)
		}
	}
	return out, nil
}

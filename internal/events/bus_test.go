package events

import (
	m "github.com/ndx-au/ndx-dash/internal/model"
	"testing"
)

func TestSwitch(t *testing.T) {
	b := New(2)
	p := m.Provenance{ProfileID: "a", InstanceID: "one", Generation: 1, SourceKind: m.SourceDemo}
	if b.SwitchSource(p) != nil {
		t.Fatal()
	}
	for range 4 {
		if b.Publish(Event{Provenance: p}) != nil {
			t.Fatal()
		}
	}
	if _, e := b.Replay(p, 1); e != ErrGap {
		t.Fatal(e)
	}
	v, e := b.Replay(p, 3)
	if e != nil || len(v) != 1 || v[0].ID != 4 || v[0].Banner != m.DemoBanner {
		t.Fatal(v, e)
	}
	q := p
	q.Generation++
	q.SourceKind = m.SourceLive
	if b.SwitchSource(q) != nil || b.SwitchSource(p) != ErrSource {
		t.Fatal()
	}
	for _, bad := range []m.Provenance{p, q} {
		if bad == p {
			bad.Generation++
		} else {
			bad.Generation--
		}
		if b.Publish(Event{Provenance: bad}) != ErrSource {
			t.Fatal("late event accepted")
		}
	}
	if v, e = b.Replay(q, 0); e != nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	if _, e = b.Replay(q, 4); e != ErrGap {
		t.Fatal(e)
	}
}

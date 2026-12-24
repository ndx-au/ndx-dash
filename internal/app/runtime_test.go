package app

import (
	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"path/filepath"
	"testing"
)

func TestModes(t *testing.T) {
	live := model.Provenance{SourceKind: model.SourceLive, ProfileID: "a", InstanceID: "one", Generation: 2}
	isolated := NewDemo()
	if isolated.SwitchReal(live, capabilities.Registry{}) == nil || isolated.Current().Providers.Topology().Banner != model.DemoBanner {
		t.Fatal("escaped isolated mode")
	}
	s := profiles.Store{Path: filepath.Join(t.TempDir(), "profiles")}
	if e := s.Save(profiles.Metadata{ID: "a"}, []byte("one")); e != nil {
		t.Fatal(e)
	}
	r := New(s, preferences.Store{})
	if e := r.TryDemo(); e != nil {
		t.Fatal(e)
	}
	d := r.Current()
	if r.SwitchReal(live, d.Providers) == nil {
		t.Fatal("demo registry escaped")
	}
	if e := r.SwitchReal(live, capabilities.Registry{}); e != nil {
		t.Fatal(e)
	}
	d.Demo.Revoke()
	if v, e := r.Events.Replay(live, 0); e != nil || len(v) != 0 {
		t.Fatal(v, e)
	}
	if _, key, e := r.ActiveProfile(live); e != nil || string(key) != "one" {
		t.Fatal(e)
	}
	if r.TryDemo() != nil || r.Current().Source.Generation != 3 {
		t.Fatal()
	}
	if _, _, e := r.ActiveProfile(live); e == nil {
		t.Fatal("credential leak")
	}
}

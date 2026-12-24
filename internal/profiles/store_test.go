package profiles

import (
	m "github.com/ndx-au/ndx-dash/internal/model"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func TestIsolation(t *testing.T) {
	before := os.Environ()
	root := t.TempDir()
	dir := filepath.Join(root, "private")
	must(t, os.Mkdir(dir, 0700))
	must(t, os.Chmod(dir, 0700))
	alias := filepath.Join(root, "alias")
	must(t, os.Symlink(root, alias))
	s := Store{filepath.Join(alias, "private")}
	for _, id := range []string{"a", "b"} {
		must(t, s.Save(Metadata{id, "example"}, []byte("key-"+id)))
	}
	for _, id := range []string{"a", "b"} {
		meta, c, e := s.Load(id)
		must(t, e)
		if meta.ID != id || string(c) != "key-"+id {
			t.Fatal("cross-profile leak")
		}
	}
	bad := func(s Store) {
		t.Helper()
		if _, _, e := s.Load("a"); e == nil {
			t.Fatal("unsafe read")
		} else {
			t.Log(e)
		}
	}
	bad(Store{"relative"})
	leaf := filepath.Join(root, "leaf")
	must(t, os.Symlink(dir, leaf))
	bad(Store{leaf})
	must(t, os.Chmod(dir, 0755))
	bad(s)
	must(t, os.Chmod(dir, 0700))
	p := filepath.Join(dir, name("a", "credential"))
	must(t, os.Chmod(p, 0644))
	bad(s)
	must(t, os.Remove(p))
	must(t, os.Symlink(name("b", "credential"), p))
	bad(s)
	if s.Save(Metadata{ID: "a"}, []byte("wrong")) == nil {
		t.Fatal("symlink write")
	}
	if !reflect.DeepEqual(before, os.Environ()) {
		t.Fatal("environment changed")
	}
}
func TestPinRejectsDemo(t *testing.T) {
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "a", InstanceID: "one", Generation: 1}
	s := PinStore{filepath.Join(t.TempDir(), "pins"), p}
	o := m.Observation[string]{Value: "original", Provenance: p, Freshness: m.Fresh, Verification: m.Verified}
	must(t, s.Put(o))
	o.Provenance.SourceKind = m.SourceDemo
	o.Value = "replacement"
	if e := s.Put(o); e == nil {
		t.Fatal("demo pin accepted")
	} else {
		t.Log(e)
	}
	if v, e := s.Get(); e != nil || v != "original" {
		t.Fatal(v, e)
	}
}
func TestSwappedCredential(t *testing.T) {
	s := Store{filepath.Join(t.TempDir(), "private")}
	for _, id := range []string{"a", "b"} {
		must(t, s.Save(Metadata{id, "example"}, []byte(id)))
	}
	must(t, os.Rename(filepath.Join(s.Path, name("a", "credential")), filepath.Join(s.Path, name("b", "credential"))))
	if _, _, e := s.Load("b"); e == nil {
		t.Fatal("accepted swapped credential")
	}
}

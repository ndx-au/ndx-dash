package preferences

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestPrincipals(t *testing.T) {
	s := Store{filepath.Join(t.TempDir(), "prefs"), "one"}
	v, e := s.Load()
	if e != nil || !v.HintsEnabled || v.WelcomeDismissed || v.Version != 1 {
		t.Fatal(v, e)
	}
	v.HintsEnabled = false
	v.WelcomeDismissed = true
	v.Tutorials["mesh"] = Progress{map[string]bool{"source": true}, map[string]bool{}}
	if e = s.Save(v); e != nil {
		t.Fatal(e)
	}
	if w, e := s.Load(); e != nil || !reflect.DeepEqual(v, w) {
		t.Fatal(w, e)
	}
	f, e := os.Stat(filepath.Join(s.Path, s.name()))
	if e != nil || f.Mode() != 0600 {
		t.Fatal(e)
	}
	s.Principal = "two"
	if w, e := s.Load(); e != nil || !w.HintsEnabled || len(w.Tutorials) != 0 {
		t.Fatal(w, e)
	}
}

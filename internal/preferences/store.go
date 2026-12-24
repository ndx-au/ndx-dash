package preferences

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"os"
)

type Progress struct {
	DemoCompleted map[string]bool `json:"demo_completed"`
	RealVerified  map[string]bool `json:"real_verified"`
}
type Settings struct {
	Version          int                 `json:"version"`
	HintsEnabled     bool                `json:"hints_enabled"`
	WelcomeDismissed bool                `json:"welcome_dismissed"`
	Tutorials        map[string]Progress `json:"tutorials"`
}
type Store struct{ Path, Principal string }

func (s Store) name() string {
	return fmt.Sprintf("preferences-%x.json", sha256.Sum256([]byte(s.Principal)))
}
func (s Store) Load() (Settings, error) {
	v := Settings{Version: 1, HintsEnabled: true, Tutorials: map[string]Progress{}}
	if s.Principal == "" {
		return v, os.ErrInvalid
	}
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return v, e
	}
	defer d.Close()
	b, e := d.Read(s.name())
	if errors.Is(e, os.ErrNotExist) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	if e = json.Unmarshal(b, &v); e != nil {
		return v, e
	}
	if v.Version != 1 || v.Tutorials == nil {
		return v, os.ErrInvalid
	}
	return v, nil
}
func (s Store) Save(v Settings) error {
	if s.Principal == "" || v.Version != 1 || v.Tutorials == nil {
		return os.ErrInvalid
	}
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return e
	}
	defer d.Close()
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	return d.Write(s.name(), b)
}

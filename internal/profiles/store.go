package profiles

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

type Metadata struct{ ID, Endpoint string }

// Bind credentials to their endpoint so interrupted updates fail closed.
type credentialFile struct {
	Profile Metadata
	Secret  []byte
}
type Store struct{ Path string }

func name(id, kind string) string { return fmt.Sprintf("%x.%s", sha256.Sum256([]byte(id)), kind) }
func (s Store) Save(meta Metadata, credential []byte) error {
	if meta.ID == "" || len(credential) == 0 {
		return errors.New("missing profile or credential")
	}
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return e
	}
	defer d.Close()
	b, e := json.Marshal(meta)
	if e != nil {
		return e
	}
	secret, e := json.Marshal(credentialFile{meta, credential})
	if e != nil {
		return e
	}
	if e = d.Write(name(meta.ID, "credential"), secret); e != nil {
		return e
	}
	return d.Write(name(meta.ID, "json"), b)
}
func (s Store) Load(id string) (Metadata, []byte, error) {
	var m Metadata
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return m, nil, e
	}
	defer d.Close()
	b, e := d.Read(name(id, "json"))
	if e != nil {
		return m, nil, e
	}
	if json.Unmarshal(b, &m) != nil || m.ID != id || id == "" {
		return Metadata{}, nil, errors.New("profile mismatch")
	}
	c, e := d.Read(name(id, "credential"))
	if e != nil {
		return Metadata{}, nil, e
	}
	var file credentialFile
	if json.Unmarshal(c, &file) != nil || file.Profile != m || len(file.Secret) == 0 {
		return Metadata{}, nil, errors.New("credential mismatch")
	}
	return m, file.Secret, nil
}

type PinStore struct {
	Path   string
	Target model.Provenance
}

func (s PinStore) key() string {
	return name(fmt.Sprintf("%d:%q:%q", s.Target.SourceKind, s.Target.ProfileID, s.Target.InstanceID), "pin")
}
func (s PinStore) Put(o model.Observation[string]) error {
	if !s.Target.Valid() || s.Target.SourceKind == model.SourceDemo || o.Provenance != s.Target || o.Value == "" || o.Verification != model.Verified || o.Freshness != model.Fresh {
		return errors.New("untrusted pin observation")
	}
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Write(s.key(), []byte(o.Value))
}
func (s PinStore) Get() (string, error) {
	if !s.Target.Valid() || s.Target.SourceKind == model.SourceDemo {
		return "", errors.New("invalid pin target")
	}
	d, e := privatefile.Open(s.Path)
	if e != nil {
		return "", e
	}
	defer d.Close()
	b, e := d.Read(s.key())
	return string(b), e
}

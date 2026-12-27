package profiles

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"golang.org/x/sys/unix"
)

var inventoryLocks sync.Map // map[string]*sync.RWMutex

func inventoryLock(path string) *sync.RWMutex {
	key := filepath.Clean(path)
	if v, ok := inventoryLocks.Load(key); ok {
		return v.(*sync.RWMutex)
	}
	mu := &sync.RWMutex{}
	actual, _ := inventoryLocks.LoadOrStore(key, mu)
	return actual.(*sync.RWMutex)
}

const (
	inventoryIndexFile      = "inventory.index.json"
	defaultMigrationWS      = "default"
	defaultMigrationSeconds = 15
)

// ConnectionProfile describes one persistent multi-target connection entry.
type ConnectionProfile struct {
	ID              string   `json:"id"`
	WorkspaceID     string   `json:"workspace_id,omitempty"`
	TargetID        string   `json:"target_id"`
	Alias           string   `json:"alias,omitempty"`
	Kind            string   `json:"kind"`
	Transport       string   `json:"transport"`
	Endpoint        string   `json:"endpoint,omitempty"`
	Socket          string   `json:"socket,omitempty"`
	Authority       string   `json:"authority,omitempty"`
	PermittedCaps   []string `json:"permitted_caps,omitempty"`
	IntervalSeconds int      `json:"interval_seconds,omitempty"`
	Site            string   `json:"site,omitempty"`
	Tags            []string `json:"tags,omitempty"`
	Enabled         bool     `json:"enabled"`
}

// CredentialBinding captures the immutable identity and destination tuple
// cryptographically/structurally bound to a stored credential. Relocating a
// credential to any other endpoint, socket, authority, transport, kind, or ID
// fails closed on load.
type CredentialBinding struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	Transport string `json:"transport"`
	Endpoint  string `json:"endpoint,omitempty"`
	Socket    string `json:"socket,omitempty"`
	Authority string `json:"authority,omitempty"`
}

// Binding returns the strict credential-binding tuple for p.
func (p ConnectionProfile) Binding() CredentialBinding {
	return CredentialBinding{
		ID:        p.ID,
		Kind:      p.Kind,
		Transport: p.Transport,
		Endpoint:  p.Endpoint,
		Socket:    p.Socket,
		Authority: p.Authority,
	}
}

func (p ConnectionProfile) validate() error {
	if strings.TrimSpace(p.ID) == "" {
		return errors.New("missing connection profile ID")
	}
	if strings.TrimSpace(p.Kind) == "" {
		return errors.New("missing connection profile kind")
	}
	if strings.TrimSpace(p.Transport) == "" {
		return errors.New("missing connection profile transport")
	}
	if strings.TrimSpace(p.Endpoint) == "" && strings.TrimSpace(p.Socket) == "" {
		return errors.New("connection profile requires endpoint or socket")
	}
	if p.IntervalSeconds < 0 {
		return errors.New("negative connection interval")
	}
	return nil
}

func (p ConnectionProfile) normalized() ConnectionProfile {
	out := p
	if out.TargetID == "" {
		out.TargetID = out.ID
	}
	out.PermittedCaps = slices.Clone(p.PermittedCaps)
	out.Tags = slices.Clone(p.Tags)
	return out
}

type storedProfileFile struct {
	Profile       ConnectionProfile `json:"profile"`
	HasCredential bool              `json:"has_credential"`
}

type inventoryCredentialFile struct {
	Binding CredentialBinding `json:"binding"`
	Secret  []byte            `json:"secret"`
}

type inventoryIndex struct {
	IDs []string `json:"ids"`
}

// InventoryStore persists multi-target ConnectionProfiles and strictly bound
// credentials inside an owner-only private directory (0700/0600).
type InventoryStore struct {
	Path string
}

func invName(id, suffix string) string {
	return fmt.Sprintf("inv-%x.%s", sha256.Sum256([]byte(id)), suffix)
}

// Save stores profile and its credential, binding the credential strictly to
// (ID, Kind, Transport, Endpoint, Socket, Authority).
func (s InventoryStore) Save(profile ConnectionProfile, credential []byte) error {
	if err := profile.validate(); err != nil {
		return err
	}
	if len(credential) == 0 {
		return errors.New("missing credential")
	}
	mu := inventoryLock(s.Path)
	mu.Lock()
	defer mu.Unlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return err
	}
	defer d.Close()

	return saveToDir(d, profile.normalized(), credential)
}

func saveToDir(d privatefile.Dir, profile ConnectionProfile, credential []byte) error {
	credPayload, err := json.Marshal(inventoryCredentialFile{
		Binding: profile.Binding(),
		Secret:  bytes.Clone(credential),
	})
	if err != nil {
		return err
	}
	profPayload, err := json.Marshal(storedProfileFile{
		Profile:       profile,
		HasCredential: true,
	})
	if err != nil {
		return err
	}

	// Write credential first, then profile, then index so partial writes fail closed.
	if err := d.Write(invName(profile.ID, "credential"), credPayload); err != nil {
		return err
	}
	if err := d.Write(invName(profile.ID, "json"), profPayload); err != nil {
		return err
	}
	return addInventoryID(d, profile.ID)
}

// SaveWithoutCredential stores a profile that carries no secret credential
// (for example, a read-only local Unix socket observer). It fails closed if a
// credential file already exists for the same profile ID.
func (s InventoryStore) SaveWithoutCredential(profile ConnectionProfile) error {
	if err := profile.validate(); err != nil {
		return err
	}
	profile = profile.normalized()

	mu := inventoryLock(s.Path)
	mu.Lock()
	defer mu.Unlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return err
	}
	defer d.Close()

	if _, err := d.Read(invName(profile.ID, "credential")); err == nil {
		return errors.New("cannot strip existing credential from profile")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	profPayload, err := json.Marshal(storedProfileFile{
		Profile:       profile,
		HasCredential: false,
	})
	if err != nil {
		return err
	}
	if err := d.Write(invName(profile.ID, "json"), profPayload); err != nil {
		return err
	}
	return addInventoryID(d, profile.ID)
}

// Load reads profile id and verifies that any bound credential strictly matches
// (ID, Kind, Transport, Endpoint, Socket, Authority).
func (s InventoryStore) Load(id string) (ConnectionProfile, []byte, error) {
	if strings.TrimSpace(id) == "" {
		return ConnectionProfile{}, nil, errors.New("missing profile ID")
	}
	mu := inventoryLock(s.Path)
	mu.RLock()
	defer mu.RUnlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return ConnectionProfile{}, nil, err
	}
	defer d.Close()

	return loadFromDir(d, id)
}

func loadFromDir(d privatefile.Dir, id string) (ConnectionProfile, []byte, error) {
	rawProf, err := d.Read(invName(id, "json"))
	if err != nil {
		return ConnectionProfile{}, nil, err
	}
	var stored storedProfileFile
	if err := json.Unmarshal(rawProf, &stored); err != nil {
		return ConnectionProfile{}, nil, errors.New("corrupt profile metadata")
	}
	if stored.Profile.ID != id {
		return ConnectionProfile{}, nil, errors.New("profile ID mismatch")
	}
	if err := stored.Profile.validate(); err != nil {
		return ConnectionProfile{}, nil, err
	}

	if !stored.HasCredential {
		if _, err := d.Read(invName(id, "credential")); err == nil {
			return ConnectionProfile{}, nil, errors.New("unexpected credential file for credential-less profile")
		} else if !errors.Is(err, os.ErrNotExist) {
			return ConnectionProfile{}, nil, err
		}
		return stored.Profile.normalized(), nil, nil
	}

	rawCred, err := d.Read(invName(id, "credential"))
	if err != nil {
		return ConnectionProfile{}, nil, err
	}
	var cred inventoryCredentialFile
	if err := json.Unmarshal(rawCred, &cred); err != nil {
		return ConnectionProfile{}, nil, errors.New("corrupt credential file")
	}
	if cred.Binding != stored.Profile.Binding() || len(cred.Secret) == 0 {
		return ConnectionProfile{}, nil, errors.New("credential binding mismatch")
	}
	return stored.Profile.normalized(), bytes.Clone(cred.Secret), nil
}

// List returns all verified profiles in deterministic ID order. If any indexed
// profile fails permission or credential-binding verification, List fails closed.
func (s InventoryStore) List() ([]ConnectionProfile, error) {
	mu := inventoryLock(s.Path)
	mu.RLock()
	defer mu.RUnlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return nil, err
	}
	defer d.Close()

	idx, err := readInventoryIndex(d)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectionProfile, 0, len(idx.IDs))
	for _, id := range idx.IDs {
		prof, _, err := loadFromDir(d, id)
		if err != nil {
			return nil, fmt.Errorf("profile %q: %w", id, err)
		}
		out = append(out, prof)
	}
	return out, nil
}

// Delete removes profile id and its bound credential from the inventory store.
func (s InventoryStore) Delete(id string) error {
	if strings.TrimSpace(id) == "" {
		return errors.New("missing profile ID")
	}
	mu := inventoryLock(s.Path)
	mu.Lock()
	defer mu.Unlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return err
	}
	defer d.Close()

	if err := removeInventoryID(d, id); err != nil {
		return err
	}
	fd := int(d.Fd())
	for _, suffix := range []string{"credential", "json"} {
		if err := unix.Unlinkat(fd, invName(id, suffix), 0); err != nil && !errors.Is(err, unix.ENOENT) {
			return err
		}
	}
	return d.Sync()
}

// MigrateLegacy deterministically migrates a legacy Metadata{ID, Endpoint}
// profile and its bound credential from legacyStore into s. It verifies the
// legacy credential's endpoint binding, derives a deterministic authority,
// rejects cross-endpoint or cross-binding conflicts with any existing profile,
// and leaves legacyStore untouched.
func (s InventoryStore) MigrateLegacy(legacyStore Store, legacyID string, kind, transport string) (ConnectionProfile, error) {
	if strings.TrimSpace(legacyID) == "" {
		return ConnectionProfile{}, errors.New("missing legacy profile ID")
	}
	if strings.TrimSpace(kind) == "" || strings.TrimSpace(transport) == "" {
		return ConnectionProfile{}, errors.New("missing target kind or transport")
	}

	meta, secret, err := legacyStore.Load(legacyID)
	if err != nil {
		return ConnectionProfile{}, fmt.Errorf("load legacy profile %q: %w", legacyID, err)
	}
	if meta.ID != legacyID {
		return ConnectionProfile{}, errors.New("legacy profile ID mismatch")
	}
	if strings.TrimSpace(meta.Endpoint) == "" {
		return ConnectionProfile{}, errors.New("legacy profile missing endpoint")
	}

	migrated := ConnectionProfile{
		ID:              meta.ID,
		WorkspaceID:     defaultMigrationWS,
		TargetID:        meta.ID,
		Alias:           meta.ID,
		Kind:            kind,
		Transport:       transport,
		Endpoint:        meta.Endpoint,
		Authority:       deriveAuthority(meta.Endpoint),
		IntervalSeconds: defaultMigrationSeconds,
		Enabled:         true,
	}

	mu := inventoryLock(s.Path)
	mu.Lock()
	defer mu.Unlock()

	d, err := privatefile.Open(s.Path)
	if err != nil {
		return ConnectionProfile{}, err
	}
	defer d.Close()

	// If the destination already holds a profile for this ID, allow idempotent
	// re-migration only when the full binding tuple and secret match exactly.
	if existing, existingSecret, err := loadFromDir(d, legacyID); err == nil {
		if existing.Binding() != migrated.Binding() || !bytes.Equal(existingSecret, secret) {
			return ConnectionProfile{}, errors.New("destination profile exists with conflicting binding or credential")
		}
		return existing, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return ConnectionProfile{}, fmt.Errorf("inspect destination profile %q: %w", legacyID, err)
	}

	if err := saveToDir(d, migrated.normalized(), secret); err != nil {
		return ConnectionProfile{}, err
	}
	return migrated.normalized(), nil
}

func deriveAuthority(endpoint string) string {
	trimmed := strings.TrimSpace(endpoint)
	if strings.Contains(trimmed, "://") {
		if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
			return strings.ToLower(u.Host)
		}
	}
	return strings.ToLower(trimmed)
}

func readInventoryIndex(d privatefile.Dir) (inventoryIndex, error) {
	raw, err := d.Read(inventoryIndexFile)
	if errors.Is(err, os.ErrNotExist) {
		return inventoryIndex{}, nil
	}
	if err != nil {
		return inventoryIndex{}, err
	}
	var idx inventoryIndex
	if err := json.Unmarshal(raw, &idx); err != nil {
		return inventoryIndex{}, errors.New("corrupt inventory index")
	}
	return idx, nil
}

func writeInventoryIndex(d privatefile.Dir, idx inventoryIndex) error {
	slices.Sort(idx.IDs)
	idx.IDs = slices.Compact(idx.IDs)
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	return d.Write(inventoryIndexFile, raw)
}

func addInventoryID(d privatefile.Dir, id string) error {
	idx, err := readInventoryIndex(d)
	if err != nil {
		return err
	}
	idx.IDs = append(idx.IDs, id)
	return writeInventoryIndex(d, idx)
}

func removeInventoryID(d privatefile.Dir, id string) error {
	idx, err := readInventoryIndex(d)
	if err != nil {
		return err
	}
	filtered := make([]string, 0, len(idx.IDs))
	for _, existing := range idx.IDs {
		if existing != id {
			filtered = append(filtered, existing)
		}
	}
	idx.IDs = filtered
	return writeInventoryIndex(d, idx)
}

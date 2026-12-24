// Package migrate imports exported legacy sentinel-dash JSON profiles,
// Ed25519 keypairs, and certificate pins into the private ndx-dash store.
// Direct SQLite database reads are explicitly forbidden.
package migrate

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"golang.org/x/sys/unix"
)

var (
	ErrSQLiteUnsupported   = errors.New("direct SQLite database migration is unsupported; export legacy sentinel-dash data to JSON first")
	ErrInsecurePermissions = errors.New("source path has insecure permissions or is a symlink")
	ErrInvalidProfile      = errors.New("invalid legacy profile")
	ErrInvalidKeypair      = errors.New("invalid Ed25519 keypair")
	ErrInvalidCertPin      = errors.New("invalid certificate pin")
	ErrCollision           = errors.New("duplicate or colliding profile identifier")
)

const (
	openFlags    = unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK
	maxFileBytes = 8 << 20
)

var (
	sqliteMagic = []byte("SQLite format 3\x00")
	idPattern   = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]{0,127}$`)
	hexSHA256   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// Options configures a legacy sentinel-dash migration run.
type Options struct {
	From   string
	To     string
	DryRun bool
}

// LegacyExport is the JSON export format produced from legacy sentinel-dash.
type LegacyExport struct {
	Version   string           `json:"version,omitempty"`
	Instances []LegacyInstance `json:"instances,omitempty"`
	Runtimes  []LegacyInstance `json:"runtimes,omitempty"`
	Keypairs  []LegacyKeypair  `json:"keypairs,omitempty"`
	CertPins  []LegacyCertPin  `json:"cert_pins,omitempty"`
}

// LegacyInstance models a legacy sentinel-dash instance or runtime target.
type LegacyInstance struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Addr        string `json:"addr"`
	Project     string `json:"project,omitempty"`
	Transport   string `json:"transport,omitempty"`
	BearerToken string `json:"bearer_token,omitempty"`
	KeypairID   string `json:"keypair_id,omitempty"`
}

// LegacyKeypair models an exported Ed25519 signing keypair.
type LegacyKeypair struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	PublicKey   string `json:"public_key"`
	PrivateKey  string `json:"private_key"`
	Fingerprint string `json:"fingerprint"`
}

// LegacyCertPin models an exported TLS certificate pin.
type LegacyCertPin struct {
	HarnessAddr string `json:"harness_addr"`
	Fingerprint string `json:"fingerprint"`
	ProfileID   string `json:"profile_id,omitempty"`
}

// MigratedCredential is the private per-profile payload stored via profiles.Store.
type MigratedCredential struct {
	ProfileID   string             `json:"profile_id"`
	Name        string             `json:"name,omitempty"`
	Project     string             `json:"project,omitempty"`
	Transport   string             `json:"transport"`
	Endpoint    string             `json:"endpoint"`
	BearerToken string             `json:"bearer_token,omitempty"`
	KeypairID   string             `json:"keypair_id,omitempty"`
	PublicKey   string             `json:"public_key,omitempty"`
	PrivateKey  ed25519.PrivateKey `json:"private_key,omitempty"`
	Fingerprint string             `json:"fingerprint,omitempty"`
}

// ProfileSummary is a secret-free summary of a migrated profile.
type ProfileSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name,omitempty"`
	Endpoint       string `json:"endpoint"`
	Transport      string `json:"transport"`
	HasBearerToken bool   `json:"has_bearer_token"`
	KeypairID      string `json:"keypair_id,omitempty"`
	KeyFingerprint string `json:"key_fingerprint,omitempty"`
	CertPinCount   int    `json:"cert_pin_count"`
}

// PinSummary is a secret-free summary of a migrated certificate pin.
type PinSummary struct {
	ProfileID   string `json:"profile_id"`
	HarnessAddr string `json:"harness_addr"`
	Fingerprint string `json:"fingerprint"`
}

// Result reports the outcome of a migration without exposing any secret material.
type Result struct {
	DryRun           bool             `json:"dry_run"`
	Source           string           `json:"source"`
	Destination      string           `json:"destination"`
	MigratedProfiles []ProfileSummary `json:"migrated_profiles"`
	MigratedPins     []PinSummary     `json:"migrated_pins,omitempty"`
}

type validatedKeypair struct {
	id          string
	pub         ed25519.PublicKey
	priv        ed25519.PrivateKey
	pubB64      string
	fingerprint string
}

type validatedProfile struct {
	meta profiles.Metadata
	cred MigratedCredential
	pins []PinSummary
}

// LoadMigratedCredential loads and decodes a migrated profile from profiles.Store.
func LoadMigratedCredential(store profiles.Store, id string) (profiles.Metadata, MigratedCredential, error) {
	meta, raw, err := store.Load(id)
	if err != nil {
		return profiles.Metadata{}, MigratedCredential{}, err
	}
	var cred MigratedCredential
	if err := json.Unmarshal(raw, &cred); err != nil {
		return profiles.Metadata{}, MigratedCredential{}, ErrInvalidProfile
	}
	if cred.ProfileID != meta.ID || cred.Endpoint != meta.Endpoint {
		return profiles.Metadata{}, MigratedCredential{}, ErrInvalidProfile
	}
	if len(cred.PrivateKey) > 0 {
		if len(cred.PrivateKey) != ed25519.PrivateKeySize {
			return profiles.Metadata{}, MigratedCredential{}, ErrInvalidKeypair
		}
		pub := cred.PrivateKey.Public().(ed25519.PublicKey)
		if cred.PublicKey != base64.StdEncoding.EncodeToString(pub) || cred.Fingerprint != fingerprintHex(pub) {
			return profiles.Metadata{}, MigratedCredential{}, ErrInvalidKeypair
		}
	}
	return meta, cred, nil
}

// Migrate validates an exported legacy sentinel-dash JSON file or directory and
// atomically writes migrated profiles, credentials, and certificate pins into opt.To.
func Migrate(opt Options) (Result, error) {
	if !filepath.IsAbs(opt.From) || filepath.Clean(opt.From) != opt.From {
		return Result{}, fmt.Errorf("%w: source path must be absolute and clean", ErrInvalidProfile)
	}
	if !filepath.IsAbs(opt.To) || filepath.Clean(opt.To) != opt.To {
		return Result{}, fmt.Errorf("%w: destination path must be absolute and clean", ErrInvalidProfile)
	}
	if isSQLitePath(opt.From) {
		return Result{}, ErrSQLiteUnsupported
	}

	exp, err := loadExport(opt.From)
	if err != nil {
		return Result{}, err
	}

	validated, pinSummaries, err := validateExport(exp)
	if err != nil {
		return Result{}, err
	}

	res := Result{
		DryRun:           opt.DryRun,
		Source:           opt.From,
		Destination:      opt.To,
		MigratedProfiles: make([]ProfileSummary, 0, len(validated)),
		MigratedPins:     pinSummaries,
	}
	for _, vp := range validated {
		res.MigratedProfiles = append(res.MigratedProfiles, ProfileSummary{
			ID:             vp.meta.ID,
			Name:           vp.cred.Name,
			Endpoint:       vp.meta.Endpoint,
			Transport:      vp.cred.Transport,
			HasBearerToken: vp.cred.BearerToken != "",
			KeypairID:      vp.cred.KeypairID,
			KeyFingerprint: vp.cred.Fingerprint,
			CertPinCount:   len(vp.pins),
		})
	}

	if opt.DryRun {
		return res, nil
	}

	if err := stageAndCommit(opt.To, validated); err != nil {
		return Result{}, err
	}
	return res, nil
}

func isSQLitePath(p string) bool {
	lower := strings.ToLower(p)
	for _, ext := range []string{".db", ".sqlite", ".sqlite3", ".db-wal", ".db-shm"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	return false
}

func isSQLiteContent(b []byte) bool {
	return len(b) >= len(sqliteMagic) && bytes.Equal(b[:len(sqliteMagic)], sqliteMagic)
}

func openParentDir(path string) (int, error) {
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return -1, err
	}
	fd, err := unix.Open("/", openFlags|unix.O_DIRECTORY, 0)
	if err != nil {
		return -1, err
	}
	for _, part := range strings.Split(strings.TrimPrefix(parent, "/"), "/") {
		if part == "" {
			continue
		}
		next, e := unix.Openat(fd, part, openFlags|unix.O_DIRECTORY, 0)
		unix.Close(fd)
		if e != nil {
			return -1, e
		}
		fd = next
	}
	return fd, nil
}

func checkPrivateFileStat(fd int, wantDir bool) (os.FileInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if int(st.Uid) != os.Geteuid() {
		return nil, ErrInsecurePermissions
	}
	fileType := st.Mode & unix.S_IFMT
	perm := os.FileMode(st.Mode & 0777)
	if wantDir {
		if fileType != unix.S_IFDIR || perm&^0700 != 0 {
			return nil, ErrInsecurePermissions
		}
	} else {
		if fileType != unix.S_IFREG || perm&^0600 != 0 || st.Nlink != 1 {
			return nil, ErrInsecurePermissions
		}
	}
	return nil, nil
}

func readPrivateFD(parentFD int, name string) ([]byte, error) {
	if isSQLitePath(name) {
		return nil, ErrSQLiteUnsupported
	}
	if !filepath.IsLocal(name) || filepath.Base(name) != name || name == "." {
		return nil, ErrInvalidProfile
	}
	fd, err := unix.Openat(parentFD, name, openFlags, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) {
			return nil, ErrInsecurePermissions
		}
		return nil, err
	}
	if _, err := checkPrivateFileStat(fd, false); err != nil {
		unix.Close(fd)
		return nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileBytes {
		return nil, fmt.Errorf("%w: export file exceeds size limit", ErrInvalidProfile)
	}
	if isSQLiteContent(data) {
		return nil, ErrSQLiteUnsupported
	}
	return data, nil
}

func decodeStrictJSON(data []byte, dst any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: malformed JSON export", ErrInvalidProfile)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%w: trailing data in JSON export", ErrInvalidProfile)
	}
	return nil
}

func loadExport(src string) (LegacyExport, error) {
	parentFD, err := openParentDir(src)
	if err != nil {
		return LegacyExport{}, err
	}
	defer unix.Close(parentFD)

	leaf := filepath.Base(src)
	fd, err := unix.Openat(parentFD, leaf, openFlags, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) {
			return LegacyExport{}, ErrInsecurePermissions
		}
		return LegacyExport{}, err
	}

	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		unix.Close(fd)
		return LegacyExport{}, err
	}
	if int(st.Uid) != os.Geteuid() {
		unix.Close(fd)
		return LegacyExport{}, ErrInsecurePermissions
	}

	fileType := st.Mode & unix.S_IFMT
	perm := os.FileMode(st.Mode & 0777)

	switch fileType {
	case unix.S_IFREG:
		if perm&^0600 != 0 || st.Nlink != 1 {
			unix.Close(fd)
			return LegacyExport{}, ErrInsecurePermissions
		}
		f := os.NewFile(uintptr(fd), leaf)
		defer f.Close()
		data, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
		if err != nil {
			return LegacyExport{}, err
		}
		if len(data) > maxFileBytes {
			return LegacyExport{}, fmt.Errorf("%w: export file exceeds size limit", ErrInvalidProfile)
		}
		if isSQLiteContent(data) {
			return LegacyExport{}, ErrSQLiteUnsupported
		}
		var exp LegacyExport
		if err := decodeStrictJSON(data, &exp); err != nil {
			return LegacyExport{}, err
		}
		return exp, nil

	case unix.S_IFDIR:
		if perm&^0700 != 0 {
			unix.Close(fd)
			return LegacyExport{}, ErrInsecurePermissions
		}
		dirFile := os.NewFile(uintptr(fd), leaf)
		defer dirFile.Close()
		return loadExportDir(fd, dirFile)

	default:
		unix.Close(fd)
		return LegacyExport{}, ErrInsecurePermissions
	}
}

func loadExportDir(dirFD int, dirFile *os.File) (LegacyExport, error) {
	entries, err := dirFile.ReadDir(-1)
	if err != nil {
		return LegacyExport{}, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if isSQLitePath(name) {
			return LegacyExport{}, ErrSQLiteUnsupported
		}
		names = append(names, name)
	}
	slices.Sort(names)

	data, err := readPrivateFD(dirFD, "profiles.json")
	if err != nil {
		return LegacyExport{}, err
	}
	var exp LegacyExport
	if err := decodeStrictJSON(data, &exp); err != nil {
		return LegacyExport{}, err
	}

	// Load optional per-profile keypair files (*.key.json) from the export directory
	// or from an optional private keys/ subdirectory.
	for _, name := range names {
		if strings.HasSuffix(name, ".key.json") {
			raw, err := readPrivateFD(dirFD, name)
			if err != nil {
				return LegacyExport{}, err
			}
			var kp LegacyKeypair
			if err := decodeStrictJSON(raw, &kp); err != nil {
				return LegacyExport{}, fmt.Errorf("%w: %s", ErrInvalidKeypair, name)
			}
			exp.Keypairs = append(exp.Keypairs, kp)
		} else if name == "keys" {
			if err := loadKeysSubdir(dirFD, &exp); err != nil {
				return LegacyExport{}, err
			}
		}
	}
	return exp, nil
}

func loadKeysSubdir(dirFD int, exp *LegacyExport) error {
	kfd, err := unix.Openat(dirFD, "keys", openFlags|unix.O_DIRECTORY, 0)
	if err != nil {
		if errors.Is(err, unix.ELOOP) || errors.Is(err, unix.EMLINK) {
			return ErrInsecurePermissions
		}
		return err
	}
	if _, err := checkPrivateFileStat(kfd, true); err != nil {
		unix.Close(kfd)
		return err
	}
	kf := os.NewFile(uintptr(kfd), "keys")
	defer kf.Close()
	entries, err := kf.ReadDir(-1)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if isSQLitePath(e.Name()) {
			return ErrSQLiteUnsupported
		}
		if strings.HasSuffix(e.Name(), ".json") {
			names = append(names, e.Name())
		}
	}
	slices.Sort(names)
	for _, name := range names {
		raw, err := readPrivateFD(kfd, name)
		if err != nil {
			return err
		}
		var kp LegacyKeypair
		if err := decodeStrictJSON(raw, &kp); err != nil {
			return fmt.Errorf("%w: keys/%s", ErrInvalidKeypair, name)
		}
		exp.Keypairs = append(exp.Keypairs, kp)
	}
	return nil
}

func validateExport(exp LegacyExport) ([]validatedProfile, []PinSummary, error) {
	allInstances := make([]LegacyInstance, 0, len(exp.Instances)+len(exp.Runtimes))
	allInstances = append(allInstances, exp.Instances...)
	allInstances = append(allInstances, exp.Runtimes...)
	if len(allInstances) == 0 {
		return nil, nil, fmt.Errorf("%w: export contains no instances or runtimes", ErrInvalidProfile)
	}

	keypairs := make(map[string]validatedKeypair, len(exp.Keypairs))
	for _, kp := range exp.Keypairs {
		vk, err := validateKeypair(kp)
		if err != nil {
			return nil, nil, err
		}
		if _, exists := keypairs[vk.id]; exists {
			return nil, nil, fmt.Errorf("%w: duplicate keypair %q", ErrCollision, vk.id)
		}
		keypairs[vk.id] = vk
	}

	seenProfiles := make(map[string]int, len(allInstances))
	byAddr := make(map[string]int, len(allInstances))
	out := make([]validatedProfile, 0, len(allInstances))

	for _, inst := range allInstances {
		if !validID(inst.ID) {
			return nil, nil, fmt.Errorf("%w: invalid profile id", ErrInvalidProfile)
		}
		if _, exists := seenProfiles[inst.ID]; exists {
			return nil, nil, fmt.Errorf("%w: duplicate profile %q", ErrCollision, inst.ID)
		}

		transport, endpoint, err := validateEndpoint(inst.Transport, inst.Addr)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: profile %q: %v", ErrInvalidProfile, inst.ID, err)
		}

		cred := MigratedCredential{
			ProfileID:   inst.ID,
			Name:        inst.Name,
			Project:     inst.Project,
			Transport:   transport,
			Endpoint:    endpoint,
			BearerToken: inst.BearerToken,
		}

		kpID := inst.KeypairID
		if kpID != "" {
			vk, ok := keypairs[kpID]
			if !ok {
				return nil, nil, fmt.Errorf("%w: profile %q references missing keypair %q", ErrInvalidKeypair, inst.ID, kpID)
			}
			cred.KeypairID = vk.id
			cred.PublicKey = vk.pubB64
			cred.PrivateKey = vk.priv
			cred.Fingerprint = vk.fingerprint
		} else if vk, ok := keypairs[inst.ID]; ok {
			cred.KeypairID = vk.id
			cred.PublicKey = vk.pubB64
			cred.PrivateKey = vk.priv
			cred.Fingerprint = vk.fingerprint
		}

		if transport == "server" && cred.BearerToken == "" && len(cred.PrivateKey) == 0 {
			return nil, nil, fmt.Errorf("%w: server profile %q requires a keypair or bearer token", ErrInvalidProfile, inst.ID)
		}

		idx := len(out)
		seenProfiles[inst.ID] = idx
		byAddr[endpoint] = idx
		out = append(out, validatedProfile{
			meta: profiles.Metadata{ID: inst.ID, Endpoint: endpoint},
			cred: cred,
		})
	}

	pinSummaries := make([]PinSummary, 0, len(exp.CertPins))
	seenPins := make(map[string]bool, len(exp.CertPins))
	for _, pin := range exp.CertPins {
		normAddr, err := normalizePinAddr(pin.HarnessAddr)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid harness_addr", ErrInvalidCertPin)
		}
		fp, err := normalizeFingerprint(pin.Fingerprint)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: invalid fingerprint", ErrInvalidCertPin)
		}

		var idx int
		var ok bool
		if pin.ProfileID != "" {
			if !validID(pin.ProfileID) {
				return nil, nil, fmt.Errorf("%w: invalid profile_id", ErrInvalidCertPin)
			}
			idx, ok = seenProfiles[pin.ProfileID]
		} else {
			idx, ok = byAddr[normAddr]
		}
		if !ok {
			return nil, nil, fmt.Errorf("%w: cert pin does not match any migrated profile", ErrInvalidCertPin)
		}
		profID := out[idx].meta.ID
		pinKey := profID + "\x00" + normAddr
		if seenPins[pinKey] {
			return nil, nil, fmt.Errorf("%w: duplicate cert pin for profile %q", ErrCollision, profID)
		}
		seenPins[pinKey] = true

		summary := PinSummary{
			ProfileID:   profID,
			HarnessAddr: normAddr,
			Fingerprint: fp,
		}
		out[idx].pins = append(out[idx].pins, summary)
		pinSummaries = append(pinSummaries, summary)
	}

	return out, pinSummaries, nil
}

func validID(s string) bool {
	return idPattern.MatchString(s) && !strings.Contains(s, "..") && !strings.Contains(s, "/") && !strings.Contains(s, `\`)
}

func validateEndpoint(transport, rawAddr string) (string, string, error) {
	t := strings.ToLower(strings.TrimSpace(transport))
	if t == "" {
		t = "server"
	}
	addr := strings.TrimSpace(rawAddr)
	if addr == "" {
		return "", "", errors.New("empty address")
	}
	switch t {
	case "server":
		u, err := url.Parse(addr)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			return "", "", errors.New("invalid server URL")
		}
		return t, strings.TrimSuffix(addr, "/"), nil
	case "companion":
		if strings.HasPrefix(addr, "/") {
			if filepath.Clean(addr) != addr || strings.Contains(addr, "..") {
				return "", "", errors.New("invalid companion socket path")
			}
			return t, addr, nil
		}
		if strings.HasPrefix(addr, "unix://") {
			p := strings.TrimPrefix(addr, "unix://")
			if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.Contains(p, "..") {
				return "", "", errors.New("invalid companion unix socket URL")
			}
			return t, p, nil
		}
		u, err := url.Parse(addr)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return "", "", errors.New("invalid companion loopback URL")
		}
		ip := net.ParseIP(u.Hostname())
		if ip == nil || !ip.IsLoopback() {
			return "", "", errors.New("companion URL must be loopback")
		}
		return t, strings.TrimSuffix(addr, "/"), nil
	case "mesh":
		p := strings.TrimPrefix(addr, "unix://")
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.Contains(p, "..") {
			return "", "", errors.New("mesh transport requires an absolute socket path")
		}
		return t, p, nil
	default:
		return "", "", errors.New("unsupported transport")
	}
}

func normalizePinAddr(raw string) (string, error) {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		return "", errors.New("empty harness address")
	}
	if strings.HasPrefix(addr, "/") {
		if filepath.Clean(addr) != addr || strings.Contains(addr, "..") {
			return "", errors.New("invalid socket path")
		}
		return addr, nil
	}
	if strings.HasPrefix(addr, "unix://") {
		p := strings.TrimPrefix(addr, "unix://")
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || strings.Contains(p, "..") {
			return "", errors.New("invalid unix socket")
		}
		return p, nil
	}
	u, err := url.Parse(addr)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("invalid harness URL")
	}
	return strings.TrimSuffix(addr, "/"), nil
}

func decodeBase64Flexible(s string) ([]byte, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, errors.New("empty base64")
	}
	if b, err := base64.StdEncoding.DecodeString(trimmed); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(trimmed)
}

func fingerprintHex(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

func normalizeFingerprint(raw string) (string, error) {
	fp := strings.ToLower(strings.TrimSpace(raw))
	fp = strings.TrimPrefix(fp, "sha256:")
	if !hexSHA256.MatchString(fp) {
		return "", errors.New("fingerprint must be 64-character SHA-256 hex")
	}
	return fp, nil
}

func validateKeypair(kp LegacyKeypair) (validatedKeypair, error) {
	if !validID(kp.ID) {
		return validatedKeypair{}, fmt.Errorf("%w: invalid keypair id", ErrInvalidKeypair)
	}
	privRaw, err := decodeBase64Flexible(kp.PrivateKey)
	if err != nil {
		return validatedKeypair{}, fmt.Errorf("%w: keypair %q has invalid private key encoding", ErrInvalidKeypair, kp.ID)
	}
	var priv ed25519.PrivateKey
	switch len(privRaw) {
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(privRaw)
	case ed25519.PrivateKeySize:
		candidate := ed25519.PrivateKey(privRaw)
		derived := ed25519.NewKeyFromSeed(candidate.Seed())
		if !bytes.Equal(candidate, derived) {
			return validatedKeypair{}, fmt.Errorf("%w: keypair %q private key seed does not match embedded public key", ErrInvalidKeypair, kp.ID)
		}
		priv = derived
	default:
		return validatedKeypair{}, fmt.Errorf("%w: keypair %q has unsupported Ed25519 private key length", ErrInvalidKeypair, kp.ID)
	}

	derivedPub := priv.Public().(ed25519.PublicKey)
	pubRaw, err := decodeBase64Flexible(kp.PublicKey)
	if err != nil || len(pubRaw) != ed25519.PublicKeySize || !bytes.Equal(pubRaw, derivedPub) {
		return validatedKeypair{}, fmt.Errorf("%w: keypair %q public key does not match private key", ErrInvalidKeypair, kp.ID)
	}

	wantFP, err := normalizeFingerprint(kp.Fingerprint)
	if err != nil {
		return validatedKeypair{}, fmt.Errorf("%w: keypair %q has invalid fingerprint", ErrInvalidKeypair, kp.ID)
	}
	gotFP := fingerprintHex(derivedPub)
	if gotFP != wantFP {
		return validatedKeypair{}, fmt.Errorf("%w: keypair %q fingerprint mismatch", ErrInvalidKeypair, kp.ID)
	}

	return validatedKeypair{
		id:          kp.ID,
		pub:         derivedPub,
		priv:        priv,
		pubB64:      base64.StdEncoding.EncodeToString(derivedPub),
		fingerprint: gotFP,
	}, nil
}

func stageAndCommit(toDir string, records []validatedProfile) error {
	dest, err := privatefile.Open(toDir)
	if err != nil {
		return err
	}
	defer dest.Close()

	// Check for collisions with corrupted existing profiles in toDir before staging.
	destStore := profiles.Store{Path: toDir}
	for _, rec := range records {
		_, _, err := destStore.Load(rec.meta.ID)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w: existing profile %q in destination is corrupted", ErrCollision, rec.meta.ID)
		}
	}

	stageName := ".migrate-stage-" + rand.Text()
	stagePath := filepath.Join(toDir, stageName)
	stageDir, err := privatefile.Open(stagePath)
	if err != nil {
		return err
	}
	defer func() {
		stageDir.Close()
		_ = os.RemoveAll(stagePath)
	}()

	stageStore := profiles.Store{Path: stagePath}
	now := time.Now().UTC()

	for _, rec := range records {
		credBytes, err := json.Marshal(rec.cred)
		if err != nil {
			return fmt.Errorf("%w: cannot encode profile %q", ErrInvalidProfile, rec.meta.ID)
		}
		if err := stageStore.Save(rec.meta, credBytes); err != nil {
			return err
		}
		for _, pin := range rec.pins {
			prov := model.Provenance{
				SourceKind: model.SourceLive,
				ProfileID:  rec.meta.ID,
				InstanceID: pin.HarnessAddr,
				Generation: 1,
			}
			obs := model.Observe(prov, now, pin.Fingerprint)
			obs.Freshness = model.Fresh
			obs.Verification = model.Verified
			ps := profiles.PinStore{Path: stagePath, Target: prov}
			if err := ps.Put(obs); err != nil {
				return fmt.Errorf("%w: cannot stage cert pin for profile %q", ErrInvalidCertPin, rec.meta.ID)
			}
		}
	}

	// Validate 100% of staged records through internal/profiles before committing.
	for _, rec := range records {
		gotMeta, gotCred, err := LoadMigratedCredential(stageStore, rec.meta.ID)
		if err != nil {
			return err
		}
		if gotMeta != rec.meta || gotCred.Fingerprint != rec.cred.Fingerprint {
			return fmt.Errorf("%w: staged verification mismatch for %q", ErrInvalidProfile, rec.meta.ID)
		}
		for _, pin := range rec.pins {
			prov := model.Provenance{
				SourceKind: model.SourceLive,
				ProfileID:  rec.meta.ID,
				InstanceID: pin.HarnessAddr,
				Generation: 1,
			}
			ps := profiles.PinStore{Path: stagePath, Target: prov}
			gotPin, err := ps.Get()
			if err != nil || gotPin != pin.Fingerprint {
				return fmt.Errorf("%w: staged cert pin verification failed for %q", ErrInvalidCertPin, rec.meta.ID)
			}
		}
	}

	// Commit every staged regular file atomically into dest via Renameat.
	entries, err := os.ReadDir(stagePath)
	if err != nil {
		return err
	}
	stageFD := int(stageDir.Fd())
	destFD := int(dest.Fd())
	for _, e := range entries {
		name := e.Name()
		if !filepath.IsLocal(name) || filepath.Base(name) != name {
			return ErrInvalidProfile
		}
		var st unix.Stat_t
		if err := unix.Fstatat(stageFD, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			return err
		}
		if st.Mode&unix.S_IFMT != unix.S_IFREG || os.FileMode(st.Mode&0777) != 0600 {
			return ErrInsecurePermissions
		}
		if err := unix.Renameat(stageFD, name, destFD, name); err != nil {
			return err
		}
	}
	if err := dest.Sync(); err != nil {
		return err
	}

	// Verify destination directory permissions remain 0700.
	info, err := dest.Stat()
	if err != nil {
		return err
	}
	stat := info.Sys().(*syscall.Stat_t)
	if info.Mode() != os.ModeDir|0700 || int(stat.Uid) != os.Geteuid() {
		return ErrInsecurePermissions
	}
	return nil
}

package opsbase

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

var (
	// ErrInvalidCandidate indicates missing binding fields or invalid candidate identifier.
	ErrInvalidCandidate = errors.New("opsbase: invalid migration candidate")
	// ErrUnsafePayload indicates a nomination attempted to persist secret material, source code, or local workstation paths.
	ErrUnsafePayload = errors.New("opsbase: privacy-unsafe nomination content rejected")
	// ErrCandidateNotFound indicates the requested local nomination draft does not exist.
	ErrCandidateNotFound = errors.New("opsbase: migration candidate draft not found")
)

var (
	validCandidateIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
	// Reject workstation absolute paths (Unix home/mnt/var/etc/tmp, macOS Users, Windows drive letters, file://).
	workstationPathRe = regexp.MustCompile(`(?i)(file://|(^|[\s"'])/(home|users|var|etc|tmp|mnt|opt|root)/|[a-z]:\\)`)
	// Reject obvious raw secret/token blobs or Lua source code fragments.
	secretOrCodeRe = regexp.MustCompile(`(?i)(-----begin [a-z ]*private key-----|ghp_[a-z0-9]{10,}|sk-[a-z0-9]{10,}|(api[_-]?key|password|secret[_-]?value|bearer)\s*[:=]\s*\S+|\blocal\s+function\b|\brequire\s*\()`)
)

// CandidateAssessment captures the three independent graduation axes in a published nomination.
type CandidateAssessment struct {
	Demand    model.DemandLevel    `json:"demand"`
	Readiness model.ReadinessLevel `json:"readiness"`
	Risk      model.RiskLevel      `json:"risk"`
}

// CandidatePreflightSummary captures optional read-only preflight summary metadata in a published nomination.
type CandidatePreflightSummary struct {
	DestinationCapabilitiesOK bool     `json:"destination_capabilities_ok"`
	RequiredOrigins           []string `json:"required_origins,omitempty"`
	RequiredSecretRefs        []string `json:"required_secret_refs,omitempty"`
	NDXIPGrantChecked         bool     `json:"ndxip_grant_checked"`
	NDXIPGrantAllowed         bool     `json:"ndxip_grant_allowed"`
}

// FlagRequest binds a local "Flag for Server Migration" nomination strictly to
// (PublisherID, KitID, Revision).
type FlagRequest struct {
	ID                    string
	PublisherID           string
	KitID                 string
	KitName               string
	Revision              string
	DestinationTarget     string
	Reason                string
	RequestedCapabilities []string
	NominatedBy           string
	Now                   time.Time
}

// NominationStore manages private local nomination drafts (0700/0600 via privatefile)
// and explicit separate publication to an authorized Corporate Ops-Base Git repository.
type NominationStore struct {
	PrivateDir string
	Clock      func() time.Time
}

// NewNominationStore creates a NominationStore rooted at privateDir.
func NewNominationStore(privateDir string) *NominationStore {
	return &NominationStore{
		PrivateDir: privateDir,
		Clock:      func() time.Time { return time.Now().UTC() },
	}
}

func (s *NominationStore) now(override time.Time) time.Time {
	if !override.IsZero() {
		return override.UTC()
	}
	if s != nil && s.Clock != nil {
		return s.Clock().UTC()
	}
	return time.Now().UTC()
}

func (s *NominationStore) openDraftsDir() (privatefile.Dir, error) {
	if s == nil || strings.TrimSpace(s.PrivateDir) == "" {
		return privatefile.Dir{}, errors.New("opsbase: private directory not configured")
	}
	base := filepath.Clean(s.PrivateDir)
	if !filepath.IsAbs(base) {
		return privatefile.Dir{}, fmt.Errorf("%w: private directory must be absolute", os.ErrInvalid)
	}
	// Ensure base, nominations, and drafts directories exist with 0700 and no symlinks.
	rootDir, err := privatefile.Open(base)
	if err != nil {
		return privatefile.Dir{}, err
	}
	rootDir.Close()

	nomDir, err := privatefile.Open(filepath.Join(base, "nominations"))
	if err != nil {
		return privatefile.Dir{}, err
	}
	nomDir.Close()

	return privatefile.Open(filepath.Join(base, "nominations", "drafts"))
}

// ValidateCandidateID ensures a nomination identifier is safe for filenames and cannot traverse paths.
func ValidateCandidateID(id string) error {
	id = strings.TrimSpace(id)
	if id == "" || strings.Contains(id, "..") || strings.ContainsAny(id, `/\`) {
		return fmt.Errorf("%w: unsafe candidate id %q", ErrInvalidCandidate, id)
	}
	if !validCandidateIDRe.MatchString(id) {
		return fmt.Errorf("%w: invalid candidate id %q", ErrInvalidCandidate, id)
	}
	return nil
}

// ValidatePrivacySafe verifies that nomination fields contain no raw secrets,
// Lua/source code fragments, or local workstation paths.
func ValidatePrivacySafe(c model.MigrationCandidate) error {
	fields := []struct {
		name  string
		value string
		max   int
	}{
		{"id", c.ID, 64},
		{"publisher_id", c.PublisherID, 128},
		{"kit_id", c.KitID, 128},
		{"kit_name", c.KitName, 128},
		{"revision", c.Revision, 128},
		{"destination_target", c.DestinationTarget, 128},
		{"reason", c.Reason, 1024},
	}
	for _, f := range fields {
		if len(f.value) > f.max {
			return fmt.Errorf("%w: %s exceeds maximum length (%d)", ErrUnsafePayload, f.name, f.max)
		}
		if workstationPathRe.MatchString(f.value) {
			return fmt.Errorf("%w: %s must not contain local filesystem paths", ErrUnsafePayload, f.name)
		}
		if secretOrCodeRe.MatchString(f.value) {
			return fmt.Errorf("%w: %s appears to contain secret material or source code", ErrUnsafePayload, f.name)
		}
	}
	if strings.Contains(c.Reason, "\n") && strings.Count(c.Reason, "\n") > 4 {
		return fmt.Errorf("%w: reason must be a concise rationale, not source code", ErrUnsafePayload)
	}
	for _, capName := range c.RequestedCapabilities {
		if len(capName) > 128 || workstationPathRe.MatchString(capName) || secretOrCodeRe.MatchString(capName) {
			return fmt.Errorf("%w: requested capability %q rejected", ErrUnsafePayload, capName)
		}
	}
	if c.RepoPath != "" {
		if filepath.IsAbs(c.RepoPath) || strings.Contains(c.RepoPath, "..") || workstationPathRe.MatchString(c.RepoPath) {
			return fmt.Errorf("%w: repo_path must be a clean repository-relative path", ErrUnsafePayload)
		}
	}
	return nil
}

func generateCandidateID(now time.Time) (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("MC-%04d-%s", now.UTC().Year(), strings.ToUpper(hex.EncodeToString(b[:]))), nil
}

// Flag creates or updates a local draft migration candidate strictly bound to
// (PublisherID, KitID, Revision). DraftOnly is always true; Flag never writes to Git.
func (s *NominationStore) Flag(req FlagRequest) (model.MigrationCandidate, error) {
	pub := strings.TrimSpace(req.PublisherID)
	kitID := strings.TrimSpace(req.KitID)
	rev := strings.TrimSpace(req.Revision)
	if pub == "" || kitID == "" || rev == "" {
		return model.MigrationCandidate{}, fmt.Errorf("%w: publisher_id, kit_id, and revision are required", ErrInvalidCandidate)
	}
	now := s.now(req.Now)
	id := strings.TrimSpace(req.ID)
	if id == "" {
		var err error
		id, err = generateCandidateID(now)
		if err != nil {
			return model.MigrationCandidate{}, err
		}
	}
	if err := ValidateCandidateID(id); err != nil {
		return model.MigrationCandidate{}, err
	}
	kitName := strings.TrimSpace(req.KitName)
	if kitName == "" {
		_, kitName = splitKitID(kitID)
	}
	caps := make([]string, 0, len(req.RequestedCapabilities))
	for _, c := range req.RequestedCapabilities {
		if trimmed := strings.TrimSpace(c); trimmed != "" {
			caps = appendUnique(caps, trimmed)
		}
	}
	cand := model.MigrationCandidate{
		Schema:                MigrationCandidateSchema,
		ID:                    id,
		PublisherID:           pub,
		KitID:                 kitID,
		KitName:               kitName,
		Revision:              rev,
		DestinationTarget:     strings.TrimSpace(req.DestinationTarget),
		Reason:                strings.TrimSpace(req.Reason),
		RequestedCapabilities: caps,
		State:                 model.MigrationDraft,
		DraftOnly:             true,
		RepoPath:              "",
		CreatedAt:             now,
		UpdatedAt:             now,
	}
	if err := ValidatePrivacySafe(cand); err != nil {
		return model.MigrationCandidate{}, err
	}
	dir, err := s.openDraftsDir()
	if err != nil {
		return model.MigrationCandidate{}, err
	}
	defer dir.Close()

	// Preserve original CreatedAt when updating an existing draft.
	if existingRaw, err := dir.Read(id + ".json"); err == nil {
		if prev, pErr := ParseNominationJSON(existingRaw, "", true); pErr == nil && !prev.CreatedAt.IsZero() {
			cand.CreatedAt = prev.CreatedAt
		}
	}

	raw, err := json.MarshalIndent(cand, "", "  ")
	if err != nil {
		return model.MigrationCandidate{}, err
	}
	raw = append(raw, '\n')
	if err := dir.Write(id+".json", raw); err != nil {
		return model.MigrationCandidate{}, err
	}
	return cand, nil
}

// GetDraft reads one local draft nomination by ID from private storage.
func (s *NominationStore) GetDraft(id string) (model.MigrationCandidate, error) {
	if err := ValidateCandidateID(id); err != nil {
		return model.MigrationCandidate{}, err
	}
	dir, err := s.openDraftsDir()
	if err != nil {
		return model.MigrationCandidate{}, err
	}
	defer dir.Close()

	raw, err := dir.Read(id + ".json")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return model.MigrationCandidate{}, ErrCandidateNotFound
		}
		return model.MigrationCandidate{}, err
	}
	cand, err := ParseNominationJSON(raw, "", true)
	if err != nil {
		return model.MigrationCandidate{}, err
	}
	cand.DraftOnly = true
	cand.RepoPath = ""
	return cand, nil
}

// ListDrafts returns all local draft nominations in deterministic ID order.
func (s *NominationStore) ListDrafts() ([]model.MigrationCandidate, error) {
	if s == nil || strings.TrimSpace(s.PrivateDir) == "" {
		return []model.MigrationCandidate{}, nil
	}
	draftsPath := filepath.Join(filepath.Clean(s.PrivateDir), "nominations", "drafts")
	if _, err := os.Lstat(draftsPath); errors.Is(err, os.ErrNotExist) {
		return []model.MigrationCandidate{}, nil
	}
	dir, err := s.openDraftsDir()
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	entries, err := os.ReadDir(draftsPath)
	if err != nil {
		return nil, err
	}
	out := make([]model.MigrationCandidate, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := dir.Read(name)
		if err != nil {
			return nil, err
		}
		cand, err := ParseNominationJSON(raw, "", true)
		if err != nil {
			return nil, fmt.Errorf("opsbase: draft %s: %w", name, err)
		}
		cand.DraftOnly = true
		cand.RepoPath = ""
		out = append(out, cand)
	}
	slices.SortFunc(out, func(a, b model.MigrationCandidate) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// canonicalPublishedDoc is the on-disk schema written to .ops-base/nominations/<id>.json.
// It satisfies ndx.migration-candidate.v1 (matching testdata/pulse/v1/migration-candidate.json)
// without leaking local workstation paths, raw secrets, or source code.
type canonicalPublishedDoc struct {
	Schema                string                     `json:"schema"`
	ID                    string                     `json:"id"`
	Kit                   string                     `json:"kit"`
	KitName               string                     `json:"kit_name,omitempty"`
	KitRevision           string                     `json:"kit_revision"`
	Stage                 model.MigrationState       `json:"stage"`
	SourcePublisher       string                     `json:"source_publisher"`
	TargetServer          string                     `json:"target_server,omitempty"`
	NominatedUnix         int64                      `json:"nominated_unix"`
	Rationale             string                     `json:"rationale,omitempty"`
	RequestedCapabilities []string                   `json:"requested_capabilities,omitempty"`
	DraftOnly             bool                       `json:"draft_only"`
	RepoPath              string                     `json:"repo_path"`
	Assessment            *CandidateAssessment       `json:"assessment,omitempty"`
	Preflight             *CandidatePreflightSummary `json:"preflight,omitempty"`
}

// PublishToGitRepo explicitly writes a clean canonical ndx.migration-candidate.v1
// JSON file to <repoDir>/.ops-base/nominations/<id>.json (DraftOnly: false,
// State: model.MigrationNominated). It rejects unsafe IDs, path traversal, symlinks,
// and privacy-unsafe fields, and returns the clean repo-relative path.
func PublishToGitRepo(repoDir string, candidate model.MigrationCandidate) (string, error) {
	return PublishToGitRepoWithMetadata(repoDir, candidate, nil, nil)
}

// PublishToGitRepoWithMetadata writes a canonical ndx.migration-candidate.v1 file
// with optional independent assessment and preflight summary fields.
func PublishToGitRepoWithMetadata(
	repoDir string,
	candidate model.MigrationCandidate,
	assessment *CandidateAssessment,
	preflight *CandidatePreflightSummary,
) (string, error) {
	root, err := validateRepoRoot(repoDir)
	if err != nil {
		return "", err
	}
	if err := ValidateCandidateID(candidate.ID); err != nil {
		return "", err
	}
	candidate.ID = strings.TrimSpace(candidate.ID)
	candidate.PublisherID = strings.TrimSpace(candidate.PublisherID)
	candidate.KitID = strings.TrimSpace(candidate.KitID)
	candidate.Revision = strings.TrimSpace(candidate.Revision)
	if candidate.PublisherID == "" || candidate.KitID == "" || candidate.Revision == "" {
		return "", fmt.Errorf("%w: publisher_id, kit_id, and revision are required for publication", ErrInvalidCandidate)
	}
	if candidate.KitName == "" {
		_, candidate.KitName = splitKitID(candidate.KitID)
	}

	relPath := ".ops-base/nominations/" + candidate.ID + ".json"
	candidate.Schema = MigrationCandidateSchema
	candidate.DraftOnly = false
	candidate.State = model.MigrationNominated
	candidate.RepoPath = relPath

	if err := ValidatePrivacySafe(candidate); err != nil {
		return "", err
	}

	// Ensure .ops-base and .ops-base/nominations exist inside root without symlinks.
	opsBaseDir := filepath.Join(root, ".ops-base")
	if err := ensureDirNoSymlink(root, opsBaseDir); err != nil {
		return "", err
	}
	nomDir := filepath.Join(opsBaseDir, "nominations")
	if err := ensureDirNoSymlink(root, nomDir); err != nil {
		return "", err
	}

	targetPath := filepath.Join(nomDir, candidate.ID+".json")
	if err := ensureWithin(root, targetPath); err != nil {
		return "", err
	}
	if st, err := os.Lstat(targetPath); err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("%w: %s", ErrSymlinkRejected, relPath)
		}
		if st.IsDir() {
			return "", fmt.Errorf("%w: target is a directory", ErrInvalidCandidate)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}

	nomTime := candidate.UpdatedAt
	if nomTime.IsZero() {
		nomTime = candidate.CreatedAt
	}
	if nomTime.IsZero() {
		nomTime = time.Now().UTC()
	}

	doc := canonicalPublishedDoc{
		Schema:                MigrationCandidateSchema,
		ID:                    candidate.ID,
		Kit:                   candidate.KitID,
		KitName:               candidate.KitName,
		KitRevision:           candidate.Revision,
		Stage:                 model.MigrationNominated,
		SourcePublisher:       candidate.PublisherID,
		TargetServer:          candidate.DestinationTarget,
		NominatedUnix:         nomTime.UTC().Unix(),
		Rationale:             candidate.Reason,
		RequestedCapabilities: slices.Clone(candidate.RequestedCapabilities),
		DraftOnly:             false,
		RepoPath:              relPath,
		Assessment:            assessment,
		Preflight:             preflight,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "", err
	}
	raw = append(raw, '\n')

	if err := writeFileAtomicNoFollow(nomDir, candidate.ID+".json", raw); err != nil {
		return "", err
	}
	return relPath, nil
}

// PublishToGitRepo publishes an existing local draft (by ID) into repoDir as an
// explicit separate action, returning the published candidate and repo-relative path.
func (s *NominationStore) PublishToGitRepo(repoDir string, candidateID string, assessment *CandidateAssessment, preflight *CandidatePreflightSummary) (model.MigrationCandidate, string, error) {
	cand, err := s.GetDraft(candidateID)
	if err != nil {
		return model.MigrationCandidate{}, "", err
	}
	cand.UpdatedAt = s.now(time.Time{})
	relPath, err := PublishToGitRepoWithMetadata(repoDir, cand, assessment, preflight)
	if err != nil {
		return model.MigrationCandidate{}, "", err
	}
	cand.DraftOnly = false
	cand.State = model.MigrationNominated
	cand.RepoPath = relPath
	return cand, relPath, nil
}

func ensureDirNoSymlink(root, dir string) error {
	if err := ensureWithin(root, dir); err != nil {
		return err
	}
	st, err := os.Lstat(dir)
	if err == nil {
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkRejected, filepath.Base(dir))
		}
		if !st.IsDir() {
			return fmt.Errorf("%w: %s is not a directory", ErrInvalidRepo, filepath.Base(dir))
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Mkdir(dir, 0755); err != nil {
		return err
	}
	return ensureWithin(root, dir)
}

func writeFileAtomicNoFollow(dir, name string, data []byte) error {
	dfd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(dfd)

	var rb [6]byte
	if _, err := rand.Read(rb[:]); err != nil {
		return err
	}
	tmp := ".nomination-" + hex.EncodeToString(rb[:]) + ".tmp"
	fd, err := unix.Openat(dfd, tmp, unix.O_WRONLY|unix.O_CREAT|unix.O_EXCL|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0644)
	if err != nil {
		return err
	}
	defer unix.Unlinkat(dfd, tmp, 0)

	f := os.NewFile(uintptr(fd), tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := unix.Renameat(dfd, tmp, dfd, name); err != nil {
		return err
	}
	return nil
}

// IsCandidateStale reports whether an observed kit revision has diverged from the
// revision bound in candidate, invalidating prior readiness until reassessed.
func IsCandidateStale(candidate *model.MigrationCandidate, observedRevision string) bool {
	if candidate == nil {
		return false
	}
	obs := strings.TrimSpace(observedRevision)
	bound := strings.TrimSpace(candidate.Revision)
	if obs == "" || bound == "" {
		return false
	}
	return obs != bound
}

// ReconcileCandidateRevision checks whether candidate is bound to observedRevision.
// When stale, it returns stale=true and a plain-English explanation requiring reassessment.
func ReconcileCandidateRevision(candidate *model.MigrationCandidate, observedRevision string) (stale bool, reason string) {
	if !IsCandidateStale(candidate, observedRevision) {
		return false, ""
	}
	return true, fmt.Sprintf("Kit revision changed from nominated revision %s to %s; re-test and reassess before graduation.",
		candidate.Revision, observedRevision)
}

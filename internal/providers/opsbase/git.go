// Package opsbase provides read-only Corporate Ops-Base Git repository scanning,
// Yin-Yang lifecycle correlation, three-axis graduation assessment, nomination
// draft/publication storage, and read-only server graduation preflight checks.
package opsbase

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
)

// MigrationCandidateSchema is the canonical schema identifier for Ops-Base nominations.
const MigrationCandidateSchema = "ndx.migration-candidate.v1"

// Source provenance labels for the three Yin-Yang lifecycle stages.
const (
	SourceLabelCompanionPulse = "SHARED · Companion pulse"
	SourceLabelGitReviewed    = "GIT · Reviewed revision"
	SourceLabelLiveServer     = "LIVE · Deployed on Server"
)

var (
	// ErrInvalidRepo indicates the configured Ops-Base repository path is missing or invalid.
	ErrInvalidRepo = errors.New("opsbase: invalid repository directory")
	// ErrPathEscape indicates a path attempted traversal outside the repository root.
	ErrPathEscape = errors.New("opsbase: path escapes repository boundary")
	// ErrSymlinkRejected indicates a symlink was encountered inside a scanned or target path.
	ErrSymlinkRejected = errors.New("opsbase: symlink rejected")
)

// RepoSnapshot captures read-only metadata extracted from an authorized Ops-Base Git checkout.
type RepoSnapshot struct {
	RepoName    string                     `json:"repo_name"`
	HeadCommit  string                     `json:"head_commit,omitempty"`
	Branch      string                     `json:"branch,omitempty"`
	ScannedAt   time.Time                  `json:"scanned_at"`
	HasCatalog  bool                       `json:"has_catalog"`
	Kits        []GitKit                   `json:"kits"`
	Nominations []model.MigrationCandidate `json:"nominations"`
}

// GitKit represents one Stage-2 kit discovered statically in an Ops-Base Git repository.
// Stage is always model.StageShared; merging into Git never proves Stage-3 Server deployment.
type GitKit struct {
	ID               string         `json:"id"`
	Namespace        string         `json:"namespace,omitempty"`
	KitName          string         `json:"kit_name"`
	Name             string         `json:"name"`
	RelPath          string         `json:"rel_path"`
	Stage            model.KitStage `json:"stage"`
	Revision         string         `json:"revision"`
	TestedRevision   string         `json:"tested_revision,omitempty"`
	ValidationStatus string         `json:"validation_status,omitempty"`
	TestStatus       string         `json:"test_status,omitempty"`
	TestCount        int            `json:"test_count"`
	FlowCount        int            `json:"flow_count"`
	HasForms         bool           `json:"has_forms"`
	HasContracts     bool           `json:"has_contracts"`
	Origins          []string       `json:"origins,omitempty"`
	SecretRefs       []string       `json:"secret_refs,omitempty"`
	Stores           []string       `json:"stores,omitempty"`
	ScheduledDemand  bool           `json:"scheduled_demand"`
	SharedDemand     bool           `json:"shared_demand"`
	PublisherID      string         `json:"publisher_id,omitempty"`
	GitRepo          string         `json:"git_repo,omitempty"`
	GitBranch        string         `json:"git_branch,omitempty"`
	LoadError        string         `json:"load_error,omitempty"`
}

// CatalogManifest models an optional CI-produced sanitized catalog at .ops-base/catalog/manifest.json.
type CatalogManifest struct {
	Schema      string            `json:"schema,omitempty"`
	Revision    string            `json:"revision,omitempty"`
	Branch      string            `json:"branch,omitempty"`
	GeneratedAt string            `json:"generated_at,omitempty"`
	Kits        []CatalogKitEntry `json:"kits"`
}

// CatalogKitEntry holds static sanitized metadata for one kit in a CI catalog manifest.
type CatalogKitEntry struct {
	ID               string   `json:"id"`
	Kit              string   `json:"kit,omitempty"`
	Namespace        string   `json:"namespace,omitempty"`
	KitName          string   `json:"kit_name,omitempty"`
	Name             string   `json:"name,omitempty"`
	RelPath          string   `json:"rel_path,omitempty"`
	Revision         string   `json:"revision,omitempty"`
	TestedRevision   string   `json:"tested_revision,omitempty"`
	ValidationStatus string   `json:"validation_status,omitempty"`
	TestStatus       string   `json:"test_status,omitempty"`
	TestCount        int      `json:"test_count,omitempty"`
	FlowCount        int      `json:"flow_count,omitempty"`
	Origins          []string `json:"origins,omitempty"`
	OutboundOrigins  []string `json:"outbound_origins,omitempty"`
	SecretRefs       []string `json:"secret_refs,omitempty"`
	Stores           []string `json:"stores,omitempty"`
	ScheduledDemand  bool     `json:"scheduled_demand,omitempty"`
	SharedDemand     bool     `json:"shared_demand,omitempty"`
	PublisherID      string   `json:"publisher_id,omitempty"`
	LoadError        string   `json:"load_error,omitempty"`
}

// ScanRepo reads an authorized local or cloned Corporate Ops-Base Git repository
// strictly read-only, rejecting symlinks and path traversal outside repoDir.
// It never executes Lua or reads secret values, and keeps all discovered Git kits
// at Stage 2 (model.StageShared) regardless of PR merge state.
func ScanRepo(repoDir string) (RepoSnapshot, error) {
	root, err := validateRepoRoot(repoDir)
	if err != nil {
		return RepoSnapshot{}, err
	}

	headCommit, branch, err := readGitHead(root)
	if err != nil {
		return RepoSnapshot{}, err
	}

	repoName := filepath.Base(root)
	snap := RepoSnapshot{
		RepoName:    repoName,
		HeadCommit:  headCommit,
		Branch:      branch,
		ScannedAt:   time.Now().UTC(),
		Kits:        []GitKit{},
		Nominations: []model.MigrationCandidate{},
	}

	catalogByID := map[string]CatalogKitEntry{}
	manifestPath := filepath.Join(root, ".ops-base", "catalog", "manifest.json")
	if exists, err := regularFileWithin(root, manifestPath); err != nil {
		return RepoSnapshot{}, err
	} else if exists {
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			return RepoSnapshot{}, fmt.Errorf("opsbase: read catalog manifest: %w", err)
		}
		var manifest CatalogManifest
		if err := json.Unmarshal(raw, &manifest); err != nil {
			return RepoSnapshot{}, fmt.Errorf("opsbase: parse catalog manifest: %w", err)
		}
		snap.HasCatalog = true
		if snap.HeadCommit == "" && strings.TrimSpace(manifest.Revision) != "" {
			snap.HeadCommit = strings.TrimSpace(manifest.Revision)
		}
		if snap.Branch == "" && strings.TrimSpace(manifest.Branch) != "" {
			snap.Branch = strings.TrimSpace(manifest.Branch)
		}
		for _, entry := range manifest.Kits {
			id := strings.TrimSpace(entry.ID)
			if id == "" {
				id = strings.TrimSpace(entry.Kit)
			}
			if id == "" && entry.Namespace != "" && entry.KitName != "" {
				id = entry.Namespace + "." + entry.KitName
			}
			if id == "" {
				id = strings.TrimSpace(entry.KitName)
			}
			if id == "" {
				continue
			}
			entry.ID = id
			catalogByID[id] = entry
		}
	}

	// Discover M7 kit directories at repo root and under kits/.
	seen := map[string]int{}
	searchParents := []string{root}
	kitsSub := filepath.Join(root, "kits")
	if exists, err := dirWithin(root, kitsSub); err != nil {
		return RepoSnapshot{}, err
	} else if exists {
		searchParents = append(searchParents, kitsSub)
	}

	for _, parent := range searchParents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			return RepoSnapshot{}, fmt.Errorf("opsbase: list %s: %w", parent, err)
		}
		for _, ent := range entries {
			name := ent.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			if parent == root && name == "kits" && ent.IsDir() {
				continue
			}
			full := filepath.Join(parent, name)
			if ent.Type()&fs.ModeSymlink != 0 {
				return RepoSnapshot{}, fmt.Errorf("%w: %s", ErrSymlinkRejected, name)
			}
			if !ent.IsDir() {
				continue
			}
			ok, kit, err := scanKitDir(root, full, repoName, snap.HeadCommit, snap.Branch)
			if err != nil {
				return RepoSnapshot{}, err
			}
			if !ok {
				continue
			}
			if cat, hasCat := catalogByID[kit.ID]; hasCat {
				mergeCatalogEntry(&kit, cat)
				delete(catalogByID, kit.ID)
			}
			// Enforce Stage 2 invariant: Git checkout never proves Stage 3 deployment.
			kit.Stage = model.StageShared
			if idx, dup := seen[kit.ID]; dup {
				snap.Kits[idx] = kit
			} else {
				seen[kit.ID] = len(snap.Kits)
				snap.Kits = append(snap.Kits, kit)
			}
		}
	}

	// Include remaining manifest-only entries (still strictly Stage 2).
	for _, cat := range catalogByID {
		kit := gitKitFromCatalog(cat, repoName, snap.HeadCommit, snap.Branch)
		kit.Stage = model.StageShared
		snap.Kits = append(snap.Kits, kit)
	}

	slices.SortFunc(snap.Kits, func(a, b GitKit) int {
		return strings.Compare(a.ID, b.ID)
	})

	// Scan existing nominations in .ops-base/nominations/*.json.
	noms, err := scanRepoNominations(root)
	if err != nil {
		return RepoSnapshot{}, err
	}
	snap.Nominations = noms

	return snap, nil
}

func validateRepoRoot(repoDir string) (string, error) {
	trimmed := strings.TrimSpace(repoDir)
	if trimmed == "" {
		return "", ErrInvalidRepo
	}
	cleaned := filepath.Clean(trimmed)
	info, err := os.Lstat(cleaned)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidRepo, err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("%w: repository root", ErrSymlinkRejected)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("%w: not a directory", ErrInvalidRepo)
	}
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidRepo, err)
	}
	return abs, nil
}

// ensureWithin checks every path segment from root down to target to prevent
// symlink escapes and directory traversal.
func ensureWithin(root, target string) error {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrPathEscape, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("%w: %s", ErrPathEscape, rel)
	}
	if rel == "." {
		return nil
	}
	cur := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			return fmt.Errorf("%w: %s", ErrPathEscape, rel)
		}
		cur = filepath.Join(cur, part)
		st, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkRejected, rel)
		}
	}
	return nil
}

func regularFileWithin(root, path string) (bool, error) {
	if err := ensureWithin(root, path); err != nil {
		return false, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: %s", ErrSymlinkRejected, filepath.Base(path))
	}
	return st.Mode().IsRegular(), nil
}

func dirWithin(root, path string) (bool, error) {
	if err := ensureWithin(root, path); err != nil {
		return false, err
	}
	st, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("%w: %s", ErrSymlinkRejected, filepath.Base(path))
	}
	return st.IsDir(), nil
}

func readGitHead(root string) (commit string, branch string, err error) {
	gitPath := filepath.Join(root, ".git")
	st, statErr := os.Lstat(gitPath)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return "", "", nil
		}
		return "", "", statErr
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", "", fmt.Errorf("%w: .git", ErrSymlinkRejected)
	}

	if gitBin, lookErr := exec.LookPath("git"); lookErr == nil {
		cmd := exec.Command(gitBin, "-C", root, "rev-parse", "HEAD")
		if out, runErr := cmd.Output(); runErr == nil {
			commit = strings.TrimSpace(string(out))
		}
		bcmd := exec.Command(gitBin, "-C", root, "rev-parse", "--abbrev-ref", "HEAD")
		if out, runErr := bcmd.Output(); runErr == nil {
			b := strings.TrimSpace(string(out))
			if b != "" && b != "HEAD" {
				branch = b
			}
		}
		if commit != "" {
			return commit, branch, nil
		}
	}

	// Safe file-based fallback for bare/minimal .git directories without spawning git.
	if st.IsDir() {
		headFile := filepath.Join(gitPath, "HEAD")
		ok, err := regularFileWithin(root, headFile)
		if err != nil {
			return "", "", err
		}
		if ok {
			raw, err := os.ReadFile(headFile)
			if err != nil {
				return "", "", err
			}
			line := strings.TrimSpace(string(raw))
			if ref, isRef := strings.CutPrefix(line, "ref:"); isRef {
				ref = strings.TrimSpace(ref)
				branch = strings.TrimPrefix(ref, "refs/heads/")
				refPath := filepath.Join(gitPath, filepath.FromSlash(ref))
				if refOK, refErr := regularFileWithin(root, refPath); refErr != nil {
					return "", "", refErr
				} else if refOK {
					if refRaw, rErr := os.ReadFile(refPath); rErr == nil {
						commit = strings.TrimSpace(string(refRaw))
					}
				}
			} else if isHexLike(line) {
				commit = line
			}
		}
	}
	return commit, branch, nil
}

func isHexLike(s string) bool {
	if len(s) < 7 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func scanKitDir(root, dir, repoName, headCommit, branch string) (bool, GitKit, error) {
	if err := ensureWithin(root, dir); err != nil {
		return false, GitKit{}, err
	}
	// Check for M7 kit markers: kit.yaml, kit.yml, fl/, fm/, ct/, test/.
	var manifestFile string
	for _, name := range []string{"kit.yaml", "kit.yml"} {
		candidate := filepath.Join(dir, name)
		ok, err := regularFileWithin(root, candidate)
		if err != nil {
			return false, GitKit{}, err
		}
		if ok {
			manifestFile = candidate
			break
		}
	}
	hasFL, err := dirWithin(root, filepath.Join(dir, "fl"))
	if err != nil {
		return false, GitKit{}, err
	}
	hasFM, err := dirWithin(root, filepath.Join(dir, "fm"))
	if err != nil {
		return false, GitKit{}, err
	}
	hasCT, err := dirWithin(root, filepath.Join(dir, "ct"))
	if err != nil {
		return false, GitKit{}, err
	}
	hasTest, err := dirWithin(root, filepath.Join(dir, "test"))
	if err != nil {
		return false, GitKit{}, err
	}
	if manifestFile == "" && !hasFL && !hasFM && !hasCT && !hasTest {
		return false, GitKit{}, nil
	}

	relPath, err := filepath.Rel(root, dir)
	if err != nil {
		return false, GitKit{}, fmt.Errorf("%w: %v", ErrPathEscape, err)
	}
	base := filepath.Base(dir)
	ns, kitName := splitKitID(base)
	kit := GitKit{
		ID:           base,
		Namespace:    ns,
		KitName:      kitName,
		Name:         kitName,
		RelPath:      filepath.ToSlash(relPath),
		Stage:        model.StageShared,
		HasForms:     hasFM,
		HasContracts: hasCT,
		GitRepo:      repoName,
		GitBranch:    branch,
	}

	if hasFL {
		cnt, err := countRegularFiles(root, filepath.Join(dir, "fl"))
		if err != nil {
			return false, GitKit{}, err
		}
		kit.FlowCount = cnt
	}
	if hasTest {
		cnt, err := countRegularFiles(root, filepath.Join(dir, "test"))
		if err != nil {
			return false, GitKit{}, err
		}
		kit.TestCount = cnt
	}

	if manifestFile != "" {
		raw, err := os.ReadFile(manifestFile)
		if err != nil {
			return false, GitKit{}, fmt.Errorf("opsbase: read %s: %w", kit.RelPath, err)
		}
		applySimpleKitYAML(&kit, raw)
	}

	if kit.ID == "" {
		if kit.Namespace != "" && kit.KitName != "" {
			kit.ID = kit.Namespace + "." + kit.KitName
		} else {
			kit.ID = base
		}
	}
	if kit.Name == "" {
		kit.Name = kit.KitName
	}
	if kit.Revision == "" && headCommit != "" {
		kit.Revision = "git:" + shortRev(headCommit)
	}
	return true, kit, nil
}

func countRegularFiles(root, dir string) (int, error) {
	count := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%w: %s", ErrSymlinkRejected, path)
		}
		if err := ensureWithin(root, path); err != nil {
			return err
		}
		if d.IsDir() {
			if path != dir && strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasPrefix(d.Name(), ".") {
			count++
		}
		return nil
	})
	return count, err
}

func splitKitID(id string) (namespace, kitName string) {
	if ns, name, ok := strings.Cut(id, "."); ok && ns != "" && name != "" {
		return ns, name
	}
	return "", id
}

func shortRev(rev string) string {
	rev = strings.TrimSpace(rev)
	if len(rev) > 12 {
		return rev[:12]
	}
	return rev
}

// applySimpleKitYAML extracts static manifest metadata from kit.yaml without
// executing any code or reading external files/secrets.
func applySimpleKitYAML(kit *GitKit, raw []byte) {
	var currentList string
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimRight(rawLine, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.HasPrefix(trimmed, "- ") && currentList != "" {
			val := cleanYAMLValue(strings.TrimPrefix(trimmed, "- "))
			if val == "" {
				continue
			}
			switch currentList {
			case "origins", "outbound_origins":
				kit.Origins = appendUnique(kit.Origins, val)
			case "secret_refs", "secrets":
				kit.SecretRefs = appendUnique(kit.SecretRefs, val)
			case "stores":
				kit.Stores = appendUnique(kit.Stores, val)
			}
			continue
		}

		// Top-level key: value pair.
		if !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "\t") {
			currentList = ""
		}
		k, v, ok := strings.Cut(trimmed, ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		if val == "" {
			switch key {
			case "origins", "outbound_origins", "secret_refs", "secrets", "stores":
				currentList = key
			}
			continue
		}

		// Handle inline YAML array: [a, b]
		if strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]") {
			inner := strings.TrimSpace(val[1 : len(val)-1])
			for _, item := range strings.Split(inner, ",") {
				cv := cleanYAMLValue(item)
				if cv == "" {
					continue
				}
				switch key {
				case "origins", "outbound_origins":
					kit.Origins = appendUnique(kit.Origins, cv)
				case "secret_refs", "secrets":
					kit.SecretRefs = appendUnique(kit.SecretRefs, cv)
				case "stores":
					kit.Stores = appendUnique(kit.Stores, cv)
				}
			}
			continue
		}

		cv := cleanYAMLValue(val)
		switch key {
		case "id":
			kit.ID = cv
			if ns, name := splitKitID(cv); ns != "" {
				kit.Namespace = ns
				kit.KitName = name
			}
		case "namespace":
			kit.Namespace = cv
		case "kit_name":
			kit.KitName = cv
		case "name", "display_name":
			kit.Name = cv
		case "revision":
			kit.Revision = cv
		case "tested_revision":
			kit.TestedRevision = cv
		case "validation_status":
			kit.ValidationStatus = cv
		case "test_status":
			kit.TestStatus = cv
		case "test_count":
			if n, err := strconv.Atoi(cv); err == nil && n >= 0 {
				kit.TestCount = n
			}
		case "flow_count":
			if n, err := strconv.Atoi(cv); err == nil && n >= 0 {
				kit.FlowCount = n
			}
		case "publisher_id", "owner":
			kit.PublisherID = cv
		case "scheduled_demand":
			kit.ScheduledDemand = parseBool(cv)
		case "shared_demand":
			kit.SharedDemand = parseBool(cv)
		case "load_error":
			kit.LoadError = cv
		}
	}
}

func cleanYAMLValue(v string) string {
	v = strings.TrimSpace(v)
	if idx := strings.Index(v, " #"); idx >= 0 {
		v = strings.TrimSpace(v[:idx])
	}
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		v = v[1 : len(v)-1]
	}
	return strings.TrimSpace(v)
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "true", "yes", "1":
		return true
	default:
		return false
	}
}

func appendUnique(dst []string, val string) []string {
	if val == "" || slices.Contains(dst, val) {
		return dst
	}
	return append(dst, val)
}

func mergeCatalogEntry(kit *GitKit, cat CatalogKitEntry) {
	if cat.Namespace != "" {
		kit.Namespace = cat.Namespace
	}
	if cat.KitName != "" {
		kit.KitName = cat.KitName
	}
	if cat.Name != "" {
		kit.Name = cat.Name
	}
	if cat.Revision != "" {
		kit.Revision = cat.Revision
	}
	if cat.TestedRevision != "" {
		kit.TestedRevision = cat.TestedRevision
	}
	if cat.ValidationStatus != "" {
		kit.ValidationStatus = cat.ValidationStatus
	}
	if cat.TestStatus != "" {
		kit.TestStatus = cat.TestStatus
	}
	if cat.TestCount > kit.TestCount {
		kit.TestCount = cat.TestCount
	}
	if cat.FlowCount > kit.FlowCount {
		kit.FlowCount = cat.FlowCount
	}
	for _, o := range cat.Origins {
		kit.Origins = appendUnique(kit.Origins, strings.TrimSpace(o))
	}
	for _, o := range cat.OutboundOrigins {
		kit.Origins = appendUnique(kit.Origins, strings.TrimSpace(o))
	}
	for _, s := range cat.SecretRefs {
		kit.SecretRefs = appendUnique(kit.SecretRefs, strings.TrimSpace(s))
	}
	for _, st := range cat.Stores {
		kit.Stores = appendUnique(kit.Stores, strings.TrimSpace(st))
	}
	if cat.ScheduledDemand {
		kit.ScheduledDemand = true
	}
	if cat.SharedDemand {
		kit.SharedDemand = true
	}
	if cat.PublisherID != "" {
		kit.PublisherID = cat.PublisherID
	}
	if cat.LoadError != "" {
		kit.LoadError = cat.LoadError
	}
}

func gitKitFromCatalog(cat CatalogKitEntry, repoName, headCommit, branch string) GitKit {
	ns, kitName := splitKitID(cat.ID)
	if cat.Namespace != "" {
		ns = cat.Namespace
	}
	if cat.KitName != "" {
		kitName = cat.KitName
	}
	name := cat.Name
	if name == "" {
		name = kitName
	}
	kit := GitKit{
		ID:        cat.ID,
		Namespace: ns,
		KitName:   kitName,
		Name:      name,
		RelPath:   cat.RelPath,
		Stage:     model.StageShared,
		GitRepo:   repoName,
		GitBranch: branch,
	}
	mergeCatalogEntry(&kit, cat)
	if kit.Revision == "" && headCommit != "" {
		kit.Revision = "git:" + shortRev(headCommit)
	}
	return kit
}

func scanRepoNominations(root string) ([]model.MigrationCandidate, error) {
	nomDir := filepath.Join(root, ".ops-base", "nominations")
	exists, err := dirWithin(root, nomDir)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []model.MigrationCandidate{}, nil
	}
	entries, err := os.ReadDir(nomDir)
	if err != nil {
		return nil, fmt.Errorf("opsbase: list nominations: %w", err)
	}
	out := make([]model.MigrationCandidate, 0, len(entries))
	for _, ent := range entries {
		name := ent.Name()
		if ent.Type()&fs.ModeSymlink != 0 {
			return nil, fmt.Errorf("%w: .ops-base/nominations/%s", ErrSymlinkRejected, name)
		}
		if ent.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		full := filepath.Join(nomDir, name)
		ok, err := regularFileWithin(root, full)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			return nil, fmt.Errorf("opsbase: read nomination %s: %w", name, err)
		}
		cand, err := ParseNominationJSON(raw, ".ops-base/nominations/"+name, false)
		if err != nil {
			return nil, fmt.Errorf("opsbase: parse nomination %s: %w", name, err)
		}
		out = append(out, cand)
	}
	slices.SortFunc(out, func(a, b model.MigrationCandidate) int {
		return strings.Compare(a.ID, b.ID)
	})
	return out, nil
}

// nominationWireDoc decodes both the canonical ndx.migration-candidate.v1 contract
// fixture and model.MigrationCandidate fields.
type nominationWireDoc struct {
	Schema                string    `json:"schema"`
	ID                    string    `json:"id"`
	Kit                   string    `json:"kit,omitempty"`
	KitID                 string    `json:"kit_id,omitempty"`
	KitName               string    `json:"kit_name,omitempty"`
	KitRevision           string    `json:"kit_revision,omitempty"`
	Revision              string    `json:"revision,omitempty"`
	Stage                 string    `json:"stage,omitempty"`
	State                 string    `json:"state,omitempty"`
	SourcePublisher       string    `json:"source_publisher,omitempty"`
	PublisherID           string    `json:"publisher_id,omitempty"`
	TargetServer          string    `json:"target_server,omitempty"`
	DestinationTarget     string    `json:"destination_target,omitempty"`
	Rationale             string    `json:"rationale,omitempty"`
	Reason                string    `json:"reason,omitempty"`
	RequestedCapabilities []string  `json:"requested_capabilities,omitempty"`
	NominatedUnix         int64     `json:"nominated_unix,omitempty"`
	CreatedAt             time.Time `json:"created_at,omitempty"`
	UpdatedAt             time.Time `json:"updated_at,omitempty"`
	DraftOnly             *bool     `json:"draft_only,omitempty"`
	RepoPath              string    `json:"repo_path,omitempty"`
}

// ParseNominationJSON parses a canonical ndx.migration-candidate.v1 JSON document
// into model.MigrationCandidate.
func ParseNominationJSON(raw []byte, repoPath string, defaultDraft bool) (model.MigrationCandidate, error) {
	var doc nominationWireDoc
	dec := json.NewDecoder(bytes.NewReader(raw))
	if err := dec.Decode(&doc); err != nil {
		return model.MigrationCandidate{}, err
	}
	if strings.TrimSpace(doc.Schema) != MigrationCandidateSchema {
		return model.MigrationCandidate{}, fmt.Errorf("unsupported nomination schema %q", doc.Schema)
	}
	id := strings.TrimSpace(doc.ID)
	if err := ValidateCandidateID(id); err != nil {
		return model.MigrationCandidate{}, err
	}
	kitID := firstNonEmpty(doc.KitID, doc.Kit)
	rev := firstNonEmpty(doc.Revision, doc.KitRevision)
	pub := firstNonEmpty(doc.PublisherID, doc.SourcePublisher)
	if kitID == "" || rev == "" || pub == "" {
		return model.MigrationCandidate{}, errors.New("nomination must bind publisher_id, kit_id, and revision")
	}
	kitName := doc.KitName
	if kitName == "" {
		_, kitName = splitKitID(kitID)
	}
	stateStr := firstNonEmpty(doc.State, doc.Stage)
	state := parseMigrationState(stateStr, defaultDraft)
	draftOnly := defaultDraft
	if doc.DraftOnly != nil {
		draftOnly = *doc.DraftOnly
	}
	if repoPath != "" && !defaultDraft {
		draftOnly = false
	}
	created := doc.CreatedAt
	if created.IsZero() && doc.NominatedUnix > 0 {
		created = time.Unix(doc.NominatedUnix, 0).UTC()
	}
	updated := doc.UpdatedAt
	if updated.IsZero() {
		updated = created
	}
	rp := doc.RepoPath
	if rp == "" {
		rp = repoPath
	}
	return model.MigrationCandidate{
		Schema:                MigrationCandidateSchema,
		ID:                    id,
		PublisherID:           pub,
		KitID:                 kitID,
		KitName:               kitName,
		Revision:              rev,
		DestinationTarget:     firstNonEmpty(doc.DestinationTarget, doc.TargetServer),
		Reason:                firstNonEmpty(doc.Reason, doc.Rationale),
		RequestedCapabilities: slices.Clone(doc.RequestedCapabilities),
		State:                 state,
		DraftOnly:             draftOnly,
		RepoPath:              rp,
		CreatedAt:             created,
		UpdatedAt:             updated,
	}, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseMigrationState(raw string, draftDefault bool) model.MigrationState {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(model.MigrationDraft):
		return model.MigrationDraft
	case string(model.MigrationNominated), "published":
		return model.MigrationNominated
	case string(model.MigrationInReview):
		return model.MigrationInReview
	case string(model.MigrationApproved):
		return model.MigrationApproved
	case string(model.MigrationGraduated):
		return model.MigrationGraduated
	case string(model.MigrationDeclined):
		return model.MigrationDeclined
	case string(model.MigrationSuperseded):
		return model.MigrationSuperseded
	default:
		if draftDefault {
			return model.MigrationDraft
		}
		return model.MigrationNominated
	}
}

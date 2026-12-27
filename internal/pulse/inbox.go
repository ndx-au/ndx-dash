package pulse

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// NominationsRelDir is the relative path inside a Corporate Ops-Base Git repo
// where Flag for Server Migration nomination files live.
const NominationsRelDir = ".ops-base/nominations"

// PollInbox scans <repoDir>/.ops-base/nominations/*.json (outbound Git poll model)
// and returns only validated migration candidates matching publisherID (and
// optional kitIDs), isolating identical kit names across different publishers.
func PollInbox(repoDir, publisherID string, kitIDs []string) ([]CandidateDoc, error) {
	if strings.TrimSpace(repoDir) == "" {
		return nil, errors.New("pulse inbox: repo directory is required")
	}
	if err := validateSafeID("publisher_id", publisherID); err != nil {
		return nil, err
	}

	absRepo, err := filepath.Abs(repoDir)
	if err != nil {
		return nil, err
	}
	absRepo = filepath.Clean(absRepo)

	nomDir := filepath.Join(absRepo, ".ops-base", "nominations")
	info, err := os.Lstat(nomDir)
	if errors.Is(err, os.ErrNotExist) {
		return []CandidateDoc{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("pulse inbox: stat nominations dir: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return nil, errors.New("pulse inbox: nominations path must be a regular directory")
	}

	kitFilter := make(map[string]struct{}, len(kitIDs))
	for _, k := range kitIDs {
		k = strings.TrimSpace(k)
		if k != "" {
			kitFilter[k] = struct{}{}
		}
	}

	entries, err := os.ReadDir(nomDir)
	if err != nil {
		return nil, fmt.Errorf("pulse inbox: read nominations dir: %w", err)
	}

	matches := make([]CandidateDoc, 0)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		fullPath := filepath.Join(nomDir, name)
		st, err := os.Lstat(fullPath)
		if err != nil {
			return nil, fmt.Errorf("pulse inbox: stat %s: %w", name, err)
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return nil, fmt.Errorf("pulse inbox: refusing non-regular nomination file %s", name)
		}
		raw, err := readBoundedRegularFile(fullPath, MaxCandidateBytes)
		if err != nil {
			return nil, fmt.Errorf("pulse inbox: read %s: %w", name, err)
		}
		doc, err := DecodeMigrationCandidate(raw)
		if err != nil {
			return nil, fmt.Errorf("pulse inbox: decode %s: %w", name, err)
		}
		if doc.SourcePublisher != publisherID {
			continue
		}
		if len(kitFilter) > 0 {
			_, matchKit := kitFilter[doc.Kit]
			_, matchKitID := kitFilter[doc.KitID]
			if !matchKit && !matchKitID {
				continue
			}
		}
		matches = append(matches, doc)
	}

	slices.SortFunc(matches, compareCandidates)
	return matches, nil
}

func readBoundedRegularFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maxBytes {
		return nil, ErrPayloadTooLarge
	}
	return raw, nil
}

package pulse

import (
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

const (
	// DefaultStaleAfter is the age after which an active observation is flagged stale.
	DefaultStaleAfter = 1 * time.Hour
	// DefaultRetentionTTL is the retention period after which expired observations are pruned.
	DefaultRetentionTTL = 30 * 24 * time.Hour
	// DefaultMaxPublishers caps the number of enrolled/active publishers.
	DefaultMaxPublishers = 250
	// DefaultMaxKits caps total active kit observations stored across all publishers.
	DefaultMaxKits = 5000

	publishersFileName = "publishers.json"
)

// StoreConfig configures the bounded atomic JSON pulse store.
type StoreConfig struct {
	DataDir             string
	StaleAfter          time.Duration
	RetentionTTL        time.Duration
	MaxPublishers       int
	MaxKits             int
	MaxObservationBytes int
}

// PublisherRecord represents one enrolled pulse publisher in publishers.json.
type PublisherRecord struct {
	PublisherID string `json:"publisher_id"`
	TokenSHA256 string `json:"token_sha256"`
	Label       string `json:"label,omitempty"`
	Revoked     bool   `json:"revoked,omitempty"`
}

type publishersFile struct {
	Publishers []PublisherRecord `json:"publishers"`
}

type storedObservation struct {
	Observation ObservationDoc `json:"observation"`
	RecordedAt  time.Time      `json:"recorded_at"`
}

type publisherObservationsFile struct {
	PublisherID string                       `json:"publisher_id"`
	Kits        map[string]storedObservation `json:"kits"`
}

type publisherReplayFile struct {
	PublisherID string            `json:"publisher_id"`
	Floors      map[string]uint64 `json:"floors"`
}

// ActiveObservation represents one non-expired pulse snapshot read from the store.
type ActiveObservation struct {
	PublisherID string         `json:"publisher_id"`
	KitID       string         `json:"kit_id"`
	Observation ObservationDoc `json:"observation"`
	Pulse       model.KitPulse `json:"pulse"`
	RecordedAt  time.Time      `json:"recorded_at"`
	Stale       bool           `json:"stale"`
}

// Store persists enrolled publishers, latest kit observations, and durable
// monotonic replay floors as bounded atomic JSON snapshots under 0700/0600 permissions.
type Store struct {
	mu         sync.Mutex
	cfg        StoreConfig
	rootDir    privatefile.Dir
	obsDir     privatefile.Dir
	replayDir  privatefile.Dir
	obsPath    string
	replayPath string
}

// HashToken returns the lowercase hex SHA-256 digest of a bearer token.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func publisherFileName(publisherID string) string {
	sum := sha256.Sum256([]byte(publisherID))
	return hex.EncodeToString(sum[:]) + ".json"
}

// OpenStore opens (or initializes) a private 0700/0600 pulse store directory.
func OpenStore(cfg StoreConfig) (*Store, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("pulse store: data dir is required")
	}
	absDir, err := filepath.Abs(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("pulse store: resolve data dir: %w", err)
	}
	cfg.DataDir = filepath.Clean(absDir)
	if cfg.StaleAfter <= 0 {
		cfg.StaleAfter = DefaultStaleAfter
	}
	if cfg.RetentionTTL <= 0 {
		cfg.RetentionTTL = DefaultRetentionTTL
	}
	if cfg.MaxPublishers <= 0 {
		cfg.MaxPublishers = DefaultMaxPublishers
	}
	if cfg.MaxKits <= 0 {
		cfg.MaxKits = DefaultMaxKits
	}
	if cfg.MaxObservationBytes <= 0 {
		cfg.MaxObservationBytes = MaxObservationBytes
	}

	rootDir, err := privatefile.Open(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("pulse store: open root dir: %w", err)
	}
	obsPath := filepath.Join(cfg.DataDir, "observations")
	obsDir, err := privatefile.Open(obsPath)
	if err != nil {
		_ = rootDir.Close()
		return nil, fmt.Errorf("pulse store: open observations dir: %w", err)
	}
	replayPath := filepath.Join(cfg.DataDir, "replay")
	replayDir, err := privatefile.Open(replayPath)
	if err != nil {
		_ = obsDir.Close()
		_ = rootDir.Close()
		return nil, fmt.Errorf("pulse store: open replay dir: %w", err)
	}

	return &Store{
		cfg:        cfg,
		rootDir:    rootDir,
		obsDir:     obsDir,
		replayDir:  replayDir,
		obsPath:    obsPath,
		replayPath: replayPath,
	}, nil
}

// Close closes the underlying private directory file descriptors.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	if s.replayDir.File != nil {
		errs = append(errs, s.replayDir.Close())
	}
	if s.obsDir.File != nil {
		errs = append(errs, s.obsDir.Close())
	}
	if s.rootDir.File != nil {
		errs = append(errs, s.rootDir.Close())
	}
	return errors.Join(errs...)
}

// EnrollPublisher adds or updates a publisher record in publishers.json.
func (s *Store) EnrollPublisher(rec PublisherRecord) error {
	if err := validatePublisherRecord(rec); err != nil {
		return err
	}
	rec.TokenSHA256 = strings.ToLower(rec.TokenSHA256)

	s.mu.Lock()
	defer s.mu.Unlock()

	pubs, err := s.loadPublishersLocked()
	if err != nil {
		return err
	}
	updated := false
	for i := range pubs {
		if pubs[i].PublisherID == rec.PublisherID {
			pubs[i] = rec
			updated = true
			break
		}
	}
	if !updated {
		if len(pubs) >= s.cfg.MaxPublishers {
			return fmt.Errorf("%w: max publishers (%d) reached", ErrCapacityExceeded, s.cfg.MaxPublishers)
		}
		pubs = append(pubs, rec)
	}
	slices.SortFunc(pubs, func(a, b PublisherRecord) int {
		return cmp.Compare(a.PublisherID, b.PublisherID)
	})
	return s.savePublishersLocked(pubs)
}

// RevokePublisher marks an enrolled publisher as revoked in publishers.json.
func (s *Store) RevokePublisher(publisherID string) error {
	if err := validateSafeID("publisher_id", publisherID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	pubs, err := s.loadPublishersLocked()
	if err != nil {
		return err
	}
	found := false
	for i := range pubs {
		if pubs[i].PublisherID == publisherID {
			pubs[i].Revoked = true
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w: publisher %q not enrolled", ErrUnauthorized, publisherID)
	}
	return s.savePublishersLocked(pubs)
}

// ListPublishers returns all enrolled publisher records sorted by PublisherID.
func (s *Store) ListPublishers() ([]PublisherRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	pubs, err := s.loadPublishersLocked()
	if err != nil {
		return nil, err
	}
	return slices.Clone(pubs), nil
}

// VerifyPublisher checks publisherID and bearer token in constant time against
// publishers.json, rejecting unknown, mismatched, or revoked publishers.
func (s *Store) VerifyPublisher(publisherID, token string) (PublisherRecord, error) {
	if publisherID == "" || token == "" {
		return PublisherRecord{}, ErrUnauthorized
	}
	if err := validateSafeID("publisher_id", publisherID); err != nil {
		return PublisherRecord{}, ErrUnauthorized
	}
	presented := HashToken(token)

	s.mu.Lock()
	defer s.mu.Unlock()

	pubs, err := s.loadPublishersLocked()
	if err != nil {
		return PublisherRecord{}, err
	}
	var matched PublisherRecord
	found := false
	tokenOK := false
	for _, rec := range pubs {
		idMatch := subtle.ConstantTimeCompare([]byte(rec.PublisherID), []byte(publisherID)) == 1
		tokMatch := subtle.ConstantTimeCompare([]byte(strings.ToLower(rec.TokenSHA256)), []byte(presented)) == 1
		if idMatch {
			found = true
			matched = rec
			tokenOK = tokMatch
		}
	}
	if !found || !tokenOK || matched.Revoked {
		return PublisherRecord{}, ErrUnauthorized
	}
	return matched, nil
}

// RecordObservation validates and persists a kit observation atomically.
// It enforces monotonic sequence numbers against durable replay floors (which
// persist across observation TTL expiry), prunes expired observations, and
// enforces configured publisher and kit caps.
func (s *Store) RecordObservation(now time.Time, doc ObservationDoc) error {
	if err := doc.Validate(); err != nil {
		return err
	}
	encoded, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if len(encoded) > s.cfg.MaxObservationBytes {
		return ErrPayloadTooLarge
	}
	obsAt, err := doc.ObservedTime()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	nowUTC := now.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	// 1. Check monotonic replay floor FIRST so expired observations can never be
	// resurrected with an old sequence number.
	replayDoc, err := s.loadReplayLocked(doc.PublisherID)
	if err != nil {
		return err
	}
	if floor := replayDoc.Floors[doc.KitID]; doc.Sequence <= floor {
		return fmt.Errorf("%w: publisher=%s kit=%s sequence=%d floor=%d",
			ErrReplay, doc.PublisherID, doc.KitID, doc.Sequence, floor)
	}

	// 2. Reject an observation that is already expired at ingestion time.
	if nowUTC.Sub(obsAt) > s.cfg.RetentionTTL {
		return fmt.Errorf("%w: observed_at %s exceeds retention TTL %s",
			ErrExpired, doc.ObservedAt, s.cfg.RetentionTTL)
	}

	// 3. Prune expired observations before checking publisher/kit capacity caps.
	if _, err := s.purgeExpiredLocked(nowUTC); err != nil {
		return err
	}

	// 4. Enforce global publisher and kit bounds.
	activePublishers, totalKits, publisherExists, kitExists, err := s.countActiveLocked(doc.PublisherID, doc.KitID)
	if err != nil {
		return err
	}
	if !publisherExists && activePublishers >= s.cfg.MaxPublishers {
		return fmt.Errorf("%w: max active publishers (%d) reached", ErrCapacityExceeded, s.cfg.MaxPublishers)
	}
	if !kitExists && totalKits >= s.cfg.MaxKits {
		return fmt.Errorf("%w: max active kits (%d) reached", ErrCapacityExceeded, s.cfg.MaxKits)
	}

	// 5. Persist replay floor FIRST so a crash never regresses replay protection.
	replayDoc.PublisherID = doc.PublisherID
	if replayDoc.Floors == nil {
		replayDoc.Floors = make(map[string]uint64)
	}
	replayDoc.Floors[doc.KitID] = doc.Sequence
	if err := s.saveReplayLocked(replayDoc); err != nil {
		return err
	}

	// 6. Atomically update the publisher's latest observation snapshot for KitID.
	pubObs, err := s.loadPublisherObsLocked(doc.PublisherID)
	if err != nil {
		return err
	}
	pubObs.PublisherID = doc.PublisherID
	if pubObs.Kits == nil {
		pubObs.Kits = make(map[string]storedObservation)
	}
	pubObs.Kits[doc.KitID] = storedObservation{
		Observation: doc,
		RecordedAt:  nowUTC,
	}
	return s.savePublisherObsLocked(pubObs)
}

// ListActive returns all non-expired observations across all publishers,
// pruning expired entries while preserving durable replay floors and flagging
// entries older than StaleAfter.
func (s *Store) ListActive(now time.Time) ([]ActiveObservation, error) {
	nowUTC := now.UTC()

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, err := s.purgeExpiredLocked(nowUTC); err != nil {
		return nil, err
	}

	entries, err := os.ReadDir(s.obsPath)
	if err != nil {
		return nil, err
	}

	active := make([]ActiveObservation, 0)
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		pubObs, err := s.loadObsFileLocked(name)
		if err != nil {
			return nil, err
		}
		for kitID, rec := range pubObs.Kits {
			obsAt, err := rec.Observation.ObservedTime()
			if err != nil {
				continue
			}
			if nowUTC.Sub(obsAt) > s.cfg.RetentionTTL {
				continue
			}
			active = append(active, ActiveObservation{
				PublisherID: rec.Observation.PublisherID,
				KitID:       kitID,
				Observation: rec.Observation,
				Pulse:       ToModelPulse(rec.Observation),
				RecordedAt:  rec.RecordedAt,
				Stale:       nowUTC.Sub(obsAt) > s.cfg.StaleAfter,
			})
		}
	}

	slices.SortFunc(active, func(a, b ActiveObservation) int {
		if c := cmp.Compare(a.PublisherID, b.PublisherID); c != 0 {
			return c
		}
		return cmp.Compare(a.KitID, b.KitID)
	})
	return active, nil
}

// PurgeExpired removes observations older than RetentionTTL from observations/
// while preserving replay/ sequence floors intact.
func (s *Store) PurgeExpired(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.purgeExpiredLocked(now.UTC())
}

func (s *Store) purgeExpiredLocked(nowUTC time.Time) (int, error) {
	entries, err := os.ReadDir(s.obsPath)
	if err != nil {
		return 0, err
	}
	purged := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		pubObs, err := s.loadObsFileLocked(name)
		if err != nil {
			return purged, err
		}
		changed := false
		for kitID, rec := range pubObs.Kits {
			obsAt, err := rec.Observation.ObservedTime()
			if err != nil || nowUTC.Sub(obsAt) > s.cfg.RetentionTTL {
				delete(pubObs.Kits, kitID)
				purged++
				changed = true
			}
		}
		if !changed {
			continue
		}
		if len(pubObs.Kits) == 0 {
			if err := os.Remove(filepath.Join(s.obsPath, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return purged, err
			}
			continue
		}
		if err := s.saveObsFileLocked(name, pubObs); err != nil {
			return purged, err
		}
	}
	return purged, nil
}

func (s *Store) countActiveLocked(targetPublisher, targetKit string) (publishers int, totalKits int, publisherExists bool, kitExists bool, err error) {
	entries, err := os.ReadDir(s.obsPath)
	if err != nil {
		return 0, 0, false, false, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ".json") {
			continue
		}
		pubObs, err := s.loadObsFileLocked(name)
		if err != nil {
			return 0, 0, false, false, err
		}
		if len(pubObs.Kits) == 0 {
			continue
		}
		publishers++
		totalKits += len(pubObs.Kits)
		if pubObs.PublisherID == targetPublisher {
			publisherExists = true
			if _, ok := pubObs.Kits[targetKit]; ok {
				kitExists = true
			}
		}
	}
	return publishers, totalKits, publisherExists, kitExists, nil
}

func validatePublisherRecord(rec PublisherRecord) error {
	if err := validateSafeID("publisher_id", rec.PublisherID); err != nil {
		return err
	}
	if len(rec.TokenSHA256) != 64 {
		return fmt.Errorf("%w: token_sha256 must be 64 hex chars", ErrInvalidSchema)
	}
	if _, err := hex.DecodeString(rec.TokenSHA256); err != nil {
		return fmt.Errorf("%w: token_sha256 must be valid hex", ErrInvalidSchema)
	}
	if rec.Label != "" {
		if err := ValidateForbiddenContent("label", rec.Label); err != nil {
			return err
		}
		if !safeLabelRe.MatchString(rec.Label) {
			return fmt.Errorf("%w: invalid publisher label", ErrInvalidSchema)
		}
	}
	return nil
}

func (s *Store) loadPublishersLocked() ([]PublisherRecord, error) {
	raw, err := s.rootDir.Read(publishersFileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var doc publishersFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("pulse store: decode %s: %w", publishersFileName, err)
	}
	return doc.Publishers, nil
}

func (s *Store) savePublishersLocked(pubs []PublisherRecord) error {
	if pubs == nil {
		pubs = []PublisherRecord{}
	}
	raw, err := json.MarshalIndent(publishersFile{Publishers: pubs}, "", "  ")
	if err != nil {
		return err
	}
	return s.rootDir.Write(publishersFileName, append(raw, '\n'))
}

func (s *Store) loadPublisherObsLocked(publisherID string) (publisherObservationsFile, error) {
	name := publisherFileName(publisherID)
	doc, err := s.loadObsFileLocked(name)
	if errors.Is(err, os.ErrNotExist) {
		return publisherObservationsFile{
			PublisherID: publisherID,
			Kits:        make(map[string]storedObservation),
		}, nil
	}
	return doc, err
}

func (s *Store) loadObsFileLocked(name string) (publisherObservationsFile, error) {
	raw, err := s.obsDir.Read(name)
	if err != nil {
		return publisherObservationsFile{}, err
	}
	var doc publisherObservationsFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return publisherObservationsFile{}, fmt.Errorf("pulse store: decode observation file %s: %w", name, err)
	}
	if doc.Kits == nil {
		doc.Kits = make(map[string]storedObservation)
	}
	return doc, nil
}

func (s *Store) savePublisherObsLocked(doc publisherObservationsFile) error {
	return s.saveObsFileLocked(publisherFileName(doc.PublisherID), doc)
}

func (s *Store) saveObsFileLocked(name string, doc publisherObservationsFile) error {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return s.obsDir.Write(name, append(raw, '\n'))
}

func (s *Store) loadReplayLocked(publisherID string) (publisherReplayFile, error) {
	name := publisherFileName(publisherID)
	raw, err := s.replayDir.Read(name)
	if errors.Is(err, os.ErrNotExist) {
		return publisherReplayFile{
			PublisherID: publisherID,
			Floors:      make(map[string]uint64),
		}, nil
	}
	if err != nil {
		return publisherReplayFile{}, err
	}
	var doc publisherReplayFile
	if err := json.Unmarshal(raw, &doc); err != nil {
		return publisherReplayFile{}, fmt.Errorf("pulse store: decode replay file %s: %w", name, err)
	}
	if doc.Floors == nil {
		doc.Floors = make(map[string]uint64)
	}
	return doc, nil
}

func (s *Store) saveReplayLocked(doc publisherReplayFile) error {
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return s.replayDir.Write(publisherFileName(doc.PublisherID), append(raw, '\n'))
}

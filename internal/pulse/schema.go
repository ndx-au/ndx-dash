// Package pulse implements the privacy-minimized Stage-1 Companion Pulse schema
// (ndx.kit-pulse.v1), migration candidate schema (ndx.migration-candidate.v1),
// bounded atomic JSON persistence, isolated Pulse Receiver, headless Publisher,
// and outbound Git nomination inbox polling.
package pulse

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ndx-au/ndx-dash/internal/model"
)

const (
	// SchemaKitPulseV1 is the wire schema identifier for Stage-1 Companion kit pulses.
	SchemaKitPulseV1 = "ndx.kit-pulse.v1"
	// SchemaMigrationCandidateV1 is the wire schema identifier for migration nominations.
	SchemaMigrationCandidateV1 = "ndx.migration-candidate.v1"

	// MaxObservationBytes caps any single observation payload at 32 KiB.
	MaxObservationBytes = 32 << 10
	// MaxCandidateBytes caps any single migration candidate JSON document at 32 KiB.
	MaxCandidateBytes = 32 << 10
)

var (
	// ErrPayloadTooLarge indicates a document exceeded its maximum allowed byte size.
	ErrPayloadTooLarge = errors.New("pulse: payload exceeds 32 KiB limit")
	// ErrInvalidSchema indicates malformed JSON, unknown fields, or invalid schema values.
	ErrInvalidSchema = errors.New("pulse: invalid schema or field")
	// ErrForbiddenContent indicates a field contained secrets, filesystem paths, SQLite markers, or Lua source.
	ErrForbiddenContent = errors.New("pulse: forbidden sensitive or source content")
	// ErrUnauthorized indicates missing, unknown, mismatched, or revoked publisher credentials.
	ErrUnauthorized = errors.New("pulse: unauthorized or revoked publisher")
	// ErrReplay indicates a non-monotonic or replayed observation sequence number.
	ErrReplay = errors.New("pulse: replayed or non-monotonic sequence")
	// ErrCapacityExceeded indicates store publisher or kit capacity limits were reached.
	ErrCapacityExceeded = errors.New("pulse: store capacity limit exceeded")
	// ErrExpired indicates an observation is already older than the store retention TTL.
	ErrExpired = errors.New("pulse: observation older than retention TTL")
	// ErrTLSRequired indicates a non-loopback listener was configured without TLS.
	ErrTLSRequired = errors.New("pulse: TLS certificate and key required for non-loopback listener")
)

// ObservationDoc is the closed wire schema for a single privacy-minimized
// ndx.kit-pulse.v1 kit observation snapshot.
type ObservationDoc struct {
	Schema       string          `json:"schema"`
	PublisherID  string          `json:"publisher_id"`
	KitID        string          `json:"kit_id"`
	Sequence     uint64          `json:"sequence"`
	ObservedAt   string          `json:"observed_at"`
	WindowDays   int             `json:"window_days"`
	Kit          KitMetaDoc      `json:"kit"`
	Usage        *UsageDoc       `json:"usage,omitempty"`
	Quality      QualityDoc      `json:"quality"`
	Dependencies DependenciesDoc `json:"dependencies"`
	Demand       DemandDoc       `json:"demand"`
	Publication  PublicationDoc  `json:"publication"`
}

// KitMetaDoc identifies the observed kit metadata without source code.
type KitMetaDoc struct {
	Name             string `json:"name"`
	Namespace        string `json:"namespace,omitempty"`
	Revision         string `json:"revision"`
	DevelopmentState string `json:"development_state"`
}

// UsageDoc carries optional aggregate execution counts over WindowDays.
// When omitted from ObservationDoc, usage is unknown and never fabricated as zero.
type UsageDoc struct {
	Runs       int `json:"runs"`
	Successful int `json:"successful"`
	ActiveDays int `json:"active_days"`
}

// QualityDoc captures validation and revision-bound test summary signals.
type QualityDoc struct {
	Validation     string `json:"validation"`
	Tests          string `json:"tests"`
	TestCount      int    `json:"test_count"`
	TestedRevision string `json:"tested_revision,omitempty"`
}

// DependenciesDoc holds counts only — never raw URLs or secret values.
type DependenciesDoc struct {
	OriginCount    int `json:"origin_count"`
	SecretRefCount int `json:"secret_ref_count"`
	StoreCount     int `json:"store_count"`
}

// DemandDoc captures coarse execution-shape signals for server graduation.
type DemandDoc struct {
	ScheduledExecution bool `json:"scheduled_execution"`
	SharedExecution    bool `json:"shared_execution"`
}

// PublicationDoc tracks how far the kit has progressed toward shared publication.
type PublicationDoc struct {
	State string `json:"state"`
}

// BatchObservationDoc matches the multi-kit ndx.kit-pulse.v1 producer fixture pack
// (internal/contracts/testdata/pulse/v1/kit-observation.json).
type BatchObservationDoc struct {
	Schema       string             `json:"schema"`
	PublisherID  string             `json:"publisher_id"`
	Sequence     uint64             `json:"sequence"`
	ObservedUnix int64              `json:"observed_unix"`
	Companion    *BatchCompanionDoc `json:"companion,omitempty"`
	Kits         []BatchKitDoc      `json:"kits"`
}

// BatchCompanionDoc describes the companion runtime emitting a batch pulse.
type BatchCompanionDoc struct {
	Edition string `json:"edition"`
	Version string `json:"version"`
	Harness string `json:"harness"`
}

// BatchKitDoc represents one kit entry in a BatchObservationDoc.
type BatchKitDoc struct {
	Kit             string             `json:"kit"`
	Revision        string             `json:"revision"`
	FlowNames       []string           `json:"flow_names,omitempty"`
	FlowCount       int                `json:"flow_count"`
	OutboundOrigins []string           `json:"outbound_origins,omitempty"`
	SecretRefs      []string           `json:"secret_refs,omitempty"`
	Tests           *BatchTestsDoc     `json:"tests,omitempty"`
	ExecutionStats  *BatchExecStatsDoc `json:"execution_stats,omitempty"`
}

// BatchTestsDoc carries revision-bound test results in a BatchKitDoc.
type BatchTestsDoc struct {
	Revision string `json:"revision"`
	Passed   bool   `json:"passed"`
	Total    int    `json:"total"`
	Failed   int    `json:"failed"`
	RanUnix  int64  `json:"ran_unix"`
}

// BatchExecStatsDoc carries optional 7-day execution aggregates in a BatchKitDoc.
type BatchExecStatsDoc struct {
	Runs7d      int   `json:"runs_7d"`
	Failures7d  int   `json:"failures_7d"`
	LastRunUnix int64 `json:"last_run_unix"`
}

// CandidateDoc is the closed wire schema for ndx.migration-candidate.v1 records
// matching internal/contracts/testdata/pulse/v1/migration-candidate.json.
type CandidateDoc struct {
	Schema                string                  `json:"schema"`
	ID                    string                  `json:"id"`
	Kit                   string                  `json:"kit"`
	KitID                 string                  `json:"kit_id,omitempty"`
	KitName               string                  `json:"kit_name,omitempty"`
	KitRevision           string                  `json:"kit_revision"`
	Stage                 string                  `json:"stage"`
	SourcePublisher       string                  `json:"source_publisher"`
	TargetServer          string                  `json:"target_server"`
	NominatedBy           string                  `json:"nominated_by,omitempty"`
	NominatedUnix         int64                   `json:"nominated_unix,omitempty"`
	Rationale             string                  `json:"rationale,omitempty"`
	RequestedCapabilities []string                `json:"requested_capabilities,omitempty"`
	DraftOnly             bool                    `json:"draft_only,omitempty"`
	RepoPath              string                  `json:"repo_path,omitempty"`
	Assessment            *CandidateAssessmentDoc `json:"assessment,omitempty"`
	Preflight             *CandidatePreflightDoc  `json:"preflight,omitempty"`
	CreatedAt             string                  `json:"created_at,omitempty"`
	UpdatedAt             string                  `json:"updated_at,omitempty"`
}

// CandidateAssessmentDoc holds Demand/Readiness/Risk levels on a migration candidate.
type CandidateAssessmentDoc struct {
	Demand    string `json:"demand"`
	Readiness string `json:"readiness"`
	Risk      string `json:"risk"`
}

// CandidatePreflightDoc captures read-only destination and network grant preflight results.
type CandidatePreflightDoc struct {
	DestinationCapabilitiesOK bool     `json:"destination_capabilities_ok"`
	RequiredOrigins           []string `json:"required_origins,omitempty"`
	RequiredSecretRefs        []string `json:"required_secret_refs,omitempty"`
	NDXIPGrantChecked         bool     `json:"ndxip_grant_checked"`
	NDXIPGrantAllowed         bool     `json:"ndxip_grant_allowed"`
}

type candidateModelWire struct {
	Schema                string   `json:"schema"`
	ID                    string   `json:"id"`
	PublisherID           string   `json:"publisher_id"`
	KitID                 string   `json:"kit_id"`
	KitName               string   `json:"kit_name"`
	Revision              string   `json:"revision"`
	DestinationTarget     string   `json:"destination_target"`
	Reason                string   `json:"reason,omitempty"`
	RequestedCapabilities []string `json:"requested_capabilities,omitempty"`
	State                 string   `json:"state"`
	DraftOnly             bool     `json:"draft_only,omitempty"`
	RepoPath              string   `json:"repo_path,omitempty"`
	CreatedAt             string   `json:"created_at,omitempty"`
	UpdatedAt             string   `json:"updated_at,omitempty"`
}

var (
	safeIDRe        = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	safeRevisionRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:@/-]{0,127}$`)
	safeSecretRefRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	safeLabelRe     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9 ._:@-]{0,127}$`)

	forbiddenSecretRe = regexp.MustCompile(`(?i)(bearer[ \t]+|sk_[a-z0-9]|ndx_cmp_|-----begin|password|token=|secret=|api_?key=|authorization:)`)
	forbiddenPathRe   = regexp.MustCompile(`(?i)(/home/|/users/|c:\\|\.sqlite\b|control\.db\b|\.db-wal\b|\.db-shm\b)`)
	forbiddenLuaRe    = regexp.MustCompile(`(?i)(\bfunction\s*\(\s*ctx\b|\breturn\s+function\b|\blocal\s+function\b)`)
)

// ValidateForbiddenContent rejects secret material, absolute filesystem paths,
// SQLite database references, raw Lua code, and control characters in any string field.
func ValidateForbiddenContent(field, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: %s contains invalid UTF-8", ErrForbiddenContent, field)
	}
	for _, r := range value {
		if r < 0x20 && r != '\t' && r != '\n' || r == 0x7f {
			return fmt.Errorf("%w: %s contains control character", ErrForbiddenContent, field)
		}
	}
	if forbiddenSecretRe.MatchString(value) {
		return fmt.Errorf("%w: %s matches secret pattern", ErrForbiddenContent, field)
	}
	if forbiddenPathRe.MatchString(value) {
		return fmt.Errorf("%w: %s contains prohibited filesystem or database path", ErrForbiddenContent, field)
	}
	if forbiddenLuaRe.MatchString(value) {
		return fmt.Errorf("%w: %s contains prohibited Lua source pattern", ErrForbiddenContent, field)
	}
	return nil
}

func validateSafeID(field, value string) error {
	if err := ValidateForbiddenContent(field, value); err != nil {
		return err
	}
	if value == "" || !safeIDRe.MatchString(value) || strings.Contains(value, "..") {
		return fmt.Errorf("%w: invalid %s %q", ErrInvalidSchema, field, value)
	}
	return nil
}

func validateSafeRevision(field, value string) error {
	if err := ValidateForbiddenContent(field, value); err != nil {
		return err
	}
	if value == "" || !safeRevisionRe.MatchString(value) || strings.Contains(value, "..") {
		return fmt.Errorf("%w: invalid %s %q", ErrInvalidSchema, field, value)
	}
	return nil
}

func validateSafeName(field, value string) error {
	if err := ValidateForbiddenContent(field, value); err != nil {
		return err
	}
	if value == "" || len(value) > 128 || strings.ContainsAny(value, "\n\r\t") || strings.Contains(value, "..") {
		return fmt.Errorf("%w: invalid %s", ErrInvalidSchema, field)
	}
	return nil
}

func validateOrigin(field, raw string) error {
	if err := ValidateForbiddenContent(field, raw); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || raw != "https://"+u.Host {
		return fmt.Errorf("%w: invalid origin in %s", ErrInvalidSchema, field)
	}
	return nil
}

func validateSecretRef(field, value string) error {
	if err := ValidateForbiddenContent(field, value); err != nil {
		return err
	}
	if value == "" || !safeSecretRefRe.MatchString(value) || strings.Contains(value, "..") {
		return fmt.Errorf("%w: invalid secret ref in %s", ErrInvalidSchema, field)
	}
	return nil
}

func decodeClosedJSON(raw []byte, maxBytes int, dst any) error {
	if len(raw) > maxBytes {
		return ErrPayloadTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return fmt.Errorf("%w: expected JSON object", ErrInvalidSchema)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return fmt.Errorf("%w: unexpected trailing JSON data", ErrInvalidSchema)
	}
	return nil
}

func peekTopLevelKeys(raw []byte, maxBytes int) (map[string]json.RawMessage, error) {
	if len(raw) > maxBytes {
		return nil, ErrPayloadTooLarge
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: expected JSON object", ErrInvalidSchema)
	}
	var obj map[string]json.RawMessage
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	if err := dec.Decode(&obj); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidSchema, err)
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, fmt.Errorf("%w: unexpected trailing JSON data", ErrInvalidSchema)
	}
	if obj == nil {
		return nil, fmt.Errorf("%w: expected JSON object", ErrInvalidSchema)
	}
	return obj, nil
}

// DecodeObservation strictly decodes and validates a single ndx.kit-pulse.v1
// observation document with DisallowUnknownFields and a 32 KiB limit.
// If given a 1-kit batch fixture matching kit-observation.json, it strictly
// decodes the closed batch schema and converts it into ObservationDoc.
func DecodeObservation(raw []byte) (ObservationDoc, error) {
	keys, err := peekTopLevelKeys(raw, MaxObservationBytes)
	if err != nil {
		return ObservationDoc{}, err
	}
	if _, isBatch := keys["kits"]; isBatch {
		batch, err := DecodeBatchObservation(raw)
		if err != nil {
			return ObservationDoc{}, err
		}
		docs, err := batch.ToObservations()
		if err != nil {
			return ObservationDoc{}, err
		}
		if len(docs) != 1 {
			return ObservationDoc{}, fmt.Errorf("%w: batch contains %d kits; use DecodeObservations", ErrInvalidSchema, len(docs))
		}
		return docs[0], nil
	}
	var doc ObservationDoc
	if err := decodeClosedJSON(raw, MaxObservationBytes, &doc); err != nil {
		return ObservationDoc{}, err
	}
	if err := doc.Validate(); err != nil {
		return ObservationDoc{}, err
	}
	return doc, nil
}

// DecodeObservations strictly decodes either a single ObservationDoc or a closed
// BatchObservationDoc into one or more validated ObservationDoc values.
func DecodeObservations(raw []byte) ([]ObservationDoc, error) {
	keys, err := peekTopLevelKeys(raw, MaxObservationBytes)
	if err != nil {
		return nil, err
	}
	if _, isBatch := keys["kits"]; isBatch {
		batch, err := DecodeBatchObservation(raw)
		if err != nil {
			return nil, err
		}
		return batch.ToObservations()
	}
	var doc ObservationDoc
	if err := decodeClosedJSON(raw, MaxObservationBytes, &doc); err != nil {
		return nil, err
	}
	if err := doc.Validate(); err != nil {
		return nil, err
	}
	return []ObservationDoc{doc}, nil
}

// DecodeBatchObservation strictly decodes and validates the multi-kit
// ndx.kit-pulse.v1 producer fixture format with DisallowUnknownFields.
func DecodeBatchObservation(raw []byte) (BatchObservationDoc, error) {
	var doc BatchObservationDoc
	if err := decodeClosedJSON(raw, MaxObservationBytes, &doc); err != nil {
		return BatchObservationDoc{}, err
	}
	if err := doc.Validate(); err != nil {
		return BatchObservationDoc{}, err
	}
	return doc, nil
}

// Validate checks all schema, bounds, enum, and privacy invariants on ObservationDoc.
func (d ObservationDoc) Validate() error {
	if d.Schema != SchemaKitPulseV1 {
		return fmt.Errorf("%w: unsupported schema %q", ErrInvalidSchema, d.Schema)
	}
	if err := validateSafeID("publisher_id", d.PublisherID); err != nil {
		return err
	}
	if err := validateSafeID("kit_id", d.KitID); err != nil {
		return err
	}
	if d.Sequence == 0 {
		return fmt.Errorf("%w: sequence must be > 0", ErrInvalidSchema)
	}
	if err := ValidateForbiddenContent("observed_at", d.ObservedAt); err != nil {
		return err
	}
	if _, err := time.Parse(time.RFC3339, d.ObservedAt); err != nil {
		return fmt.Errorf("%w: observed_at must be RFC3339: %v", ErrInvalidSchema, err)
	}
	if d.WindowDays <= 0 || d.WindowDays > 366 {
		return fmt.Errorf("%w: window_days must be between 1 and 366", ErrInvalidSchema)
	}

	if err := validateSafeName("kit.name", d.Kit.Name); err != nil {
		return err
	}
	if d.Kit.Namespace != "" {
		if err := validateSafeID("kit.namespace", d.Kit.Namespace); err != nil {
			return err
		}
	}
	if err := validateSafeRevision("kit.revision", d.Kit.Revision); err != nil {
		return err
	}
	switch d.Kit.DevelopmentState {
	case "draft", "active", "stable", "archived":
	default:
		return fmt.Errorf("%w: invalid kit.development_state %q", ErrInvalidSchema, d.Kit.DevelopmentState)
	}

	if d.Usage != nil {
		if d.Usage.Runs < 0 || d.Usage.Successful < 0 || d.Usage.ActiveDays < 0 {
			return fmt.Errorf("%w: usage counts must be non-negative", ErrInvalidSchema)
		}
		if d.Usage.Successful > d.Usage.Runs {
			return fmt.Errorf("%w: usage.successful (%d) exceeds usage.runs (%d)", ErrInvalidSchema, d.Usage.Successful, d.Usage.Runs)
		}
		if d.Usage.ActiveDays > d.WindowDays {
			return fmt.Errorf("%w: usage.active_days (%d) exceeds window_days (%d)", ErrInvalidSchema, d.Usage.ActiveDays, d.WindowDays)
		}
	}

	switch d.Quality.Validation {
	case "pass", "fail", "unknown":
	default:
		return fmt.Errorf("%w: invalid quality.validation %q", ErrInvalidSchema, d.Quality.Validation)
	}
	switch d.Quality.Tests {
	case "pass", "fail", "unknown":
	default:
		return fmt.Errorf("%w: invalid quality.tests %q", ErrInvalidSchema, d.Quality.Tests)
	}
	if d.Quality.TestCount < 0 {
		return fmt.Errorf("%w: quality.test_count must be >= 0", ErrInvalidSchema)
	}
	if d.Quality.TestedRevision != "" {
		if err := validateSafeRevision("quality.tested_revision", d.Quality.TestedRevision); err != nil {
			return err
		}
	}

	if d.Dependencies.OriginCount < 0 || d.Dependencies.SecretRefCount < 0 || d.Dependencies.StoreCount < 0 {
		return fmt.Errorf("%w: dependency counts must be >= 0", ErrInvalidSchema)
	}

	switch d.Publication.State {
	case "unpublished", "local_commit", "pr_open", "merged", "deployed":
	default:
		return fmt.Errorf("%w: invalid publication.state %q", ErrInvalidSchema, d.Publication.State)
	}

	return nil
}

// ObservedTime parses ObservedAt as a UTC time.Time.
func (d ObservationDoc) ObservedTime() (time.Time, error) {
	t, err := time.Parse(time.RFC3339, d.ObservedAt)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// Validate checks all schema and privacy invariants on BatchObservationDoc.
func (b BatchObservationDoc) Validate() error {
	if b.Schema != SchemaKitPulseV1 {
		return fmt.Errorf("%w: unsupported schema %q", ErrInvalidSchema, b.Schema)
	}
	if err := validateSafeID("publisher_id", b.PublisherID); err != nil {
		return err
	}
	if b.Sequence == 0 {
		return fmt.Errorf("%w: sequence must be > 0", ErrInvalidSchema)
	}
	if b.ObservedUnix <= 0 {
		return fmt.Errorf("%w: observed_unix must be > 0", ErrInvalidSchema)
	}
	if b.Companion != nil {
		if b.Companion.Edition != "" {
			if err := validateSafeName("companion.edition", b.Companion.Edition); err != nil {
				return err
			}
		}
		if b.Companion.Version != "" {
			if err := validateSafeRevision("companion.version", b.Companion.Version); err != nil {
				return err
			}
		}
		if b.Companion.Harness != "" {
			if err := validateSafeName("companion.harness", b.Companion.Harness); err != nil {
				return err
			}
		}
	}
	if len(b.Kits) == 0 {
		return fmt.Errorf("%w: kits must not be empty", ErrInvalidSchema)
	}
	seen := make(map[string]struct{}, len(b.Kits))
	for i, k := range b.Kits {
		prefix := fmt.Sprintf("kits[%d]", i)
		if err := validateSafeID(prefix+".kit", k.Kit); err != nil {
			return err
		}
		if _, dup := seen[k.Kit]; dup {
			return fmt.Errorf("%w: duplicate kit %q in batch", ErrInvalidSchema, k.Kit)
		}
		seen[k.Kit] = struct{}{}
		if err := validateSafeRevision(prefix+".revision", k.Revision); err != nil {
			return err
		}
		if k.FlowCount < 0 {
			return fmt.Errorf("%w: %s.flow_count must be >= 0", ErrInvalidSchema, prefix)
		}
		for j, fn := range k.FlowNames {
			if err := validateSafeName(fmt.Sprintf("%s.flow_names[%d]", prefix, j), fn); err != nil {
				return err
			}
		}
		for j, o := range k.OutboundOrigins {
			if err := validateOrigin(fmt.Sprintf("%s.outbound_origins[%d]", prefix, j), o); err != nil {
				return err
			}
		}
		for j, sr := range k.SecretRefs {
			if err := validateSecretRef(fmt.Sprintf("%s.secret_refs[%d]", prefix, j), sr); err != nil {
				return err
			}
		}
		if k.Tests != nil {
			if k.Tests.Revision != "" {
				if err := validateSafeRevision(prefix+".tests.revision", k.Tests.Revision); err != nil {
					return err
				}
			}
			if k.Tests.Total < 0 || k.Tests.Failed < 0 || k.Tests.Failed > k.Tests.Total {
				return fmt.Errorf("%w: invalid %s.tests counts", ErrInvalidSchema, prefix)
			}
		}
		if k.ExecutionStats != nil {
			if k.ExecutionStats.Runs7d < 0 || k.ExecutionStats.Failures7d < 0 || k.ExecutionStats.Failures7d > k.ExecutionStats.Runs7d {
				return fmt.Errorf("%w: invalid %s.execution_stats counts", ErrInvalidSchema, prefix)
			}
		}
	}
	return nil
}

// ToObservations normalizes a validated BatchObservationDoc into per-kit ObservationDoc entries.
func (b BatchObservationDoc) ToObservations() ([]ObservationDoc, error) {
	if err := b.Validate(); err != nil {
		return nil, err
	}
	observedAt := time.Unix(b.ObservedUnix, 0).UTC().Format(time.RFC3339)
	out := make([]ObservationDoc, 0, len(b.Kits))
	for _, k := range b.Kits {
		ns, name := splitKitNamespaceName(k.Kit)
		doc := ObservationDoc{
			Schema:      SchemaKitPulseV1,
			PublisherID: b.PublisherID,
			KitID:       k.Kit,
			Sequence:    b.Sequence,
			ObservedAt:  observedAt,
			WindowDays:  7,
			Kit: KitMetaDoc{
				Name:             name,
				Namespace:        ns,
				Revision:         k.Revision,
				DevelopmentState: "active",
			},
			Quality: QualityDoc{
				Validation: "unknown",
				Tests:      "unknown",
			},
			Dependencies: DependenciesDoc{
				OriginCount:    len(k.OutboundOrigins),
				SecretRefCount: len(k.SecretRefs),
				StoreCount:     0,
			},
			Demand: DemandDoc{
				ScheduledExecution: false,
				SharedExecution:    false,
			},
			Publication: PublicationDoc{
				State: "unpublished",
			},
		}
		if k.ExecutionStats != nil {
			doc.Usage = &UsageDoc{
				Runs:       k.ExecutionStats.Runs7d,
				Successful: k.ExecutionStats.Runs7d - k.ExecutionStats.Failures7d,
				ActiveDays: 0,
			}
		}
		if k.Tests != nil {
			if k.Tests.Passed && k.Tests.Failed == 0 {
				doc.Quality.Tests = "pass"
			} else {
				doc.Quality.Tests = "fail"
			}
			doc.Quality.TestCount = k.Tests.Total
			doc.Quality.TestedRevision = k.Tests.Revision
		}
		if err := doc.Validate(); err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	return out, nil
}

// DecodeMigrationCandidate strictly decodes and validates an ndx.migration-candidate.v1
// document with DisallowUnknownFields and strict privacy checks.
func DecodeMigrationCandidate(raw []byte) (CandidateDoc, error) {
	keys, err := peekTopLevelKeys(raw, MaxCandidateBytes)
	if err != nil {
		return CandidateDoc{}, err
	}
	_, hasSourcePub := keys["source_publisher"]
	_, hasPubID := keys["publisher_id"]
	if !hasSourcePub && hasPubID {
		var w candidateModelWire
		if err := decodeClosedJSON(raw, MaxCandidateBytes, &w); err != nil {
			return CandidateDoc{}, err
		}
		kit := w.KitName
		if kit == "" {
			kit = w.KitID
		}
		doc := CandidateDoc{
			Schema:                w.Schema,
			ID:                    w.ID,
			Kit:                   kit,
			KitID:                 w.KitID,
			KitRevision:           w.Revision,
			Stage:                 w.State,
			SourcePublisher:       w.PublisherID,
			TargetServer:          w.DestinationTarget,
			Rationale:             w.Reason,
			RequestedCapabilities: slices.Clone(w.RequestedCapabilities),
			DraftOnly:             w.DraftOnly,
			RepoPath:              w.RepoPath,
			CreatedAt:             w.CreatedAt,
			UpdatedAt:             w.UpdatedAt,
		}
		if err := doc.Validate(); err != nil {
			return CandidateDoc{}, err
		}
		return doc, nil
	}

	var doc CandidateDoc
	if err := decodeClosedJSON(raw, MaxCandidateBytes, &doc); err != nil {
		return CandidateDoc{}, err
	}
	if err := doc.Validate(); err != nil {
		return CandidateDoc{}, err
	}
	return doc, nil
}

// Validate checks all schema, enum, and privacy invariants on CandidateDoc.
func (c CandidateDoc) Validate() error {
	if c.Schema != SchemaMigrationCandidateV1 {
		return fmt.Errorf("%w: unsupported candidate schema %q", ErrInvalidSchema, c.Schema)
	}
	if err := validateSafeID("id", c.ID); err != nil {
		return err
	}
	if err := validateSafeName("kit", c.Kit); err != nil {
		return err
	}
	if c.KitID != "" {
		if err := validateSafeID("kit_id", c.KitID); err != nil {
			return err
		}
	}
	if c.KitName != "" {
		if err := validateSafeName("kit_name", c.KitName); err != nil {
			return err
		}
	}
	if err := validateSafeRevision("kit_revision", c.KitRevision); err != nil {
		return err
	}
	switch model.MigrationState(c.Stage) {
	case model.MigrationDraft, model.MigrationNominated, model.MigrationInReview,
		model.MigrationApproved, model.MigrationGraduated, model.MigrationDeclined, model.MigrationSuperseded:
	default:
		return fmt.Errorf("%w: invalid migration stage %q", ErrInvalidSchema, c.Stage)
	}
	if err := validateSafeID("source_publisher", c.SourcePublisher); err != nil {
		return err
	}
	if err := validateSafeID("target_server", c.TargetServer); err != nil {
		return err
	}
	if c.NominatedBy != "" {
		if err := validateSafeName("nominated_by", c.NominatedBy); err != nil {
			return err
		}
	}
	if c.NominatedUnix < 0 {
		return fmt.Errorf("%w: nominated_unix must be >= 0", ErrInvalidSchema)
	}
	if c.Rationale != "" {
		if len(c.Rationale) > 2048 {
			return fmt.Errorf("%w: rationale exceeds maximum length", ErrInvalidSchema)
		}
		if err := ValidateForbiddenContent("rationale", c.Rationale); err != nil {
			return err
		}
	}
	if c.RepoPath != "" {
		if err := ValidateForbiddenContent("repo_path", c.RepoPath); err != nil {
			return err
		}
		if strings.HasPrefix(c.RepoPath, "/") || strings.Contains(c.RepoPath, "..") || strings.Contains(c.RepoPath, `\`) {
			return fmt.Errorf("%w: repo_path must be relative and clean", ErrInvalidSchema)
		}
	}
	for i, capName := range c.RequestedCapabilities {
		if err := validateSafeID(fmt.Sprintf("requested_capabilities[%d]", i), capName); err != nil {
			return err
		}
	}
	if c.CreatedAt != "" {
		if err := ValidateForbiddenContent("created_at", c.CreatedAt); err != nil {
			return err
		}
		if _, err := time.Parse(time.RFC3339, c.CreatedAt); err != nil {
			return fmt.Errorf("%w: created_at must be RFC3339", ErrInvalidSchema)
		}
	}
	if c.UpdatedAt != "" {
		if err := ValidateForbiddenContent("updated_at", c.UpdatedAt); err != nil {
			return err
		}
		if _, err := time.Parse(time.RFC3339, c.UpdatedAt); err != nil {
			return fmt.Errorf("%w: updated_at must be RFC3339", ErrInvalidSchema)
		}
	}
	if c.Assessment != nil {
		switch model.DemandLevel(c.Assessment.Demand) {
		case model.DemandUnknown, model.DemandLow, model.DemandMedium, model.DemandHigh:
		default:
			return fmt.Errorf("%w: invalid assessment.demand %q", ErrInvalidSchema, c.Assessment.Demand)
		}
		switch model.ReadinessLevel(c.Assessment.Readiness) {
		case model.ReadinessUnknown, model.ReadinessDraft, model.ReadinessNeedsWork, model.ReadinessReady:
		default:
			return fmt.Errorf("%w: invalid assessment.readiness %q", ErrInvalidSchema, c.Assessment.Readiness)
		}
		switch model.RiskLevel(c.Assessment.Risk) {
		case model.RiskUnknown, model.RiskLow, model.RiskMedium, model.RiskHigh:
		default:
			return fmt.Errorf("%w: invalid assessment.risk %q", ErrInvalidSchema, c.Assessment.Risk)
		}
	}
	if c.Preflight != nil {
		for i, o := range c.Preflight.RequiredOrigins {
			if err := validateOrigin(fmt.Sprintf("preflight.required_origins[%d]", i), o); err != nil {
				return err
			}
		}
		for i, sr := range c.Preflight.RequiredSecretRefs {
			if err := validateSecretRef(fmt.Sprintf("preflight.required_secret_refs[%d]", i), sr); err != nil {
				return err
			}
		}
	}
	return nil
}

// ToModelPulse converts a wire ObservationDoc into the normalized model.KitPulse.
// When doc.Usage is nil, UsageKnown is false and usage counters are never fabricated.
func ToModelPulse(doc ObservationDoc) model.KitPulse {
	obsAt, _ := doc.ObservedTime()
	p := model.KitPulse{
		Schema:           doc.Schema,
		PublisherID:      doc.PublisherID,
		KitID:            doc.KitID,
		Sequence:         doc.Sequence,
		ObservedAt:       obsAt,
		WindowDays:       doc.WindowDays,
		Name:             doc.Kit.Name,
		Namespace:        doc.Kit.Namespace,
		Revision:         doc.Kit.Revision,
		DevelopmentState: doc.Kit.DevelopmentState,
		UsageKnown:       doc.Usage != nil,
		ValidationStatus: doc.Quality.Validation,
		TestStatus:       doc.Quality.Tests,
		TestCount:        doc.Quality.TestCount,
		TestedRevision:   doc.Quality.TestedRevision,
		OriginCount:      doc.Dependencies.OriginCount,
		SecretRefCount:   doc.Dependencies.SecretRefCount,
		StoreCount:       doc.Dependencies.StoreCount,
		ScheduledDemand:  doc.Demand.ScheduledExecution,
		SharedDemand:     doc.Demand.SharedExecution,
		PublicationState: doc.Publication.State,
	}
	if doc.Usage != nil {
		p.Runs = doc.Usage.Runs
		p.Successful = doc.Usage.Successful
		p.ActiveDays = doc.Usage.ActiveDays
	}
	return p
}

// ToModelCandidate converts a wire CandidateDoc into the normalized model.MigrationCandidate.
func ToModelCandidate(doc CandidateDoc) model.MigrationCandidate {
	kitID := doc.KitID
	if kitID == "" {
		kitID = doc.Kit
	}
	var createdAt, updatedAt time.Time
	if doc.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339, doc.CreatedAt); err == nil {
			createdAt = t.UTC()
		}
	} else if doc.NominatedUnix > 0 {
		createdAt = time.Unix(doc.NominatedUnix, 0).UTC()
	}
	if doc.UpdatedAt != "" {
		if t, err := time.Parse(time.RFC3339, doc.UpdatedAt); err == nil {
			updatedAt = t.UTC()
		}
	} else {
		updatedAt = createdAt
	}
	kitName := doc.KitName
	if kitName == "" {
		kitName = doc.Kit
	}
	return model.MigrationCandidate{
		Schema:                doc.Schema,
		ID:                    doc.ID,
		PublisherID:           doc.SourcePublisher,
		KitID:                 kitID,
		KitName:               kitName,
		Revision:              doc.KitRevision,
		DestinationTarget:     doc.TargetServer,
		Reason:                doc.Rationale,
		RequestedCapabilities: slices.Clone(doc.RequestedCapabilities),
		State:                 model.MigrationState(doc.Stage),
		DraftOnly:             doc.DraftOnly || model.MigrationState(doc.Stage) == model.MigrationDraft,
		RepoPath:              doc.RepoPath,
		CreatedAt:             createdAt,
		UpdatedAt:             updatedAt,
	}
}

func splitKitNamespaceName(full string) (string, string) {
	if ns, name, ok := strings.Cut(full, "."); ok && ns != "" && name != "" {
		return ns, name
	}
	return "", full
}

func compareCandidates(a, b CandidateDoc) int {
	aUnix := candidateTimestampUnix(a)
	bUnix := candidateTimestampUnix(b)
	if c := cmp.Compare(aUnix, bUnix); c != 0 {
		return c
	}
	return cmp.Compare(a.ID, b.ID)
}

func candidateTimestampUnix(c CandidateDoc) int64 {
	if c.NominatedUnix > 0 {
		return c.NominatedUnix
	}
	if c.CreatedAt != "" {
		if t, err := time.Parse(time.RFC3339, c.CreatedAt); err == nil {
			return t.Unix()
		}
	}
	return 0
}

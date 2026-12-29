package model

import "time"

// Coverage describes how complete an observation is with respect to the
// underlying target's full state.
type Coverage string

const (
	CoverageComplete        Coverage = "complete"
	CoverageExportedOnly    Coverage = "exported_only"
	CoveragePrincipalOnly   Coverage = "principal_only"
	CoverageOwnerSharedOnly Coverage = "owner_shared_only"
	CoveragePartial         Coverage = "partial"
	CoverageUnknown         Coverage = "unknown"
)

// Label returns a human-readable coverage label for UI and CLI surfaces.
func (c Coverage) Label() string {
	switch c {
	case CoverageComplete:
		return "Complete"
	case CoverageExportedOnly:
		return "Exported Only"
	case CoveragePrincipalOnly:
		return "Principal Only"
	case CoverageOwnerSharedOnly:
		return "Owner-Shared Only"
	case CoveragePartial:
		return "Partial"
	default:
		return "Unknown"
	}
}

// Valid reports whether c is one of the defined coverage values.
func (c Coverage) Valid() bool {
	switch c {
	case CoverageComplete, CoverageExportedOnly, CoveragePrincipalOnly,
		CoverageOwnerSharedOnly, CoveragePartial, CoverageUnknown:
		return true
	default:
		return false
	}
}

// CredentialScope declares the intended access scope of a target credential.
// A fleet observer credential is unscoped and privileged (broad read access);
// a kit-scoped credential is limited to kit operations and scoped SSE and
// must never be sent to global observation endpoints.
type CredentialScope string

const (
	CredentialScopeUnspecified   CredentialScope = ""
	CredentialScopeFleetObserver CredentialScope = "fleet_observer"
	CredentialScopeKitScoped     CredentialScope = "kit_scoped"
	// CredentialScopeFabricGrant is a read-only ndx-ip fabric grant issued to
	// the observing node; it controls reachability only.
	CredentialScopeFabricGrant CredentialScope = "fabric_grant"
)

// Valid reports whether s is one of the defined credential scopes.
func (s CredentialScope) Valid() bool {
	switch s {
	case CredentialScopeUnspecified, CredentialScopeFleetObserver, CredentialScopeKitScoped, CredentialScopeFabricGrant:
		return true
	default:
		return false
	}
}

// Label returns a human-readable label for the scope.
func (s CredentialScope) Label() string {
	switch s {
	case CredentialScopeFleetObserver:
		return "Fleet Observer"
	case CredentialScopeKitScoped:
		return "Kit Scoped"
	case CredentialScopeFabricGrant:
		return "Fabric Grant"
	default:
		return "Unspecified"
	}
}

// SignalState describes the outcome of one read-only observation attempt.
// It makes API-unavailable, policy-denied, and transport failures explicit
// instead of flattening them into a single error string.
type SignalState string

const (
	SignalOK            SignalState = "ok"
	SignalNotConfigured SignalState = "not_configured"
	SignalUnavailable   SignalState = "unavailable"
	SignalPolicyDenied  SignalState = "policy_denied"
	SignalAuthFailed    SignalState = "auth_failed"
	SignalUnreachable   SignalState = "unreachable"
	SignalDecodeError   SignalState = "decode_error"
	// SignalStale indicates a stale policy/directory view (treat as unavailable).
	SignalStale SignalState = "stale"
	// SignalUnsupportedOverFabric indicates a field the fabric read surface does not expose.
	SignalUnsupportedOverFabric SignalState = "unsupported_over_fabric"
	SignalError                 SignalState = "error"
)

// Valid reports whether s is one of the defined signal states.
func (s SignalState) Valid() bool {
	switch s {
	case SignalOK, SignalNotConfigured, SignalUnavailable, SignalPolicyDenied,
		SignalAuthFailed, SignalUnreachable, SignalDecodeError, SignalStale,
		SignalUnsupportedOverFabric, SignalError:
		return true
	default:
		return false
	}
}

// Label returns a human-readable label for use in text UIs and reports.
func (s SignalState) Label() string {
	switch s {
	case SignalOK:
		return "OK"
	case SignalNotConfigured:
		return "Not configured"
	case SignalUnavailable:
		return "API unavailable"
	case SignalPolicyDenied:
		return "Policy denied"
	case SignalAuthFailed:
		return "Auth failed"
	case SignalUnreachable:
		return "Unreachable"
	case SignalDecodeError:
		return "Decode error"
	case SignalStale:
		return "Stale"
	case SignalUnsupportedOverFabric:
		return "Unsupported over fabric"
	default:
		return "Error"
	}
}

// OK reports whether the observation succeeded.
func (s SignalState) OK() bool { return s == SignalOK }

// FleetSignals records the per-endpoint observation state for one Sentinel instance.
// A signal is OK only when the endpoint answered 200 with a valid payload.
type FleetSignals struct {
	HealthLive   SignalState `json:"health_live"`
	HealthReady  SignalState `json:"health_ready"`
	Identity     SignalState `json:"identity"`
	Capabilities SignalState `json:"capabilities"`
	Diagnostics  SignalState `json:"diagnostics"`
	Kits         SignalState `json:"kits"`
	Flows        SignalState `json:"flows"`
	Executions   SignalState `json:"executions"`
}

// ExecutionsObserved reports whether the executions endpoint answered.
func (s FleetSignals) ExecutionsObserved() bool { return s.Executions.OK() }

// ObservationVersion tracks monotonic local collection progress alongside
// upstream revisions, same-generation view sequences, and consensus generations.
type ObservationVersion struct {
	CollectionEpoch uint64 `json:"collection_epoch"`
	SourceRevision  string `json:"source_revision,omitempty"`
	ViewSequence    uint64 `json:"view_sequence"`
	Generation      uint64 `json:"generation"`
}

// Workspace groups targets under a single source-provenance mode.
type Workspace struct {
	ID   string     `json:"id"`
	Name string     `json:"name"`
	Mode SourceKind `json:"mode"`
}

// TargetKind identifies the infrastructure or automation role of a target.
type TargetKind string

const (
	TargetMesh              TargetKind = "mesh"
	TargetDirectory         TargetKind = "directory"
	TargetRelay             TargetKind = "relay"
	TargetNode              TargetKind = "node"
	TargetSentinelServer    TargetKind = "sentinel_server"
	TargetSentinelCompanion TargetKind = "sentinel_companion"
	TargetOpsBase           TargetKind = "ops_base"
	TargetPulseReceiver     TargetKind = "pulse_receiver"
)

// Valid reports whether k is a recognized TargetKind.
func (k TargetKind) Valid() bool {
	switch k {
	case TargetMesh, TargetDirectory, TargetRelay, TargetNode,
		TargetSentinelServer, TargetSentinelCompanion, TargetOpsBase, TargetPulseReceiver:
		return true
	default:
		return false
	}
}

// Target identifies one supervised infrastructure or automation entity.
type Target struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	Kind        TargetKind `json:"kind"`
	Name        string     `json:"name"`
	Edition     string     `json:"edition,omitempty"`
	Site        string     `json:"site,omitempty"`
	Tags        []string   `json:"tags,omitempty"`
}

// Connection describes how a collector reaches a specific target.
type Connection struct {
	ID        string        `json:"id"`
	TargetID  string        `json:"target_id"`
	Transport string        `json:"transport"`
	Endpoint  string        `json:"endpoint,omitempty"`
	Socket    string        `json:"socket,omitempty"`
	Authority string        `json:"authority,omitempty"`
	Enabled   bool          `json:"enabled"`
	Interval  time.Duration `json:"interval"`
}

// Principal identifies an authenticated caller, operator, or agent harness.
type Principal struct {
	ID      string `json:"id"`
	Kind    string `json:"kind,omitempty"`
	Harness string `json:"harness,omitempty"`
}

// ResourceRef uniquely addresses a resource scoped to a target.
type ResourceRef struct {
	TargetID  string `json:"target_id"`
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name,omitempty"`
}

// Page wraps a bounded slice of items with pagination metadata and coverage.
type Page[T any] struct {
	Items      []T      `json:"items"`
	NextCursor string   `json:"next_cursor,omitempty"`
	Truncated  bool     `json:"truncated,omitempty"`
	Coverage   Coverage `json:"coverage"`
}

// --- Pillar 1: Mesh Infrastructure ---

// DirectoryObservation captures all seven /v3/diagnostics fields alongside
// independent reachability, authorization, HTTP status, and latency.
type DirectoryObservation struct {
	TargetID         string        `json:"target_id,omitempty"`
	Endpoint         string        `json:"endpoint,omitempty"`
	Mode             uint8         `json:"mode"`
	Generation       uint64        `json:"generation"`
	RaftID           uint64        `json:"raft_id"`
	RaftLeader       uint64        `json:"raft_leader"`
	AdminCount       int           `json:"admin_count"`
	ViewerCount      int           `json:"viewer_count"`
	CertNotAfterUnix int64         `json:"cert_not_after_unix"`
	Reachable        bool          `json:"reachable"`
	Authorized       bool          `json:"authorized"`
	StatusCode       int           `json:"status_code"`
	Latency          time.Duration `json:"latency"`
}

// CertExpires returns the directory certificate expiry as UTC time, or zero if unset.
func (d DirectoryObservation) CertExpires() time.Time {
	if d.CertNotAfterUnix <= 0 {
		return time.Time{}
	}
	return time.Unix(d.CertNotAfterUnix, 0).UTC()
}

// RelayObservation captures authenticated ndx-relay diagnostics and reachability.
type RelayObservation struct {
	TargetID          string    `json:"target_id,omitempty"`
	Endpoint          string    `json:"endpoint,omitempty"`
	ActiveSessions    int       `json:"active_sessions"`
	ActiveConnections int       `json:"active_connections"`
	TrustRevision     uint64    `json:"trust_revision"`
	Draining          bool      `json:"draining"`
	CertExpires       time.Time `json:"cert_expires,omitempty"`
	LastReloadError   string    `json:"last_reload_error,omitempty"`
	LastReloadAt      time.Time `json:"last_reload_at,omitempty"`
	Reachable         bool      `json:"reachable"`
	Authorized        bool      `json:"authorized"`
}

// TrustContinuity tracks authority checkpoint continuity, same-generation
// updates, and PQ security posture.
type TrustContinuity struct {
	Generation      uint64    `json:"generation"`
	ViewSequence    uint64    `json:"view_sequence"`
	CheckpointID    string    `json:"checkpoint_id,omitempty"`
	SecurityProfile string    `json:"security_profile,omitempty"`
	PeerPQReadiness string    `json:"peer_pq_readiness,omitempty"`
	LastVerifiedAt  time.Time `json:"last_verified_at,omitempty"`
	LastError       string    `json:"last_error,omitempty"`
}

// MetricGauge represents a bounded Prometheus gauge or derived rate sample.
type MetricGauge struct {
	Name       string            `json:"name"`
	Labels     map[string]string `json:"labels,omitempty"`
	Value      float64           `json:"value"`
	RatePerSec float64           `json:"rate_per_sec,omitempty"`
	ObservedAt time.Time         `json:"observed_at,omitempty"`
}

// --- Pillar 2: Sentinel Fleet ---

// SentinelInstance summarizes one observed NDX Sentinel Server or Companion instance.
type SentinelInstance struct {
	TargetID         string          `json:"target_id"`
	Name             string          `json:"name"`
	Edition          string          `json:"edition,omitempty"`
	Version          string          `json:"version,omitempty"`
	Build            string          `json:"build,omitempty"`
	Transport        string          `json:"transport,omitempty"`
	Principal        string          `json:"principal,omitempty"`
	Harness          string          `json:"harness,omitempty"`
	Healthy          bool            `json:"healthy"`
	Ready            bool            `json:"ready"`
	LedgerAvailable  bool            `json:"ledger_available"`
	MeshIngress      bool            `json:"mesh_ingress"`
	Capabilities     map[string]bool `json:"capabilities,omitempty"`
	Coverage         Coverage        `json:"coverage"`
	KitCount         int             `json:"kit_count"`
	FlowCount        int             `json:"flow_count"`
	LoadErrorCount   int             `json:"load_error_count"`
	PendingProposals int             `json:"pending_proposals"`
	License          *LicenseStatus  `json:"license,omitempty"`
	LastObserved     time.Time       `json:"last_observed,omitempty"`
	Error            string          `json:"error,omitempty"`
}

// CatalogKit describes one kit discovered on a Sentinel target.
type CatalogKit struct {
	Ref         ResourceRef `json:"ref"`
	Namespace   string      `json:"namespace,omitempty"`
	KitName     string      `json:"kit_name"`
	DisplayName string      `json:"display_name,omitempty"`
	Description string      `json:"description,omitempty"`
	Version     string      `json:"version,omitempty"`
	Revision    string      `json:"revision,omitempty"`
	Public      bool        `json:"public"`
	Protected   bool        `json:"protected"`
	HasUI       bool        `json:"has_ui"`
	PageCount   int         `json:"page_count"`
	FormCount   int         `json:"form_count"`
	Enabled     bool        `json:"enabled"`
	LoadError   string      `json:"load_error,omitempty"`
	Triggers    []string    `json:"triggers,omitempty"`
	Stores      []string    `json:"stores,omitempty"`
	Origins     []string    `json:"origins,omitempty"`
	SecretRefs  []string    `json:"secret_refs,omitempty"`
}

// CatalogFlow describes one flow belonging to a kit on a Sentinel target.
type CatalogFlow struct {
	Ref         ResourceRef   `json:"ref"`
	KitID       string        `json:"kit_id"`
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Version     string        `json:"version,omitempty"`
	Capability  string        `json:"capability,omitempty"`
	Consequence string        `json:"consequence,omitempty"`
	Timeout     time.Duration `json:"timeout,omitempty"`
	Exported    bool          `json:"exported"`
}

// ExecutionRecord represents one Control v2 execution entry.
type ExecutionRecord struct {
	ExecutionID  string    `json:"execution_id"`
	OperationID  string    `json:"operation_id,omitempty"`
	AttemptID    string    `json:"attempt_id,omitempty"`
	CausationID  string    `json:"causation_id,omitempty"`
	Principal    string    `json:"principal,omitempty"`
	Scope        string    `json:"scope,omitempty"`
	Kit          string    `json:"kit"`
	Flow         string    `json:"flow"`
	Revision     string    `json:"revision,omitempty"`
	IntentDigest string    `json:"intent_digest,omitempty"`
	Status       string    `json:"status"`
	ErrorCode    string    `json:"error_code,omitempty"`
	ErrorMessage string    `json:"error_message,omitempty"`
	CreatedAt    time.Time `json:"created_at,omitempty"`
	UpdatedAt    time.Time `json:"updated_at,omitempty"`
}

// ExecutionLogLine represents one structured execution log entry.
type ExecutionLogLine struct {
	Level   string    `json:"level"`
	Message string    `json:"message"`
	Time    time.Time `json:"time"`
}

// --- Pillar 3: Reviews (P22/P23) ---

// ProposalFile describes one file mutation included in an authoring proposal.
type ProposalFile struct {
	Path         string `json:"path"`
	Absent       bool   `json:"absent,omitempty"`
	ExpectedETag string `json:"expected_etag,omitempty"`
	Content      string `json:"content,omitempty"`
}

// ProposalEffect declares an external side effect requested by a proposal.
type ProposalEffect struct {
	Kind  string `json:"kind"`
	Value string `json:"value"`
}

// ProposalItem represents a pending, decided, or recovery human review item.
type ProposalItem struct {
	ProposalID      string           `json:"proposal_id"`
	TargetID        string           `json:"target_id"`
	Principal       string           `json:"principal,omitempty"`
	Harness         string           `json:"harness,omitempty"`
	Scope           string           `json:"scope,omitempty"`
	OperationID     string           `json:"operation_id,omitempty"`
	Operation       string           `json:"operation"`
	Kit             string           `json:"kit"`
	Revision        string           `json:"revision,omitempty"`
	Consequence     string           `json:"consequence,omitempty"`
	IntentDigest    string           `json:"intent_digest"`
	DiffText        string           `json:"diff_text,omitempty"`
	Effects         []ProposalEffect `json:"effects,omitempty"`
	Files           []ProposalFile   `json:"files,omitempty"`
	Status          string           `json:"status"`
	Approver        string           `json:"approver,omitempty"`
	ApprovalChannel string           `json:"approval_channel,omitempty"`
	ApprovedAt      time.Time        `json:"approved_at,omitempty"`
	DecisionReason  string           `json:"decision_reason,omitempty"`
	ExecutionID     string           `json:"execution_id,omitempty"`
	ErrorCode       string           `json:"error_code,omitempty"`
	ErrorMessage    string           `json:"error_message,omitempty"`
	CreatedAt       time.Time        `json:"created_at,omitempty"`
	UpdatedAt       time.Time        `json:"updated_at,omitempty"`
	ExpiresAt       time.Time        `json:"expires_at,omitempty"`
	Authority       string           `json:"authority,omitempty"`
	LegacyHermes    bool             `json:"legacy_hermes,omitempty"`
}

// --- Pillar 4: Ops-Base & Pulse (Design X) ---

// KitStage tracks a kit's progression across Yin-Yang lifecycle stages.
type KitStage string

const (
	StagePersonal KitStage = "personal"
	StageShared   KitStage = "shared"
	StageDeployed KitStage = "deployed"
)

// DemandLevel classifies observed demand for migrating or sharing a kit.
type DemandLevel string

const (
	DemandUnknown DemandLevel = "unknown"
	DemandLow     DemandLevel = "low"
	DemandMedium  DemandLevel = "medium"
	DemandHigh    DemandLevel = "high"
)

// ReadinessLevel classifies validation and test readiness of a kit revision.
type ReadinessLevel string

const (
	ReadinessUnknown   ReadinessLevel = "unknown"
	ReadinessDraft     ReadinessLevel = "draft"
	ReadinessNeedsWork ReadinessLevel = "needs_work"
	ReadinessReady     ReadinessLevel = "ready"
)

// RiskLevel classifies operational risk based on origins, secrets, and stores.
type RiskLevel string

const (
	RiskUnknown RiskLevel = "unknown"
	RiskLow     RiskLevel = "low"
	RiskMedium  RiskLevel = "medium"
	RiskHigh    RiskLevel = "high"
)

// KitPulse is the privacy-minimized ndx.kit-pulse.v1 observation snapshot.
type KitPulse struct {
	Schema           string    `json:"schema"`
	PublisherID      string    `json:"publisher_id"`
	KitID            string    `json:"kit_id"`
	Sequence         uint64    `json:"sequence"`
	ObservedAt       time.Time `json:"observed_at"`
	WindowDays       int       `json:"window_days"`
	Name             string    `json:"name"`
	Namespace        string    `json:"namespace,omitempty"`
	Revision         string    `json:"revision"`
	DevelopmentState string    `json:"development_state,omitempty"`
	UsageKnown       bool      `json:"usage_known"`
	Runs             int       `json:"runs"`
	Successful       int       `json:"successful"`
	ActiveDays       int       `json:"active_days"`
	ValidationStatus string    `json:"validation_status,omitempty"`
	TestStatus       string    `json:"test_status,omitempty"`
	TestCount        int       `json:"test_count"`
	TestedRevision   string    `json:"tested_revision,omitempty"`
	OriginCount      int       `json:"origin_count"`
	SecretRefCount   int       `json:"secret_ref_count"`
	StoreCount       int       `json:"store_count"`
	ScheduledDemand  bool      `json:"scheduled_demand"`
	SharedDemand     bool      `json:"shared_demand"`
	PublicationState string    `json:"publication_state,omitempty"`
}

// MigrationState tracks the lifecycle of a Flag for Server Migration nomination.
type MigrationState string

const (
	MigrationDraft      MigrationState = "draft"
	MigrationNominated  MigrationState = "nominated"
	MigrationInReview   MigrationState = "in_review"
	MigrationApproved   MigrationState = "approved"
	MigrationGraduated  MigrationState = "graduated"
	MigrationDeclined   MigrationState = "declined"
	MigrationSuperseded MigrationState = "superseded"
)

// MigrationCandidate represents an ndx.migration-candidate.v1 nomination record.
type MigrationCandidate struct {
	Schema                string         `json:"schema"`
	ID                    string         `json:"id"`
	PublisherID           string         `json:"publisher_id"`
	KitID                 string         `json:"kit_id"`
	KitName               string         `json:"kit_name"`
	Revision              string         `json:"revision"`
	DestinationTarget     string         `json:"destination_target"`
	Reason                string         `json:"reason,omitempty"`
	RequestedCapabilities []string       `json:"requested_capabilities,omitempty"`
	State                 MigrationState `json:"state"`
	DraftOnly             bool           `json:"draft_only"`
	RepoPath              string         `json:"repo_path,omitempty"`
	CreatedAt             time.Time      `json:"created_at,omitempty"`
	UpdatedAt             time.Time      `json:"updated_at,omitempty"`
}

// OpsBaseKit correlates Stage-1 pulses, Stage-2 Git Ops-Base, and Stage-3 Servers.
type OpsBaseKit struct {
	ID                 string              `json:"id"`
	Name               string              `json:"name"`
	Namespace          string              `json:"namespace,omitempty"`
	Stage              KitStage            `json:"stage"`
	SourceLabel        string              `json:"source_label,omitempty"`
	PublisherID        string              `json:"publisher_id,omitempty"`
	Revision           string              `json:"revision,omitempty"`
	TestedRevision     string              `json:"tested_revision,omitempty"`
	TestsMatchRevision bool                `json:"tests_match_revision"`
	Demand             DemandLevel         `json:"demand"`
	Readiness          ReadinessLevel      `json:"readiness"`
	Risk               RiskLevel           `json:"risk"`
	Pulse              *KitPulse           `json:"pulse,omitempty"`
	GitRepo            string              `json:"git_repo,omitempty"`
	GitBranch          string              `json:"git_branch,omitempty"`
	DeployedTargets    []string            `json:"deployed_targets,omitempty"`
	OverlapKitIDs      []string            `json:"overlap_kit_ids,omitempty"`
	Candidate          *MigrationCandidate `json:"candidate,omitempty"`
}

// PreflightCheck describes one read-only destination or mesh preflight check.
type PreflightCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// GraduationPreflight aggregates read-only readiness checks for server graduation.
type GraduationPreflight struct {
	KitID               string           `json:"kit_id"`
	DestinationTargetID string           `json:"destination_target_id"`
	Checks              []PreflightCheck `json:"checks"`
	Ready               bool             `json:"ready"`
}

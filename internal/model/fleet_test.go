package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestCoverageLabelsAndValidity(t *testing.T) {
	cases := []struct {
		cov   Coverage
		label string
		valid bool
	}{
		{CoverageComplete, "Complete", true},
		{CoverageExportedOnly, "Exported Only", true},
		{CoveragePrincipalOnly, "Principal Only", true},
		{CoverageOwnerSharedOnly, "Owner-Shared Only", true},
		{CoveragePartial, "Partial", true},
		{CoverageUnknown, "Unknown", true},
		{Coverage("bogus"), "Unknown", false},
	}
	for _, tc := range cases {
		if got := tc.cov.Label(); got != tc.label {
			t.Errorf("Coverage(%q).Label() = %q, want %q", tc.cov, got, tc.label)
		}
		if got := tc.cov.Valid(); got != tc.valid {
			t.Errorf("Coverage(%q).Valid() = %v, want %v", tc.cov, got, tc.valid)
		}
	}
}

func TestTargetKindValidity(t *testing.T) {
	validKinds := []TargetKind{
		TargetMesh,
		TargetDirectory,
		TargetRelay,
		TargetNode,
		TargetSentinelServer,
		TargetSentinelCompanion,
		TargetOpsBase,
		TargetPulseReceiver,
	}
	for _, k := range validKinds {
		if !k.Valid() {
			t.Errorf("TargetKind(%q).Valid() = false, want true", k)
		}
	}
	if TargetKind("unknown_kind").Valid() {
		t.Error("expected unknown TargetKind to be invalid")
	}
}

func TestDirectoryObservationCertExpires(t *testing.T) {
	zero := DirectoryObservation{}
	if !zero.CertExpires().IsZero() {
		t.Fatalf("expected zero CertExpires, got %v", zero.CertExpires())
	}
	ts := int64(1800000000)
	obs := DirectoryObservation{
		TargetID:         "dir-1",
		Endpoint:         "https://dir1.example:8443",
		Mode:             2,
		Generation:       5042,
		RaftID:           1,
		RaftLeader:       1,
		AdminCount:       2,
		ViewerCount:      7,
		CertNotAfterUnix: ts,
		Reachable:        true,
		Authorized:       true,
		StatusCode:       200,
		Latency:          12 * time.Millisecond,
	}
	if got := obs.CertExpires(); !got.Equal(time.Unix(ts, 0).UTC()) {
		t.Fatalf("CertExpires() = %v, want %v", got, time.Unix(ts, 0).UTC())
	}
}

func TestFleetTypesJSONRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 27, 8, 30, 0, 0, time.UTC)

	type bundle struct {
		Version    ObservationVersion   `json:"version"`
		Workspace  Workspace            `json:"workspace"`
		Target     Target               `json:"target"`
		Connection Connection           `json:"connection"`
		Principal  Principal            `json:"principal"`
		Page       Page[CatalogKit]     `json:"page"`
		Directory  DirectoryObservation `json:"directory"`
		Relay      RelayObservation     `json:"relay"`
		Continuity TrustContinuity      `json:"continuity"`
		Metric     MetricGauge          `json:"metric"`
		Instance   SentinelInstance     `json:"instance"`
		Flow       CatalogFlow          `json:"flow"`
		Execution  ExecutionRecord      `json:"execution"`
		Log        ExecutionLogLine     `json:"log"`
		Proposal   ProposalItem         `json:"proposal"`
		OpsBaseKit OpsBaseKit           `json:"ops_base_kit"`
		Preflight  GraduationPreflight  `json:"preflight"`
	}

	in := bundle{
		Version: ObservationVersion{
			CollectionEpoch: 4,
			SourceRevision:  "rev-99",
			ViewSequence:    12,
			Generation:      5001,
		},
		Workspace: Workspace{ID: "ws-live", Name: "Primary", Mode: SourceLive},
		Target: Target{
			ID: "sn-1", WorkspaceID: "ws-live", Kind: TargetSentinelServer,
			Name: "Sentinel Prod", Edition: "server", Site: "syd", Tags: []string{"prod"},
		},
		Connection: Connection{
			ID: "conn-1", TargetID: "sn-1", Transport: "http",
			Endpoint: "https://sentinel.example", Authority: "sentinel.example",
			Enabled: true, Interval: 15 * time.Second,
		},
		Principal: Principal{ID: "op-1", Kind: "operator", Harness: "dash"},
		Page: Page[CatalogKit]{
			Items: []CatalogKit{{
				Ref:         ResourceRef{TargetID: "sn-1", Kind: "kit", ID: "kit-1", Namespace: "core", Name: "sync"},
				Namespace:   "core",
				KitName:     "sync",
				DisplayName: "Customer Sync",
				Version:     "1.2.0",
				Revision:    "sha256:abc",
				Public:      false,
				Protected:   true,
				HasUI:       true,
				PageCount:   2,
				FormCount:   1,
				Enabled:     true,
				Triggers:    []string{"cron"},
				Stores:      []string{"kv"},
				Origins:     []string{"https://api.example"},
				SecretRefs:  []string{"sn.secret.ref.crm"},
			}},
			NextCursor: "cur-2",
			Truncated:  true,
			Coverage:   CoverageExportedOnly,
		},
		Directory: DirectoryObservation{
			TargetID: "dir-1", Mode: 2, Generation: 5001, RaftID: 1, RaftLeader: 1,
			AdminCount: 2, ViewerCount: 5, CertNotAfterUnix: now.Add(24 * time.Hour).Unix(),
			Reachable: true, Authorized: true, StatusCode: 200, Latency: 8 * time.Millisecond,
		},
		Relay: RelayObservation{
			TargetID: "relay-1", ActiveSessions: 14, ActiveConnections: 20, TrustRevision: 88,
			Draining: true, CertExpires: now.Add(48 * time.Hour), LastReloadAt: now,
			Reachable: true, Authorized: true,
		},
		Continuity: TrustContinuity{
			Generation: 5001, ViewSequence: 12, CheckpointID: "cp-5000",
			SecurityProfile: "PQ_STRICT", PeerPQReadiness: "unknown", LastVerifiedAt: now,
		},
		Metric: MetricGauge{
			Name: "ndx_relay_active_sessions", Labels: map[string]string{"relay": "r1"},
			Value: 14, RatePerSec: 0.5, ObservedAt: now,
		},
		Instance: SentinelInstance{
			TargetID: "sn-1", Name: "Sentinel Prod", Edition: "server", Version: "0.9.0",
			Build: "abc123", Transport: "http", Principal: "op-1", Harness: "dash",
			Healthy: true, Ready: true, LedgerAvailable: true, MeshIngress: true,
			Capabilities: map[string]bool{"sentinel.catalog.read": true},
			Coverage:     CoverageComplete, KitCount: 3, FlowCount: 9, PendingProposals: 1,
			License:      &LicenseStatus{Product: "sentinel", Edition: "server", Tier: "pro", Status: "active"},
			LastObserved: now,
		},
		Flow: CatalogFlow{
			Ref:   ResourceRef{TargetID: "sn-1", Kind: "flow", ID: "f1"},
			KitID: "kit-1", ID: "f1", Name: "sync_all", Version: "1.0",
			Capability: "crm.write", Consequence: "C2", Timeout: 30 * time.Second, Exported: true,
		},
		Execution: ExecutionRecord{
			ExecutionID: "ex-1", OperationID: "op-1", AttemptID: "att-1", CausationID: "c-1",
			Principal: "agent-1", Scope: "crm", Kit: "sync", Flow: "sync_all",
			Revision: "sha256:abc", IntentDigest: "digest-1", Status: "succeeded",
			CreatedAt: now, UpdatedAt: now,
		},
		Log: ExecutionLogLine{Level: "info", Message: "completed", Time: now},
		Proposal: ProposalItem{
			ProposalID: "prop-1", TargetID: "sn-local", Principal: "agent-1", Harness: "hermes",
			Scope: "author", OperationID: "op-2", Operation: "kit.write", Kit: "crm-helper",
			Revision: "rev-2", Consequence: "C3", IntentDigest: "sha256:intent",
			DiffText: "+allow origin", Effects: []ProposalEffect{{Kind: "origin", Value: "https://api.example"}},
			Files:  []ProposalFile{{Path: "kit.yaml", ExpectedETag: "etag-1", Content: "name: crm-helper"}},
			Status: "pending", CreatedAt: now, UpdatedAt: now, ExpiresAt: now.Add(time.Hour),
			Authority: "local-companion", LegacyHermes: false,
		},
		OpsBaseKit: OpsBaseKit{
			ID: "ob-1", Name: "crm-helper", Namespace: "sales", Stage: StagePersonal,
			SourceLabel: "companion-pulse", PublisherID: "pub-1", Revision: "rev-2",
			TestedRevision: "rev-2", TestsMatchRevision: true,
			Demand: DemandHigh, Readiness: ReadinessReady, Risk: RiskMedium,
			Pulse: &KitPulse{
				Schema: "ndx.kit-pulse.v1", PublisherID: "pub-1", KitID: "ob-1",
				Sequence: 7, ObservedAt: now, WindowDays: 14, Name: "crm-helper",
				Revision: "rev-2", UsageKnown: true, Runs: 42, Successful: 41, ActiveDays: 10,
				ValidationStatus: "pass", TestStatus: "pass", TestCount: 8, TestedRevision: "rev-2",
				OriginCount: 1, SecretRefCount: 1, StoreCount: 1, ScheduledDemand: true, SharedDemand: true,
			},
			DeployedTargets: []string{"sn-1"},
			OverlapKitIDs:   []string{"ob-legacy"},
			Candidate: &MigrationCandidate{
				Schema: "ndx.migration-candidate.v1", ID: "MC-001", PublisherID: "pub-1",
				KitID: "ob-1", KitName: "crm-helper", Revision: "rev-2",
				DestinationTarget: "sn-1", Reason: "shared team usage",
				RequestedCapabilities: []string{"crm.read"}, State: MigrationNominated,
				DraftOnly: false, RepoPath: ".ops-base/nominations/MC-001.json",
				CreatedAt: now, UpdatedAt: now,
			},
		},
		Preflight: GraduationPreflight{
			KitID: "ob-1", DestinationTargetID: "sn-1",
			Checks: []PreflightCheck{{Name: "mesh_grant", Status: "pass", Detail: "active grant"}},
			Ready:  true,
		},
	}

	raw, err := json.Marshal(in)
	if err != nil {
		t.Fatalf("marshal failed: %v", err)
	}
	var out bundle
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if out.Page.Coverage != CoverageExportedOnly || len(out.Page.Items) != 1 || out.Page.Items[0].KitName != "sync" {
		t.Fatalf("unexpected page round-trip: %+v", out.Page)
	}
	if out.Proposal.ProposalID != "prop-1" || len(out.Proposal.Files) != 1 || len(out.Proposal.Effects) != 1 {
		t.Fatalf("unexpected proposal round-trip: %+v", out.Proposal)
	}
	if out.OpsBaseKit.Candidate == nil || out.OpsBaseKit.Candidate.State != MigrationNominated {
		t.Fatalf("unexpected opsbase round-trip: %+v", out.OpsBaseKit)
	}
	if !out.Preflight.Ready || len(out.Preflight.Checks) != 1 {
		t.Fatalf("unexpected preflight round-trip: %+v", out.Preflight)
	}
}

func TestSignalStateLabelsAndValidity(t *testing.T) {
	cases := []struct {
		state SignalState
		label string
		valid bool
	}{
		{SignalOK, "OK", true},
		{SignalNotConfigured, "Not configured", true},
		{SignalUnavailable, "API unavailable", true},
		{SignalPolicyDenied, "Policy denied", true},
		{SignalAuthFailed, "Auth failed", true},
		{SignalUnreachable, "Unreachable", true},
		{SignalDecodeError, "Decode error", true},
		{SignalStale, "Stale", true},
		{SignalUnsupportedOverFabric, "Unsupported over fabric", true},
		{SignalError, "Error", true},
		{SignalState("bogus"), "Error", false},
	}
	for _, tc := range cases {
		if got := tc.state.Label(); got != tc.label {
			t.Errorf("SignalState(%q).Label() = %q, want %q", tc.state, got, tc.label)
		}
		if got := tc.state.Valid(); got != tc.valid {
			t.Errorf("SignalState(%q).Valid() = %v, want %v", tc.state, got, tc.valid)
		}
	}
	if !SignalOK.OK() || SignalPolicyDenied.OK() {
		t.Fatal("SignalState.OK() mismatch")
	}
}

func TestCredentialScopeValidity(t *testing.T) {
	cases := []struct {
		scope CredentialScope
		label string
		valid bool
	}{
		{CredentialScopeUnspecified, "Unspecified", true},
		{CredentialScopeFleetObserver, "Fleet Observer", true},
		{CredentialScopeKitScoped, "Kit Scoped", true},
		{CredentialScopeFabricGrant, "Fabric Grant", true},
		{CredentialScope("bogus"), "Unspecified", false},
	}
	for _, tc := range cases {
		if got := tc.scope.Label(); got != tc.label {
			t.Errorf("CredentialScope(%q).Label() = %q, want %q", tc.scope, got, tc.label)
		}
		if got := tc.scope.Valid(); got != tc.valid {
			t.Errorf("CredentialScope(%q).Valid() = %v, want %v", tc.scope, got, tc.valid)
		}
	}
}

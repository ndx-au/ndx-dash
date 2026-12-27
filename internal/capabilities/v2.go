package capabilities

import (
	"context"
	"slices"
	"strings"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

// CapKey identifies a fine-grained operator capability across the four pillars.
type CapKey string

const (
	CapNetworkTopologyRead         CapKey = "network.topology.read"
	CapNetworkDirectoryDiagnostics CapKey = "network.directory.diagnostics"
	CapNetworkRelayDiagnostics     CapKey = "network.relay.diagnostics"
	CapNetworkNodeMetrics          CapKey = "network.node.metrics"
	CapNetworkAuthorizationExplain CapKey = "network.authorization.explain"

	CapSentinelCatalogRead      CapKey = "sentinel.catalog.read"
	CapSentinelExecutionHistory CapKey = "sentinel.execution.history"
	CapSentinelExecutionLogs    CapKey = "sentinel.execution.logs"
	CapSentinelMeshInventory    CapKey = "sentinel.mesh.inventory"
	CapSentinelLicenseRead      CapKey = "sentinel.license.read"

	CapProposalListOwn      CapKey = "proposal.list.own"
	CapProposalListOperator CapKey = "proposal.list.operator"
	CapProposalReview       CapKey = "proposal.review"
	CapProposalDecide       CapKey = "proposal.decide"

	CapOpsBaseCatalogRead CapKey = "opsbase.catalog.read"
	CapFleetEvidenceRead  CapKey = "fleet.evidence.read"
	CapMigrationNominate  CapKey = "migration.nominate"
)

// AllCapKeys returns all defined fine-grained capability keys in stable order.
func AllCapKeys() []CapKey {
	return []CapKey{
		CapNetworkTopologyRead,
		CapNetworkDirectoryDiagnostics,
		CapNetworkRelayDiagnostics,
		CapNetworkNodeMetrics,
		CapNetworkAuthorizationExplain,
		CapSentinelCatalogRead,
		CapSentinelExecutionHistory,
		CapSentinelExecutionLogs,
		CapSentinelMeshInventory,
		CapSentinelLicenseRead,
		CapProposalListOwn,
		CapProposalListOperator,
		CapProposalReview,
		CapProposalDecide,
		CapOpsBaseCatalogRead,
		CapFleetEvidenceRead,
		CapMigrationNominate,
	}
}

// CapState represents the resolved availability of a single capability.
type CapState string

const (
	CapSupported    CapState = "supported"
	CapUnsupported  CapState = "unsupported"
	CapInaccessible CapState = "inaccessible"
	CapUnknown      CapState = "unknown"
)

// CapabilityStatus records the resolved state and human-readable explanation
// for one capability key on a connection.
type CapabilityStatus struct {
	Key    CapKey   `json:"key"`
	State  CapState `json:"state"`
	Reason string   `json:"reason,omitempty"`
}

// NegotiatedMap holds explained capability statuses keyed by CapKey.
type NegotiatedMap map[CapKey]CapabilityStatus

// Explain returns the recorded CapabilityStatus for key, or an explicit
// CapUnknown status if key has not been evaluated.
func (n NegotiatedMap) Explain(key CapKey) CapabilityStatus {
	if n != nil {
		if st, ok := n[key]; ok {
			return st
		}
	}
	return CapabilityStatus{
		Key:    key,
		State:  CapUnknown,
		Reason: "capability has not been evaluated",
	}
}

// Supported reports whether key resolved to CapSupported.
func (n NegotiatedMap) Supported(key CapKey) bool {
	return n.Explain(key).State == CapSupported
}

// Keys returns all evaluated capability keys in sorted order.
func (n NegotiatedMap) Keys() []CapKey {
	out := make([]CapKey, 0, len(n))
	for k := range n {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Evaluate computes an explained NegotiatedMap across five independent gates:
// local provider implementation, upstream target advertisement, transport
// constraints, authenticated principal permissions, and local connection policy.
//
// Any explicit denial in a known layer fails closed to CapUnsupported
// (provider/upstream) or CapInaccessible (transport/principal/policy). If no
// known layer denies a key but one or more layers are nil (unobserved), the
// capability resolves to CapUnknown with a reason naming the missing layers.
func Evaluate(provider, upstream, transport, principal, policy map[CapKey]bool) NegotiatedMap {
	keySet := make(map[CapKey]struct{})
	for _, src := range []map[CapKey]bool{provider, upstream, transport, principal, policy} {
		for k := range src {
			keySet[k] = struct{}{}
		}
	}
	out := make(NegotiatedMap, len(keySet))
	for k := range keySet {
		out[k] = evaluateKey(k, provider, upstream, transport, principal, policy)
	}
	return out
}

func evaluateKey(k CapKey, provider, upstream, transport, principal, policy map[CapKey]bool) CapabilityStatus {
	if provider != nil && !provider[k] {
		return CapabilityStatus{
			Key:    k,
			State:  CapUnsupported,
			Reason: "provider adapter does not implement this capability",
		}
	}
	if upstream != nil && !upstream[k] {
		return CapabilityStatus{
			Key:    k,
			State:  CapUnsupported,
			Reason: "upstream target does not advertise this capability",
		}
	}
	if transport != nil && !transport[k] {
		return CapabilityStatus{
			Key:    k,
			State:  CapInaccessible,
			Reason: "unavailable over the active transport",
		}
	}
	if principal != nil && !principal[k] {
		return CapabilityStatus{
			Key:    k,
			State:  CapInaccessible,
			Reason: "authenticated principal lacks permission for this capability",
		}
	}
	if policy != nil && !policy[k] {
		return CapabilityStatus{
			Key:    k,
			State:  CapInaccessible,
			Reason: "disabled by local connection policy",
		}
	}

	var unknownLayers []string
	if provider == nil {
		unknownLayers = append(unknownLayers, "provider")
	}
	if upstream == nil {
		unknownLayers = append(unknownLayers, "upstream")
	}
	if transport == nil {
		unknownLayers = append(unknownLayers, "transport")
	}
	if principal == nil {
		unknownLayers = append(unknownLayers, "principal")
	}
	if policy == nil {
		unknownLayers = append(unknownLayers, "policy")
	}
	if len(unknownLayers) > 0 {
		return CapabilityStatus{
			Key:    k,
			State:  CapUnknown,
			Reason: "pending evaluation: " + strings.Join(unknownLayers, ", ") + " capabilities not yet observed",
		}
	}

	return CapabilityStatus{
		Key:    k,
		State:  CapSupported,
		Reason: "supported by provider, upstream, transport, principal, and policy",
	}
}

// PageRequest specifies cursor-based pagination parameters.
type PageRequest struct {
	Cursor string
	Limit  int
}

// ExecutionFilter filters paginated execution history queries.
type ExecutionFilter struct {
	Kit    string
	Flow   string
	Status string
	Page   PageRequest
}

// ProposalFilter filters paginated proposal queries.
type ProposalFilter struct {
	Status string
	Kit    string
	Page   PageRequest
}

// ProposalDecisionRequest carries an intent-bound human review decision.
// Passphrase is used strictly in-memory for interactive operator verification
// and must never be persisted or logged.
type ProposalDecisionRequest struct {
	ProposalID   string
	IntentDigest string
	Approve      bool
	Reason       string
	ChallengeID  string
	Passphrase   string
}

// NominationRequest specifies a Flag for Server Migration nomination.
type NominationRequest struct {
	KitID                 string
	KitName               string
	PublisherID           string
	Revision              string
	DestinationTarget     string
	Reason                string
	RequestedCapabilities []string
	DraftOnly             bool
}

// CatalogReader reads paginated kit and flow catalogs from a Sentinel target.
type CatalogReader interface {
	ListKits(ctx context.Context, page PageRequest) (m.Observation[m.Page[m.CatalogKit]], error)
	ListFlows(ctx context.Context, kitID string, page PageRequest) (m.Observation[m.Page[m.CatalogFlow]], error)
}

// ExecutionReaderV2 reads paginated execution history and log snapshots.
type ExecutionReaderV2 interface {
	ListExecutions(ctx context.Context, filter ExecutionFilter) (m.Observation[m.Page[m.ExecutionRecord]], error)
	GetExecution(ctx context.Context, executionID string) (m.Observation[m.ExecutionRecord], error)
	ExecutionLogs(ctx context.Context, executionID string, page PageRequest) (m.Observation[m.Page[m.ExecutionLogLine]], error)
}

// ProposalReader reads paginated human review proposals without mutation access.
type ProposalReader interface {
	ListProposals(ctx context.Context, filter ProposalFilter) (m.Observation[m.Page[m.ProposalItem]], error)
	GetProposal(ctx context.Context, proposalID string) (m.Observation[m.ProposalItem], error)
}

// ProposalReviewer extends ProposalReader with intent-bound approve/deny review.
type ProposalReviewer interface {
	ProposalReader
	DecideProposal(ctx context.Context, req ProposalDecisionRequest) (m.Observation[m.ProposalItem], error)
}

// DirectoryDiagnosticsReader observes per-directory Raft and TLS diagnostics.
type DirectoryDiagnosticsReader interface {
	DirectoryDiagnostics(ctx context.Context) (m.Observation[[]m.DirectoryObservation], error)
}

// RelayDiagnosticsReader observes authenticated ndx-relay diagnostics.
type RelayDiagnosticsReader interface {
	RelayDiagnostics(ctx context.Context) (m.Observation[[]m.RelayObservation], error)
}

// MetricsReader reads bounded Prometheus gauges and derived rates.
type MetricsReader interface {
	Metrics(ctx context.Context, page PageRequest) (m.Observation[m.Page[m.MetricGauge]], error)
}

// OpsBaseReader reads correlated Yin-Yang Ops-Base kits and graduation preflights.
type OpsBaseReader interface {
	ListOpsBaseKits(ctx context.Context, page PageRequest) (m.Observation[m.Page[m.OpsBaseKit]], error)
	PreflightGraduation(ctx context.Context, kitID, destinationTargetID string) (m.Observation[m.GraduationPreflight], error)
}

// MigrationNominator creates draft or published migration candidates.
type MigrationNominator interface {
	NominateMigration(ctx context.Context, req NominationRequest) (m.Observation[m.MigrationCandidate], error)
}

// RegistryV2 aggregates v2 paginated provider interfaces for a connection.
type RegistryV2 struct {
	TopologyReader
	DirectoryDiagnosticsReader
	RelayDiagnosticsReader
	MetricsReader
	CatalogReader
	ExecutionReaderV2
	ProposalReader
	ProposalReviewer
	LicenseStatusReader
	OpsBaseReader
	MigrationNominator
}

// ProviderCaps reports which fine-grained capabilities have concrete adapter
// implementations wired on this RegistryV2.
func (r RegistryV2) ProviderCaps() map[CapKey]bool {
	return map[CapKey]bool{
		CapNetworkTopologyRead:         r.TopologyReader != nil,
		CapNetworkDirectoryDiagnostics: r.DirectoryDiagnosticsReader != nil,
		CapNetworkRelayDiagnostics:     r.RelayDiagnosticsReader != nil,
		CapNetworkNodeMetrics:          r.MetricsReader != nil,
		CapNetworkAuthorizationExplain: r.TopologyReader != nil,
		CapSentinelCatalogRead:         r.CatalogReader != nil,
		CapSentinelExecutionHistory:    r.ExecutionReaderV2 != nil,
		CapSentinelExecutionLogs:       r.ExecutionReaderV2 != nil,
		CapSentinelMeshInventory:       r.CatalogReader != nil,
		CapSentinelLicenseRead:         r.LicenseStatusReader != nil,
		CapProposalListOwn:             r.ProposalReader != nil || r.ProposalReviewer != nil,
		CapProposalListOperator:        r.ProposalReviewer != nil,
		CapProposalReview:              r.ProposalReader != nil || r.ProposalReviewer != nil,
		CapProposalDecide:              r.ProposalReviewer != nil,
		CapOpsBaseCatalogRead:          r.OpsBaseReader != nil,
		CapFleetEvidenceRead:           r.OpsBaseReader != nil,
		CapMigrationNominate:           r.MigrationNominator != nil,
	}
}

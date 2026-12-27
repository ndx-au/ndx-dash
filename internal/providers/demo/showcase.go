package demo

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
	"github.com/ndx-au/ndx-dash/internal/pulse"
	w "github.com/ndx-au/ndx-ip/core/wire"
)

const (
	// ShowcaseOrgName is the coherent fictional organization modeled across all 4 pillars.
	ShowcaseOrgName = "Acme Ops"

	// ShowcaseTargetFinanceServer is the target ID of Acme Ops's Finance Automation Sentinel Server.
	ShowcaseTargetFinanceServer = "finance-automation"
	// ShowcaseTargetOpsServer is the target ID of Acme Ops's Operations Automation Sentinel Server.
	ShowcaseTargetOpsServer = "ops-automation"
	// ShowcaseTargetCompanion is the target ID of the local Sentinel Companion workstation.
	ShowcaseTargetCompanion = "my-companion"

	// ShowcaseKitInvoiceSync is the Stage-1 personal automation graduated in Tutorial 3.
	ShowcaseKitInvoiceSync = "agent.invoice_sync"
	// ShowcaseKitCRMRefresh is the Stage-2 Ops-Base Git kit.
	ShowcaseKitCRMRefresh = "agent.crm_refresh"
	// ShowcaseKitStockReport is the Stage-3 kit deployed on Operations Automation.
	ShowcaseKitStockReport = "ops.stock_report"

	// ShowcaseCandidateInvoiceSync is the migration candidate ID for agent.invoice_sync.
	ShowcaseCandidateInvoiceSync = "MC-2026-INV01"
	// ShowcaseCandidateCRMRefresh is the migration candidate ID for agent.crm_refresh.
	ShowcaseCandidateCRMRefresh = "MC-2026-CRM02"

	// ShowcaseProposalInvoiceSync is the multi-file Companion P23 proposal for Tutorial 3.
	ShowcaseProposalInvoiceSync = "prop-acme-invoice-sync-01"
	// ShowcaseProposalApprovedAwaitingApply demonstrates Approval != Dispatch.
	ShowcaseProposalApprovedAwaitingApply = "prop-acme-crm-refresh-02"
	// ShowcaseProposalUnknownOutcome demonstrates operator recovery handling.
	ShowcaseProposalUnknownOutcome = "prop-acme-recovery-03"

	showcaseInvoiceSyncRev  = "sha256:inv01c3a4b5c6d7e8f90123456789abcdef0123456789abcdef0123456789abc"
	showcaseCRMRefreshRev   = "sha256:crm222a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f7"
	showcaseStockReportRev  = "sha256:stk333b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708"
	showcaseFinReconcileRev = "sha256:fin901a2b3c4d5e6f708192a3b4c5d6e7f8091a2b3c4d5e6f708192a3b4c5d6e7"

	showcaseProposalInvoiceIntent = "9a4f7c2b1e8d6a3c5f0e2d4b6a8c1e3f5a7b9c0d2e4f6a8b1c3d5e7f9a0b2c4d"
	showcaseProposalCRMIntent     = "3d5e7f9a0b2c4d6e8f1a3b5c7d9e0f2a4b6c8d0e2f4a6b8c0d2e4f6a8b0c2d4e"
	showcaseProposalRecovIntent   = "7c9e1a3b5d7f9a1c3e5b7d9f1a3c5e7b9d1f3a5c7e9b1d3f5a7c9e1b3d5f7a9c"
)

var showcaseEpochStart = time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

var (
	// ErrCrossSourceMutation indicates a live/offline or mismatched provenance attempted to mutate Demo Mode.
	ErrCrossSourceMutation = errors.New("demo showcase: cross-source mutation rejected")
	// ErrUnknownProposal indicates the requested proposal ID does not exist in the showcase.
	ErrUnknownProposal = errors.New("demo showcase: unknown proposal")
	// ErrIntentMismatch indicates the provided intent digest did not match the proposal's bound digest.
	ErrIntentMismatch = errors.New("demo showcase: proposal intent digest mismatch")
	// ErrOwnerAckRequired indicates server deployment was attempted without owner acknowledgment.
	ErrOwnerAckRequired = errors.New("demo showcase: owner acknowledgment required before deployment")
	// ErrNominationRequired indicates server deployment was attempted before publishing the migration nomination.
	ErrNominationRequired = errors.New("demo showcase: published migration nomination required before deployment")
	// ErrUnknownTutorial indicates an unrecognized showcase tutorial identifier.
	ErrUnknownTutorial = errors.New("demo showcase: unknown tutorial")
)

// ScenarioState keeps synthetic scenario toggles strictly separate from wire DTOs (Anti-Drift Rule 3).
type ScenarioState struct {
	RelayDraining       bool
	GrantPresent        bool
	NominationPublished bool
	OwnerAcknowledged   bool
	ProposalApproved    bool
	KitDeployed         bool
	UnknownOutcome      bool
}

// DefaultScenarioState returns the initial Acme Ops multi-instance showcase state:
// one draining relay, missing Finance Server -> CRM grant, Stage-1 invoice_sync,
// pending multi-file P23 proposal, and an active unknown_outcome recovery item.
func DefaultScenarioState() ScenarioState {
	return ScenarioState{
		RelayDraining:       true,
		GrantPresent:        false,
		NominationPublished: false,
		OwnerAcknowledged:   false,
		ProposalApproved:    false,
		KitDeployed:         false,
		UnknownOutcome:      true,
	}
}

// MeshSnapshot captures Pillar 1 (NDX-IP P13) decoded from synthetic wire payloads.
type MeshSnapshot struct {
	Organization      string                   `json:"organization"`
	Topology          m.Topology               `json:"topology"`
	Collector         ndxip.CollectorStatus    `json:"collector"`
	Directories       []m.DirectoryObservation `json:"directories"`
	Relays            []ndxip.RelayReport      `json:"relays"`
	RelayObservations []m.RelayObservation     `json:"relay_observations"`
	Trust             m.TrustContinuity        `json:"trust"`
	DirectoryMetrics  ndxip.MetricsSnapshot    `json:"directory_metrics"`
	RelayMetrics      ndxip.MetricsSnapshot    `json:"relay_metrics"`
}

// FleetTargetSnapshot captures one Sentinel Server or Companion decoded through
// production control and catalog decoders.
type FleetTargetSnapshot struct {
	Target        m.Target                      `json:"target"`
	Instance      m.SentinelInstance            `json:"instance"`
	Identity      control.IdentityDoc           `json:"identity"`
	Capabilities  control.CapabilityDoc         `json:"capabilities"`
	Kits          []catalog.KitDoc              `json:"kits"`
	Flows         []catalog.FlowDoc             `json:"flows"`
	Executions    control.ExecutionPage         `json:"executions"`
	ExecutionLogs map[string][]control.LogEntry `json:"execution_logs"`
}

// FleetSnapshot captures Pillar 2 (Multi-Instance Sentinel Fleet + Staff Pulse inventory).
type FleetSnapshot struct {
	Organization string                `json:"organization"`
	Targets      []FleetTargetSnapshot `json:"targets"`
	StaffPulses  []m.KitPulse          `json:"staff_pulses"`
}

// OpsBaseSnapshot captures Pillar 3 (Yin-Yang Ops-Base & Pulse) correlated through
// production pulse and opsbase decoders/evaluators.
type OpsBaseSnapshot struct {
	Organization string                 `json:"organization"`
	Pulses       []pulse.ObservationDoc `json:"pulses"`
	Candidates   []pulse.CandidateDoc   `json:"candidates"`
	Repo         opsbase.RepoSnapshot   `json:"repo"`
	Kits         []m.OpsBaseKit         `json:"kits"`
	Preflight    m.GraduationPreflight  `json:"preflight"`
}

// ReviewsSnapshot captures Pillar 4 (Sentinel Companion P23 Reviews) decoded via
// operator.DecodeOperatorProposalList.
type ReviewsSnapshot struct {
	TargetID string              `json:"target_id"`
	RawList  operator.ListResult `json:"raw_list"`
	Items    []m.ProposalItem    `json:"items"`
	Pending  []m.ProposalItem    `json:"pending"`
	Recovery []m.ProposalItem    `json:"recovery"`
	History  []m.ProposalItem    `json:"history"`
}

// ShowcaseSnapshot combines all 4 pillars under a single SourceDemo observation.
type ShowcaseSnapshot struct {
	Organization string          `json:"organization"`
	State        ScenarioState   `json:"state"`
	Mesh         MeshSnapshot    `json:"mesh"`
	Fleet        FleetSnapshot   `json:"fleet"`
	OpsBase      OpsBaseSnapshot `json:"ops_base"`
	Reviews      ReviewsSnapshot `json:"reviews"`
}

// Showcase implements the Anti-Drift Multi-Instance Yin-Yang Demo Showcase.
// It performs zero network, socket, or filesystem I/O and decodes every synthetic
// wire payload through real production decoders.
type Showcase struct {
	mu               sync.Mutex
	source           m.Provenance
	state            ScenarioState
	now              time.Time
	bus              *events.Bus
	epoch            uint64
	draftFlagged     bool
	draftReason      string
	draftDestination string
	approvalReason   string
	approvedAt       time.Time
}

// NewShowcase constructs an isolated SourceDemo multi-instance Yin-Yang showcase
// with deterministic clock and zero I/O.
func NewShowcase(generation uint64, bus *events.Bus) *Showcase {
	if generation == 0 {
		generation = 1
	}
	s := &Showcase{
		source: m.Provenance{
			SourceKind: m.SourceDemo,
			ProfileID:  "acme-ops-demo",
			InstanceID: "acme-ops-showcase",
			Generation: generation,
		},
		bus: bus,
	}
	s.Reset()
	return s
}

// Source returns the immutable SourceDemo provenance for this showcase.
func (s *Showcase) Source() m.Provenance {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.source
}

// Now returns the showcase's deterministic clock timestamp.
func (s *Showcase) Now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// Advance moves the deterministic clock forward by d.
func (s *Showcase) Advance(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if d > 0 {
		s.now = s.now.Add(d)
		s.emitLocked("showcase.clock", d.String())
	}
}

// Reset restores the showcase to its deterministic initial ScenarioState and clock.
func (s *Showcase) Reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = showcaseEpochStart
	s.state = DefaultScenarioState()
	s.draftFlagged = false
	s.draftReason = ""
	s.draftDestination = ShowcaseTargetFinanceServer
	s.approvalReason = ""
	s.approvedAt = time.Time{}
	s.epoch++
	s.emitLocked("showcase.reset", "ready")
}

// State returns a value copy of the current ScenarioState.
func (s *Showcase) State() ScenarioState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// ValidateProvenance rejects any non-SourceDemo or mismatched provenance.
func (s *Showcase) ValidateProvenance(prov m.Provenance) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.validateProvenanceLocked(prov)
}

func (s *Showcase) validateProvenanceLocked(prov m.Provenance) error {
	if prov.SourceKind != m.SourceDemo || prov != s.source {
		return fmt.Errorf("%w: expected SourceDemo provenance %+v, got %+v", ErrCrossSourceMutation, s.source, prov)
	}
	return nil
}

// SetState updates ScenarioState after enforcing strict SourceDemo provenance.
func (s *Showcase) SetState(prov m.Provenance, fn func(*ScenarioState)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return err
	}
	if fn != nil {
		fn(&s.state)
		s.emitLocked("showcase.state", "updated")
	}
	return nil
}

// SetRelayDraining toggles syd-relay-02 draining state.
func (s *Showcase) SetRelayDraining(prov m.Provenance, draining bool) error {
	return s.SetState(prov, func(st *ScenarioState) {
		st.RelayDraining = draining
	})
}

// SetGrantPresent toggles the Finance Automation -> Acme CRM service grant.
func (s *Showcase) SetGrantPresent(prov m.Provenance, present bool) error {
	return s.SetState(prov, func(st *ScenarioState) {
		st.GrantPresent = present
	})
}

// FlagForMigration creates an in-memory local draft migration candidate for agent.invoice_sync.
// It never writes to disk, never publishes to Git, and never alters GrantPresent or KitDeployed.
func (s *Showcase) FlagForMigration(prov m.Provenance, kitID, destinationTarget, reason string) (m.Observation[m.MigrationCandidate], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	if strings.TrimSpace(kitID) != ShowcaseKitInvoiceSync {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), fmt.Errorf("demo showcase: unsupported kit %q for migration flag", kitID)
	}
	dest := strings.TrimSpace(destinationTarget)
	if dest == "" {
		dest = ShowcaseTargetFinanceServer
	}
	s.draftFlagged = true
	s.draftDestination = dest
	if strings.TrimSpace(reason) != "" {
		s.draftReason = strings.TrimSpace(reason)
	} else {
		s.draftReason = "High recurring usage (47 runs over 12 active days) with 14 revision-matched tests; nominate for Finance Automation Server."
	}
	raw, err := s.marshalInvoiceCandidateLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	doc, err := pulse.DecodeMigrationCandidate(raw)
	if err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	s.emitLocked("showcase.opsbase.flag", doc.ID)
	return observeShowcase(s.source, s.now, pulse.ToModelCandidate(doc)), nil
}

// AcknowledgeNomination records workstation owner acknowledgment of the migration nomination.
func (s *Showcase) AcknowledgeNomination(prov m.Provenance, candidateID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return err
	}
	if strings.TrimSpace(candidateID) != ShowcaseCandidateInvoiceSync {
		return fmt.Errorf("demo showcase: unknown candidate %q", candidateID)
	}
	s.draftFlagged = true
	s.state.OwnerAcknowledged = true
	s.emitLocked("showcase.opsbase.ack", candidateID)
	return nil
}

// PublishNomination publishes the migration candidate into the simulated Ops-Base Git view.
// Publishing never deploys the kit onto a Server and never creates an NDX-IP grant.
func (s *Showcase) PublishNomination(prov m.Provenance, candidateID string) (m.Observation[m.MigrationCandidate], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	if strings.TrimSpace(candidateID) != ShowcaseCandidateInvoiceSync {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), fmt.Errorf("demo showcase: unknown candidate %q", candidateID)
	}
	s.draftFlagged = true
	s.state.NominationPublished = true
	raw, err := s.marshalInvoiceCandidateLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	doc, err := pulse.DecodeMigrationCandidate(raw)
	if err != nil {
		return observeShowcase(s.source, s.now, m.MigrationCandidate{}), err
	}
	s.emitLocked("showcase.opsbase.publish", doc.ID)
	return observeShowcase(s.source, s.now, pulse.ToModelCandidate(doc)), nil
}

// ApproveProposal approves the multi-file Companion P23 proposal in Demo Mode.
// Strict human-boundary invariants:
//   - Rejects any non-SourceDemo (e.g., SourceLive) provenance.
//   - NEVER sets KitDeployed (Approval != Deployment/Graduation).
//   - NEVER sets GrantPresent (Approval != Network Policy Mutation).
//   - Leaves ExecutionID empty (Approval != Dispatch).
func (s *Showcase) ApproveProposal(prov m.Provenance, proposalID, intentDigest, reason string) (m.Observation[m.ProposalItem], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return observeShowcase(s.source, s.now, m.ProposalItem{}), err
	}
	if strings.TrimSpace(proposalID) != ShowcaseProposalInvoiceSync {
		return observeShowcase(s.source, s.now, m.ProposalItem{}), fmt.Errorf("%w: %s", ErrUnknownProposal, proposalID)
	}
	if strings.TrimSpace(intentDigest) != showcaseProposalInvoiceIntent {
		return observeShowcase(s.source, s.now, m.ProposalItem{}), ErrIntentMismatch
	}
	s.state.ProposalApproved = true
	s.approvedAt = s.now
	if strings.TrimSpace(reason) != "" {
		s.approvalReason = strings.TrimSpace(reason)
	} else {
		s.approvalReason = "Reviewed multi-file diff and declared outbound effects in Demo Mode"
	}
	// Explicitly preserve human boundaries: never auto-graduate or mutate grants.
	reviews, err := s.buildReviewsLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, m.ProposalItem{}), err
	}
	for _, item := range reviews.Items {
		if item.ProposalID == ShowcaseProposalInvoiceSync {
			s.emitLocked("showcase.review.approved", item.ProposalID)
			return observeShowcase(s.source, s.now, item), nil
		}
	}
	return observeShowcase(s.source, s.now, m.ProposalItem{}), ErrUnknownProposal
}

// SimulateServerDeployment performs a separate simulated deployment of agent.invoice_sync
// onto Finance Automation Server, advancing it to Stage 3 (Graduated).
// It requires both OwnerAcknowledged and NominationPublished to be true.
func (s *Showcase) SimulateServerDeployment(prov m.Provenance, kitID, targetID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return err
	}
	if strings.TrimSpace(kitID) != ShowcaseKitInvoiceSync {
		return fmt.Errorf("demo showcase: unsupported kit %q for simulated deployment", kitID)
	}
	if targetID != "" && strings.TrimSpace(targetID) != ShowcaseTargetFinanceServer {
		return fmt.Errorf("demo showcase: unexpected deployment target %q", targetID)
	}
	if !s.state.OwnerAcknowledged {
		return ErrOwnerAckRequired
	}
	if !s.state.NominationPublished {
		return ErrNominationRequired
	}
	s.state.KitDeployed = true
	s.emitLocked("showcase.opsbase.deployed", kitID)
	return nil
}

// ReconcileUnknownOutcome clears the unknown_outcome recovery alert after operator verification.
func (s *Showcase) ReconcileUnknownOutcome(prov m.Provenance, proposalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateProvenanceLocked(prov); err != nil {
		return err
	}
	if strings.TrimSpace(proposalID) != ShowcaseProposalUnknownOutcome {
		return fmt.Errorf("%w: %s", ErrUnknownProposal, proposalID)
	}
	s.state.UnknownOutcome = false
	s.emitLocked("showcase.review.reconciled", proposalID)
	return nil
}

// Explain evaluates directional NDX-IP :why admission for Acme Ops using the same
// ScenarioState and topology as Mesh().
func (s *Showcase) Explain(q m.Query) m.Observation[m.AdmissionExplain] {
	s.mu.Lock()
	defer s.mu.Unlock()
	return observeShowcase(s.source, s.now, s.explainLocked(q.From, q.To, q.Service))
}

// Why evaluates directional NDX-IP :why admission for (from, to, service).
func (s *Showcase) Why(from, to, service string) m.AdmissionExplain {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.explainLocked(from, to, service)
}

func (s *Showcase) explainLocked(from, to, service string) m.AdmissionExplain {
	from = strings.TrimSpace(from)
	to = strings.TrimSpace(to)
	service = strings.TrimSpace(service)
	if service == "" {
		service = "https"
	}
	knownPeers := map[string]bool{
		ShowcaseTargetFinanceServer: true,
		ShowcaseTargetOpsServer:     true,
		ShowcaseTargetCompanion:     true,
		"crm":                       true,
	}
	dnsTargets := map[string]bool{
		"crm":                       true,
		ShowcaseTargetFinanceServer: true,
		ShowcaseTargetOpsServer:     true,
	}

	ev := m.Evidence{
		Freshness: m.Fresh,
		Peer:      knownPeers[from] && knownPeers[to],
		DNS:       dnsTargets[to],
		Revoked:   false,
	}

	switch {
	case from == ShowcaseTargetOpsServer && to == "crm" && service == "https":
		ev.Grant = true
		ev.Capability = true
		ev.Authorized = true
	case from == ShowcaseTargetFinanceServer && to == "crm" && service == "https":
		ev.Grant = s.state.GrantPresent
		ev.Capability = s.state.GrantPresent
		ev.Authorized = s.state.GrantPresent
	}

	out := ev.Explain()
	if from == ShowcaseTargetFinanceServer && to == "crm" && service == "https" && !s.state.GrantPresent {
		out.Reason = "No active ServiceGrant authorizes Finance Automation -> Acme CRM (https). Peers and DNS are healthy, but network policy does not grant access."
	}
	return out
}

// Mesh returns Pillar 1 (Acme Ops 2-site PQ_STRICT mesh, 3 directory reports, 2 relays, metrics)
// decoded through real ndxip production decoders.
func (s *Showcase) Mesh() (m.Observation[MeshSnapshot], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, err := s.buildMeshLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, MeshSnapshot{}), err
	}
	return observeShowcase(s.source, s.now, snap), nil
}

// Fleet returns Pillar 2 (Finance Automation, Operations Automation, My Companion, and staff pulses)
// decoded through real control, catalog, and pulse production decoders.
func (s *Showcase) Fleet() (m.Observation[FleetSnapshot], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, err := s.buildFleetLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, FleetSnapshot{}), err
	}
	return observeShowcase(s.source, s.now, snap), nil
}

// OpsBase returns Pillar 3 (Stage 1/2/3 Yin-Yang kits, decoded Pulse & MigrationCandidate records,
// opsbase.Correlate output, and opsbase.EvaluatePreflight output).
func (s *Showcase) OpsBase() (m.Observation[OpsBaseSnapshot], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fleet, err := s.buildFleetLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, OpsBaseSnapshot{}), err
	}
	snap, err := s.buildOpsBaseLocked(fleet)
	if err != nil {
		return observeShowcase(s.source, s.now, OpsBaseSnapshot{}), err
	}
	return observeShowcase(s.source, s.now, snap), nil
}

// Reviews returns Pillar 4 (Companion P23 multi-file proposal, approved-awaiting-apply proposal,
// and unknown_outcome recovery item) decoded via operator.DecodeOperatorProposalList.
func (s *Showcase) Reviews() (m.Observation[ReviewsSnapshot], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	snap, err := s.buildReviewsLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, ReviewsSnapshot{}), err
	}
	return observeShowcase(s.source, s.now, snap), nil
}

// Snapshot builds and validates all 4 showcase pillars in one consistent SourceDemo observation.
func (s *Showcase) Snapshot() (m.Observation[ShowcaseSnapshot], error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	mesh, err := s.buildMeshLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, ShowcaseSnapshot{}), err
	}
	fleet, err := s.buildFleetLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, ShowcaseSnapshot{}), err
	}
	opsBase, err := s.buildOpsBaseLocked(fleet)
	if err != nil {
		return observeShowcase(s.source, s.now, ShowcaseSnapshot{}), err
	}
	reviews, err := s.buildReviewsLocked()
	if err != nil {
		return observeShowcase(s.source, s.now, ShowcaseSnapshot{}), err
	}
	return observeShowcase(s.source, s.now, ShowcaseSnapshot{
		Organization: ShowcaseOrgName,
		State:        s.state,
		Mesh:         mesh,
		Fleet:        fleet,
		OpsBase:      opsBase,
		Reviews:      reviews,
	}), nil
}

func observeShowcase[T any](src m.Provenance, now time.Time, v T) m.Observation[T] {
	o := m.Observe(src, now, v)
	o.Freshness = m.Fresh
	o.Verification = m.NotApplicable
	return o
}

func (s *Showcase) emitLocked(topic, payload string) {
	if s.bus != nil {
		s.bus.Publish(events.Event{
			Provenance: s.source,
			Topic:      topic,
			Payload:    payload,
			Timestamp:  s.now,
		})
	}
}

func (s *Showcase) isInvoiceGraduatedLocked() bool {
	return s.state.OwnerAcknowledged && s.state.KitDeployed
}

func (s *Showcase) isInvoiceInOpsBaseLocked() bool {
	return s.state.OwnerAcknowledged && s.state.NominationPublished
}

// --- Pillar 1: Mesh (decoded through ndxip production decoders) ---

func (s *Showcase) buildMeshLocked() (MeshSnapshot, error) {
	certExpiry := s.now.Add(180 * 24 * time.Hour).Unix()
	lastReload := s.now.Add(-20 * time.Minute).Unix()

	// 1. Decode directory diagnostics through ndxip.DecodeDirectoryDiagnostics.
	dir1Raw := fmt.Appendf(nil,
		`{"mode":2,"generation":5012,"raft_id":1,"raft_leader":1,"admin_count":2,"viewer_count":8,"cert_not_after_unix":%d}`,
		certExpiry,
	)
	dir1Diag, err := ndxip.DecodeDirectoryDiagnostics(bytes.NewReader(dir1Raw))
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: decode syd-dir-01: %w", err)
	}

	dir2Raw := fmt.Appendf(nil,
		`{"mode":2,"generation":5012,"raft_id":2,"raft_leader":1,"admin_count":2,"viewer_count":8,"cert_not_after_unix":%d}`,
		certExpiry,
	)
	dir2Diag, err := ndxip.DecodeDirectoryDiagnostics(bytes.NewReader(dir2Raw))
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: decode syd-dir-02: %w", err)
	}

	dirReports := []ndxip.DirectoryReport{
		{
			Endpoint:         "syd-dir-01.acme.example:9443",
			Reachable:        true,
			Authorized:       true,
			StatusCode:       200,
			Latency:          11 * time.Millisecond,
			ObservedAt:       s.now,
			Mode:             dir1Diag.Mode,
			Generation:       dir1Diag.Generation,
			RaftID:           dir1Diag.RaftID,
			RaftLeader:       dir1Diag.RaftLeader,
			AdminCount:       dir1Diag.AdminCount,
			ViewerCount:      dir1Diag.ViewerCount,
			CertNotAfterUnix: dir1Diag.CertNotAfterUnix,
		},
		{
			Endpoint:         "syd-dir-02.acme.example:9443",
			Reachable:        true,
			Authorized:       true,
			StatusCode:       200,
			Latency:          14 * time.Millisecond,
			ObservedAt:       s.now,
			Mode:             dir2Diag.Mode,
			Generation:       dir2Diag.Generation,
			RaftID:           dir2Diag.RaftID,
			RaftLeader:       dir2Diag.RaftLeader,
			AdminCount:       dir2Diag.AdminCount,
			ViewerCount:      dir2Diag.ViewerCount,
			CertNotAfterUnix: dir2Diag.CertNotAfterUnix,
		},
		{
			// Reachable over TLS, but credential rejected (HTTP 403): zero diagnostics fields populated.
			Endpoint:   "mel-dir-01.acme.example:9443",
			Reachable:  true,
			Authorized: false,
			StatusCode: 403,
			Latency:    19 * time.Millisecond,
			ObservedAt: s.now,
			Error:      "directory authorization rejected (HTTP 403)",
		},
	}

	dirObs := make([]m.DirectoryObservation, 0, len(dirReports))
	for _, r := range dirReports {
		targetID := strings.Split(r.Endpoint, ".")[0]
		dirObs = append(dirObs, m.DirectoryObservation{
			TargetID:         targetID,
			Endpoint:         r.Endpoint,
			Mode:             r.Mode,
			Generation:       r.Generation,
			RaftID:           r.RaftID,
			RaftLeader:       r.RaftLeader,
			AdminCount:       r.AdminCount,
			ViewerCount:      r.ViewerCount,
			CertNotAfterUnix: r.CertNotAfterUnix,
			Reachable:        r.Reachable,
			Authorized:       r.Authorized,
			StatusCode:       r.StatusCode,
			Latency:          r.Latency,
		})
	}

	// 2. Decode relay diagnostics through ndxip.DecodeRelayDiagnostics.
	relay1Raw := fmt.Appendf(nil,
		`{"active_sessions":6,"active_connections":9,"trust_revision":18,"draining":false,"cert_not_after_unix":%d,"last_reload_error":"","last_reload_unix":%d}`,
		certExpiry, lastReload,
	)
	relay1Diag, err := ndxip.DecodeRelayDiagnostics(bytes.NewReader(relay1Raw))
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: decode syd-relay-01: %w", err)
	}

	relay2Sessions, relay2Conns := 5, 8
	if s.state.RelayDraining {
		relay2Sessions, relay2Conns = 1, 1
	}
	relay2Raw := fmt.Appendf(nil,
		`{"active_sessions":%d,"active_connections":%d,"trust_revision":18,"draining":%t,"cert_not_after_unix":%d,"last_reload_error":"","last_reload_unix":%d}`,
		relay2Sessions, relay2Conns, s.state.RelayDraining, certExpiry, lastReload,
	)
	relay2Diag, err := ndxip.DecodeRelayDiagnostics(bytes.NewReader(relay2Raw))
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: decode syd-relay-02: %w", err)
	}

	relayReports := []ndxip.RelayReport{
		{
			Endpoint:          "syd-relay-01.acme.example:9444",
			PathUsed:          "/diagnostics",
			Reachable:         true,
			Authorized:        true,
			StatusCode:        200,
			Latency:           9 * time.Millisecond,
			ObservedAt:        s.now,
			ActiveSessions:    relay1Diag.ActiveSessions,
			ActiveConnections: relay1Diag.ActiveConnections,
			TrustRevision:     relay1Diag.TrustRevision,
			Draining:          relay1Diag.Draining,
			CertNotAfterUnix:  relay1Diag.CertNotAfterUnix,
			LastReloadError:   relay1Diag.LastReloadError,
			LastReloadUnix:    relay1Diag.LastReloadUnix,
		},
		{
			Endpoint:          "syd-relay-02.acme.example:9444",
			PathUsed:          "/diagnostics",
			Reachable:         true,
			Authorized:        true,
			StatusCode:        200,
			Latency:           12 * time.Millisecond,
			ObservedAt:        s.now,
			ActiveSessions:    relay2Diag.ActiveSessions,
			ActiveConnections: relay2Diag.ActiveConnections,
			TrustRevision:     relay2Diag.TrustRevision,
			Draining:          relay2Diag.Draining,
			CertNotAfterUnix:  relay2Diag.CertNotAfterUnix,
			LastReloadError:   relay2Diag.LastReloadError,
			LastReloadUnix:    relay2Diag.LastReloadUnix,
		},
	}

	relayObs := make([]m.RelayObservation, 0, len(relayReports))
	for _, r := range relayReports {
		targetID := strings.Split(r.Endpoint, ".")[0]
		relayObs = append(relayObs, m.RelayObservation{
			TargetID:          targetID,
			Endpoint:          r.Endpoint,
			ActiveSessions:    r.ActiveSessions,
			ActiveConnections: r.ActiveConnections,
			TrustRevision:     r.TrustRevision,
			Draining:          r.Draining,
			CertExpires:       time.Unix(r.CertNotAfterUnix, 0).UTC(),
			LastReloadError:   r.LastReloadError,
			LastReloadAt:      time.Unix(r.LastReloadUnix, 0).UTC(),
			Reachable:         r.Reachable,
			Authorized:        r.Authorized,
		})
	}

	// 3. Decode Prometheus metrics through ndxip.ParseMetrics.
	dirProm := fmt.Sprintf(
		"# TYPE ndx_ipd_mode gauge\nndx_ipd_mode %d\n"+
			"# TYPE ndx_ipd_generation gauge\nndx_ipd_generation %d\n"+
			"# TYPE ndx_ipd_raft_leader_id gauge\nndx_ipd_raft_leader_id %d\n"+
			"# TYPE ndx_ipd_raft_is_leader gauge\nndx_ipd_raft_is_leader 1\n"+
			"# TYPE ndx_ipd_viewers gauge\nndx_ipd_viewers %d\n"+
			"# TYPE ndx_ipd_admins gauge\nndx_ipd_admins %d\n"+
			"# TYPE ndx_ipd_cert_not_after_unix gauge\nndx_ipd_cert_not_after_unix %d\n"+
			"# TYPE ndx_ipd_auth_failures_total counter\nndx_ipd_auth_failures_total 1\n",
		dir1Diag.Mode, dir1Diag.Generation, dir1Diag.RaftLeader, dir1Diag.ViewerCount, dir1Diag.AdminCount, dir1Diag.CertNotAfterUnix,
	)
	dirMetrics, err := ndxip.ParseMetrics(strings.NewReader(dirProm), ndxip.DirectoryMetricsAllowlist(), ndxip.MaxMetricsBytes)
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: parse directory metrics: %w", err)
	}
	dirMetrics.Source = ndxip.MetricsSourceDirectory
	dirMetrics.Endpoint = "syd-dir-01.acme.example:9443"
	dirMetrics.ObservedAt = s.now

	drainingGauge := 0
	if relay2Diag.Draining {
		drainingGauge = 1
	}
	relayProm := fmt.Sprintf(
		"# TYPE ndx_relay_active_sessions gauge\nndx_relay_active_sessions %d\n"+
			"# TYPE ndx_relay_active_connections gauge\nndx_relay_active_connections %d\n"+
			"# TYPE ndx_relay_trust_revision gauge\nndx_relay_trust_revision %d\n"+
			"# TYPE ndx_relay_draining gauge\nndx_relay_draining %d\n"+
			"# TYPE ndx_relay_cert_not_after_unix gauge\nndx_relay_cert_not_after_unix %d\n"+
			"# TYPE ndx_relay_reload_errors_total counter\nndx_relay_reload_errors_total 0\n",
		relay2Diag.ActiveSessions, relay2Diag.ActiveConnections, relay2Diag.TrustRevision, drainingGauge, relay2Diag.CertNotAfterUnix,
	)
	relayMetrics, err := ndxip.ParseMetrics(strings.NewReader(relayProm), ndxip.RelayMetricsAllowlist(), ndxip.MaxMetricsBytes)
	if err != nil {
		return MeshSnapshot{}, fmt.Errorf("demo showcase: parse relay metrics: %w", err)
	}
	relayMetrics.Source = ndxip.MetricsSourceRelay
	relayMetrics.Endpoint = "syd-relay-02.acme.example:9444"
	relayMetrics.ObservedAt = s.now

	// 4. Construct PQ_STRICT (Profile 2) collector status with PeerReadinessUnknown.
	secProfile := ndxip.FormatSecurityProfile(w.ProfilePQStrict)
	collectorStatus := ndxip.CollectorStatus{
		Generation:           dir1Diag.Generation,
		ViewSequence:         7,
		ObservationRevision:  19,
		CheckpointID:         "ckpt-5000-acme-ops",
		CheckpointFloor:      5000,
		SecurityProfile:      secProfile,
		ProfileCode:          w.ProfilePQStrict,
		PeerRuntimeReadiness: ndxip.PeerReadinessUnknown,
		ActiveStream:         "syd-dir-01.acme.example:9443",
		Stale:                false,
		Failovers:            0,
		Directories:          dirReports,
	}

	edges := []m.GrantEdge{
		{
			From:     ShowcaseTargetOpsServer,
			FromName: "Operations Automation",
			To:       "crm",
			ToName:   "Acme CRM",
			Service:  "https",
			Revoked:  false,
		},
	}
	if s.state.GrantPresent {
		edges = append(edges, m.GrantEdge{
			From:     ShowcaseTargetFinanceServer,
			FromName: "Finance Automation",
			To:       "crm",
			ToName:   "Acme CRM",
			Service:  "https",
			Revoked:  false,
		})
	}

	topo := m.Topology{
		Generation: dir1Diag.Generation,
		Authority:  "Acme Ops Sovereign Root (isolated demo)",
		Viewer:     "Finance Automation (Office HQ)",
		DirectoryEndpoints: []string{
			"syd-dir-01.acme.example:9443",
			"syd-dir-02.acme.example:9443",
			"mel-dir-01.acme.example:9443",
		},
		Sites: []m.Site{
			{ID: "hq", Name: "Office HQ"},
			{ID: "syd", Name: "Sydney Edge"},
		},
		Peers: []m.Peer{
			{ID: ShowcaseTargetFinanceServer, Name: "Finance Automation", SiteID: "hq"},
			{ID: ShowcaseTargetCompanion, Name: "My Companion", SiteID: "hq"},
			{ID: ShowcaseTargetOpsServer, Name: "Operations Automation", SiteID: "syd"},
			{ID: "crm", Name: "Acme CRM", SiteID: "syd"},
		},
		Edges: edges,
		DNS: []m.DNSRecord{
			{Name: "crm.acme.example", Target: "crm", TargetName: "Acme CRM"},
			{Name: "finance.acme.example", Target: ShowcaseTargetFinanceServer, TargetName: "Finance Automation"},
			{Name: "ops.acme.example", Target: ShowcaseTargetOpsServer, TargetName: "Operations Automation"},
		},
		Services: []m.Service{
			{Provider: "crm", Name: "https", Port: 443},
		},
		Quorum: m.QuorumStatus{
			Reachable:    true,
			Verification: m.Verified,
		},
		Expiry: []m.ExpiryItem{
			{Name: "DirectoryCert", Subject: "syd-dir-01.acme.example", Authority: "Acme Ops Root", Expires: time.Unix(certExpiry, 0).UTC()},
			{Name: "RelayCert", Subject: "syd-relay-01.acme.example", Authority: "Acme Ops Root", Expires: time.Unix(certExpiry, 0).UTC()},
			{Name: "ServiceGrant", Subject: "Operations Automation -> Acme CRM · https", Authority: "Acme Ops Authority", Expires: s.now.Add(14 * 24 * time.Hour)},
		},
		Admission: s.explainLocked(ShowcaseTargetFinanceServer, "crm", "https"),
	}

	trust := m.TrustContinuity{
		Generation:      collectorStatus.Generation,
		ViewSequence:    collectorStatus.ViewSequence,
		CheckpointID:    collectorStatus.CheckpointID,
		SecurityProfile: string(collectorStatus.SecurityProfile),
		PeerPQReadiness: string(collectorStatus.PeerRuntimeReadiness),
		LastVerifiedAt:  s.now,
	}

	return MeshSnapshot{
		Organization:      ShowcaseOrgName,
		Topology:          topo,
		Collector:         collectorStatus,
		Directories:       dirObs,
		Relays:            relayReports,
		RelayObservations: relayObs,
		Trust:             trust,
		DirectoryMetrics:  dirMetrics,
		RelayMetrics:      relayMetrics,
	}, nil
}

// --- Pillar 2: Fleet (decoded through control & catalog production decoders) ---

func (s *Showcase) buildFleetLocked() (FleetSnapshot, error) {
	fin, err := s.buildFinanceServerLocked()
	if err != nil {
		return FleetSnapshot{}, err
	}
	ops, err := s.buildOpsServerLocked()
	if err != nil {
		return FleetSnapshot{}, err
	}
	cmp, err := s.buildCompanionLocked()
	if err != nil {
		return FleetSnapshot{}, err
	}
	pulseDocs, err := s.decodePulsesLocked()
	if err != nil {
		return FleetSnapshot{}, err
	}
	staffPulses := make([]m.KitPulse, 0, len(pulseDocs))
	for _, doc := range pulseDocs {
		staffPulses = append(staffPulses, pulse.ToModelPulse(doc))
	}

	return FleetSnapshot{
		Organization: ShowcaseOrgName,
		Targets:      []FleetTargetSnapshot{fin, ops, cmp},
		StaffPulses:  staffPulses,
	}, nil
}

func (s *Showcase) buildFinanceServerLocked() (FleetTargetSnapshot, error) {
	idRaw := []byte(`{"ok":true,"edition":"server","product":"server","version":"0.9.0","build":"prod","principal":"ed25519:finance-automation"}`)
	idDoc, err := control.DecodeIdentity(idRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance identity: %w", err)
	}

	capsRaw := []byte(`{
		"ok": true,
		"edition": "server",
		"api_version": "2",
		"execution.history.durable": true,
		"execution.idempotency": true,
		"triggers.dynamic": true,
		"transport.unix": false,
		"outbound.http": true,
		"outbound.secrets": true,
		"mesh.ingress": true,
		"approval.server_validation": true,
		"approval.legacy_evidence": true,
		"approval.native_review": false,
		"mcp.stdio": false,
		"mcp.remote": false,
		"proposal.durable": false,
		"proposal.apply": false,
		"authoring.source.create": false,
		"authoring.source.write": false,
		"authoring.kit.scaffold": false,
		"authoring.kit.reload": false,
		"authoring.revision_guard": false
	}`)
	capDoc, err := control.DecodeCapabilities(capsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance capabilities: %w", err)
	}

	kitEntries := []map[string]any{
		{
			"name":        "Invoice Reconciliation",
			"namespace":   "finance",
			"kit_name":    "invoice_reconcile",
			"description": "Reconciles Acme Ops supplier invoices against CRM account status.",
			"version":     "1.4.2",
			"public":      false,
			"protected":   true,
			"has_ui":      true,
			"page_count":  2,
			"form_count":  1,
			"on":          true,
		},
		{
			"dir_name":   "finance_legacy_import",
			"load_error": "kit.yaml: missing required outbound_origins allowlist entry",
		},
	}
	if s.isInvoiceGraduatedLocked() {
		kitEntries = append(kitEntries, map[string]any{
			"name":        "Invoice Sync",
			"namespace":   "agent",
			"kit_name":    "invoice_sync",
			"description": "Graduated invoice synchronization kit deployed on Finance Automation.",
			"version":     "1.0.0",
			"public":      false,
			"protected":   true,
			"has_ui":      false,
			"page_count":  0,
			"form_count":  0,
			"on":          true,
		})
	}
	kitsRaw, err := json.Marshal(map[string]any{"ok": true, "kits": kitEntries})
	if err != nil {
		return FleetTargetSnapshot{}, err
	}
	kits, err := catalog.DecodeKits(kitsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance kits: %w", err)
	}

	lastRun := s.now.Add(-8 * time.Minute).UTC().Format(time.RFC3339)
	flowsRaw := fmt.Appendf(nil, `{
		"flows": [
			{
				"id": "finance-invoice_reconcile:reconcile_invoices",
				"name": "reconcile_invoices",
				"desc": "Match approved invoices with CRM customer billing records.",
				"ver": "1.4.2",
				"params": {"batch_date": "string", "dry_run": "boolean"},
				"kit": "finance.invoice_reconcile",
				"src": "kit",
				"triggers": ["cron:0 * * * *"],
				"stats": {"last_run": %q, "run_count": 84}
			}
		]
	}`, lastRun)
	flows, err := catalog.DecodeFlows(flowsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance flows: %w", err)
	}

	execsRaw := fmt.Appendf(nil, `{
		"ok": true,
		"executions": [
			{
				"principal": "ed25519:finance-automation",
				"scope": "server",
				"operation_id": "op-acme-fin-20261227-02",
				"kit": "finance.invoice_reconcile",
				"flow": "reconcile_invoices",
				"revision": %q,
				"causation_id": "cron-20261227-0852",
				"intent_digest": "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
				"execution_id": "exec-acme-fin-002",
				"attempt_id": "att-acme-fin-002",
				"status": "failed",
				"result": null,
				"logs": [],
				"error_code": "OUTBOUND.DENIED",
				"error_message": "mesh service grant missing for finance-automation -> crm/https",
				"created_unix": %d,
				"updated_unix": %d
			},
			{
				"principal": "ed25519:finance-automation",
				"scope": "server",
				"operation_id": "op-acme-fin-20261227-01",
				"kit": "finance.invoice_reconcile",
				"flow": "reconcile_invoices",
				"revision": %q,
				"causation_id": "cron-20261227-0752",
				"intent_digest": "7f83b1657ff1fc53b92dc18148a1d65dfc2d4b1fa3d677284addd200126d9069",
				"execution_id": "exec-acme-fin-001",
				"attempt_id": "att-acme-fin-001",
				"status": "completed",
				"result": null,
				"logs": [],
				"error_code": "",
				"error_message": "",
				"created_unix": %d,
				"updated_unix": %d
			}
		],
		"next_cursor": 20
	}`,
		showcaseFinReconcileRev, s.now.Add(-8*time.Minute).Unix(), s.now.Add(-7*time.Minute).Unix(),
		showcaseFinReconcileRev, s.now.Add(-68*time.Minute).Unix(), s.now.Add(-67*time.Minute).Unix(),
	)
	execPage, err := control.DecodeExecutionPage(execsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance executions: %w", err)
	}

	failLogsRaw := []byte(`{
		"ok": true,
		"logs": [
			{"level": "INFO", "msg": "loaded 38 pending invoices for Acme Ops reconciliation batch"},
			{"level": "WARN", "msg": "CRM lookup denied: no active ndx-ip ServiceGrant for finance-automation -> crm/https"},
			{"level": "ERROR", "msg": "invoice reconciliation failed (OUTBOUND.DENIED): network policy denied CRM access"}
		]
	}`)
	failLogs, err := control.DecodeExecutionLogs(failLogsRaw, "")
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: finance execution logs: %w", err)
	}

	loadErrors := 0
	for _, k := range kits {
		if k.LoadError != "" {
			loadErrors++
		}
	}

	lic := &m.LicenseStatus{
		Product: "server",
		Edition: "Server",
		Tier:    "Business",
		Status:  "active",
		Expires: s.now.AddDate(1, 0, 0),
	}

	return FleetTargetSnapshot{
		Target: m.Target{
			ID:          ShowcaseTargetFinanceServer,
			WorkspaceID: "acme-ops",
			Kind:        m.TargetSentinelServer,
			Name:        "Finance Automation",
			Edition:     idDoc.Edition,
			Site:        "Office HQ",
			Tags:        []string{"finance", "production"},
		},
		Instance: m.SentinelInstance{
			TargetID:        ShowcaseTargetFinanceServer,
			Name:            "Finance Automation",
			Edition:         idDoc.Edition,
			Version:         idDoc.Version,
			Build:           idDoc.Build,
			Transport:       "http",
			Principal:       idDoc.Principal,
			Healthy:         true,
			Ready:           true,
			LedgerAvailable: capDoc.Has("execution.history.durable"),
			MeshIngress:     capDoc.Has("mesh.ingress"),
			Capabilities:    maps.Clone(capDoc.Flags),
			Coverage:        m.CoverageComplete,
			KitCount:        len(kits),
			FlowCount:       len(flows),
			LoadErrorCount:  loadErrors,
			License:         lic,
			LastObserved:    s.now,
		},
		Identity:     idDoc,
		Capabilities: capDoc,
		Kits:         kits,
		Flows:        flows,
		Executions:   execPage,
		ExecutionLogs: map[string][]control.LogEntry{
			"exec-acme-fin-002": failLogs,
		},
	}, nil
}

func (s *Showcase) buildOpsServerLocked() (FleetTargetSnapshot, error) {
	idRaw := []byte(`{"ok":true,"edition":"server","product":"server","version":"0.9.0","build":"prod","principal":"ed25519:ops-automation"}`)
	idDoc, err := control.DecodeIdentity(idRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops identity: %w", err)
	}

	capsRaw := []byte(`{
		"ok": true,
		"edition": "server",
		"api_version": "2",
		"execution.history.durable": true,
		"execution.idempotency": true,
		"triggers.dynamic": true,
		"transport.unix": false,
		"outbound.http": true,
		"outbound.secrets": true,
		"mesh.ingress": true,
		"approval.server_validation": true,
		"approval.legacy_evidence": true,
		"approval.native_review": false,
		"mcp.stdio": false,
		"mcp.remote": false,
		"proposal.durable": false,
		"proposal.apply": false,
		"authoring.source.create": false,
		"authoring.source.write": false,
		"authoring.kit.scaffold": false,
		"authoring.kit.reload": false,
		"authoring.revision_guard": false
	}`)
	capDoc, err := control.DecodeCapabilities(capsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops capabilities: %w", err)
	}

	kitsRaw := []byte(`{
		"ok": true,
		"kits": [
			{
				"name": "Stock Report",
				"namespace": "ops",
				"kit_name": "stock_report",
				"description": "Publishes daily warehouse stock summaries for Acme Ops.",
				"version": "2.1.0",
				"public": false,
				"protected": true,
				"has_ui": true,
				"page_count": 1,
				"form_count": 0,
				"on": true
			}
		]
	}`)
	kits, err := catalog.DecodeKits(kitsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops kits: %w", err)
	}

	lastRun := s.now.Add(-3 * time.Hour).UTC().Format(time.RFC3339)
	flowsRaw := fmt.Appendf(nil, `{
		"flows": [
			{
				"id": "ops-stock_report:publish_stock_report",
				"name": "publish_stock_report",
				"desc": "Compile and distribute morning stock counts.",
				"ver": "2.1.0",
				"params": {"warehouse": "string"},
				"kit": "ops.stock_report",
				"src": "kit",
				"triggers": ["cron:0 6 * * *"],
				"stats": {"last_run": %q, "run_count": 312}
			}
		]
	}`, lastRun)
	flows, err := catalog.DecodeFlows(flowsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops flows: %w", err)
	}

	execsRaw := fmt.Appendf(nil, `{
		"ok": true,
		"executions": [
			{
				"principal": "ed25519:ops-automation",
				"scope": "server",
				"operation_id": "op-acme-ops-20261227-01",
				"kit": "ops.stock_report",
				"flow": "publish_stock_report",
				"revision": %q,
				"causation_id": "cron-20261227-0600",
				"intent_digest": "a665a45920422f9d417e4867efdc4fb8a04a1f3fff1fa07e998e86f7f7a27ae3",
				"execution_id": "exec-acme-ops-001",
				"attempt_id": "att-acme-ops-001",
				"status": "completed",
				"result": null,
				"logs": [],
				"error_code": "",
				"error_message": "",
				"created_unix": %d,
				"updated_unix": %d
			}
		]
	}`, showcaseStockReportRev, s.now.Add(-3*time.Hour).Unix(), s.now.Add(-3*time.Hour+4*time.Second).Unix())
	execPage, err := control.DecodeExecutionPage(execsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops executions: %w", err)
	}

	logsRaw := []byte(`{
		"ok": true,
		"logs": [
			{"level": "INFO", "msg": "queried warehouse stock counts (1,420 SKUs)"},
			{"level": "INFO", "msg": "published daily Acme Ops stock report"}
		]
	}`)
	logs, err := control.DecodeExecutionLogs(logsRaw, "")
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: ops execution logs: %w", err)
	}

	// Operations Automation intentionally has nil optional License to demonstrate
	// that missing optional license status never blocks executions, kits, or flows.
	return FleetTargetSnapshot{
		Target: m.Target{
			ID:          ShowcaseTargetOpsServer,
			WorkspaceID: "acme-ops",
			Kind:        m.TargetSentinelServer,
			Name:        "Operations Automation",
			Edition:     idDoc.Edition,
			Site:        "Sydney Edge",
			Tags:        []string{"operations", "production"},
		},
		Instance: m.SentinelInstance{
			TargetID:        ShowcaseTargetOpsServer,
			Name:            "Operations Automation",
			Edition:         idDoc.Edition,
			Version:         idDoc.Version,
			Build:           idDoc.Build,
			Transport:       "http",
			Principal:       idDoc.Principal,
			Healthy:         true,
			Ready:           true,
			LedgerAvailable: capDoc.Has("execution.history.durable"),
			MeshIngress:     capDoc.Has("mesh.ingress"),
			Capabilities:    maps.Clone(capDoc.Flags),
			Coverage:        m.CoverageComplete,
			KitCount:        len(kits),
			FlowCount:       len(flows),
			LoadErrorCount:  0,
			License:         nil,
			LastObserved:    s.now,
		},
		Identity:     idDoc,
		Capabilities: capDoc,
		Kits:         kits,
		Flows:        flows,
		Executions:   execPage,
		ExecutionLogs: map[string][]control.LogEntry{
			"exec-acme-ops-001": logs,
		},
	}, nil
}

func (s *Showcase) buildCompanionLocked() (FleetTargetSnapshot, error) {
	idRaw := []byte(`{"ok":true,"edition":"companion","product":"companion","version":"0.9.0","build":"dev","principal":"client:alex-workstation","harness":"snlite-workstation"}`)
	idDoc, err := control.DecodeIdentity(idRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion identity: %w", err)
	}

	capsRaw := []byte(`{
		"ok": true,
		"edition": "companion",
		"api_version": "2",
		"execution.history.durable": true,
		"execution.idempotency": true,
		"triggers.dynamic": false,
		"transport.unix": true,
		"outbound.http": true,
		"outbound.secrets": true,
		"mesh.ingress": false,
		"approval.server_validation": true,
		"approval.legacy_evidence": true,
		"approval.native_review": true,
		"mcp.stdio": true,
		"mcp.remote": false,
		"proposal.durable": true,
		"proposal.apply": true,
		"authoring.source.create": true,
		"authoring.source.write": true,
		"authoring.kit.scaffold": true,
		"authoring.kit.reload": true,
		"authoring.revision_guard": true
	}`)
	capDoc, err := control.DecodeCapabilities(capsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion capabilities: %w", err)
	}

	kitsRaw := []byte(`{
		"ok": true,
		"kits": [
			{
				"namespace": "agent",
				"kit_name": "invoice_sync",
				"name": "Invoice Sync"
			}
		]
	}`)
	kits, err := catalog.DecodeKits(kitsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion kits: %w", err)
	}

	flowsRaw := []byte(`{
		"ok": true,
		"flows": [
			{
				"id": "agent-invoice_sync:sync_invoices",
				"kit": "agent.invoice_sync",
				"name": "sync_invoices"
			}
		]
	}`)
	flows, err := catalog.DecodeFlows(flowsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion flows: %w", err)
	}

	execsRaw := fmt.Appendf(nil, `{
		"ok": true,
		"executions": [
			{
				"principal": "client:alex-workstation",
				"scope": "companion",
				"operation_id": "op-acme-cmp-20261227-01",
				"kit": "agent.invoice_sync",
				"flow": "sync_invoices",
				"revision": %q,
				"causation_id": "manual-20261227-0845",
				"intent_digest": "b94d27b9934d3e08a52e52d7da7dabfac484efe37a5380ee9088f7ace2efcde9",
				"execution_id": "exec-acme-cmp-001",
				"attempt_id": "att-acme-cmp-001",
				"status": "completed",
				"result": null,
				"logs": [],
				"error_code": "",
				"error_message": "",
				"created_unix": %d,
				"updated_unix": %d
			}
		]
	}`, showcaseInvoiceSyncRev, s.now.Add(-15*time.Minute).Unix(), s.now.Add(-15*time.Minute+2*time.Second).Unix())
	execPage, err := control.DecodeExecutionPage(execsRaw)
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion executions: %w", err)
	}

	logsRaw := []byte(`{
		"ok": true,
		"logs": [
			{"level": "INFO", "msg": "validated 12 invoice drafts on local Companion"},
			{"level": "INFO", "msg": "completed personal invoice sync run"}
		]
	}`)
	logs, err := control.DecodeExecutionLogs(logsRaw, "")
	if err != nil {
		return FleetTargetSnapshot{}, fmt.Errorf("demo showcase: companion execution logs: %w", err)
	}

	pendingCount := 0
	if !s.state.ProposalApproved {
		pendingCount++
	}

	return FleetTargetSnapshot{
		Target: m.Target{
			ID:          ShowcaseTargetCompanion,
			WorkspaceID: "acme-ops",
			Kind:        m.TargetSentinelCompanion,
			Name:        "My Companion",
			Edition:     idDoc.Edition,
			Site:        "Office HQ",
			Tags:        []string{"companion", "local"},
		},
		Instance: m.SentinelInstance{
			TargetID:         ShowcaseTargetCompanion,
			Name:             "My Companion",
			Edition:          idDoc.Edition,
			Version:          idDoc.Version,
			Build:            idDoc.Build,
			Transport:        "unix",
			Principal:        idDoc.Principal,
			Harness:          idDoc.Harness,
			Healthy:          true,
			Ready:            true,
			LedgerAvailable:  capDoc.Has("execution.history.durable"),
			MeshIngress:      capDoc.Has("mesh.ingress"),
			Capabilities:     maps.Clone(capDoc.Flags),
			Coverage:         m.CoveragePrincipalOnly,
			KitCount:         len(kits),
			FlowCount:        len(flows),
			LoadErrorCount:   0,
			PendingProposals: pendingCount,
			License:          nil,
			LastObserved:     s.now,
		},
		Identity:     idDoc,
		Capabilities: capDoc,
		Kits:         kits,
		Flows:        flows,
		Executions:   execPage,
		ExecutionLogs: map[string][]control.LogEntry{
			"exec-acme-cmp-001": logs,
		},
	}, nil
}

// --- Pillar 3: Ops-Base & Pulse (decoded through pulse & opsbase) ---

func (s *Showcase) decodePulsesLocked() ([]pulse.ObservationDoc, error) {
	pubState := "unpublished"
	switch {
	case s.isInvoiceGraduatedLocked():
		pubState = "deployed"
	case s.isInvoiceInOpsBaseLocked():
		pubState = "merged"
	case s.state.NominationPublished:
		pubState = "pr_open"
	}

	invPulseRaw := fmt.Appendf(nil, `{
		"schema": "ndx.kit-pulse.v1",
		"publisher_id": "workstation-alex",
		"kit_id": "agent.invoice_sync",
		"sequence": 47,
		"observed_at": %q,
		"window_days": 30,
		"kit": {
			"name": "Invoice Sync",
			"namespace": "agent",
			"revision": %q,
			"development_state": "active"
		},
		"usage": {
			"runs": 47,
			"successful": 46,
			"active_days": 12
		},
		"quality": {
			"validation": "pass",
			"tests": "pass",
			"test_count": 14,
			"tested_revision": %q
		},
		"dependencies": {
			"origin_count": 1,
			"secret_ref_count": 1,
			"store_count": 1
		},
		"demand": {
			"scheduled_execution": true,
			"shared_execution": true
		},
		"publication": {
			"state": %q
		}
	}`, s.now.UTC().Format(time.RFC3339), showcaseInvoiceSyncRev, showcaseInvoiceSyncRev, pubState)
	invDoc, err := pulse.DecodeObservation(invPulseRaw)
	if err != nil {
		return nil, fmt.Errorf("demo showcase: decode invoice_sync pulse: %w", err)
	}

	crmPulseRaw := fmt.Appendf(nil, `{
		"schema": "ndx.kit-pulse.v1",
		"publisher_id": "workstation-priya",
		"kit_id": "agent.crm_refresh",
		"sequence": 18,
		"observed_at": %q,
		"window_days": 30,
		"kit": {
			"name": "CRM Refresh",
			"namespace": "agent",
			"revision": %q,
			"development_state": "stable"
		},
		"usage": {
			"runs": 18,
			"successful": 18,
			"active_days": 5
		},
		"quality": {
			"validation": "pass",
			"tests": "pass",
			"test_count": 8,
			"tested_revision": %q
		},
		"dependencies": {
			"origin_count": 1,
			"secret_ref_count": 1,
			"store_count": 0
		},
		"demand": {
			"scheduled_execution": true,
			"shared_execution": true
		},
		"publication": {
			"state": "merged"
		}
	}`, s.now.Add(-5*time.Minute).UTC().Format(time.RFC3339), showcaseCRMRefreshRev, showcaseCRMRefreshRev)
	crmDoc, err := pulse.DecodeObservation(crmPulseRaw)
	if err != nil {
		return nil, fmt.Errorf("demo showcase: decode crm_refresh pulse: %w", err)
	}

	return []pulse.ObservationDoc{invDoc, crmDoc}, nil
}

func (s *Showcase) marshalInvoiceCandidateLocked() ([]byte, error) {
	stage := string(m.MigrationDraft)
	draftOnly := true
	repoPath := ""
	readiness := string(m.ReadinessDraft)

	switch {
	case s.isInvoiceGraduatedLocked():
		stage = string(m.MigrationGraduated)
		draftOnly = false
		repoPath = ".ops-base/nominations/" + ShowcaseCandidateInvoiceSync + ".json"
		readiness = string(m.ReadinessReady)
	case s.state.NominationPublished:
		stage = string(m.MigrationNominated)
		draftOnly = false
		repoPath = ".ops-base/nominations/" + ShowcaseCandidateInvoiceSync + ".json"
		readiness = string(m.ReadinessReady)
	}

	dest := s.draftDestination
	if dest == "" {
		dest = ShowcaseTargetFinanceServer
	}
	reason := s.draftReason
	if reason == "" {
		reason = "High recurring usage (47 runs over 12 active days) with 14 revision-matched tests; nominate for Finance Automation Server."
	}

	doc := pulse.CandidateDoc{
		Schema:                pulse.SchemaMigrationCandidateV1,
		ID:                    ShowcaseCandidateInvoiceSync,
		Kit:                   ShowcaseKitInvoiceSync,
		KitID:                 ShowcaseKitInvoiceSync,
		KitRevision:           showcaseInvoiceSyncRev,
		Stage:                 stage,
		SourcePublisher:       "workstation-alex",
		TargetServer:          dest,
		NominatedBy:           "ops-lead",
		NominatedUnix:         s.now.UTC().Unix(),
		Rationale:             reason,
		RequestedCapabilities: []string{"triggers.dynamic", "outbound.http", "outbound.secrets", "execution.history.durable"},
		DraftOnly:             draftOnly,
		RepoPath:              repoPath,
		Assessment: &pulse.CandidateAssessmentDoc{
			Demand:    string(m.DemandHigh),
			Readiness: readiness,
			Risk:      string(m.RiskHigh),
		},
		Preflight: &pulse.CandidatePreflightDoc{
			DestinationCapabilitiesOK: true,
			RequiredOrigins:           []string{"https://crm.acme.example"},
			RequiredSecretRefs:        []string{"sn.secret.ref:acme-crm-finance"},
			NDXIPGrantChecked:         true,
			NDXIPGrantAllowed:         s.state.GrantPresent,
		},
		CreatedAt: s.now.UTC().Format(time.RFC3339),
		UpdatedAt: s.now.UTC().Format(time.RFC3339),
	}
	return json.Marshal(doc)
}

func (s *Showcase) buildOpsBaseLocked(fleet FleetSnapshot) (OpsBaseSnapshot, error) {
	pulseDocs, err := s.decodePulsesLocked()
	if err != nil {
		return OpsBaseSnapshot{}, err
	}
	modelPulses := make([]m.KitPulse, 0, len(pulseDocs))
	for _, doc := range pulseDocs {
		modelPulses = append(modelPulses, pulse.ToModelPulse(doc))
	}

	// Stage-2 Git Ops-Base catalog (in-memory, zero filesystem I/O).
	gitKits := []opsbase.GitKit{
		{
			ID:               ShowcaseKitCRMRefresh,
			Namespace:        "agent",
			KitName:          "crm_refresh",
			Name:             "CRM Refresh",
			RelPath:          "kits/agent.crm_refresh",
			Stage:            m.StageShared,
			Revision:         showcaseCRMRefreshRev,
			TestedRevision:   showcaseCRMRefreshRev,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			TestCount:        8,
			FlowCount:        2,
			Origins:          []string{"https://crm.acme.example"},
			SecretRefs:       []string{"sn.secret.ref:acme-crm-sync"},
			ScheduledDemand:  true,
			SharedDemand:     true,
			PublisherID:      "workstation-priya",
			GitRepo:          "acme-ops-base",
			GitBranch:        "main",
		},
		{
			ID:               ShowcaseKitStockReport,
			Namespace:        "ops",
			KitName:          "stock_report",
			Name:             "Stock Report",
			RelPath:          "kits/ops.stock_report",
			Stage:            m.StageShared,
			Revision:         showcaseStockReportRev,
			TestedRevision:   showcaseStockReportRev,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			TestCount:        11,
			FlowCount:        1,
			Stores:           []string{"warehouse_stock"},
			ScheduledDemand:  true,
			SharedDemand:     true,
			GitRepo:          "acme-ops-base",
			GitBranch:        "main",
		},
	}

	// Only promote agent.invoice_sync into Stage-2 Ops-Base Git when owner acknowledged AND nomination published.
	if s.isInvoiceInOpsBaseLocked() {
		gitKits = append(gitKits, opsbase.GitKit{
			ID:               ShowcaseKitInvoiceSync,
			Namespace:        "agent",
			KitName:          "invoice_sync",
			Name:             "Invoice Sync",
			RelPath:          "kits/agent.invoice_sync",
			Stage:            m.StageShared,
			Revision:         showcaseInvoiceSyncRev,
			TestedRevision:   showcaseInvoiceSyncRev,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			TestCount:        14,
			FlowCount:        1,
			Origins:          []string{"https://crm.acme.example"},
			SecretRefs:       []string{"sn.secret.ref:acme-crm-finance"},
			Stores:           []string{"invoice_cache"},
			ScheduledDemand:  true,
			SharedDemand:     true,
			PublisherID:      "workstation-alex",
			GitRepo:          "acme-ops-base",
			GitBranch:        "main",
		})
	}

	// Decode MigrationCandidate records through pulse.DecodeMigrationCandidate.
	crmCandRaw := fmt.Appendf(nil, `{
		"schema": "ndx.migration-candidate.v1",
		"id": "MC-2026-CRM02",
		"kit": "agent.crm_refresh",
		"kit_id": "agent.crm_refresh",
		"kit_revision": %q,
		"stage": "in_review",
		"source_publisher": "workstation-priya",
		"target_server": "ops-automation",
		"nominated_by": "ops-lead",
		"nominated_unix": %d,
		"rationale": "Shared CRM enrichment kit reviewed in Ops-Base Git and queued for Operations Automation.",
		"requested_capabilities": ["triggers.dynamic", "outbound.http", "outbound.secrets"],
		"draft_only": false,
		"repo_path": ".ops-base/nominations/MC-2026-CRM02.json",
		"assessment": {"demand": "high", "readiness": "ready", "risk": "high"},
		"preflight": {
			"destination_capabilities_ok": true,
			"required_origins": ["https://crm.acme.example"],
			"required_secret_refs": ["sn.secret.ref:acme-crm-sync"],
			"ndxip_grant_checked": true,
			"ndxip_grant_allowed": true
		}
	}`, showcaseCRMRefreshRev, s.now.Add(-24*time.Hour).Unix())
	crmCandDoc, err := pulse.DecodeMigrationCandidate(crmCandRaw)
	if err != nil {
		return OpsBaseSnapshot{}, fmt.Errorf("demo showcase: decode crm candidate: %w", err)
	}

	candidates := []pulse.CandidateDoc{crmCandDoc}
	var draftCands []m.MigrationCandidate
	gitCands := []m.MigrationCandidate{pulse.ToModelCandidate(crmCandDoc)}

	if s.draftFlagged || s.state.NominationPublished || s.state.OwnerAcknowledged || s.state.KitDeployed {
		invCandRaw, err := s.marshalInvoiceCandidateLocked()
		if err != nil {
			return OpsBaseSnapshot{}, err
		}
		invCandDoc, err := pulse.DecodeMigrationCandidate(invCandRaw)
		if err != nil {
			return OpsBaseSnapshot{}, fmt.Errorf("demo showcase: decode invoice candidate: %w", err)
		}
		candidates = append(candidates, invCandDoc)
		modelCand := pulse.ToModelCandidate(invCandDoc)
		if modelCand.DraftOnly {
			draftCands = append(draftCands, modelCand)
		} else {
			gitCands = append(gitCands, modelCand)
		}
	}

	// Stage-3 live Sentinel Server deployments (ONLY actual Server deployment evidence promotes to StageDeployed).
	deployed := []opsbase.DeployedKitRef{
		{
			TargetID:         ShowcaseTargetOpsServer,
			TargetName:       "Operations Automation",
			KitID:            ShowcaseKitStockReport,
			Namespace:        "ops",
			KitName:          "stock_report",
			DisplayName:      "Stock Report",
			Revision:         showcaseStockReportRev,
			TestedRevision:   showcaseStockReportRev,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			TestCount:        11,
			Stores:           []string{"warehouse_stock"},
			Triggers:         []string{"cron:0 6 * * *"},
		},
	}
	if s.isInvoiceGraduatedLocked() {
		deployed = append(deployed, opsbase.DeployedKitRef{
			TargetID:         ShowcaseTargetFinanceServer,
			TargetName:       "Finance Automation",
			KitID:            ShowcaseKitInvoiceSync,
			Namespace:        "agent",
			KitName:          "invoice_sync",
			DisplayName:      "Invoice Sync",
			Revision:         showcaseInvoiceSyncRev,
			TestedRevision:   showcaseInvoiceSyncRev,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			TestCount:        14,
			Origins:          []string{"https://crm.acme.example"},
			SecretRefs:       []string{"sn.secret.ref:acme-crm-finance"},
			Stores:           []string{"invoice_cache"},
			Triggers:         []string{"cron:0 */2 * * *"},
		})
	}

	repoSnap := opsbase.RepoSnapshot{
		RepoName:    "acme-ops-base",
		HeadCommit:  "a1b2c3d4e5f6",
		Branch:      "main",
		ScannedAt:   s.now,
		HasCatalog:  true,
		Kits:        gitKits,
		Nominations: slices.Clone(gitCands),
	}

	correlated := opsbase.Correlate(opsbase.CorrelateInput{
		Pulses:          modelPulses,
		Repo:            &repoSnap,
		Deployed:        deployed,
		DraftCandidates: draftCands,
	})

	// Evaluate destination + NDX-IP :why preflight for agent.invoice_sync -> Finance Automation.
	var invoiceKit m.OpsBaseKit
	for _, k := range correlated {
		if k.ID == ShowcaseKitInvoiceSync {
			invoiceKit = k
			break
		}
	}
	var financeServer m.SentinelInstance
	for _, t := range fleet.Targets {
		if t.Instance.TargetID == ShowcaseTargetFinanceServer {
			financeServer = t.Instance
			break
		}
	}

	preflight := opsbase.EvaluatePreflight(invoiceKit, financeServer, func(from, to, service string) m.AdmissionExplain {
		// Map agent.invoice_sync's CRM egress requirement to the real Acme Ops Finance -> CRM path.
		if from == ShowcaseTargetFinanceServer && (to == "crm" || to == "agent" || service == ShowcaseKitInvoiceSync) {
			return s.explainLocked(ShowcaseTargetFinanceServer, "crm", "https")
		}
		return s.explainLocked(from, to, service)
	})

	return OpsBaseSnapshot{
		Organization: ShowcaseOrgName,
		Pulses:       pulseDocs,
		Candidates:   candidates,
		Repo:         repoSnap,
		Kits:         correlated,
		Preflight:    preflight,
	}, nil
}

// --- Pillar 4: Reviews (decoded through operator.DecodeOperatorProposalList) ---

func (s *Showcase) buildReviewsLocked() (ReviewsSnapshot, error) {
	invStatus := "pending_review"
	invApprover := ""
	invChannel := ""
	var invApprovedUnix int64
	invDecisionReason := ""
	if s.state.ProposalApproved {
		invStatus = "approved"
		invApprover = "alex"
		invChannel = operator.ChannelOperatorUI
		if !s.approvedAt.IsZero() {
			invApprovedUnix = s.approvedAt.UTC().Unix()
		} else {
			invApprovedUnix = s.now.UTC().Unix()
		}
		invDecisionReason = s.approvalReason
		if invDecisionReason == "" {
			invDecisionReason = "Reviewed multi-file diff and declared outbound effects in Demo Mode"
		}
	}

	recovStatus := "applied"
	recovErrCode := ""
	recovErrMsg := ""
	if s.state.UnknownOutcome {
		recovStatus = "unknown_outcome"
		recovErrCode = "EXEC.UNCERTAIN"
		recovErrMsg = "companion restarted while applying reload; verify kit state before retrying"
	}

	props := []control.ProposalDoc{
		{
			ProposalID:   ShowcaseProposalInvoiceSync,
			Principal:    "client:alex-workstation",
			Harness:      "snlite-workstation",
			Scope:        "companion",
			OperationID:  "op-prop-acme-20261227-01",
			Operation:    "source.write",
			Kit:          ShowcaseKitInvoiceSync,
			Revision:     showcaseInvoiceSyncRev,
			Consequence:  "C3",
			IntentDigest: showcaseProposalInvoiceIntent,
			Args:         json.RawMessage(`{}`),
			DiffText:     "--- a/fl/invoice_sync.lua\n+++ b/fl/invoice_sync.lua\n@@ -1,2 +1,4 @@\n local endpoint = 'https://crm.acme.example/v2/invoices'\n+local token = sn.secret.ref('sn.secret.ref:acme-crm-finance')\n+return sn.http.post(endpoint, { secret = token })\n--- a/test/invoice_sync.yaml\n+++ b/test/invoice_sync.yaml\n@@ -1,2 +1,3 @@\n suite: invoice_sync\n+expect_secret_ref: sn.secret.ref:acme-crm-finance\n",
			Effects:      json.RawMessage(`{"outbound.origins":["https://crm.acme.example"],"sn.secret.ref":["sn.secret.ref:acme-crm-finance"]}`),
			Files: []control.ProposalFileDoc{
				{
					Path:         "fl/invoice_sync.lua",
					Absent:       false,
					ExpectedETag: "etag-invoice-sync-lua-v1",
					Content:      "local endpoint = 'https://crm.acme.example/v2/invoices'\nlocal token = sn.secret.ref('sn.secret.ref:acme-crm-finance')\nreturn sn.http.post(endpoint, { secret = token })\n",
				},
				{
					Path:         "test/invoice_sync.yaml",
					Absent:       false,
					ExpectedETag: "etag-invoice-sync-test-v1",
					Content:      "suite: invoice_sync\nexpect_secret_ref: sn.secret.ref:acme-crm-finance\n",
				},
			},
			Status:          invStatus,
			Approver:        invApprover,
			ApprovalChannel: invChannel,
			ApprovedUnix:    invApprovedUnix,
			DecisionReason:  invDecisionReason,
			ExecutionID:     "", // Strictly empty: Approval != Dispatch!
			CreatedUnix:     s.now.Add(-12 * time.Minute).Unix(),
			UpdatedUnix:     s.now.Unix(),
			ExpiresUnix:     s.now.Add(45 * time.Minute).Unix(),
		},
		{
			ProposalID:      ShowcaseProposalApprovedAwaitingApply,
			Principal:       "client:priya-workstation",
			Harness:         "snlite-workstation",
			Scope:           "companion",
			OperationID:     "op-prop-acme-20261227-02",
			Operation:       "source.write",
			Kit:             ShowcaseKitCRMRefresh,
			Revision:        showcaseCRMRefreshRev,
			Consequence:     "C3",
			IntentDigest:    showcaseProposalCRMIntent,
			Args:            json.RawMessage(`{}`),
			DiffText:        "--- a/fl/crm_refresh.lua\n+++ b/fl/crm_refresh.lua\n@@ -1 +1,2 @@\n local batch_limit = 50\n+local retry_after = 5\n",
			Effects:         json.RawMessage(`{"outbound.origins":["https://crm.acme.example"],"sn.secret.ref":["sn.secret.ref:acme-crm-sync"]}`),
			Status:          "approved",
			Approver:        "priya",
			ApprovalChannel: operator.ChannelOperatorUI,
			ApprovedUnix:    s.now.Add(-25 * time.Minute).Unix(),
			DecisionReason:  "Verified CRM batch limit; awaiting separate agent /apply",
			ExecutionID:     "", // Approved awaiting separate apply.
			CreatedUnix:     s.now.Add(-30 * time.Minute).Unix(),
			UpdatedUnix:     s.now.Add(-25 * time.Minute).Unix(),
			ExpiresUnix:     s.now.Add(30 * time.Minute).Unix(),
		},
		{
			ProposalID:      ShowcaseProposalUnknownOutcome,
			Principal:       "client:alex-workstation",
			Harness:         "snlite-workstation",
			Scope:           "companion",
			OperationID:     "op-prop-acme-20261227-03",
			Operation:       "kit.reload",
			Kit:             ShowcaseKitInvoiceSync,
			Revision:        showcaseInvoiceSyncRev,
			Consequence:     "C3",
			IntentDigest:    showcaseProposalRecovIntent,
			Args:            json.RawMessage(`{}`),
			DiffText:        "",
			Effects:         json.RawMessage(`{"outbound.origins":[],"sn.secret.ref":[]}`),
			Status:          recovStatus,
			Approver:        "alex",
			ApprovalChannel: operator.ChannelOperatorUI,
			ApprovedUnix:    s.now.Add(-40 * time.Minute).Unix(),
			DecisionReason:  "Approved reload after local test run",
			ExecutionID:     "exec-acme-cmp-uncertain-03",
			ErrorCode:       recovErrCode,
			ErrorMessage:    recovErrMsg,
			CreatedUnix:     s.now.Add(-45 * time.Minute).Unix(),
			UpdatedUnix:     s.now.Add(-39 * time.Minute).Unix(),
			ExpiresUnix:     s.now.Add(15 * time.Minute).Unix(),
		},
	}

	raw, err := json.Marshal(props)
	if err != nil {
		return ReviewsSnapshot{}, err
	}
	listRes, err := operator.DecodeOperatorProposalList(raw)
	if err != nil {
		return ReviewsSnapshot{}, fmt.Errorf("demo showcase: decode operator proposals: %w", err)
	}
	items := operator.ToModelProposals(ShowcaseTargetCompanion, listRes.Proposals)

	var pending, recovery, history []m.ProposalItem
	for _, item := range items {
		switch {
		case operator.IsUnknownOutcome(item.Status):
			recovery = append(recovery, item)
		case item.Status == "pending_review":
			pending = append(pending, item)
		default:
			history = append(history, item)
		}
	}

	return ReviewsSnapshot{
		TargetID: ShowcaseTargetCompanion,
		RawList:  listRes,
		Items:    items,
		Pending:  pending,
		Recovery: recovery,
		History:  history,
	}, nil
}

// --- Streamlined 3 Outcome-Driven Tutorials ---

// TutorialID identifies one of the 3 streamlined outcome-driven showcase tutorials.
type TutorialID string

const (
	// TutorialExplainConnection is Tutorial 1: Explain a network connection.
	TutorialExplainConnection TutorialID = "explain_connection"
	// TutorialInvestigateAutomation is Tutorial 2: Investigate automation.
	TutorialInvestigateAutomation TutorialID = "investigate_automation"
	// TutorialGraduateAutomation is Tutorial 3: Graduate a personal automation.
	TutorialGraduateAutomation TutorialID = "graduate_automation"
)

// TutorialStep captures one verifiable outcome step within a showcase tutorial.
type TutorialStep struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	Summary   string `json:"summary"`
	Completed bool   `json:"completed"`
	Detail    string `json:"detail,omitempty"`
}

// TutorialDefinition describes one of the 3 streamlined showcase tutorials.
type TutorialDefinition struct {
	ID      TutorialID     `json:"id"`
	Title   string         `json:"title"`
	Outcome string         `json:"outcome"`
	Steps   []TutorialStep `json:"steps"`
}

// TutorialEvidence carries observed showcase records inspected by the operator.
type TutorialEvidence struct {
	Provenance           m.Provenance
	InspectedWhy         *m.AdmissionExplain
	InspectedDirectories []ndxip.DirectoryReport
	InspectedRelays      []ndxip.RelayReport
	InspectedServer      *m.SentinelInstance
	InspectedKits        []catalog.KitDoc
	InspectedExecution   *control.ExecutionDoc
	InspectedLogs        []control.LogEntry
	InspectedOpsBaseKit  *m.OpsBaseKit
	InspectedPreflight   *m.GraduationPreflight
	InspectedProposal    *m.ProposalItem
	FlaggedCandidate     *m.MigrationCandidate
}

// TutorialEvaluation summarizes step-by-step evaluation of one showcase tutorial.
type TutorialEvaluation struct {
	TutorialID TutorialID     `json:"tutorial_id"`
	Title      string         `json:"title"`
	Provenance m.Provenance   `json:"provenance"`
	Banner     string         `json:"banner"`
	Steps      []TutorialStep `json:"steps"`
	Completed  bool           `json:"completed"`
}

// ShowcaseTutorials returns the definitions of the 3 streamlined outcome-driven tutorials.
func ShowcaseTutorials() []TutorialDefinition {
	return []TutorialDefinition{
		{
			ID:      TutorialExplainConnection,
			Title:   "Explain a network connection",
			Outcome: "Discover the missing Finance Automation -> Acme CRM grant, inspect :why, and distinguish network policy from infrastructure availability.",
			Steps: []TutorialStep{
				{ID: "discover_missing_grant", Title: "Discover missing Finance Server -> CRM grant", Summary: "Inspect Finance Automation -> Acme CRM (https) and observe Denied."},
				{ID: "inspect_why", Title: "Inspect :why admission evidence", Summary: "Review all 6 structured admission checks and plain-English reason."},
				{ID: "distinguish_policy_availability", Title: "Distinguish policy from availability", Summary: "Confirm peers, DNS, and reachable directories/relays are up while ServiceGrant is absent."},
			},
		},
		{
			ID:      TutorialInvestigateAutomation,
			Title:   "Investigate automation",
			Outcome: "Find the failed invoice reconciliation run on Finance Automation Server and inspect its capabilities, kits (including load_error), execution, and JSON log snapshot.",
			Steps: []TutorialStep{
				{ID: "find_failed_execution", Title: "Find failed invoice reconciliation", Summary: "Locate the failed reconcile_invoices execution on Finance Automation."},
				{ID: "inspect_capabilities", Title: "Inspect dotted Server capabilities", Summary: "Verify Finance Automation Control v2 flat dotted capabilities."},
				{ID: "inspect_kits", Title: "Inspect kit catalog and load_error row", Summary: "Confirm finance.invoice_reconcile and the preserved load_error kit row."},
				{ID: "inspect_logs", Title: "Inspect JSON log snapshot", Summary: "Read structured JSON log lines explaining OUTBOUND.DENIED."},
			},
		},
		{
			ID:      TutorialGraduateAutomation,
			Title:   "Graduate a personal automation",
			Outcome: "Advance agent.invoice_sync from Stage-1 Pulse through nomination, owner acknowledgment, Ops-Base Git publication, preflight, Companion P23 review, and separate Server deployment to Stage 3 Graduated.",
			Steps: []TutorialStep{
				{ID: "discover_stage1", Title: "Discover Stage-1 agent.invoice_sync", Summary: "Observe opted-in Pulse telemetry (47 runs, 12 active days, 14 revision-matched tests)."},
				{ID: "inspect_axes", Title: "Inspect Demand, Readiness, and Risk", Summary: "Review independent Demand/Readiness/Risk axes with revision-bound tests."},
				{ID: "flag_migration", Title: "Flag for Server migration", Summary: "Create a revision-bound migration candidate nomination for Finance Automation."},
				{ID: "owner_acknowledges", Title: "Owner acknowledges nomination", Summary: "Record workstation owner acknowledgment before Ops-Base publication/deployment."},
				{ID: "published_opsbase", Title: "Published to Ops-Base", Summary: "Publish the nomination and kit into Stage-2 Corporate Ops-Base Git."},
				{ID: "preflight_missing_grant", Title: "Preflight discovers missing ndx-ip grant", Summary: "Run read-only destination + :why preflight and observe missing ndxip_grant without policy mutation."},
				{ID: "review_companion_proposal", Title: "Review multi-file Companion P23 proposal", Summary: "Approve fl/invoice_sync.lua + test/invoice_sync.yaml without auto-deploying or mutating grants."},
				{ID: "separate_deployment_graduated", Title: "Separate simulated deployment advances to Stage 3 Graduated", Summary: "Confirm Stage 3 Deployed / Graduated only after owner acknowledgment and separate Server deployment."},
			},
		},
	}
}

// EvaluateShowcaseTutorial evaluates one of the 3 streamlined tutorials against the
// Showcase's SourceDemo provenance, live decoded state, and supplied evidence.
// Cross-source (e.g., SourceLive) provenance fails closed.
func EvaluateShowcaseTutorial(s *Showcase, id TutorialID, ev TutorialEvidence) (TutorialEvaluation, error) {
	if s == nil {
		return TutorialEvaluation{}, errors.New("demo showcase: nil showcase")
	}
	if err := s.ValidateProvenance(ev.Provenance); err != nil {
		return TutorialEvaluation{}, err
	}

	snapObs, err := s.Snapshot()
	if err != nil {
		return TutorialEvaluation{}, err
	}
	snap := snapObs.Value

	var def *TutorialDefinition
	for _, d := range ShowcaseTutorials() {
		if d.ID == id {
			dCopy := d
			def = &dCopy
			break
		}
	}
	if def == nil {
		return TutorialEvaluation{}, fmt.Errorf("%w: %s", ErrUnknownTutorial, id)
	}

	eval := TutorialEvaluation{
		TutorialID: def.ID,
		Title:      def.Title,
		Provenance: snapObs.Provenance,
		Banner:     snapObs.Banner,
		Steps:      slices.Clone(def.Steps),
	}

	switch id {
	case TutorialExplainConnection:
		evaluateTutorial1(&eval, ev)
	case TutorialInvestigateAutomation:
		evaluateTutorial2(&eval, ev)
	case TutorialGraduateAutomation:
		evaluateTutorial3(&eval, snap, ev)
	}

	eval.Completed = len(eval.Steps) > 0
	for _, st := range eval.Steps {
		if !st.Completed {
			eval.Completed = false
			break
		}
	}
	return eval, nil
}

func checkPassed(a *m.AdmissionExplain, name string) (found bool, passed bool) {
	if a == nil {
		return false, false
	}
	for _, c := range a.Checks {
		if c.Name == name {
			return true, c.Passed
		}
	}
	return false, false
}

func evaluateTutorial1(eval *TutorialEvaluation, ev TutorialEvidence) {
	why := ev.InspectedWhy
	hasGrant, grantOK := checkPassed(why, "ServiceGrant")
	hasPeer, peerOK := checkPassed(why, "PeerPresence")
	hasDNS, dnsOK := checkPassed(why, "DNSDiscovery")
	hasFresh, freshOK := checkPassed(why, "SnapshotFreshness")

	// Step 1: Discover missing Finance Server -> CRM grant.
	if why != nil && !why.Allowed && why.Verdict == "Denied" && hasGrant && !grantOK {
		eval.Steps[0].Completed = true
		eval.Steps[0].Detail = "Finance Automation -> Acme CRM (https) is Denied due to missing ServiceGrant."
	}

	// Step 2: Inspect :why structured evidence and plain-English reason.
	if why != nil && len(why.Checks) == 6 && strings.TrimSpace(why.Reason) != "" {
		eval.Steps[1].Completed = true
		eval.Steps[1].Detail = why.Reason
	}

	// Step 3: Distinguish policy from availability (peers/DNS/freshness OK, 200+403 dirs, serving+draining relays).
	hasAuthorizedDir := false
	hasForbiddenDir := false
	for _, d := range ev.InspectedDirectories {
		if d.Reachable && d.Authorized && d.StatusCode == 200 {
			hasAuthorizedDir = true
		}
		if d.Reachable && !d.Authorized && d.StatusCode == 403 {
			hasForbiddenDir = true
		}
	}
	hasServingRelay := false
	for _, r := range ev.InspectedRelays {
		if r.Reachable && r.Authorized && !r.Draining {
			hasServingRelay = true
		}
	}
	if hasPeer && peerOK && hasDNS && dnsOK && hasFresh && freshOK && hasGrant && !grantOK &&
		hasAuthorizedDir && hasForbiddenDir && hasServingRelay {
		eval.Steps[2].Completed = true
		eval.Steps[2].Detail = "Infrastructure is reachable (200 dirs, serving relay, peer + DNS present); access is blocked by missing ServiceGrant policy."
	}
}

func evaluateTutorial2(eval *TutorialEvaluation, ev TutorialEvidence) {
	// Step 1: Find failed invoice reconciliation execution on Finance Automation.
	if ev.InspectedExecution != nil &&
		ev.InspectedExecution.ExecutionID != "" &&
		ev.InspectedExecution.Kit == "finance.invoice_reconcile" &&
		ev.InspectedExecution.Flow == "reconcile_invoices" &&
		ev.InspectedExecution.Status == "failed" {
		eval.Steps[0].Completed = true
		eval.Steps[0].Detail = fmt.Sprintf("Execution %s failed (%s).", ev.InspectedExecution.ExecutionID, ev.InspectedExecution.ErrorCode)
	}

	// Step 2: Inspect Finance Automation Server dotted capabilities.
	if ev.InspectedServer != nil &&
		ev.InspectedServer.TargetID == ShowcaseTargetFinanceServer &&
		ev.InspectedServer.Edition == "server" &&
		ev.InspectedServer.Capabilities["execution.history.durable"] &&
		ev.InspectedServer.Capabilities["triggers.dynamic"] &&
		ev.InspectedServer.Capabilities["outbound.http"] &&
		ev.InspectedServer.Capabilities["outbound.secrets"] {
		eval.Steps[1].Completed = true
		eval.Steps[1].Detail = "Finance Automation advertises Control v2 dotted Server capabilities."
	}

	// Step 3: Inspect kits including finance.invoice_reconcile and load_error row.
	hasReconcile := false
	hasLoadErr := false
	for _, k := range ev.InspectedKits {
		if k.FullName() == "finance.invoice_reconcile" && k.IsEnabled() {
			hasReconcile = true
		}
		if k.LoadError != "" && k.DirName != "" {
			hasLoadErr = true
		}
	}
	if hasReconcile && hasLoadErr {
		eval.Steps[2].Completed = true
		eval.Steps[2].Detail = "Verified loaded finance.invoice_reconcile kit alongside preserved load_error row."
	}

	// Step 4: Inspect JSON log snapshot explaining OUTBOUND.DENIED.
	hasErrorLog := false
	for _, line := range ev.InspectedLogs {
		if strings.EqualFold(line.Level, "ERROR") && strings.Contains(line.Message, "OUTBOUND.DENIED") {
			hasErrorLog = true
			break
		}
	}
	if len(ev.InspectedLogs) > 0 && hasErrorLog {
		eval.Steps[3].Completed = true
		eval.Steps[3].Detail = "Inspected structured JSON log snapshot identifying OUTBOUND.DENIED."
	}
}

func evaluateTutorial3(eval *TutorialEvaluation, snap ShowcaseSnapshot, ev TutorialEvidence) {
	kit := ev.InspectedOpsBaseKit
	var currentKit *m.OpsBaseKit
	for i := range snap.OpsBase.Kits {
		if snap.OpsBase.Kits[i].ID == ShowcaseKitInvoiceSync {
			currentKit = &snap.OpsBase.Kits[i]
			break
		}
	}
	if kit == nil {
		kit = currentKit
	}

	// Step 1: Discover Stage-1 agent.invoice_sync via Pulse (47 runs, 12 active days, 14 revision-matched tests).
	if kit != nil && kit.ID == ShowcaseKitInvoiceSync && kit.Pulse != nil &&
		kit.Pulse.Schema == pulse.SchemaKitPulseV1 &&
		kit.Pulse.Runs == 47 && kit.Pulse.ActiveDays == 12 &&
		kit.Pulse.TestCount == 14 && kit.Pulse.TestedRevision == kit.Pulse.Revision {
		eval.Steps[0].Completed = true
		eval.Steps[0].Detail = "Observed Stage-1 Pulse telemetry (47 runs, 12 active days, 14 revision-matched tests)."
	}

	// Step 2: Inspect Demand, Readiness, and Risk independently.
	if kit != nil && kit.Demand == m.DemandHigh && kit.TestsMatchRevision && kit.Risk == m.RiskHigh {
		eval.Steps[1].Completed = true
		eval.Steps[1].Detail = fmt.Sprintf("Demand=%s Readiness=%s Risk=%s (TestsMatchRevision=true).", kit.Demand, kit.Readiness, kit.Risk)
	}

	// Step 3: Flag for migration.
	if ev.FlaggedCandidate != nil &&
		ev.FlaggedCandidate.KitID == ShowcaseKitInvoiceSync &&
		ev.FlaggedCandidate.Revision == showcaseInvoiceSyncRev {
		eval.Steps[2].Completed = true
		eval.Steps[2].Detail = fmt.Sprintf("Flagged %s (%s) for %s.", ev.FlaggedCandidate.ID, ev.FlaggedCandidate.KitID, ev.FlaggedCandidate.DestinationTarget)
	}

	// Step 4: Owner acknowledges nomination.
	if snap.State.OwnerAcknowledged {
		eval.Steps[3].Completed = true
		eval.Steps[3].Detail = "Workstation owner acknowledged migration nomination."
	}

	// Step 5: Published to Ops-Base (requires NominationPublished + OwnerAcknowledged).
	if snap.State.NominationPublished && snap.State.OwnerAcknowledged {
		eval.Steps[4].Completed = true
		eval.Steps[4].Detail = "Published agent.invoice_sync and nomination into Stage-2 Ops-Base Git."
	}

	// Step 6: Preflight discovers missing ndx-ip grant (without mutating network policy).
	if ev.InspectedPreflight != nil && ev.InspectedPreflight.KitID == ShowcaseKitInvoiceSync {
		serverOK := false
		revOK := false
		grantMissing := false
		for _, chk := range ev.InspectedPreflight.Checks {
			switch chk.Name {
			case "destination_server":
				serverOK = chk.Status == "pass"
			case "revision_tests":
				revOK = chk.Status == "pass"
			case "ndxip_grant":
				grantMissing = chk.Status == "missing" || chk.Status == "blocked"
			}
		}
		if serverOK && revOK && grantMissing && !ev.InspectedPreflight.Ready {
			eval.Steps[5].Completed = true
			eval.Steps[5].Detail = "Preflight passed destination checks and surfaced missing Finance Automation -> Acme CRM ndx-ip grant."
		}
	}

	// Step 7: Review multi-file Companion P23 proposal (Approval != Dispatch).
	if snap.State.ProposalApproved && ev.InspectedProposal != nil &&
		ev.InspectedProposal.ProposalID == ShowcaseProposalInvoiceSync &&
		ev.InspectedProposal.Status == "approved" &&
		ev.InspectedProposal.ExecutionID == "" &&
		hasProposalFiles(ev.InspectedProposal, "fl/invoice_sync.lua", "test/invoice_sync.yaml") {
		eval.Steps[6].Completed = true
		eval.Steps[6].Detail = "Approved multi-file Companion P23 proposal (ExecutionID empty; Approval != Dispatch)."
	}

	// Step 8: Separate simulated deployment advances to Stage 3 Graduated.
	// Strictly requires OwnerAcknowledged AND KitDeployed AND StageDeployed/MigrationGraduated.
	if snap.State.OwnerAcknowledged && snap.State.KitDeployed && snap.State.NominationPublished &&
		currentKit != nil && currentKit.Stage == m.StageDeployed &&
		currentKit.Candidate != nil && currentKit.Candidate.State == m.MigrationGraduated {
		eval.Steps[7].Completed = true
		eval.Steps[7].Detail = "Separate Server deployment graduated agent.invoice_sync to Stage 3 (Deployed on Finance Automation)."
	}
}

func hasProposalFiles(item *m.ProposalItem, wantPaths ...string) bool {
	if item == nil {
		return false
	}
	found := make(map[string]bool, len(item.Files))
	for _, f := range item.Files {
		found[f.Path] = true
	}
	for _, p := range wantPaths {
		if !found[p] {
			return false
		}
	}
	return true
}

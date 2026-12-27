package demo_test

import (
	"errors"
	"go/parser"
	"go/token"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
	"github.com/ndx-au/ndx-dash/internal/pulse"
	w "github.com/ndx-au/ndx-ip/core/wire"
)

func checkShowcaseObs[T any](t *testing.T, o m.Observation[T], want m.Provenance) T {
	t.Helper()
	if o.Provenance != want || o.Provenance.SourceKind != m.SourceDemo || o.Banner != m.DemoBanner || o.ObservedAt.IsZero() {
		t.Fatalf("invalid demo observation metadata: %+v", o)
	}
	if o.Freshness != m.Fresh {
		t.Fatalf("expected Fresh observation, got %v", o.Freshness)
	}
	return o.Value
}

func TestShowcaseDecodersAndFourPillars(t *testing.T) {
	bus := events.New(64)
	s := demo.NewShowcase(1, bus)
	src := s.Source()
	if err := bus.SwitchSource(src); err != nil {
		t.Fatalf("SwitchSource: %v", err)
	}

	// Deterministic clock check (no wall-clock drift).
	t0 := s.Now()
	s.Advance(30 * time.Second)
	if s.Now().Sub(t0) != 30*time.Second {
		t.Fatalf("expected deterministic clock advance of 30s, got %v", s.Now().Sub(t0))
	}

	snapObs, err := s.Snapshot()
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	snap := checkShowcaseObs(t, snapObs, src)
	if snap.Organization != demo.ShowcaseOrgName {
		t.Fatalf("expected organization %q, got %q", demo.ShowcaseOrgName, snap.Organization)
	}

	// --- Pillar 1: Mesh ---
	mesh := snap.Mesh
	if len(mesh.Topology.Sites) != 2 || mesh.Topology.Sites[0].Name != "Office HQ" || mesh.Topology.Sites[1].Name != "Sydney Edge" {
		t.Fatalf("unexpected sites: %+v", mesh.Topology.Sites)
	}
	if mesh.Collector.SecurityProfile != ndxip.SecurityProfilePQStrict || mesh.Collector.ProfileCode != w.ProfilePQStrict {
		t.Fatalf("expected PQ_STRICT (Profile 2), got profile=%q code=%d", mesh.Collector.SecurityProfile, mesh.Collector.ProfileCode)
	}
	if mesh.Collector.PeerRuntimeReadiness != ndxip.PeerReadinessUnknown {
		t.Fatalf("expected PeerReadinessUnknown, got %q", mesh.Collector.PeerRuntimeReadiness)
	}
	if len(mesh.Collector.Directories) != 3 {
		t.Fatalf("expected 3 directory reports, got %d", len(mesh.Collector.Directories))
	}
	// Verify syd-dir-01 (200 leader), syd-dir-02 (200 follower), mel-dir-01 (403 unauthorized).
	d0, d1, d2 := mesh.Collector.Directories[0], mesh.Collector.Directories[1], mesh.Collector.Directories[2]
	if !strings.HasPrefix(d0.Endpoint, "syd-dir-01") || d0.StatusCode != 200 || !d0.Authorized || d0.RaftID != 1 || d0.RaftLeader != 1 {
		t.Fatalf("unexpected syd-dir-01 report: %+v", d0)
	}
	if !strings.HasPrefix(d1.Endpoint, "syd-dir-02") || d1.StatusCode != 200 || !d1.Authorized || d1.RaftID != 2 || d1.RaftLeader != 1 {
		t.Fatalf("unexpected syd-dir-02 report: %+v", d1)
	}
	if !strings.HasPrefix(d2.Endpoint, "mel-dir-01") || !d2.Reachable || d2.Authorized || d2.StatusCode != 403 || d2.Generation != 0 || d2.RaftID != 0 {
		t.Fatalf("unexpected mel-dir-01 403 report: %+v", d2)
	}

	// Verify 2 relays: syd-relay-01 Serving, syd-relay-02 controlled by RelayDraining.
	if len(mesh.Relays) != 2 || mesh.Relays[0].Draining || !mesh.Relays[1].Draining {
		t.Fatalf("expected syd-relay-01 serving and syd-relay-02 draining, got %+v", mesh.Relays)
	}
	if len(mesh.DirectoryMetrics.Samples) == 0 || len(mesh.RelayMetrics.Samples) == 0 {
		t.Fatalf("expected parsed Prometheus metrics samples for directory and relay")
	}
	if err := s.SetRelayDraining(src, false); err != nil {
		t.Fatalf("SetRelayDraining(false): %v", err)
	}
	meshAfterRelay, err := s.Mesh()
	if err != nil {
		t.Fatalf("Mesh after relay toggle: %v", err)
	}
	if meshAfterRelay.Value.Relays[1].Draining {
		t.Fatalf("expected syd-relay-02 to be serving after SetRelayDraining(false)")
	}
	if v, ok := meshAfterRelay.Value.RelayMetrics.Value("ndx_relay_draining"); !ok || v != 0 {
		t.Fatalf("expected ndx_relay_draining=0 after toggle, got %v (ok=%v)", v, ok)
	}
	if err := s.SetRelayDraining(src, true); err != nil {
		t.Fatalf("restore RelayDraining: %v", err)
	}

	// Verify Finance -> CRM grant controlled by GrantPresent.
	if why := s.Why(demo.ShowcaseTargetFinanceServer, "crm", "https"); why.Allowed || why.Verdict != "Denied" {
		t.Fatalf("expected Finance -> CRM initially Denied, got %+v", why)
	}
	if why := s.Why(demo.ShowcaseTargetOpsServer, "crm", "https"); !why.Allowed || why.Verdict != "Allowed" {
		t.Fatalf("expected Ops -> CRM Allowed, got %+v", why)
	}

	// --- Pillar 2: Fleet ---
	fleet := snap.Fleet
	if len(fleet.Targets) != 3 {
		t.Fatalf("expected 3 fleet targets, got %d", len(fleet.Targets))
	}
	byTarget := map[string]demo.FleetTargetSnapshot{}
	for _, ft := range fleet.Targets {
		byTarget[ft.Instance.TargetID] = ft
	}

	fin, ok := byTarget[demo.ShowcaseTargetFinanceServer]
	if !ok || fin.Identity.Edition != "server" || fin.Capabilities.APIVersion != "2" || !fin.Capabilities.Has("triggers.dynamic") {
		t.Fatalf("unexpected Finance Automation target: %+v", fin)
	}
	if fin.Instance.LoadErrorCount != 1 {
		t.Fatalf("expected 1 load_error kit row on Finance Automation, got %d", fin.Instance.LoadErrorCount)
	}
	if fin.Executions.NextCursor == 0 || len(fin.Executions.Executions) < 2 || fin.Executions.Executions[0].ExecutionID == "" {
		t.Fatalf("expected paginated executions with execution_id on Finance Automation: %+v", fin.Executions)
	}
	if len(fin.ExecutionLogs["exec-acme-fin-002"]) < 3 {
		t.Fatalf("expected decoded JSON execution logs on Finance Automation: %+v", fin.ExecutionLogs)
	}

	opsTarget, ok := byTarget[demo.ShowcaseTargetOpsServer]
	if !ok || opsTarget.Identity.Edition != "server" {
		t.Fatalf("unexpected Operations Automation target: %+v", opsTarget)
	}
	if opsTarget.Instance.License != nil {
		t.Fatalf("expected nil optional license on Operations Automation, got %+v", opsTarget.Instance.License)
	}
	if len(opsTarget.Kits) == 0 || len(opsTarget.Flows) == 0 || len(opsTarget.Executions.Executions) == 0 {
		t.Fatalf("nil optional license must not hide Operations Automation kits/flows/executions")
	}

	cmpTarget, ok := byTarget[demo.ShowcaseTargetCompanion]
	if !ok || cmpTarget.Identity.Edition != "companion" || cmpTarget.Capabilities.Has("triggers.dynamic") || !cmpTarget.Capabilities.Has("approval.native_review") {
		t.Fatalf("unexpected My Companion target: %+v", cmpTarget)
	}
	if len(fleet.StaffPulses) < 2 {
		t.Fatalf("expected shared staff pulse inventory, got %d", len(fleet.StaffPulses))
	}

	// --- Pillar 3: Ops-Base ---
	opsBase := snap.OpsBase
	if len(opsBase.Kits) != 3 {
		t.Fatalf("expected 3 Ops-Base kits across stages 1/2/3, got %d", len(opsBase.Kits))
	}
	kitsByID := map[string]m.OpsBaseKit{}
	for _, k := range opsBase.Kits {
		kitsByID[k.ID] = k
	}
	inv := kitsByID[demo.ShowcaseKitInvoiceSync]
	if inv.Stage != m.StagePersonal || inv.Pulse == nil || inv.Pulse.Schema != pulse.SchemaKitPulseV1 ||
		inv.Pulse.Runs != 47 || inv.Pulse.ActiveDays != 12 || inv.Pulse.TestCount != 14 || !inv.TestsMatchRevision ||
		inv.Demand != m.DemandHigh || inv.Risk != m.RiskHigh {
		t.Fatalf("unexpected Stage-1 agent.invoice_sync correlation: %+v", inv)
	}
	crm := kitsByID[demo.ShowcaseKitCRMRefresh]
	if crm.Stage != m.StageShared || crm.Candidate == nil || crm.Candidate.ID != demo.ShowcaseCandidateCRMRefresh {
		t.Fatalf("unexpected Stage-2 agent.crm_refresh correlation: %+v", crm)
	}
	stock := kitsByID[demo.ShowcaseKitStockReport]
	if stock.Stage != m.StageDeployed || len(stock.DeployedTargets) != 1 || stock.DeployedTargets[0] != "Operations Automation" {
		t.Fatalf("unexpected Stage-3 ops.stock_report correlation: %+v", stock)
	}
	if opsBase.Preflight.Ready {
		t.Fatalf("expected initial preflight not ready while Finance -> CRM grant is absent: %+v", opsBase.Preflight)
	}

	// --- Pillar 4: Reviews ---
	reviews := snap.Reviews
	if len(reviews.Items) != 3 || len(reviews.Pending) != 1 || len(reviews.Recovery) != 1 || len(reviews.History) != 1 {
		t.Fatalf("unexpected Reviews buckets: items=%d pending=%d recovery=%d history=%d",
			len(reviews.Items), len(reviews.Pending), len(reviews.Recovery), len(reviews.History))
	}
	pending := reviews.Pending[0]
	if pending.ProposalID != demo.ShowcaseProposalInvoiceSync || len(pending.Files) != 2 ||
		pending.Files[0].Path != "fl/invoice_sync.lua" || pending.Files[1].Path != "test/invoice_sync.yaml" ||
		pending.Authority != operator.AuthorityCompanion {
		t.Fatalf("unexpected multi-file P23 proposal: %+v", pending)
	}
	if reviews.History[0].ProposalID != demo.ShowcaseProposalApprovedAwaitingApply || reviews.History[0].Status != "approved" || reviews.History[0].ExecutionID != "" {
		t.Fatalf("unexpected approved-awaiting-apply proposal: %+v", reviews.History[0])
	}
	if reviews.Recovery[0].ProposalID != demo.ShowcaseProposalUnknownOutcome || !operator.IsUnknownOutcome(reviews.Recovery[0].Status) {
		t.Fatalf("unexpected unknown_outcome recovery item: %+v", reviews.Recovery[0])
	}

	if err := s.ReconcileUnknownOutcome(src, demo.ShowcaseProposalUnknownOutcome); err != nil {
		t.Fatalf("ReconcileUnknownOutcome: %v", err)
	}
	revAfter, err := s.Reviews()
	if err != nil {
		t.Fatalf("Reviews after reconcile: %v", err)
	}
	if len(revAfter.Value.Recovery) != 0 {
		t.Fatalf("expected 0 recovery items after reconciliation, got %+v", revAfter.Value.Recovery)
	}
}

func TestShowcaseTutorial1ExplainConnection(t *testing.T) {
	s := demo.NewShowcase(1, nil)
	src := s.Source()
	meshObs, err := s.Mesh()
	if err != nil {
		t.Fatalf("Mesh: %v", err)
	}
	whyObs := s.Explain(m.Query{From: demo.ShowcaseTargetFinanceServer, To: "crm", Service: "https"})
	why := checkShowcaseObs(t, whyObs, src)

	ev := demo.TutorialEvidence{
		Provenance:           src,
		InspectedWhy:         &why,
		InspectedDirectories: meshObs.Value.Collector.Directories,
		InspectedRelays:      meshObs.Value.Relays,
	}
	eval, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialExplainConnection, ev)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(1): %v", err)
	}
	if !eval.Completed || eval.Banner != m.DemoBanner {
		t.Fatalf("expected Tutorial 1 completed, got %+v", eval)
	}

	// Known-bad control: without 403 directory separation, step 3 must not falsely pass.
	badEv := ev
	badEv.InspectedDirectories = meshObs.Value.Collector.Directories[:2]
	badEval, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialExplainConnection, badEv)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(1 negative): %v", err)
	}
	if badEval.Completed || badEval.Steps[2].Completed {
		t.Fatalf("expected Tutorial 1 step 3 incomplete without 403 directory observation: %+v", badEval)
	}
}

func TestShowcaseTutorial2InvestigateAutomation(t *testing.T) {
	s := demo.NewShowcase(1, nil)
	src := s.Source()
	fleetObs, err := s.Fleet()
	if err != nil {
		t.Fatalf("Fleet: %v", err)
	}
	var fin demo.FleetTargetSnapshot
	for _, ft := range fleetObs.Value.Targets {
		if ft.Instance.TargetID == demo.ShowcaseTargetFinanceServer {
			fin = ft
			break
		}
	}
	var failedExec control.ExecutionDoc
	for _, ex := range fin.Executions.Executions {
		if ex.Status == "failed" {
			failedExec = ex
			break
		}
	}
	ev := demo.TutorialEvidence{
		Provenance:         src,
		InspectedServer:    &fin.Instance,
		InspectedKits:      fin.Kits,
		InspectedExecution: &failedExec,
		InspectedLogs:      fin.ExecutionLogs[failedExec.ExecutionID],
	}
	eval, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialInvestigateAutomation, ev)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(2): %v", err)
	}
	if !eval.Completed {
		t.Fatalf("expected Tutorial 2 completed, got %+v", eval)
	}

	// Known-bad control: filtering out load_error kit rows prevents step 3 completion.
	var loadedOnly []catalog.KitDoc
	for _, k := range fin.Kits {
		if k.LoadError == "" {
			loadedOnly = append(loadedOnly, k)
		}
	}
	badEv := ev
	badEv.InspectedKits = loadedOnly
	badEval, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialInvestigateAutomation, badEv)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(2 negative): %v", err)
	}
	if badEval.Completed || badEval.Steps[2].Completed {
		t.Fatalf("expected Tutorial 2 step 3 incomplete without load_error kit row: %+v", badEval)
	}
}

func TestShowcaseTutorial3GraduatePersonalAutomationAndHumanBoundaries(t *testing.T) {
	s := demo.NewShowcase(1, nil)
	src := s.Source()

	// Step 1-2: Discover Stage-1 agent.invoice_sync and inspect Demand/Readiness/Risk.
	opsObs, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase initial: %v", err)
	}
	var stage1Kit m.OpsBaseKit
	for _, k := range opsObs.Value.Kits {
		if k.ID == demo.ShowcaseKitInvoiceSync {
			stage1Kit = k
			break
		}
	}
	if stage1Kit.Stage != m.StagePersonal {
		t.Fatalf("expected Stage-1 personal initially, got %s", stage1Kit.Stage)
	}

	// Step 3: Flag for migration (local draft only).
	draftObs, err := s.FlagForMigration(src, demo.ShowcaseKitInvoiceSync, demo.ShowcaseTargetFinanceServer, "")
	if err != nil {
		t.Fatalf("FlagForMigration: %v", err)
	}
	draft := checkShowcaseObs(t, draftObs, src)
	if !draft.DraftOnly || draft.State != m.MigrationDraft {
		t.Fatalf("expected local draft candidate, got %+v", draft)
	}

	// Known-bad control: deploying before owner acknowledgment must fail closed.
	if err := s.SimulateServerDeployment(src, demo.ShowcaseKitInvoiceSync, demo.ShowcaseTargetFinanceServer); !errors.Is(err, demo.ErrOwnerAckRequired) {
		t.Fatalf("expected ErrOwnerAckRequired before owner ack, got %v", err)
	}

	// Step 4: Owner acknowledges nomination.
	if err := s.AcknowledgeNomination(src, draft.ID); err != nil {
		t.Fatalf("AcknowledgeNomination: %v", err)
	}

	// Step 5: Publish to Ops-Base (Stage 2 Shared, still NOT deployed!).
	pubObs, err := s.PublishNomination(src, draft.ID)
	if err != nil {
		t.Fatalf("PublishNomination: %v", err)
	}
	pub := checkShowcaseObs(t, pubObs, src)
	if pub.DraftOnly || pub.State != m.MigrationNominated {
		t.Fatalf("expected published nominated candidate, got %+v", pub)
	}

	// Step 6: Preflight discovers missing ndx-ip grant without mutating network policy.
	opsStage2, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase stage 2: %v", err)
	}
	preflightMissing := opsStage2.Value.Preflight
	if preflightMissing.Ready {
		t.Fatalf("expected preflight not ready while Finance -> CRM grant is absent: %+v", preflightMissing)
	}
	var stage2Kit m.OpsBaseKit
	for _, k := range opsStage2.Value.Kits {
		if k.ID == demo.ShowcaseKitInvoiceSync {
			stage2Kit = k
			break
		}
	}
	if stage2Kit.Stage != m.StageShared || stage2Kit.Readiness != m.ReadinessReady {
		t.Fatalf("expected Stage-2 Shared + ReadinessReady after owner ack & publication, got %+v", stage2Kit)
	}

	// Step 7: Review and approve multi-file Companion P23 proposal.
	revObs, err := s.Reviews()
	if err != nil {
		t.Fatalf("Reviews before approval: %v", err)
	}
	pending := revObs.Value.Pending[0]
	approvedObs, err := s.ApproveProposal(src, pending.ProposalID, pending.IntentDigest, "approved in Tutorial 3")
	if err != nil {
		t.Fatalf("ApproveProposal: %v", err)
	}
	approved := checkShowcaseObs(t, approvedObs, src)
	if approved.Status != "approved" || approved.ExecutionID != "" {
		t.Fatalf("approval must record approved status with empty ExecutionID (Approval != Dispatch): %+v", approved)
	}

	// STRICT HUMAN-BOUNDARY INVARIANTS after approving Companion proposal:
	stAfterApprove := s.State()
	if stAfterApprove.KitDeployed {
		t.Fatalf("HUMAN BOUNDARY VIOLATION: approving Companion proposal auto-set KitDeployed=true")
	}
	if stAfterApprove.GrantPresent {
		t.Fatalf("HUMAN BOUNDARY VIOLATION: approving Companion proposal auto-resolved GrantPresent=true")
	}

	evBeforeDeploy := demo.TutorialEvidence{
		Provenance:          src,
		InspectedOpsBaseKit: &stage1Kit,
		FlaggedCandidate:    &draft,
		InspectedPreflight:  &preflightMissing,
		InspectedProposal:   &approved,
	}
	evalBeforeDeploy, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialGraduateAutomation, evBeforeDeploy)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(3 before deploy): %v", err)
	}
	if evalBeforeDeploy.Completed || evalBeforeDeploy.Steps[7].Completed {
		t.Fatalf("Tutorial 3 must NOT reach Stage 3 Graduated before separate simulated deployment: %+v", evalBeforeDeploy)
	}
	for i := 0; i < 7; i++ {
		if !evalBeforeDeploy.Steps[i].Completed {
			t.Fatalf("expected Tutorial 3 step %d (%s) complete prior to deployment: %+v", i, evalBeforeDeploy.Steps[i].ID, evalBeforeDeploy.Steps[i])
		}
	}

	// Step 8: Separate simulated server deployment advances to Stage 3 Graduated.
	if err := s.SimulateServerDeployment(src, demo.ShowcaseKitInvoiceSync, demo.ShowcaseTargetFinanceServer); err != nil {
		t.Fatalf("SimulateServerDeployment: %v", err)
	}
	opsStage3, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase stage 3: %v", err)
	}
	var stage3Kit m.OpsBaseKit
	for _, k := range opsStage3.Value.Kits {
		if k.ID == demo.ShowcaseKitInvoiceSync {
			stage3Kit = k
			break
		}
	}
	if stage3Kit.Stage != m.StageDeployed || stage3Kit.Candidate == nil || stage3Kit.Candidate.State != m.MigrationGraduated {
		t.Fatalf("expected Stage 3 Deployed + Graduated after separate deployment, got %+v", stage3Kit)
	}

	evalDone, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialGraduateAutomation, evBeforeDeploy)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(3 done): %v", err)
	}
	if !evalDone.Completed {
		t.Fatalf("expected Tutorial 3 completed after separate deployment, got %+v", evalDone)
	}

	// Human-boundary control 1: removing OwnerAcknowledged prevents Stage 3 Graduated.
	if err := s.SetState(src, func(st *demo.ScenarioState) { st.OwnerAcknowledged = false }); err != nil {
		t.Fatalf("clear OwnerAcknowledged: %v", err)
	}
	opsNoAck, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase without OwnerAcknowledged: %v", err)
	}
	for _, k := range opsNoAck.Value.Kits {
		if k.ID == demo.ShowcaseKitInvoiceSync {
			if k.Stage == m.StageDeployed || (k.Candidate != nil && k.Candidate.State == m.MigrationGraduated) {
				t.Fatalf("removing OwnerAcknowledged must prevent Stage 3 Graduated, got %+v", k)
			}
		}
	}
	evalNoAck, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialGraduateAutomation, evBeforeDeploy)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(3 no ack): %v", err)
	}
	if evalNoAck.Completed || evalNoAck.Steps[7].Completed {
		t.Fatalf("Tutorial 3 must not stay Graduated when OwnerAcknowledged is false: %+v", evalNoAck)
	}

	// Human-boundary control 2: restoring OwnerAcknowledged and removing KitDeployed prevents Stage 3 Graduated.
	if err := s.SetState(src, func(st *demo.ScenarioState) {
		st.OwnerAcknowledged = true
		st.KitDeployed = false
	}); err != nil {
		t.Fatalf("restore OwnerAcknowledged, clear KitDeployed: %v", err)
	}
	opsNoDeploy, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase without KitDeployed: %v", err)
	}
	for _, k := range opsNoDeploy.Value.Kits {
		if k.ID == demo.ShowcaseKitInvoiceSync {
			if k.Stage == m.StageDeployed || (k.Candidate != nil && k.Candidate.State == m.MigrationGraduated) {
				t.Fatalf("removing KitDeployed must prevent Stage 3 Graduated, got %+v", k)
			}
		}
	}
	evalNoDeploy, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialGraduateAutomation, evBeforeDeploy)
	if err != nil {
		t.Fatalf("EvaluateShowcaseTutorial(3 no deploy): %v", err)
	}
	if evalNoDeploy.Completed || evalNoDeploy.Steps[7].Completed {
		t.Fatalf("Tutorial 3 must not stay Graduated when KitDeployed is false: %+v", evalNoDeploy)
	}

	// Separate grant provisioning turns preflight green.
	if err := s.SetGrantPresent(src, true); err != nil {
		t.Fatalf("SetGrantPresent(true): %v", err)
	}
	opsWithGrant, err := s.OpsBase()
	if err != nil {
		t.Fatalf("OpsBase with grant: %v", err)
	}
	if !opsWithGrant.Value.Preflight.Ready {
		t.Fatalf("expected preflight Ready after separate grant provisioning, got %+v", opsWithGrant.Value.Preflight)
	}
}

func TestShowcaseCrossSourceAndZeroIOControls(t *testing.T) {
	// Verify zero filesystem writes or credential touches under isolated HOME/XDG_CONFIG_HOME.
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, name := range []string{"pin.json", "profile.json"} {
		if err := os.WriteFile(name, []byte("untouched-live-credential"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	s := demo.NewShowcase(1, nil)
	src := s.Source()
	liveProv := m.Provenance{
		SourceKind: m.SourceLive,
		ProfileID:  src.ProfileID,
		InstanceID: src.InstanceID,
		Generation: src.Generation,
	}
	offlineProv := m.Provenance{
		SourceKind: m.SourceOffline,
		ProfileID:  src.ProfileID,
		InstanceID: src.InstanceID,
		Generation: src.Generation,
	}

	revObs, err := s.Reviews()
	if err != nil {
		t.Fatalf("Reviews: %v", err)
	}
	pending := revObs.Value.Pending[0]

	// Known-bad controls: SourceLive and SourceOffline mutations/approvals MUST fail closed.
	for _, badProv := range []m.Provenance{liveProv, offlineProv} {
		if _, err := s.ApproveProposal(badProv, pending.ProposalID, pending.IntentDigest, "cross-source"); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("ApproveProposal(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if _, err := s.FlagForMigration(badProv, demo.ShowcaseKitInvoiceSync, demo.ShowcaseTargetFinanceServer, "x"); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("FlagForMigration(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if err := s.AcknowledgeNomination(badProv, demo.ShowcaseCandidateInvoiceSync); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("AcknowledgeNomination(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if _, err := s.PublishNomination(badProv, demo.ShowcaseCandidateInvoiceSync); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("PublishNomination(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if err := s.SimulateServerDeployment(badProv, demo.ShowcaseKitInvoiceSync, demo.ShowcaseTargetFinanceServer); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("SimulateServerDeployment(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if err := s.SetGrantPresent(badProv, true); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("SetGrantPresent(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if err := s.SetRelayDraining(badProv, false); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("SetRelayDraining(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if err := s.ReconcileUnknownOutcome(badProv, demo.ShowcaseProposalUnknownOutcome); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("ReconcileUnknownOutcome(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
		if _, err := demo.EvaluateShowcaseTutorial(s, demo.TutorialExplainConnection, demo.TutorialEvidence{Provenance: badProv}); !errors.Is(err, demo.ErrCrossSourceMutation) {
			t.Fatalf("EvaluateShowcaseTutorial(%v): expected ErrCrossSourceMutation, got %v", badProv.SourceKind, err)
		}
	}

	// Verify state was completely untouched by rejected cross-source attempts.
	if got := s.State(); got != demo.DefaultScenarioState() {
		t.Fatalf("rejected cross-source calls mutated ScenarioState: got %+v want %+v", got, demo.DefaultScenarioState())
	}

	// Verify zero live credential or workspace file mutation.
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("unexpected filesystem mutation in temp dir: entries=%d err=%v", len(entries), err)
	}
	for _, name := range []string{"pin.json", "profile.json"} {
		data, err := os.ReadFile(name)
		if err != nil || string(data) != "untouched-live-credential" {
			t.Fatalf("credential file %s changed: data=%q err=%v", name, string(data), err)
		}
	}
}

func TestShowcaseZeroNetworkAndZeroSQLiteImports(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "showcase.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("ParseFile(showcase.go): %v", err)
	}
	bannedPrefixes := []string{
		"net",
		"os",
		"syscall",
		"database/",
		"io/fs",
		"path/filepath",
		"github.com/ndx-au/ndx-dash/internal/profiles",
		"github.com/ndx-au/ndx-dash/internal/privatefile",
	}
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		for _, ban := range bannedPrefixes {
			if path == ban || strings.HasPrefix(path, ban+"/") || strings.HasPrefix(path, ban) && strings.HasSuffix(ban, "/") {
				t.Fatalf("showcase.go imported forbidden I/O or credential package %q", path)
			}
		}
	}
}

func TestShowcaseConcurrencyRace(t *testing.T) {
	s := demo.NewShowcase(1, events.New(128))
	src := s.Source()
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if _, err := s.Snapshot(); err != nil {
					t.Errorf("worker %d Snapshot: %v", id, err)
					return
				}
				_ = s.Why(demo.ShowcaseTargetFinanceServer, "crm", "https")
				if id%2 == 0 {
					_ = s.SetRelayDraining(src, j%2 == 0)
					_ = s.SetGrantPresent(src, j%3 == 0)
				}
			}
		}(i)
	}
	wg.Wait()
}

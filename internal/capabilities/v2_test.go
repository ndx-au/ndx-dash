package capabilities

import (
	"context"
	"strings"
	"testing"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

func TestAllCapKeysUniqueAndComplete(t *testing.T) {
	keys := AllCapKeys()
	if len(keys) != 17 {
		t.Fatalf("AllCapKeys() len = %d, want 17", len(keys))
	}
	seen := make(map[CapKey]bool, len(keys))
	for _, k := range keys {
		if k == "" {
			t.Fatal("empty CapKey")
		}
		if seen[k] {
			t.Fatalf("duplicate CapKey %q", k)
		}
		seen[k] = true
	}
}

func TestEvaluateGatesAndExplanations(t *testing.T) {
	provider := map[CapKey]bool{
		CapSentinelCatalogRead:      true,
		CapSentinelExecutionHistory: true,
		CapSentinelLicenseRead:      true,
		CapProposalDecide:           true,
		CapMigrationNominate:        true,
		CapNetworkNodeMetrics:       false,
	}
	upstream := map[CapKey]bool{
		CapSentinelCatalogRead:      true,
		CapSentinelExecutionHistory: true,
		CapSentinelLicenseRead:      false, // server omits/disables optional license
		CapProposalDecide:           true,
		CapMigrationNominate:        true,
		CapNetworkNodeMetrics:       true,
	}
	transport := map[CapKey]bool{
		CapSentinelCatalogRead:      true,
		CapSentinelExecutionHistory: true,
		CapSentinelLicenseRead:      true,
		CapProposalDecide:           false, // remote BFF cannot decide local companion proposal
		CapMigrationNominate:        true,
		CapNetworkNodeMetrics:       true,
	}
	principal := map[CapKey]bool{
		CapSentinelCatalogRead:      true,
		CapSentinelExecutionHistory: false, // principal lacks history scope
		CapSentinelLicenseRead:      true,
		CapProposalDecide:           true,
		CapMigrationNominate:        true,
		CapNetworkNodeMetrics:       true,
	}
	policy := map[CapKey]bool{
		CapSentinelCatalogRead:      true,
		CapSentinelExecutionHistory: true,
		CapSentinelLicenseRead:      true,
		CapProposalDecide:           true,
		CapMigrationNominate:        false, // disabled in local profile policy
		CapNetworkNodeMetrics:       true,
	}

	got := Evaluate(provider, upstream, transport, principal, policy)

	cases := []struct {
		key       CapKey
		wantState CapState
		wantSub   string
	}{
		{CapSentinelCatalogRead, CapSupported, "supported"},
		{CapNetworkNodeMetrics, CapUnsupported, "provider"},
		{CapSentinelLicenseRead, CapUnsupported, "upstream"},
		{CapProposalDecide, CapInaccessible, "transport"},
		{CapSentinelExecutionHistory, CapInaccessible, "principal"},
		{CapMigrationNominate, CapInaccessible, "policy"},
		{CapOpsBaseCatalogRead, CapUnknown, "not been evaluated"},
	}
	for _, tc := range cases {
		st := got.Explain(tc.key)
		if st.Key != tc.key {
			t.Errorf("Explain(%q).Key = %q", tc.key, st.Key)
		}
		if st.State != tc.wantState {
			t.Errorf("Explain(%q).State = %q, want %q (reason: %q)", tc.key, st.State, tc.wantState, st.Reason)
		}
		if !strings.Contains(strings.ToLower(st.Reason), tc.wantSub) {
			t.Errorf("Explain(%q).Reason = %q, want substring %q", tc.key, st.Reason, tc.wantSub)
		}
	}
	if !got.Supported(CapSentinelCatalogRead) {
		t.Fatal("expected CapSentinelCatalogRead to be supported")
	}
	if got.Supported(CapProposalDecide) {
		t.Fatal("expected CapProposalDecide to not be supported")
	}
	if len(got.Keys()) != 6 {
		t.Fatalf("Keys() len = %d, want 6", len(got.Keys()))
	}
}

func TestEvaluateUnknownLayersAndFailClosedPrecedence(t *testing.T) {
	provider := map[CapKey]bool{
		CapSentinelCatalogRead: true,
		CapProposalDecide:      true,
		CapNetworkNodeMetrics:  false,
	}
	policy := map[CapKey]bool{
		CapSentinelCatalogRead: true,
		CapProposalDecide:      false,
		CapNetworkNodeMetrics:  true,
	}

	// Upstream, transport, principal have not been observed yet (nil).
	got := Evaluate(provider, nil, nil, nil, policy)

	if st := got.Explain(CapSentinelCatalogRead); st.State != CapUnknown || !strings.Contains(st.Reason, "upstream") {
		t.Fatalf("expected CapUnknown naming upstream, got %+v", st)
	}
	// Known policy denial must take precedence over unknown upstream.
	if st := got.Explain(CapProposalDecide); st.State != CapInaccessible {
		t.Fatalf("expected known policy denial to win as CapInaccessible, got %+v", st)
	}
	// Known provider lack of support must take precedence over unknown upstream.
	if st := got.Explain(CapNetworkNodeMetrics); st.State != CapUnsupported {
		t.Fatalf("expected known provider unsupported to win as CapUnsupported, got %+v", st)
	}

	var nilMap NegotiatedMap
	if st := nilMap.Explain(CapNetworkTopologyRead); st.State != CapUnknown {
		t.Fatalf("nil NegotiatedMap.Explain should return CapUnknown, got %+v", st)
	}
}

type stubProvider struct{}

func (stubProvider) Topology() m.Observation[m.Topology] { return m.Observation[m.Topology]{} }
func (stubProvider) License() m.Observation[m.LicenseStatus] {
	return m.Observation[m.LicenseStatus]{}
}
func (stubProvider) ListKits(context.Context, PageRequest) (m.Observation[m.Page[m.CatalogKit]], error) {
	return m.Observation[m.Page[m.CatalogKit]]{}, nil
}
func (stubProvider) ListFlows(context.Context, string, PageRequest) (m.Observation[m.Page[m.CatalogFlow]], error) {
	return m.Observation[m.Page[m.CatalogFlow]]{}, nil
}
func (stubProvider) ListExecutions(context.Context, ExecutionFilter) (m.Observation[m.Page[m.ExecutionRecord]], error) {
	return m.Observation[m.Page[m.ExecutionRecord]]{}, nil
}
func (stubProvider) GetExecution(context.Context, string) (m.Observation[m.ExecutionRecord], error) {
	return m.Observation[m.ExecutionRecord]{}, nil
}
func (stubProvider) ExecutionLogs(context.Context, string, PageRequest) (m.Observation[m.Page[m.ExecutionLogLine]], error) {
	return m.Observation[m.Page[m.ExecutionLogLine]]{}, nil
}
func (stubProvider) ListProposals(context.Context, ProposalFilter) (m.Observation[m.Page[m.ProposalItem]], error) {
	return m.Observation[m.Page[m.ProposalItem]]{}, nil
}
func (stubProvider) GetProposal(context.Context, string) (m.Observation[m.ProposalItem], error) {
	return m.Observation[m.ProposalItem]{}, nil
}
func (stubProvider) DecideProposal(context.Context, ProposalDecisionRequest) (m.Observation[m.ProposalItem], error) {
	return m.Observation[m.ProposalItem]{}, nil
}
func (stubProvider) DirectoryDiagnostics(context.Context) (m.Observation[[]m.DirectoryObservation], error) {
	return m.Observation[[]m.DirectoryObservation]{}, nil
}
func (stubProvider) RelayDiagnostics(context.Context) (m.Observation[[]m.RelayObservation], error) {
	return m.Observation[[]m.RelayObservation]{}, nil
}
func (stubProvider) Metrics(context.Context, PageRequest) (m.Observation[m.Page[m.MetricGauge]], error) {
	return m.Observation[m.Page[m.MetricGauge]]{}, nil
}
func (stubProvider) ListOpsBaseKits(context.Context, PageRequest) (m.Observation[m.Page[m.OpsBaseKit]], error) {
	return m.Observation[m.Page[m.OpsBaseKit]]{}, nil
}
func (stubProvider) PreflightGraduation(context.Context, string, string) (m.Observation[m.GraduationPreflight], error) {
	return m.Observation[m.GraduationPreflight]{}, nil
}
func (stubProvider) NominateMigration(context.Context, NominationRequest) (m.Observation[m.MigrationCandidate], error) {
	return m.Observation[m.MigrationCandidate]{}, nil
}

func TestRegistryV2InterfacesAndProviderCaps(t *testing.T) {
	var s stubProvider
	var _ CatalogReader = s
	var _ ExecutionReaderV2 = s
	var _ ProposalReader = s
	var _ ProposalReviewer = s
	var _ DirectoryDiagnosticsReader = s
	var _ RelayDiagnosticsReader = s
	var _ MetricsReader = s
	var _ OpsBaseReader = s
	var _ MigrationNominator = s

	reg := RegistryV2{
		TopologyReader:             s,
		DirectoryDiagnosticsReader: s,
		RelayDiagnosticsReader:     s,
		MetricsReader:              s,
		CatalogReader:              s,
		ExecutionReaderV2:          s,
		ProposalReader:             s,
		ProposalReviewer:           s,
		LicenseStatusReader:        s,
		OpsBaseReader:              s,
		MigrationNominator:         s,
	}
	caps := reg.ProviderCaps()
	for _, k := range AllCapKeys() {
		if !caps[k] {
			t.Errorf("RegistryV2.ProviderCaps()[%q] = false, want true", k)
		}
	}

	emptyCaps := (RegistryV2{}).ProviderCaps()
	for _, k := range AllCapKeys() {
		if emptyCaps[k] {
			t.Errorf("empty RegistryV2.ProviderCaps()[%q] = true, want false", k)
		}
	}
}

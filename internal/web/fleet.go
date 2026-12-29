package web

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/mesh"
)

// FleetTarget configures one live NDX Sentinel instance for multi-instance fleet supervision.
type FleetTarget struct {
	ID        string
	Name      string
	Edition   string // "server" or "companion"
	Transport string // e.g. "https", "unix", "ndx-mesh"
	Control   *control.Client
	Catalog   *catalog.Client
	Mesh      *mesh.Client
	Legacy    *sentinel.Client
}

// FleetInstanceSummary is the normalized fleet inventory row returned by GET /api/fleet.
type FleetInstanceSummary struct {
	TargetID        string            `json:"target_id"`
	Name            string            `json:"name"`
	Edition         string            `json:"edition"`
	EditionLabel    string            `json:"edition_label"`
	Transport       string            `json:"transport"`
	Coverage        m.Coverage        `json:"coverage"`
	CoverageLabel   string            `json:"coverage_label"`
	CredentialScope m.CredentialScope `json:"credential_scope,omitempty"`
	Signals         m.FleetSignals    `json:"signals"`
	Healthy         bool              `json:"healthy"`
	Ready           bool              `json:"ready"`
	LedgerAvailable bool              `json:"ledger_available"`
	Capabilities    map[string]bool   `json:"capabilities"`
	KitCount        int               `json:"kit_count"`
	FlowCount       int               `json:"flow_count"`
	LoadErrorCount  int               `json:"load_error_count"`
	RunCount        int               `json:"run_count"`
	License         *m.LicenseStatus  `json:"license,omitempty"`
	Freshness       string            `json:"freshness"`
	SourceLabel     string            `json:"source_label"`
	Version         string            `json:"version,omitempty"`
	Principal       string            `json:"principal,omitempty"`
	Error           string            `json:"error,omitempty"`
}

// FleetListResponse wraps GET /api/fleet.
type FleetListResponse struct {
	Generation uint64                 `json:"generation"`
	Demo       bool                   `json:"demo"`
	Instances  []FleetInstanceSummary `json:"instances"`
}

// FleetKitsResponse wraps GET /api/fleet/{id}/kits.
type FleetKitsResponse struct {
	TargetID      string          `json:"target_id"`
	Name          string          `json:"name"`
	Edition       string          `json:"edition"`
	EditionLabel  string          `json:"edition_label"`
	Coverage      m.Coverage      `json:"coverage"`
	CoverageLabel string          `json:"coverage_label"`
	SourceLabel   string          `json:"source_label"`
	Freshness     string          `json:"freshness"`
	Kits          []m.CatalogKit  `json:"kits"`
	Flows         []m.CatalogFlow `json:"flows"`
}

// FleetExecutionsResponse wraps GET /api/fleet/{id}/executions (always blobs=0).
type FleetExecutionsResponse struct {
	TargetID      string              `json:"target_id"`
	Name          string              `json:"name"`
	Coverage      m.Coverage          `json:"coverage"`
	CoverageLabel string              `json:"coverage_label"`
	SourceLabel   string              `json:"source_label"`
	Freshness     string              `json:"freshness"`
	Blobs         int                 `json:"blobs"`
	NextCursor    int64               `json:"next_cursor,omitempty"`
	Executions    []m.ExecutionRecord `json:"executions"`
}

// FleetLogsResponse wraps GET /api/fleet/{id}/executions/{eid}/logs.
type FleetLogsResponse struct {
	TargetID    string               `json:"target_id"`
	ExecutionID string               `json:"execution_id"`
	SourceLabel string               `json:"source_label"`
	Logs        []m.ExecutionLogLine `json:"logs"`
}

// NodeMetricRow is one bounded ndx-netd metric displayed in Mesh Infrastructure.
type NodeMetricRow struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Value  string `json:"value"`
	Status string `json:"status,omitempty"`
}

// MeshInfrastructure holds Pillar 1 Infrastructure and Trust Continuity observations.
type MeshInfrastructure struct {
	Directories          []ndxip.DirectoryReport  `json:"directories"`
	Relays               []ndxip.RelayReport      `json:"relays"`
	NodeMetrics          []NodeMetricRow          `json:"node_metrics"`
	SecurityProfile      ndxip.SecurityProfile    `json:"security_profile"`
	PeerRuntimeReadiness ndxip.PeerReadinessState `json:"peer_runtime_readiness"`
	PeerReadinessLabel   string                   `json:"peer_readiness_label"`
	CheckpointID         string                   `json:"checkpoint_id,omitempty"`
	CheckpointFloor      uint64                   `json:"checkpoint_floor"`
	ViewSequence         uint64                   `json:"view_sequence"`
	ObservationRevision  uint64                   `json:"observation_revision"`
	ActiveStream         string                   `json:"active_stream,omitempty"`
	Failovers            uint64                   `json:"failovers"`
	LeaderNote           string                   `json:"leader_note"`
}

// AttentionItem is a cross-pillar alert shown in the top-bar Needs Attention popover.
type AttentionItem struct {
	Pillar   string `json:"pillar"`
	Severity string `json:"severity"`
	Title    string `json:"title"`
	Detail   string `json:"detail,omitempty"`
	Href     string `json:"href"`
}

// OpsBaseResponse wraps GET /api/opsbase.
type OpsBaseResponse struct {
	Generation uint64         `json:"generation"`
	Demo       bool           `json:"demo"`
	Configured bool           `json:"configured"`
	Kits       []m.OpsBaseKit `json:"kits"`
}

const leaderReportNote = "Leader reports are per-directory local claims and do not prove verified quorum."

func peerReadinessLabel(state ndxip.PeerReadinessState) string {
	if state == "" || state == ndxip.PeerReadinessUnknown {
		return "Not reported by node"
	}
	return string(state)
}

func (s *server) buildMeshInfrastructure(ctx context.Context, a *session, o ndxip.Observation) MeshInfrastructure {
	infra := MeshInfrastructure{
		SecurityProfile:      ndxip.SecurityProfileUnknown,
		PeerRuntimeReadiness: ndxip.PeerReadinessUnknown,
		PeerReadinessLabel:   peerReadinessLabel(ndxip.PeerReadinessUnknown),
		LeaderNote:           leaderReportNote,
	}
	if a.source.Demo != nil {
		sc := demo.NewShowcase(a.target.Generation, nil)
		meshObs, err := sc.Mesh()
		if err != nil {
			return infra
		}
		st := meshObs.Value.Collector
		staleVal := "0 (Fresh)"
		staleStatus := "ok"
		if o.Freshness == m.Stale {
			staleVal = "1 (Stale)"
			staleStatus = "warn"
		}
		infra.Directories = st.Directories
		infra.Relays = meshObs.Value.Relays
		infra.NodeMetrics = []NodeMetricRow{
			{Name: "ndx_netd_peers", Label: "Active peers", Value: strconv.Itoa(len(o.Value.Peers)), Status: "ok"},
			{Name: "ndx_netd_relay_connected", Label: "Relay connected", Value: "1", Status: "ok"},
			{Name: "ndx_netd_stale", Label: "Snapshot staleness", Value: staleVal, Status: staleStatus},
			{Name: "ndx_netd_handshake_failures_total", Label: "Handshake failures", Value: "0", Status: "ok"},
		}
		infra.SecurityProfile = st.SecurityProfile
		infra.PeerRuntimeReadiness = st.PeerRuntimeReadiness
		infra.PeerReadinessLabel = peerReadinessLabel(st.PeerRuntimeReadiness)
		infra.CheckpointID = st.CheckpointID
		infra.CheckpointFloor = st.CheckpointFloor
		infra.ViewSequence = st.ViewSequence
		infra.ObservationRevision = st.ObservationRevision
		infra.ActiveStream = st.ActiveStream
		infra.Failovers = st.Failovers
		return infra
	}
	if a.source.Live != nil {
		st := a.source.Live.CollectorStatus()
		dirs := a.source.Live.Directories()
		if len(dirs) == 0 && len(st.Directories) > 0 {
			dirs = st.Directories
		}
		infra.Directories = dirs
		infra.SecurityProfile = st.SecurityProfile
		infra.PeerRuntimeReadiness = st.PeerRuntimeReadiness
		infra.PeerReadinessLabel = peerReadinessLabel(st.PeerRuntimeReadiness)
		infra.CheckpointID = st.CheckpointID
		infra.CheckpointFloor = st.CheckpointFloor
		infra.ViewSequence = st.ViewSequence
		infra.ObservationRevision = st.ObservationRevision
		infra.ActiveStream = st.ActiveStream
		infra.Failovers = st.Failovers
		staleVal := "0 (Fresh)"
		staleStatus := "ok"
		if st.Stale || o.Freshness == m.Stale {
			staleVal = "1 (Stale)"
			staleStatus = "warn"
		}
		infra.NodeMetrics = []NodeMetricRow{
			{Name: "ndx_netd_peers", Label: "Observed peers", Value: strconv.Itoa(len(o.Value.Peers)), Status: "ok"},
			{Name: "ndx_netd_generation", Label: "Mesh generation", Value: strconv.FormatUint(st.Generation, 10), Status: "ok"},
			{Name: "ndx_netd_stale", Label: "Snapshot staleness", Value: staleVal, Status: staleStatus},
		}
	}
	for _, rc := range s.relays {
		if rc == nil {
			continue
		}
		probeCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		rep, _ := rc.Diagnostics(probeCtx)
		cancel()
		infra.Relays = append(infra.Relays, rep)
	}
	return infra
}

func (s *server) handleMeshInfrastructure(w http.ResponseWriter, r *http.Request, a *session) {
	if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Target changed", http.StatusConflict)
		return
	}
	o, err := a.read(nil)
	if err != nil {
		http.Error(w, "Target changed or unavailable", http.StatusConflict)
		return
	}
	infra := s.buildMeshInfrastructure(r.Context(), a, o)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(infra)
}

func (s *server) configuredFleet() []FleetTarget {
	if len(s.fleet) > 0 {
		return s.fleet
	}
	if s.targetClient != nil {
		edition := "server"
		transport := "https"
		if s.targetClient.Companion() {
			edition = "companion"
			transport = "local"
		}
		name := s.targetClient.Source().InstanceID
		if name == "" {
			name = "NDX Sentinel"
		}
		return []FleetTarget{{
			ID:        name,
			Name:      name,
			Edition:   edition,
			Transport: transport,
			Legacy:    s.targetClient,
		}}
	}
	return nil
}

func isCompanionTarget(t FleetTarget) bool {
	if strings.EqualFold(t.Edition, "companion") {
		return true
	}
	if t.Control != nil && t.Control.Transport() == control.TransportCompanionLocal {
		return true
	}
	if t.Legacy != nil && t.Legacy.Companion() {
		return true
	}
	return false
}

func demoFleetData(a *session) ([]FleetInstanceSummary, map[string]FleetKitsResponse, map[string][]m.ExecutionRecord, map[string]map[string][]m.ExecutionLogLine) {
	now := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	runStatus := "Read customer records"
	var runLogs []m.ExecutionLogLine
	if a.source.Demo != nil {
		ex := a.source.Demo.Execution()
		runStatus = ex.Value.Status
		now = ex.ObservedAt
		ch := a.source.Demo.Logs(context.Background())
		for line := range ch {
			runLogs = append(runLogs, m.ExecutionLogLine{
				Level:   "info",
				Message: line.Value.Message,
				Time:    line.Value.Time,
			})
		}
	}
	if len(runLogs) == 0 {
		runLogs = []m.ExecutionLogLine{{Level: "info", Message: "Read customer records", Time: now}}
	}

	finLic := &m.LicenseStatus{
		Product: "server",
		Edition: "Enterprise",
		Tier:    "Production",
		Status:  "active",
		Expires: now.AddDate(1, 0, 0),
	}

	instances := []FleetInstanceSummary{
		{
			TargetID:        "fin-server",
			Name:            "Finance Automation",
			Edition:         "server",
			EditionLabel:    m.EditionLabel("server"),
			Transport:       "https (mTLS)",
			Coverage:        m.CoverageComplete,
			CoverageLabel:   m.CoverageComplete.Label(),
			Healthy:         true,
			Ready:           true,
			LedgerAvailable: true,
			Capabilities: map[string]bool{
				"control.v2":              true,
				"control.executions":      true,
				"control.proposals":       true,
				"catalog.kits":            true,
				"catalog.flows":           true,
				"ledger.durable":          true,
				"triggers.dynamic":        true,
				"triggers.cron":           true,
				"governance.c3_approvals": true,
				"governance.audit_log":    true,
			},
			KitCount:       3,
			FlowCount:      2,
			LoadErrorCount: 1,
			RunCount:       4,
			License:        finLic,
			Freshness:      "Fresh",
			SourceLabel:    "DEMO · Synthetic data",
			Version:        "2.4.0",
			Principal:      "finance-ops",
		},
		{
			TargetID:        "ops-server",
			Name:            "Operations",
			Edition:         "server",
			EditionLabel:    m.EditionLabel("server"),
			Transport:       "ndx-mesh",
			Coverage:        m.CoverageComplete,
			CoverageLabel:   m.CoverageComplete.Label(),
			Healthy:         true,
			Ready:           true,
			LedgerAvailable: true,
			Capabilities: map[string]bool{
				"control.v2":              true,
				"control.executions":      true,
				"control.proposals":       true,
				"catalog.kits":            true,
				"catalog.flows":           true,
				"ledger.durable":          true,
				"triggers.dynamic":        true,
				"mesh.ingress":            true,
				"governance.c3_approvals": true,
			},
			KitCount:       2,
			FlowCount:      2,
			LoadErrorCount: 0,
			RunCount:       2,
			License:        nil, // Optional: absence must never hide executions.
			Freshness:      "Fresh",
			SourceLabel:    "DEMO · Synthetic data",
			Version:        "2.4.0",
			Principal:      "ops-console",
		},
		{
			TargetID:        "my-companion",
			Name:            "My Companion",
			Edition:         "companion",
			EditionLabel:    m.EditionLabel("companion"),
			Transport:       "unix (local)",
			Coverage:        m.CoveragePrincipalOnly,
			CoverageLabel:   m.CoveragePrincipalOnly.Label(),
			Healthy:         true,
			Ready:           true,
			LedgerAvailable: true,
			Capabilities: map[string]bool{
				"control.v2":            true,
				"control.executions":    true,
				"catalog.kits":          true,
				"catalog.flows":         true,
				"ledger.durable":        true,
				"triggers.dynamic":      false,
				"governance.local_only": true,
			},
			KitCount:       2,
			FlowCount:      2,
			LoadErrorCount: 0,
			RunCount:       2,
			License:        nil,
			Freshness:      "Fresh",
			SourceLabel:    "DEMO · Synthetic data",
			Version:        "2.4.0-companion",
			Principal:      "local-operator",
		},
	}

	kits := map[string]FleetKitsResponse{
		"fin-server": {
			TargetID:      "fin-server",
			Name:          "Finance Automation",
			Edition:       "server",
			EditionLabel:  m.EditionLabel("server"),
			Coverage:      m.CoverageComplete,
			CoverageLabel: m.CoverageComplete.Label(),
			SourceLabel:   "DEMO · Synthetic data",
			Freshness:     "Fresh",
			Kits: []m.CatalogKit{
				{
					Ref:         m.ResourceRef{TargetID: "fin-server", Kind: "kit", ID: "finance.invoice-sync", Namespace: "finance", Name: "invoice-sync"},
					Namespace:   "finance",
					KitName:     "invoice-sync",
					DisplayName: "Invoice Sync",
					Description: "Reconciles daily ERP invoices with the durable finance ledger.",
					Version:     "2.4.0",
					Revision:    "invoice-sync@24",
					Protected:   true,
					HasUI:       true,
					PageCount:   2,
					FormCount:   1,
					Enabled:     true,
					Triggers:    []string{"cron", "webhook"},
					Stores:      []string{"invoices"},
					Origins:     []string{"https://erp.example.invalid"},
					SecretRefs:  []string{"sn.secret.ref:fin-erp"},
				},
				{
					Ref:         m.ResourceRef{TargetID: "fin-server", Kind: "kit", ID: "finance.payroll-audit", Namespace: "finance", Name: "payroll-audit"},
					Namespace:   "finance",
					KitName:     "payroll-audit",
					DisplayName: "Payroll Audit",
					Description: "Read-only reconciliation of payroll ledger checksums.",
					Version:     "1.2.0",
					Revision:    "payroll-audit@12",
					Protected:   true,
					Enabled:     true,
					Triggers:    []string{"manual"},
					Stores:      []string{"audit-ledger"},
				},
				{
					Ref:         m.ResourceRef{TargetID: "fin-server", Kind: "kit", ID: "broken-export", Name: "broken-export"},
					KitName:     "broken-export",
					DisplayName: "broken-export",
					Enabled:     false,
					LoadError:   "kit.yaml: missing required permission declaration for store ledger",
				},
			},
			Flows: []m.CatalogFlow{
				{
					Ref:         m.ResourceRef{TargetID: "fin-server", Kind: "flow", ID: "fin-sync-1"},
					KitID:       "finance.invoice-sync",
					ID:          "fin-sync-1",
					Name:        "Sync Daily Invoices",
					Description: "Pulls approved invoices and verifies totals.",
					Version:     "2.4.0",
					Capability:  "write",
					Consequence: "C2",
					Exported:    true,
				},
				{
					Ref:         m.ResourceRef{TargetID: "fin-server", Kind: "flow", ID: "fin-audit-1"},
					KitID:       "finance.payroll-audit",
					ID:          "fin-audit-1",
					Name:        "Verify Payroll Ledger",
					Description: "Checks cryptographic ledger sequence continuity.",
					Version:     "1.2.0",
					Capability:  "read",
					Consequence: "C1",
					Exported:    true,
				},
			},
		},
		"ops-server": {
			TargetID:      "ops-server",
			Name:          "Operations",
			Edition:       "server",
			EditionLabel:  m.EditionLabel("server"),
			Coverage:      m.CoverageComplete,
			CoverageLabel: m.CoverageComplete.Label(),
			SourceLabel:   "DEMO · Synthetic data",
			Freshness:     "Fresh",
			Kits: []m.CatalogKit{
				{
					Ref:         m.ResourceRef{TargetID: "ops-server", Kind: "kit", ID: "ops.customer-sync", Namespace: "ops", Name: "customer-sync"},
					Namespace:   "ops",
					KitName:     "customer-sync",
					DisplayName: "Customer Sync",
					Description: "Synchronizes customer records with CRM under C3 approval guardrails.",
					Version:     "3.0.0",
					Revision:    "crm-sync@3",
					Protected:   true,
					Enabled:     true,
					Triggers:    []string{"manual", "webhook"},
					Stores:      []string{"customers"},
					Origins:     []string{"https://crm.example.invalid"},
					SecretRefs:  []string{"sn.secret.ref:demo-crm"},
				},
				{
					Ref:         m.ResourceRef{TargetID: "ops-server", Kind: "kit", ID: "ops.incident-triage", Namespace: "ops", Name: "incident-triage"},
					Namespace:   "ops",
					KitName:     "incident-triage",
					DisplayName: "Incident Triage",
					Description: "Classifies inbound mesh and service alerts.",
					Version:     "1.1.0",
					Revision:    "incident-triage@7",
					Enabled:     true,
					Triggers:    []string{"webhook"},
					Stores:      []string{"alerts"},
				},
			},
			Flows: []m.CatalogFlow{
				{
					Ref:         m.ResourceRef{TargetID: "ops-server", Kind: "flow", ID: "ops-crm-sync"},
					KitID:       "ops.customer-sync",
					ID:          "ops-crm-sync",
					Name:        "sync",
					Description: "Synchronize customer record updates.",
					Version:     "3.0.0",
					Capability:  "write",
					Consequence: "C3",
					Exported:    true,
				},
				{
					Ref:         m.ResourceRef{TargetID: "ops-server", Kind: "flow", ID: "ops-triage"},
					KitID:       "ops.incident-triage",
					ID:          "ops-triage",
					Name:        "classify-alert",
					Description: "Triage incoming alert payload.",
					Version:     "1.1.0",
					Capability:  "read",
					Consequence: "C1",
					Exported:    true,
				},
			},
		},
		"my-companion": {
			TargetID:      "my-companion",
			Name:          "My Companion",
			Edition:       "companion",
			EditionLabel:  m.EditionLabel("companion"),
			Coverage:      m.CoveragePrincipalOnly,
			CoverageLabel: m.CoveragePrincipalOnly.Label(),
			SourceLabel:   "DEMO · Synthetic data",
			Freshness:     "Fresh",
			Kits: []m.CatalogKit{
				{
					Ref:         m.ResourceRef{TargetID: "my-companion", Kind: "kit", ID: "personal.daily-brief", Namespace: "personal", Name: "daily-brief"},
					Namespace:   "personal",
					KitName:     "daily-brief",
					DisplayName: "Daily Brief",
					Description: "Summarizes morning mesh health and pending human reviews.",
					Version:     "0.9.0",
					Revision:    "daily-brief@9",
					Enabled:     true,
					Triggers:    []string{"manual"},
				},
				{
					Ref:         m.ResourceRef{TargetID: "my-companion", Kind: "kit", ID: "personal.crm-helper", Namespace: "personal", Name: "crm-helper"},
					Namespace:   "personal",
					KitName:     "crm-helper",
					DisplayName: "CRM Helper",
					Description: "Drafts CRM updates locally for C3 human approval.",
					Version:     "0.4.0",
					Revision:    "crm-helper@4",
					Enabled:     true,
					Triggers:    []string{"manual"},
					Origins:     []string{"https://crm.example.invalid"},
					SecretRefs:  []string{"sn.secret.ref:demo-crm"},
				},
			},
			Flows: []m.CatalogFlow{
				{
					Ref:         m.ResourceRef{TargetID: "my-companion", Kind: "flow", ID: "comp-brief"},
					KitID:       "personal.daily-brief",
					ID:          "comp-brief",
					Name:        "morning-summary",
					Version:     "0.9.0",
					Capability:  "read",
					Consequence: "C0",
					Exported:    true,
				},
				{
					Ref:         m.ResourceRef{TargetID: "my-companion", Kind: "flow", ID: "comp-crm"},
					KitID:       "personal.crm-helper",
					ID:          "comp-crm",
					Name:        "draft-email-update",
					Version:     "0.4.0",
					Capability:  "write",
					Consequence: "C3",
					Exported:    true,
				},
			},
		},
	}

	execs := map[string][]m.ExecutionRecord{
		"fin-server": {
			{
				ExecutionID: "exec-fin-104",
				Principal:   "finance-ops",
				Kit:         "finance.invoice-sync",
				Flow:        "Sync Daily Invoices",
				Revision:    "invoice-sync@24",
				Status:      "succeeded",
				CreatedAt:   now.Add(-8 * time.Minute),
				UpdatedAt:   now.Add(-7 * time.Minute),
			},
			{
				ExecutionID: "exec-fin-103",
				Principal:   "finance-ops",
				Kit:         "finance.payroll-audit",
				Flow:        "Verify Payroll Ledger",
				Revision:    "payroll-audit@12",
				Status:      "succeeded",
				CreatedAt:   now.Add(-42 * time.Minute),
				UpdatedAt:   now.Add(-41 * time.Minute),
			},
			{
				ExecutionID:  "exec-fin-102",
				Principal:    "finance-ops",
				Kit:          "finance.invoice-sync",
				Flow:         "Sync Daily Invoices",
				Revision:     "invoice-sync@24",
				Status:       "failed",
				ErrorCode:    "UPSTREAM_TIMEOUT",
				ErrorMessage: "ERP endpoint timed out after 10s",
				CreatedAt:    now.Add(-2 * time.Hour),
				UpdatedAt:    now.Add(-2*time.Hour + 11*time.Second),
			},
			{
				ExecutionID: "exec-fin-101",
				Principal:   "finance-ops",
				Kit:         "finance.invoice-sync",
				Flow:        "Sync Daily Invoices",
				Revision:    "invoice-sync@23",
				Status:      "succeeded",
				CreatedAt:   now.Add(-24 * time.Hour),
				UpdatedAt:   now.Add(-24*time.Hour + 9*time.Second),
			},
		},
		"ops-server": {
			{
				ExecutionID: "run-1",
				Principal:   "ops-console",
				Kit:         "ops.customer-sync",
				Flow:        "sync",
				Revision:    "crm-sync@3",
				Status:      runStatus,
				CreatedAt:   now.Add(-3 * time.Minute),
				UpdatedAt:   now,
			},
			{
				ExecutionID: "exec-ops-201",
				Principal:   "ops-console",
				Kit:         "ops.incident-triage",
				Flow:        "classify-alert",
				Revision:    "incident-triage@7",
				Status:      "succeeded",
				CreatedAt:   now.Add(-35 * time.Minute),
				UpdatedAt:   now.Add(-34 * time.Minute),
			},
		},
		"my-companion": {
			{
				ExecutionID: "exec-comp-09",
				Principal:   "local-operator",
				Kit:         "personal.daily-brief",
				Flow:        "morning-summary",
				Revision:    "daily-brief@9",
				Status:      "succeeded",
				CreatedAt:   now.Add(-15 * time.Minute),
				UpdatedAt:   now.Add(-14 * time.Minute),
			},
			{
				ExecutionID: "exec-comp-08",
				Principal:   "local-operator",
				Kit:         "personal.crm-helper",
				Flow:        "draft-email-update",
				Revision:    "crm-helper@4",
				Status:      "awaiting_approval",
				CreatedAt:   now.Add(-5 * time.Minute),
				UpdatedAt:   now.Add(-5 * time.Minute),
			},
		},
	}

	logs := map[string]map[string][]m.ExecutionLogLine{
		"fin-server": {
			"exec-fin-104": {
				{Level: "info", Message: "Loaded finance.invoice-sync@24 from durable ledger", Time: now.Add(-8 * time.Minute)},
				{Level: "info", Message: "Fetched 42 approved invoices from erp.example.invalid", Time: now.Add(-7*time.Minute - 45*time.Second)},
				{Level: "info", Message: "Ledger reconciliation complete: 0 discrepancies", Time: now.Add(-7 * time.Minute)},
			},
			"exec-fin-103": {
				{Level: "info", Message: "Verified payroll ledger checksum chain (height 1284)", Time: now.Add(-41 * time.Minute)},
			},
			"exec-fin-102": {
				{Level: "info", Message: "Connecting to erp.example.invalid", Time: now.Add(-2 * time.Hour)},
				{Level: "error", Message: "UPSTREAM_TIMEOUT: ERP endpoint timed out after 10s", Time: now.Add(-2*time.Hour + 11*time.Second)},
			},
			"exec-fin-101": {
				{Level: "info", Message: "Daily invoice batch completed (38 records)", Time: now.Add(-24*time.Hour + 9*time.Second)},
			},
		},
		"ops-server": {
			"run-1": runLogs,
			"exec-ops-201": {
				{Level: "info", Message: "Classified alert severity=low route=mesh-ops", Time: now.Add(-34 * time.Minute)},
			},
		},
		"my-companion": {
			"exec-comp-09": {
				{Level: "info", Message: "Generated local morning summary (2 peers, 1 pending review)", Time: now.Add(-14 * time.Minute)},
			},
			"exec-comp-08": {
				{Level: "info", Message: "Prepared C3 intent digest for Update customer email", Time: now.Add(-5 * time.Minute)},
				{Level: "warn", Message: "Paused: awaiting explicit human C3 approval (execution has not started)", Time: now.Add(-5 * time.Minute)},
			},
		},
	}
	for i := range instances {
		instances[i].CredentialScope = m.CredentialScopeFleetObserver
		instances[i].Signals = m.FleetSignals{
			HealthLive:   m.SignalOK,
			HealthReady:  m.SignalOK,
			Identity:     m.SignalOK,
			Capabilities: m.SignalOK,
			Diagnostics:  m.SignalOK,
			Kits:         m.SignalOK,
			Flows:        m.SignalOK,
			Executions:   m.SignalOK,
		}
	}
	return instances, kits, execs, logs
}

func (s *server) summarizeLiveTarget(ctx context.Context, r *http.Request, a *session, t FleetTarget) FleetInstanceSummary {
	ed := t.Edition
	if ed == "" {
		if isCompanionTarget(t) {
			ed = "companion"
		} else {
			ed = "server"
		}
	}
	cov := m.CoverageComplete
	if ed == "companion" {
		cov = m.CoveragePrincipalOnly
	}
	transport := t.Transport
	if transport == "" {
		if ed == "companion" {
			transport = "local"
		} else {
			transport = "https"
		}
	}
	sum := FleetInstanceSummary{
		TargetID:      t.ID,
		Name:          t.Name,
		Edition:       ed,
		EditionLabel:  m.EditionLabel(ed),
		Transport:     transport,
		Coverage:      cov,
		CoverageLabel: cov.Label(),
		Capabilities:  map[string]bool{},
		Freshness:     "Unknown",
		SourceLabel:   "LIVE · " + t.ID,
		Signals: m.FleetSignals{
			HealthLive:   m.SignalNotConfigured,
			HealthReady:  m.SignalNotConfigured,
			Identity:     m.SignalNotConfigured,
			Capabilities: m.SignalNotConfigured,
			Diagnostics:  m.SignalNotConfigured,
			Kits:         m.SignalNotConfigured,
			Flows:        m.SignalNotConfigured,
			Executions:   m.SignalNotConfigured,
		},
	}
	if sum.Name == "" {
		sum.Name = t.ID
	}
	if isCompanionTarget(t) && control.ValidateCompanionAccess(r.RemoteAddr) != nil {
		sum.Error = "Companion requires local access"
		return sum
	}
	if t.Control != nil {
		sum.CredentialScope = t.Control.Scope()
		probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if idDoc, err := t.Control.Identity(probeCtx); err == nil {
			if idDoc.Edition != "" {
				sum.Edition = idDoc.Edition
				sum.EditionLabel = m.EditionLabel(idDoc.Edition)
			}
			sum.Version = idDoc.Version
			sum.Principal = idDoc.Principal
			sum.Freshness = "Fresh"
			sum.Signals.Identity = m.SignalOK
		} else {
			sum.Signals.Identity = control.SignalStateOf(err)
			sum.Error = err.Error()
		}
		if capDoc, err := t.Control.Capabilities(probeCtx); err == nil {
			sum.Capabilities = capDoc.Flags
			sum.Freshness = "Fresh"
			sum.Signals.Capabilities = m.SignalOK
		} else {
			sum.Signals.Capabilities = control.SignalStateOf(err)
		}
		if h, err := t.Control.HealthLive(probeCtx); err == nil {
			sum.Healthy = h.OK
			sum.Signals.HealthLive = m.SignalOK
		} else {
			sum.Signals.HealthLive = control.SignalStateOf(err)
		}
		if h, err := t.Control.HealthReady(probeCtx); err == nil {
			sum.Ready = h.OK
			sum.Signals.HealthReady = m.SignalOK
		} else {
			sum.Signals.HealthReady = control.SignalStateOf(err)
		}
		if d, err := t.Control.Diagnostics(probeCtx); err == nil {
			sum.LedgerAvailable = d.Ledger
			sum.Signals.Diagnostics = m.SignalOK
		} else {
			sum.Signals.Diagnostics = control.SignalStateOf(err)
		}
		if t.Catalog != nil {
			if kits, err := t.Catalog.ListKits(probeCtx); err == nil {
				sum.KitCount = len(kits)
				for _, k := range kits {
					if k.LoadError != "" {
						sum.LoadErrorCount++
					}
				}
				sum.Signals.Kits = m.SignalOK
			} else {
				sum.Signals.Kits = control.SignalStateOf(err)
			}
			if flows, err := t.Catalog.ListFlows(probeCtx); err == nil {
				sum.FlowCount = len(flows)
				sum.Signals.Flows = m.SignalOK
			} else {
				sum.Signals.Flows = control.SignalStateOf(err)
			}
		}
		if page, err := t.Control.ListExecutions(probeCtx, 50, 0, false); err == nil {
			sum.RunCount = len(page.Executions)
			sum.Signals.Executions = m.SignalOK
		} else {
			sum.Signals.Executions = control.SignalStateOf(err)
		}
		if t.Legacy != nil {
			lic := t.Legacy.WithGeneration(a.target.Generation).License()
			if lic.Verification != m.Failed && lic.Value.Status != "" {
				v := lic.Value
				sum.License = &v
			}
		}
		return sum
	}
	if t.Mesh != nil && t.Control == nil {
		// Fabric-gated observation: ndx-ip grant controls reachability to the
		// Sentinel Server internal/mesh read routes. The fabric surface is
		// limited to /ops/v1/{health,inventory,flows,executions/<id>}; other
		// observations are explicitly unsupported over fabric, not errors.
		// execution-read is owner-scoped, so broad history is not available.
		sum.CredentialScope = m.CredentialScopeFabricGrant
		sum.Transport = "ndx-mesh"
		sum.Coverage = m.CoveragePartial
		sum.CoverageLabel = m.CoveragePartial.Label()
		sum.Signals.HealthReady = m.SignalUnsupportedOverFabric
		sum.Signals.Capabilities = m.SignalUnsupportedOverFabric
		sum.Signals.Diagnostics = m.SignalUnsupportedOverFabric
		sum.Signals.Executions = m.SignalUnsupportedOverFabric
		probeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if _, err := t.Mesh.Health(probeCtx); err == nil {
			sum.Signals.HealthLive = m.SignalOK
			sum.Signals.Identity = m.SignalOK
			sum.Healthy = true
			sum.Freshness = "Fresh"
		} else {
			st := mesh.SignalStateOf(err)
			sum.Signals.HealthLive = st
			sum.Signals.Identity = st
			sum.Error = err.Error()
		}
		if inv, err := t.Mesh.Inventory(probeCtx); err == nil {
			sum.KitCount = len(inv.Kits)
			sum.Signals.Kits = m.SignalOK
			if sum.Freshness == "Unknown" {
				sum.Freshness = "Fresh"
			}
		} else {
			sum.Signals.Kits = mesh.SignalStateOf(err)
		}
		if flows, err := t.Mesh.Flows(probeCtx); err == nil {
			sum.FlowCount = len(flows)
			sum.Signals.Flows = m.SignalOK
		} else {
			sum.Signals.Flows = mesh.SignalStateOf(err)
		}
		return sum
	}
	if t.Legacy != nil {
		sum.CredentialScope = t.Legacy.Scope()
		live := t.Legacy.WithGeneration(a.target.Generation)
		sum.SourceLabel = "LIVE · " + live.Source().ProfileID
		caps := live.Capabilities()
		if caps.Verification == m.Failed || caps.Freshness != m.Fresh {
			sum.Signals.Identity = m.SignalUnreachable
			sum.Signals.Capabilities = m.SignalUnreachable
			sum.Error = "NDX Sentinel read unavailable"
			return sum
		}
		sum.Freshness = "Fresh"
		sum.Signals.Identity = m.SignalOK
		sum.Signals.Capabilities = m.SignalOK
		sum.Healthy = true
		sum.Ready = true
		sum.LedgerAvailable = caps.Value.DurableLedger
		if caps.Value.Identity.Product != "" {
			sum.Edition = caps.Value.Identity.Product
			sum.EditionLabel = m.EditionLabel(caps.Value.Identity.Product)
		}
		sum.Capabilities["ledger.durable"] = caps.Value.DurableLedger
		sum.Capabilities["triggers.dynamic"] = caps.Value.DynamicTriggers
		for _, op := range caps.Value.Operations {
			sum.Capabilities["control."+op] = true
		}
		kit, flow := live.Catalog()
		if kit.Verification != m.Failed && kit.Value.Name != "" {
			sum.KitCount = 1
			sum.Signals.Kits = m.SignalOK
		}
		if flow.Verification != m.Failed && flow.Value.Name != "" {
			sum.FlowCount = 1
			sum.Signals.Flows = m.SignalOK
		}
		if ex := live.Execution(); ex.Verification != m.Failed && ex.Value.ID != "" {
			sum.RunCount = 1
			sum.Signals.Executions = m.SignalOK
		}
		// License is optional — never block or fail instance summary if unavailable.
		if lic := live.License(); lic.Verification != m.Failed && lic.Value.Status != "" {
			v := lic.Value
			sum.License = &v
		}
	}
	return sum
}

func (s *server) handleFleet(w http.ResponseWriter, r *http.Request, a *session) {
	if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Target changed", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)

	if r.URL.Path == "/api/fleet" {
		if a.source.Demo != nil {
			instances, _, _, _ := demoFleetData(a)
			enc.Encode(FleetListResponse{
				Generation: a.target.Generation,
				Demo:       true,
				Instances:  instances,
			})
			return
		}
		targets := s.configuredFleet()
		instances := make([]FleetInstanceSummary, 0, len(targets))
		for _, t := range targets {
			instances = append(instances, s.summarizeLiveTarget(r.Context(), r, a, t))
		}
		enc.Encode(FleetListResponse{
			Generation: a.target.Generation,
			Demo:       false,
			Instances:  instances,
		})
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/api/fleet/")
	parts := strings.Split(rest, "/")
	if len(parts) < 2 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	targetID := parts[0]
	sub := parts[1]

	if a.source.Demo != nil {
		instances, kitsMap, execsMap, logsMap := demoFleetData(a)
		var inst *FleetInstanceSummary
		for i := range instances {
			if instances[i].TargetID == targetID {
				inst = &instances[i]
				break
			}
		}
		if inst == nil {
			http.NotFound(w, r)
			return
		}
		switch {
		case len(parts) == 2 && sub == "kits":
			enc.Encode(kitsMap[targetID])
			return
		case len(parts) == 2 && sub == "executions":
			all := execsMap[targetID]
			limit := parsePositiveInt(r.URL.Query().Get("limit"), 20, 100)
			cursor := parseNonNegInt64(r.URL.Query().Get("cursor"))
			start := int(cursor)
			if start > len(all) {
				start = len(all)
			}
			end := start + limit
			var next int64
			if end < len(all) {
				next = int64(end)
			} else {
				end = len(all)
			}
			enc.Encode(FleetExecutionsResponse{
				TargetID:      inst.TargetID,
				Name:          inst.Name,
				Coverage:      inst.Coverage,
				CoverageLabel: inst.CoverageLabel,
				SourceLabel:   inst.SourceLabel,
				Freshness:     inst.Freshness,
				Blobs:         0,
				NextCursor:    next,
				Executions:    all[start:end],
			})
			return
		case len(parts) == 4 && sub == "executions" && parts[3] == "logs":
			eid := parts[2]
			lines, ok := logsMap[targetID][eid]
			if !ok {
				http.NotFound(w, r)
				return
			}
			enc.Encode(FleetLogsResponse{
				TargetID:    inst.TargetID,
				ExecutionID: eid,
				SourceLabel: inst.SourceLabel,
				Logs:        lines,
			})
			return
		default:
			http.NotFound(w, r)
			return
		}
	}

	var found *FleetTarget
	for _, t := range s.configuredFleet() {
		if t.ID == targetID {
			copyT := t
			found = &copyT
			break
		}
	}
	if found == nil {
		http.NotFound(w, r)
		return
	}
	if isCompanionTarget(*found) && control.ValidateCompanionAccess(r.RemoteAddr) != nil {
		http.Error(w, "Companion requires local access", http.StatusForbidden)
		return
	}
	cov := m.CoverageComplete
	if isCompanionTarget(*found) {
		cov = m.CoveragePrincipalOnly
	}
	if found.Mesh != nil && found.Control == nil && found.Legacy == nil {
		cov = m.CoveragePartial
	}
	sourceLabel := "LIVE · " + found.ID
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	switch {
	case len(parts) == 2 && sub == "kits":
		resp := FleetKitsResponse{
			TargetID:      found.ID,
			Name:          found.Name,
			Edition:       found.Edition,
			EditionLabel:  m.EditionLabel(found.Edition),
			Coverage:      cov,
			CoverageLabel: cov.Label(),
			SourceLabel:   sourceLabel,
			Freshness:     "Fresh",
			Kits:          []m.CatalogKit{},
			Flows:         []m.CatalogFlow{},
		}
		if found.Catalog != nil {
			kdocs, err := found.Catalog.ListKits(ctx)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			for _, kd := range kdocs {
				id := kd.FullName()
				disp := kd.Name
				if disp == "" {
					disp = id
				}
				resp.Kits = append(resp.Kits, m.CatalogKit{
					Ref:         m.ResourceRef{TargetID: found.ID, Kind: "kit", ID: id, Namespace: kd.Namespace, Name: kd.KitName},
					Namespace:   kd.Namespace,
					KitName:     kd.KitName,
					DisplayName: disp,
					Description: kd.Description,
					Version:     kd.Version,
					Public:      kd.Public,
					Protected:   kd.Protected,
					HasUI:       kd.HasUI,
					PageCount:   kd.PageCount,
					FormCount:   kd.FormCount,
					Enabled:     kd.IsEnabled(),
					LoadError:   kd.LoadError,
				})
			}
			fdocs, err := found.Catalog.ListFlows(ctx)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			for _, fd := range fdocs {
				resp.Flows = append(resp.Flows, m.CatalogFlow{
					Ref:         m.ResourceRef{TargetID: found.ID, Kind: "flow", ID: fd.ID},
					KitID:       fd.Kit,
					ID:          fd.ID,
					Name:        fd.Name,
					Description: fd.Desc,
					Version:     fd.Ver,
					Exported:    true,
				})
			}
			enc.Encode(resp)
			return
		}
		if found.Mesh != nil && found.Control == nil && found.Legacy == nil {
			inv, err := found.Mesh.Inventory(ctx)
			if err != nil {
				http.Error(w, mesh.SignalStateOf(err).Label()+": "+err.Error(), http.StatusBadGateway)
				return
			}
			for _, k := range inv.Kits {
				resp.Kits = append(resp.Kits, m.CatalogKit{
					Ref: m.ResourceRef{TargetID: found.ID, Kind: "kit", ID: k}, KitName: k, DisplayName: k, Enabled: true,
				})
			}
			flows, err := found.Mesh.Flows(ctx)
			if err != nil {
				http.Error(w, mesh.SignalStateOf(err).Label()+": "+err.Error(), http.StatusBadGateway)
				return
			}
			for _, f := range flows {
				resp.Flows = append(resp.Flows, m.CatalogFlow{
					Ref: m.ResourceRef{TargetID: found.ID, Kind: "flow", ID: f.Name}, ID: f.Name, Name: f.Name,
					Description: f.Flow, Capability: f.Capability, Consequence: f.Consequence, Exported: true,
				})
			}
			enc.Encode(resp)
			return
		}
		if found.Legacy != nil {
			k, f := found.Legacy.WithGeneration(a.target.Generation).Catalog()
			if k.Verification == m.Failed {
				http.Error(w, "NDX Sentinel read unavailable", http.StatusBadGateway)
				return
			}
			if k.Value.Name != "" {
				resp.Kits = append(resp.Kits, m.CatalogKit{
					Ref:         m.ResourceRef{TargetID: found.ID, Kind: "kit", ID: k.Value.Name},
					KitName:     k.Value.Name,
					DisplayName: k.Value.Name,
					Revision:    k.Value.Revision,
					Enabled:     true,
					Triggers:    k.Value.Triggers,
					Stores:      k.Value.Stores,
					Origins:     k.Value.Origins,
					SecretRefs:  nonEmptySlice(k.Value.SecretRef),
				})
			}
			if f.Verification != m.Failed && f.Value.Name != "" {
				resp.Flows = append(resp.Flows, m.CatalogFlow{
					Ref:      m.ResourceRef{TargetID: found.ID, Kind: "flow", ID: f.Value.Name},
					KitID:    f.Value.Kit,
					ID:       f.Value.Name,
					Name:     f.Value.Name,
					Exported: true,
				})
			}
			enc.Encode(resp)
			return
		}
		http.Error(w, "Catalog client not configured", http.StatusBadGateway)
		return

	case len(parts) == 2 && sub == "executions":
		if found.Mesh != nil && found.Control == nil && found.Legacy == nil {
			http.Error(w, "unsupported over fabric: Sentinel mesh exposes only owner-scoped execution-read by id, not execution history", http.StatusNotImplemented)
			return
		}
		limit := parsePositiveInt(r.URL.Query().Get("limit"), 20, 100)
		cursor := parseNonNegInt64(r.URL.Query().Get("cursor"))
		resp := FleetExecutionsResponse{
			TargetID:      found.ID,
			Name:          found.Name,
			Coverage:      cov,
			CoverageLabel: cov.Label(),
			SourceLabel:   sourceLabel,
			Freshness:     "Fresh",
			Blobs:         0,
			Executions:    []m.ExecutionRecord{},
		}
		if found.Control != nil {
			page, err := found.Control.ListExecutions(ctx, limit, cursor, false)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			resp.NextCursor = page.NextCursor
			for _, ex := range page.Executions {
				rec := m.ExecutionRecord{
					ExecutionID:  ex.ExecutionID,
					OperationID:  ex.OperationID,
					AttemptID:    ex.AttemptID,
					CausationID:  ex.CausationID,
					Principal:    ex.Principal,
					Scope:        ex.Scope,
					Kit:          ex.Kit,
					Flow:         ex.Flow,
					Revision:     ex.Revision,
					IntentDigest: ex.IntentDigest,
					Status:       ex.Status,
					ErrorCode:    ex.ErrorCode,
					ErrorMessage: ex.ErrorMessage,
				}
				if ex.CreatedUnix > 0 {
					rec.CreatedAt = time.Unix(ex.CreatedUnix, 0).UTC()
				}
				if ex.UpdatedUnix > 0 {
					rec.UpdatedAt = time.Unix(ex.UpdatedUnix, 0).UTC()
				}
				resp.Executions = append(resp.Executions, rec)
			}
			enc.Encode(resp)
			return
		}
		if found.Legacy != nil {
			ex := found.Legacy.WithGeneration(a.target.Generation).Execution()
			if ex.Verification == m.Failed {
				http.Error(w, "NDX Sentinel read unavailable", http.StatusBadGateway)
				return
			}
			if ex.Value.ID != "" {
				resp.Executions = append(resp.Executions, m.ExecutionRecord{
					ExecutionID: ex.Value.ID,
					Flow:        ex.Value.Flow,
					Status:      ex.Value.Status,
					UpdatedAt:   ex.ObservedAt,
				})
			}
			enc.Encode(resp)
			return
		}
		http.Error(w, "Control client not configured", http.StatusBadGateway)
		return

	case len(parts) == 4 && sub == "executions" && parts[3] == "logs":
		if found.Mesh != nil && found.Control == nil && found.Legacy == nil {
			http.Error(w, "unsupported over fabric: Sentinel mesh does not expose execution logs", http.StatusNotImplemented)
			return
		}
		eid := parts[2]
		resp := FleetLogsResponse{
			TargetID:    found.ID,
			ExecutionID: eid,
			SourceLabel: sourceLabel,
			Logs:        []m.ExecutionLogLine{},
		}
		if found.Control != nil {
			entries, err := found.Control.GetExecutionLogs(ctx, eid)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			for _, e := range entries {
				lvl := e.Level
				if lvl == "" {
					lvl = "info"
				}
				resp.Logs = append(resp.Logs, m.ExecutionLogLine{
					Level:   lvl,
					Message: e.Message,
				})
			}
			enc.Encode(resp)
			return
		}
		if found.Legacy != nil {
			ch := found.Legacy.WithGeneration(a.target.Generation).LogsFor(ctx, eid)
			for line := range ch {
				resp.Logs = append(resp.Logs, m.ExecutionLogLine{
					Level:   "info",
					Message: line.Value.Message,
					Time:    line.Value.Time,
				})
			}
			if len(resp.Logs) == 0 {
				http.Error(w, "No logs available", http.StatusBadGateway)
				return
			}
			enc.Encode(resp)
			return
		}
		http.Error(w, "Control client not configured", http.StatusBadGateway)
		return

	default:
		http.NotFound(w, r)
		return
	}
}

func demoOpsBaseKits(a *session) []m.OpsBaseKit {
	now := time.Date(2026, 1, 1, 0, 10, 0, 0, time.UTC)
	if a.source.Demo != nil {
		now = a.source.Demo.Topology().ObservedAt
	}
	kits := []m.OpsBaseKit{
		{
			ID:                 "personal.daily-brief",
			Name:               "Daily Brief",
			Namespace:          "personal",
			Stage:              m.StagePersonal,
			SourceLabel:        "My Companion (local pulse)",
			PublisherID:        "local-operator",
			Revision:           "daily-brief@9",
			TestedRevision:     "daily-brief@9",
			TestsMatchRevision: true,
			Demand:             m.DemandHigh,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskLow,
			Pulse: &m.KitPulse{
				Schema:           "ndx.kit-pulse.v1",
				PublisherID:      "local-operator",
				KitID:            "personal.daily-brief",
				Sequence:         9,
				ObservedAt:       now,
				WindowDays:       14,
				Name:             "Daily Brief",
				Revision:         "daily-brief@9",
				UsageKnown:       true,
				Runs:             23,
				Successful:       23,
				ActiveDays:       11,
				ValidationStatus: "pass",
				TestStatus:       "pass",
				TestCount:        6,
				TestedRevision:   "daily-brief@9",
				ScheduledDemand:  true,
				SharedDemand:     true,
			},
		},
		{
			ID:                 "personal.crm-helper",
			Name:               "CRM Helper",
			Namespace:          "personal",
			Stage:              m.StagePersonal,
			SourceLabel:        "My Companion (local pulse)",
			PublisherID:        "local-operator",
			Revision:           "crm-helper@4",
			TestedRevision:     "crm-helper@3",
			TestsMatchRevision: false,
			Demand:             m.DemandMedium,
			Readiness:          m.ReadinessNeedsWork,
			Risk:               m.RiskHigh,
			OverlapKitIDs:      []string{"ops.customer-sync"},
			Pulse: &m.KitPulse{
				Schema:           "ndx.kit-pulse.v1",
				PublisherID:      "local-operator",
				KitID:            "personal.crm-helper",
				Sequence:         4,
				ObservedAt:       now,
				WindowDays:       14,
				Name:             "CRM Helper",
				Revision:         "crm-helper@4",
				UsageKnown:       true,
				Runs:             5,
				Successful:       4,
				ActiveDays:       3,
				ValidationStatus: "warn",
				TestStatus:       "stale",
				TestCount:        2,
				TestedRevision:   "crm-helper@3",
				OriginCount:      1,
				SecretRefCount:   1,
				SharedDemand:     true,
			},
		},
		{
			ID:                 "shared.audit-digest",
			Name:               "Audit Digest",
			Namespace:          "shared",
			Stage:              m.StageShared,
			SourceLabel:        "Ops-Base Git (main)",
			PublisherID:        "ops-team",
			Revision:           "audit-digest@5",
			TestedRevision:     "audit-digest@5",
			TestsMatchRevision: true,
			Demand:             m.DemandMedium,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskLow,
			GitRepo:            "ops-base/kits",
			GitBranch:          "main",
			Candidate: &m.MigrationCandidate{
				Schema:            "ndx.migration-candidate.v1",
				ID:                "mig-audit-digest",
				PublisherID:       "ops-team",
				KitID:             "shared.audit-digest",
				KitName:           "Audit Digest",
				Revision:          "audit-digest@5",
				DestinationTarget: "Operations",
				Reason:            "Scheduled daily digest requested by Operations team",
				State:             m.MigrationNominated,
				DraftOnly:         true,
				CreatedAt:         now.Add(-2 * time.Hour),
				UpdatedAt:         now.Add(-1 * time.Hour),
			},
		},
		{
			ID:                 "finance.invoice-sync",
			Name:               "Invoice Sync",
			Namespace:          "finance",
			Stage:              m.StageDeployed,
			SourceLabel:        "Finance Automation (Server)",
			PublisherID:        "finance-ops",
			Revision:           "invoice-sync@24",
			TestedRevision:     "invoice-sync@24",
			TestsMatchRevision: true,
			Demand:             m.DemandHigh,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskMedium,
			GitRepo:            "ops-base/kits",
			GitBranch:          "main",
			DeployedTargets:    []string{"Finance Automation"},
		},
		{
			ID:                 "ops.customer-sync",
			Name:               "Customer Sync",
			Namespace:          "ops",
			Stage:              m.StageDeployed,
			SourceLabel:        "Operations (Server)",
			PublisherID:        "ops-console",
			Revision:           "crm-sync@3",
			TestedRevision:     "crm-sync@3",
			TestsMatchRevision: true,
			Demand:             m.DemandHigh,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskHigh,
			GitRepo:            "ops-base/kits",
			GitBranch:          "main",
			DeployedTargets:    []string{"Operations"},
		},
	}
	for i := range kits {
		if cand, ok := a.flaggedKits[kits[i].ID]; ok && cand != nil {
			copyCand := *cand
			kits[i].Candidate = &copyCand
		}
	}
	return kits
}

func (s *server) handleOpsBase(w http.ResponseWriter, r *http.Request, a *session) {
	if gen := r.Header.Get("X-Generation"); gen != "" && gen != strconv.FormatUint(a.target.Generation, 10) {
		http.Error(w, "Target changed", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)

	switch r.Method + " " + r.URL.Path {
	case "GET /api/opsbase":
		if a.source.Demo != nil {
			enc.Encode(OpsBaseResponse{
				Generation: a.target.Generation,
				Demo:       true,
				Configured: true,
				Kits:       demoOpsBaseKits(a),
			})
			return
		}
		enc.Encode(OpsBaseResponse{
			Generation: a.target.Generation,
			Demo:       false,
			Configured: false,
			Kits:       []m.OpsBaseKit{},
		})
		return

	case "POST /api/opsbase/flag":
		if !auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token")) {
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		var req struct {
			KitID             string `json:"kit_id"`
			DestinationTarget string `json:"destination_target"`
			Reason            string `json:"reason"`
			Generation        uint64 `json:"generation"`
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.KitID == "" {
			http.Error(w, "Expected kit_id", http.StatusBadRequest)
			return
		}
		if req.Generation != 0 && req.Generation != a.target.Generation {
			http.Error(w, "Target changed", http.StatusConflict)
			return
		}
		if a.source.Demo == nil {
			http.Error(w, "Ops-Base backend not configured (P12 wiring required)", http.StatusConflict)
			return
		}
		kits := demoOpsBaseKits(a)
		idx := slices.IndexFunc(kits, func(k m.OpsBaseKit) bool { return k.ID == req.KitID })
		if idx < 0 {
			http.NotFound(w, r)
			return
		}
		kit := kits[idx]
		dest := strings.TrimSpace(req.DestinationTarget)
		if dest == "" {
			dest = "Operations"
		}
		reason := strings.TrimSpace(req.Reason)
		if reason == "" {
			reason = "Flagged from NDX Dash Ops-Base inspector for Server graduation review"
		}
		now := a.source.Demo.Topology().ObservedAt
		cand := &m.MigrationCandidate{
			Schema:            "ndx.migration-candidate.v1",
			ID:                "mig-" + strings.ReplaceAll(kit.ID, ".", "-"),
			PublisherID:       kit.PublisherID,
			KitID:             kit.ID,
			KitName:           kit.Name,
			Revision:          kit.Revision,
			DestinationTarget: dest,
			Reason:            reason,
			State:             m.MigrationNominated,
			DraftOnly:         true,
			CreatedAt:         now,
			UpdatedAt:         now,
		}
		if a.flaggedKits == nil {
			a.flaggedKits = map[string]*m.MigrationCandidate{}
		}
		a.flaggedKits[kit.ID] = cand
		enc.Encode(struct {
			Message   string                `json:"message"`
			Candidate *m.MigrationCandidate `json:"candidate"`
			Kits      []m.OpsBaseKit        `json:"kits"`
		}{
			Message:   "Flagged " + kit.Name + " for Server Migration to " + dest + " (draft candidate only — no server was mutated).",
			Candidate: cand,
			Kits:      demoOpsBaseKits(a),
		})
		return
	default:
		http.NotFound(w, r)
	}
}

func parsePositiveInt(raw string, def, maxVal int) int {
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return def
	}
	if v > maxVal {
		return maxVal
	}
	return v
}

func parseNonNegInt64(raw string) int64 {
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

func nonEmptySlice(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

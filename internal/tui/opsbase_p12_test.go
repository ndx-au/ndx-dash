package tui

import (
	"path/filepath"
	"strings"
	"testing"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
)

func TestOpsBaseP12RenderingAndLocalDraftFlagging(t *testing.T) {
	draftKit := m.OpsBaseKit{
		ID:                 "acme.crm_sync",
		Name:               "CRM Sync",
		Namespace:          "acme",
		Stage:              m.StageShared,
		SourceLabel:        opsbase.SourceLabelGitReviewed,
		PublisherID:        "ops-team",
		Revision:           "rev-2",
		TestedRevision:     "rev-1",
		TestsMatchRevision: false,
		Demand:             m.DemandHigh,
		Readiness:          m.ReadinessNeedsWork,
		Risk:               m.RiskHigh,
		GitRepo:            "corp-ops-base",
		GitBranch:          "main",
		OverlapKitIDs:      []string{"bob.crm-sync"},
		Candidate: &m.MigrationCandidate{
			Schema:            opsbase.MigrationCandidateSchema,
			ID:                "MC-2026-0099",
			PublisherID:       "ops-team",
			KitID:             "acme.crm_sync",
			Revision:          "rev-2",
			DestinationTarget: "ops-server-eu",
			Reason:            "Needs scheduled server execution",
			State:             m.MigrationDraft,
			DraftOnly:         true,
		},
	}

	line := RenderOpsBaseKitLine(draftKit)
	for _, want := range []string{"Stage 2 · Git Ops-Base", "demand=high", "ready=Blocked", "risk=ReviewRequired", "STALE-TESTS", "LOCAL DRAFT MC-2026-0099"} {
		if !strings.Contains(line, want) {
			t.Fatalf("RenderOpsBaseKitLine missing %q in:\n%s", want, line)
		}
	}

	pf := m.GraduationPreflight{
		KitID:               "acme.crm_sync",
		DestinationTargetID: "ops-server-eu",
		Ready:               false,
		Checks: []m.PreflightCheck{
			{Name: "revision_tests", Status: "blocked", Detail: "Tested revision (rev-1) does not match current revision (rev-2)."},
			{Name: "ndxip_grant", Status: "missing", Detail: "Create/authorize service grant via normal NDX-IP governance."},
		},
	}

	detail := RenderOpsBaseKitDetail(draftKit, &pf)
	for _, want := range []string{
		"Assessments (independent):",
		"Local workstation draft only (NOT published to Git Ops-Base)",
		"Overlap / Duplication Hints: bob.crm-sync",
		"BLOCKED (read-only preflight — no server or NDX-IP policy mutated)",
		"[MISSING] ndxip_grant",
	} {
		if !strings.Contains(detail, want) {
			t.Fatalf("RenderOpsBaseKitDetail missing %q in:\n%s", want, detail)
		}
	}

	// Published Git nomination badge vs stale nomination badge.
	pubCand := &m.MigrationCandidate{
		ID:        "MC-2026-0101",
		Revision:  "rev-2",
		State:     m.MigrationNominated,
		DraftOnly: false,
		RepoPath:  ".ops-base/nominations/MC-2026-0101.json",
	}
	if got := RenderNominationBadge(pubCand, "rev-2"); got != "PUBLISHED GIT MC-2026-0101" {
		t.Fatalf("unexpected published badge: %q", got)
	}
	if got := RenderNominationBadge(pubCand, "rev-3"); !strings.Contains(got, "STALE MC-2026-0101") {
		t.Fatalf("expected STALE badge when observed revision changed, got %q", got)
	}

	rows := BuildOpsBaseP12Rows([]m.OpsBaseKit{draftKit}, map[string]m.GraduationPreflight{draftKit.ID: pf})
	if len(rows) != 1 || rows[0].ID != "acme.crm_sync" || !strings.Contains(rows[0].Detail, "ndxip_grant") {
		t.Fatalf("unexpected table rows: %+v", rows)
	}

	// TUI local draft flagging writes privately (DraftOnly=true).
	store := opsbase.NewNominationStore(filepath.Join(t.TempDir(), "priv"))
	cand, notice, err := FlagLocalDraftTUI(store, draftKit, "ops-server-eu", "Flag from TUI")
	if err != nil {
		t.Fatalf("FlagLocalDraftTUI failed: %v", err)
	}
	if !cand.DraftOnly || cand.State != m.MigrationDraft || !strings.Contains(notice, "LOCAL DRAFT") {
		t.Fatalf("unexpected local draft result: cand=%+v notice=%q", cand, notice)
	}
}

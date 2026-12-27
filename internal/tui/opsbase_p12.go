package tui

import (
	"fmt"
	"strings"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
)

// RenderOpsBaseStageBadge returns a clear human-readable stage badge that strictly
// distinguishes Stage 1 (Companion), Stage 2 (Git Ops-Base), and Stage 3 (Server).
func RenderOpsBaseStageBadge(stage m.KitStage) string {
	switch stage {
	case m.StageDeployed:
		return "Stage 3 · Deployed"
	case m.StageShared:
		return "Stage 2 · Git Ops-Base"
	default:
		return "Stage 1 · Companion"
	}
}

// RenderNominationBadge formats a kit's nomination state, explicitly distinguishing
// local drafts (not in Git), published Git nominations, and revision-stale nominations.
func RenderNominationBadge(c *m.MigrationCandidate, observedRevision string) string {
	if c == nil {
		return "none"
	}
	if c.State == m.MigrationSuperseded || opsbase.IsCandidateStale(c, observedRevision) {
		return fmt.Sprintf("STALE %s (reassess rev)", c.ID)
	}
	if c.DraftOnly {
		return fmt.Sprintf("LOCAL DRAFT %s", c.ID)
	}
	return fmt.Sprintf("PUBLISHED GIT %s", c.ID)
}

// RenderOpsBaseKitLine renders one compact TUI table row summarizing a live Ops-Base
// kit with its three independent Demand/Readiness/Risk axes and nomination state.
func RenderOpsBaseKitLine(kit m.OpsBaseKit) string {
	testBadge := "untested"
	if kit.TestsMatchRevision {
		testBadge = "tested"
	} else if kit.TestedRevision != "" && kit.Revision != "" && kit.TestedRevision != kit.Revision {
		testBadge = "STALE-TESTS"
	}
	readinessLabel := opsbase.ReadinessCategory(kit)
	riskLabel := opsbase.RiskCategory(kit.Risk)
	nomBadge := RenderNominationBadge(kit.Candidate, kit.Revision)
	return fmt.Sprintf("%-18s %-22s demand=%-7s ready=%-10s risk=%-14s tests=%-11s nom=%s",
		kit.Name,
		RenderOpsBaseStageBadge(kit.Stage),
		kit.Demand,
		readinessLabel,
		riskLabel,
		testBadge,
		nomBadge,
	)
}

// RenderOpsBasePreflight formats read-only server graduation preflight checks for TUI display.
func RenderOpsBasePreflight(pf m.GraduationPreflight) string {
	var b strings.Builder
	verdict := "READY FOR GRADUATION (read-only preflight passed)"
	if !pf.Ready {
		verdict = "BLOCKED (read-only preflight — no server or NDX-IP policy mutated)"
	}
	fmt.Fprintf(&b, "Preflight: %s -> %s\n", emptyDash(pf.KitID), emptyDash(pf.DestinationTargetID))
	fmt.Fprintf(&b, "Verdict: %s\n", verdict)
	for _, chk := range pf.Checks {
		tag := strings.ToUpper(strings.TrimSpace(chk.Status))
		if tag == "" {
			tag = "INFO"
		}
		fmt.Fprintf(&b, "  [%s] %s: %s\n", tag, chk.Name, emptyDash(chk.Detail))
	}
	return strings.TrimRight(b.String(), "\n")
}

// RenderOpsBaseKitDetail renders the detailed TUI inspector view for a live Ops-Base kit,
// including provenance, revision-bound test state, three independent assessments,
// overlap hints, draft-vs-published nomination state, and optional preflight results.
func RenderOpsBaseKitDetail(kit m.OpsBaseKit, preflight *m.GraduationPreflight) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Kit: %s (%s)\n", kit.Name, kit.ID)
	if kit.Namespace != "" {
		fmt.Fprintf(&b, "Namespace: %s\n", kit.Namespace)
	}
	fmt.Fprintf(&b, "Lifecycle: %s\n", RenderOpsBaseStageBadge(kit.Stage))
	fmt.Fprintf(&b, "Source: %s\n", emptyDash(kit.SourceLabel))
	if kit.PublisherID != "" {
		fmt.Fprintf(&b, "Publisher: %s\n", kit.PublisherID)
	}

	testMatch := "NO (revision mismatch or untested)"
	if kit.TestsMatchRevision {
		testMatch = "YES (tests match current revision)"
	}
	fmt.Fprintf(&b, "Revision: %s   Tested Revision: %s\n", emptyDash(kit.Revision), emptyDash(kit.TestedRevision))
	fmt.Fprintf(&b, "Tests Match Revision: %s\n", testMatch)
	fmt.Fprintf(&b, "Assessments (independent):\n")
	fmt.Fprintf(&b, "  Demand:    %s\n", kit.Demand)
	fmt.Fprintf(&b, "  Readiness: %s (%s)\n", opsbase.ReadinessCategory(kit), kit.Readiness)
	fmt.Fprintf(&b, "  Risk:      %s (%s)\n", opsbase.RiskCategory(kit.Risk), kit.Risk)

	if kit.GitRepo != "" {
		fmt.Fprintf(&b, "Git Ops-Base: %s (branch %s)\n", kit.GitRepo, emptyDash(kit.GitBranch))
	}
	if len(kit.DeployedTargets) > 0 {
		fmt.Fprintf(&b, "Deployed Sentinel Servers: %s\n", strings.Join(kit.DeployedTargets, ", "))
	}
	if len(kit.OverlapKitIDs) > 0 {
		fmt.Fprintf(&b, "Overlap / Duplication Hints: %s\n", strings.Join(kit.OverlapKitIDs, ", "))
	}

	if kit.Pulse != nil {
		p := kit.Pulse
		usageText := "unknown (not reported)"
		if p.UsageKnown {
			usageText = fmt.Sprintf("%d runs (%d ok) across %d active days", p.Runs, p.Successful, p.ActiveDays)
		}
		fmt.Fprintf(&b, "\nCompanion Pulse (%s · seq %d):\n", p.Schema, p.Sequence)
		fmt.Fprintf(&b, "  Usage: %s\n", usageText)
		fmt.Fprintf(&b, "  Validation: %s · Tests: %s (%d)\n", emptyDash(p.ValidationStatus), emptyDash(p.TestStatus), p.TestCount)
		fmt.Fprintf(&b, "  Origins: %d · Secret Refs: %d · Stores: %d · Scheduled: %t · Shared: %t\n",
			p.OriginCount, p.SecretRefCount, p.StoreCount, p.ScheduledDemand, p.SharedDemand)
	}

	if kit.Candidate != nil {
		c := kit.Candidate
		fmt.Fprintf(&b, "\nMigration Nomination: %s\n", RenderNominationBadge(c, kit.Revision))
		fmt.Fprintf(&b, "  State: %s   Destination: %s\n", c.State, emptyDash(c.DestinationTarget))
		if c.DraftOnly {
			b.WriteString("  Scope: Local workstation draft only (NOT published to Git Ops-Base).\n")
		} else {
			fmt.Fprintf(&b, "  Scope: Published in Git Ops-Base (%s).\n", emptyDash(c.RepoPath))
		}
		if stale, reason := opsbase.ReconcileCandidateRevision(c, kit.Revision); stale {
			fmt.Fprintf(&b, "  WARNING: %s\n", reason)
		}
		if c.Reason != "" {
			fmt.Fprintf(&b, "  Rationale: %s\n", c.Reason)
		}
	}

	if preflight != nil {
		b.WriteString("\n")
		b.WriteString(RenderOpsBasePreflight(*preflight))
	}
	return strings.TrimRight(b.String(), "\n")
}

// BuildOpsBaseP12Rows builds TUI table rows for live correlated Ops-Base kits
// alongside optional per-kit read-only graduation preflight results.
func BuildOpsBaseP12Rows(kits []m.OpsBaseKit, preflights map[string]m.GraduationPreflight) []tableRow {
	rows := make([]tableRow, 0, len(kits))
	for _, kit := range kits {
		var pfPtr *m.GraduationPreflight
		if pf, ok := preflights[kit.ID]; ok {
			pfCopy := pf
			pfPtr = &pfCopy
		}
		candSearch := ""
		if kit.Candidate != nil {
			candSearch = strings.Join([]string{
				kit.Candidate.ID, string(kit.Candidate.State), kit.Candidate.DestinationTarget,
				kit.Candidate.RepoPath, RenderNominationBadge(kit.Candidate, kit.Revision),
			}, " ")
		}
		search := strings.Join([]string{
			kit.ID, kit.Name, kit.Namespace, string(kit.Stage), kit.SourceLabel,
			string(kit.Demand), string(kit.Readiness), opsbase.ReadinessCategory(kit),
			string(kit.Risk), opsbase.RiskCategory(kit.Risk), kit.Revision,
			kit.PublisherID, kit.GitRepo, strings.Join(kit.DeployedTargets, " "),
			strings.Join(kit.OverlapKitIDs, " "), candSearch,
		}, " ")
		rows = append(rows, tableRow{
			ID:         kit.ID,
			Summary:    RenderOpsBaseKitLine(kit),
			Detail:     RenderOpsBaseKitDetail(kit, pfPtr),
			SearchText: search,
		})
	}
	return rows
}

// FlagLocalDraftTUI flags a kit as a local workstation draft nomination via store
// and returns a concise operator notice confirming DraftOnly=true (no Git write).
func FlagLocalDraftTUI(
	store *opsbase.NominationStore,
	kit m.OpsBaseKit,
	destination string,
	reason string,
) (m.MigrationCandidate, string, error) {
	if store == nil {
		return m.MigrationCandidate{}, "", fmt.Errorf("ops-base nomination store not configured")
	}
	cand, err := store.Flag(opsbase.FlagRequest{
		PublisherID:       kit.PublisherID,
		KitID:             kit.ID,
		KitName:           kit.Name,
		Revision:          kit.Revision,
		DestinationTarget: destination,
		Reason:            reason,
	})
	if err != nil {
		return m.MigrationCandidate{}, "", err
	}
	notice := fmt.Sprintf("Flagged %s (%s) as LOCAL DRAFT %s (not published to Git; no server mutated).",
		kit.Name, kit.Revision, cand.ID)
	return cand, notice, nil
}

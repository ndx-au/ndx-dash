package tui

import (
	"fmt"
	"strings"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

func (a *Model) effectiveOpsBaseKits() []m.OpsBaseKit {
	if len(a.options.OpsBaseKits) > 0 {
		return a.options.OpsBaseKits
	}
	if a.source.Demo == nil {
		return nil
	}
	return demoOpsBaseKits()
}

func demoOpsBaseKits() []m.OpsBaseKit {
	return []m.OpsBaseKit{
		{
			ID:                 "kit-crm-sync",
			Name:               "Customer Sync",
			Namespace:          "sales",
			Stage:              m.StageDeployed,
			SourceLabel:        "DEMO · Sentinel Server",
			PublisherID:        "demo-ops",
			Revision:           "crm-sync@3",
			TestedRevision:     "crm-sync@3",
			TestsMatchRevision: true,
			Demand:             m.DemandHigh,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskLow,
			GitRepo:            "ops-base/kits/customer-sync",
			GitBranch:          "main",
			DeployedTargets:    []string{"sandbox"},
			Pulse: &m.KitPulse{
				Schema:           "ndx.kit-pulse.v1",
				PublisherID:      "demo-ops",
				KitID:            "kit-crm-sync",
				Sequence:         14,
				WindowDays:       7,
				Name:             "Customer Sync",
				Namespace:        "sales",
				Revision:         "crm-sync@3",
				UsageKnown:       true,
				Runs:             42,
				Successful:       42,
				ActiveDays:       7,
				ValidationStatus: "passed",
				TestStatus:       "passed",
				TestCount:        12,
				TestedRevision:   "crm-sync@3",
				OriginCount:      1,
				SecretRefCount:   1,
				StoreCount:       1,
				ScheduledDemand:  true,
				SharedDemand:     true,
				PublicationState: "deployed",
			},
		},
		{
			ID:                 "kit-invoice-triage",
			Name:               "Invoice Triage",
			Namespace:          "finance",
			Stage:              m.StageShared,
			SourceLabel:        "DEMO · Ops-Base Git",
			PublisherID:        "demo-analyst",
			Revision:           "invoice-triage@2",
			TestedRevision:     "invoice-triage@2",
			TestsMatchRevision: true,
			Demand:             m.DemandHigh,
			Readiness:          m.ReadinessReady,
			Risk:               m.RiskMedium,
			GitRepo:            "ops-base/kits/invoice-triage",
			GitBranch:          "main",
			Candidate: &m.MigrationCandidate{
				Schema:                "ndx.migration-candidate.v1",
				ID:                    "cand-invoice-1",
				PublisherID:           "demo-analyst",
				KitID:                 "kit-invoice-triage",
				KitName:               "Invoice Triage",
				Revision:              "invoice-triage@2",
				DestinationTarget:     "server-prod-1",
				Reason:                "Daily scheduled runs needed across finance team",
				RequestedCapabilities: []string{"scheduled_triggers", "durable_ledger"},
				State:                 m.MigrationNominated,
				DraftOnly:             false,
				RepoPath:              "kits/invoice-triage",
			},
		},
		{
			ID:                 "kit-weekly-digest",
			Name:               "Weekly Digest",
			Namespace:          "personal",
			Stage:              m.StagePersonal,
			SourceLabel:        "DEMO · Companion Pulse",
			PublisherID:        "demo-dev",
			Revision:           "weekly-digest@1",
			TestedRevision:     "weekly-digest@0",
			TestsMatchRevision: false,
			Demand:             m.DemandMedium,
			Readiness:          m.ReadinessNeedsWork,
			Risk:               m.RiskLow,
			Candidate: &m.MigrationCandidate{
				Schema:            "ndx.migration-candidate.v1",
				ID:                "cand-digest-1",
				PublisherID:       "demo-dev",
				KitID:             "kit-weekly-digest",
				KitName:           "Weekly Digest",
				Revision:          "weekly-digest@1",
				DestinationTarget: "server-prod-1",
				Reason:            "Draft candidate awaiting updated revision tests",
				State:             m.MigrationDraft,
				DraftOnly:         true,
			},
		},
	}
}

func (a *Model) opsBaseRows() (string, []tableRow, string) {
	kits := a.effectiveOpsBaseKits()
	header := "Ops-Base · Yin-Yang Kit Lifecycle & Migration Candidates (:candidates)"
	if len(kits) == 0 {
		return header, nil, "No Ops-Base kits or migration candidates configured. Use Demo Mode or supply OpsBaseKits."
	}
	counts := map[m.KitStage]int{}
	candidates := 0
	rows := make([]tableRow, 0, len(kits))
	for _, k := range kits {
		counts[k.Stage]++
		candLabel := "none"
		candSearch := ""
		if k.Candidate != nil {
			candidates++
			candLabel = string(k.Candidate.State)
			if k.Candidate.DestinationTarget != "" {
				candLabel += "->" + k.Candidate.DestinationTarget
			}
			if k.Candidate.DraftOnly {
				candLabel += " [draft]"
			}
			candSearch = strings.Join([]string{k.Candidate.ID, string(k.Candidate.State), k.Candidate.DestinationTarget, k.Candidate.Reason}, " ")
		}
		testState := "mismatch"
		if k.TestsMatchRevision {
			testState = "tested"
		} else if k.TestedRevision == "" {
			testState = "untested"
		}
		summary := fmt.Sprintf("%-18s stage=%-8s demand=%-6s ready=%-10s risk=%-6s rev=%-16s cand=%s",
			k.Name, k.Stage, k.Demand, k.Readiness, k.Risk, k.Revision, candLabel)

		var d strings.Builder
		fmt.Fprintf(&d, "Kit: %s (%s)\n", k.Name, k.ID)
		if k.Namespace != "" {
			fmt.Fprintf(&d, "Namespace: %s\n", k.Namespace)
		}
		fmt.Fprintf(&d, "Yin-Yang Stage: %s   Source: %s\n", k.Stage, emptyDash(k.SourceLabel))
		fmt.Fprintf(&d, "Revision: %s   Tested Revision: %s (%s)\n", emptyDash(k.Revision), emptyDash(k.TestedRevision), testState)
		fmt.Fprintf(&d, "Demand: %s   Readiness: %s   Risk: %s\n", k.Demand, k.Readiness, k.Risk)
		if k.PublisherID != "" {
			fmt.Fprintf(&d, "Publisher: %s\n", k.PublisherID)
		}
		if k.GitRepo != "" {
			fmt.Fprintf(&d, "Ops-Base Git: %s (branch %s)\n", k.GitRepo, emptyDash(k.GitBranch))
		}
		if len(k.DeployedTargets) > 0 {
			fmt.Fprintf(&d, "Deployed Targets: %s\n", strings.Join(k.DeployedTargets, ", "))
		}
		if len(k.OverlapKitIDs) > 0 {
			fmt.Fprintf(&d, "Overlap Kits: %s\n", strings.Join(k.OverlapKitIDs, ", "))
		}
		if k.Pulse != nil {
			p := k.Pulse
			fmt.Fprintf(&d, "\nKit Pulse (%s · seq %d · %dd window):\n", p.Schema, p.Sequence, p.WindowDays)
			fmt.Fprintf(&d, "  Runs: %d (%d ok) · Active Days: %d · Usage Known: %t\n", p.Runs, p.Successful, p.ActiveDays, p.UsageKnown)
			fmt.Fprintf(&d, "  Validation: %s · Tests: %s (%d tests)\n", emptyDash(p.ValidationStatus), emptyDash(p.TestStatus), p.TestCount)
			fmt.Fprintf(&d, "  Origins: %d · Secret Refs: %d · Stores: %d · Scheduled: %t · Shared: %t\n",
				p.OriginCount, p.SecretRefCount, p.StoreCount, p.ScheduledDemand, p.SharedDemand)
		}
		if k.Candidate != nil {
			c := k.Candidate
			fmt.Fprintf(&d, "\nMigration Candidate (%s · %s):\n", c.ID, c.State)
			fmt.Fprintf(&d, "  Destination: %s   Draft Only: %t\n", emptyDash(c.DestinationTarget), c.DraftOnly)
			if c.Reason != "" {
				fmt.Fprintf(&d, "  Reason: %s\n", c.Reason)
			}
			if len(c.RequestedCapabilities) > 0 {
				fmt.Fprintf(&d, "  Requested Capabilities: %s\n", strings.Join(c.RequestedCapabilities, ", "))
			}
			if c.RepoPath != "" {
				fmt.Fprintf(&d, "  Repo Path: %s\n", c.RepoPath)
			}
		}

		search := strings.Join([]string{
			k.ID, k.Name, k.Namespace, string(k.Stage), string(k.Demand), string(k.Readiness), string(k.Risk),
			k.Revision, k.SourceLabel, k.PublisherID, k.GitRepo, strings.Join(k.DeployedTargets, " "), candSearch,
		}, " ")
		rows = append(rows, tableRow{
			ID:         k.ID,
			Summary:    summary,
			Detail:     strings.TrimRight(d.String(), "\n"),
			SearchText: search,
		})
	}
	sub := fmt.Sprintf("%s\nStages: personal=%d  shared=%d  deployed=%d  candidates=%d",
		header, counts[m.StagePersonal], counts[m.StageShared], counts[m.StageDeployed], candidates)
	return sub, rows, "Enter inspect kit & migration candidate   / filter"
}

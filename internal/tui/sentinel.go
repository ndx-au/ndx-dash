package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ndx-au/ndx-dash/internal/console"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
)

const runsPerPage = 8

type runView string
type pollRun struct{}

type sentinelSnapshot struct {
	Instance m.SentinelInstance
	Report   string
	Kits     []m.CatalogKit
	Runs     []m.ExecutionRecord
	Logs     map[string][]m.ExecutionLogLine
}

type fleetResult struct {
	snapshots []sentinelSnapshot
	primary   string
}

func (a *Model) loadRun() tea.Cmd {
	if len(a.sentinelClients) == 0 || a.loading {
		return nil
	}
	a.loading = true
	if a.supervision == "" {
		a.supervision = "Reading NDX Sentinel..."
	}
	clients := append([]*sentinel.Client(nil), a.sentinelClients...)
	return func() tea.Msg {
		snaps := make([]sentinelSnapshot, 0, len(clients))
		primary := ""
		for i, c := range clients {
			snap := snapshotReader(c, clientTransportLabel(c))
			snaps = append(snaps, snap)
			if i == 0 {
				primary = snap.Report
			}
		}
		return fleetResult{snapshots: snaps, primary: primary}
	}
}

func clientTransportLabel(c *sentinel.Client) string {
	if c == nil {
		return "unspecified"
	}
	if c.Companion() {
		return "companion"
	}
	return "server"
}

func snapshotReader(reader sentinel.Reader, transport string) sentinelSnapshot {
	caps := reader.Capabilities()
	var kit m.Observation[m.KitSummary]
	var flow m.Observation[m.FlowSummary]
	live, ok := reader.(*sentinel.Client)
	if ok {
		kit, flow = live.Catalog()
	} else {
		kit, flow = reader.Kit(), reader.Flow()
	}
	run := reader.Execution()
	license := reader.License()

	report := string(renderRunParts(reader, caps, kit, flow, run, license))

	inst := m.SentinelInstance{
		TargetID:  caps.Provenance.ProfileID,
		Name:      caps.Provenance.InstanceID,
		Transport: transport,
		Coverage:  m.CoverageUnknown,
	}
	if inst.TargetID == "" {
		inst.TargetID = run.Provenance.ProfileID
	}
	if inst.Name == "" {
		inst.Name = run.Provenance.InstanceID
	}
	if inst.Name == "" {
		inst.Name = inst.TargetID
	}
	if caps.Freshness == m.Fresh {
		c := caps.Value
		if c.Identity.ID != "" {
			inst.Name = c.Identity.ID
		}
		inst.Edition = c.Identity.Product
		inst.Healthy = true
		inst.Ready = true
		inst.LedgerAvailable = c.DurableLedger
		inst.LastObserved = caps.ObservedAt
		inst.Coverage = m.CoverageComplete
		if len(c.Features) > 0 {
			inst.Capabilities = make(map[string]bool, len(c.Features))
			for _, f := range c.Features {
				inst.Capabilities[f] = true
			}
		}
	} else if kit.Freshness == m.Fresh || flow.Freshness == m.Fresh || run.Freshness == m.Fresh {
		inst.Coverage = m.CoveragePartial
	} else {
		inst.Error = "NDX Sentinel data unavailable"
	}
	if license.Freshness == m.Fresh {
		l := license.Value
		inst.License = &l
		if inst.Edition == "" && l.Product != "" {
			inst.Edition = l.Product
		}
	}

	var kits []m.CatalogKit
	if kit.Freshness == m.Fresh {
		inst.KitCount = 1
		var secretRefs []string
		if kit.Value.SecretRef != "" {
			secretRefs = []string{kit.Value.SecretRef}
		}
		kits = append(kits, m.CatalogKit{
			Ref:        m.ResourceRef{TargetID: inst.TargetID, Kind: "kit", ID: kit.Value.Name, Name: kit.Value.Name},
			KitName:    kit.Value.Name,
			Revision:   kit.Value.Revision,
			Enabled:    true,
			Triggers:   kit.Value.Triggers,
			Stores:     kit.Value.Stores,
			Origins:    kit.Value.Origins,
			SecretRefs: secretRefs,
		})
	}
	if flow.Freshness == m.Fresh {
		inst.FlowCount = 1
	}

	var runs []m.ExecutionRecord
	logsMap := map[string][]m.ExecutionLogLine{}
	if run.Freshness == m.Fresh {
		kitName := ""
		if kit.Freshness == m.Fresh {
			kitName = kit.Value.Name
		}
		runs = append(runs, m.ExecutionRecord{
			ExecutionID: run.Value.ID,
			Kit:         kitName,
			Flow:        run.Value.Flow,
			Status:      run.Value.Status,
			UpdatedAt:   run.ObservedAt,
		})
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var logs <-chan m.Observation[m.LogEntry]
		if ok {
			logs = live.LogsFor(ctx, run.Value.ID)
		} else {
			logs = reader.Logs(ctx)
		}
		for row := range logs {
			if row.Provenance == run.Provenance && row.Value.ExecutionID == run.Value.ID {
				logsMap[run.Value.ID] = append(logsMap[run.Value.ID], m.ExecutionLogLine{
					Level:   "info",
					Message: row.Value.Message,
					Time:    row.Value.Time,
				})
			}
		}
	}

	return sentinelSnapshot{
		Instance: inst,
		Report:   report,
		Kits:     kits,
		Runs:     runs,
		Logs:     logsMap,
	}
}

func renderRun(reader sentinel.Reader) runView {
	caps := reader.Capabilities()
	var kit m.Observation[m.KitSummary]
	var flow m.Observation[m.FlowSummary]
	if live, ok := reader.(*sentinel.Client); ok {
		kit, flow = live.Catalog()
	} else {
		kit, flow = reader.Kit(), reader.Flow()
	}
	run := reader.Execution()
	license := reader.License()
	return renderRunParts(reader, caps, kit, flow, run, license)
}

func renderRunParts(
	reader sentinel.Reader,
	caps m.Observation[m.SentinelCapabilities],
	kit m.Observation[m.KitSummary],
	flow m.Observation[m.FlowSummary],
	run m.Observation[m.ExecutionSummary],
	license m.Observation[m.LicenseStatus],
) runView {
	// License is strictly optional and must never block Sentinel capabilities,
	// kits, flows, or executions from rendering.
	if caps.Freshness != m.Fresh && kit.Freshness != m.Fresh && flow.Freshness != m.Fresh && run.Freshness != m.Fresh {
		return "NDX Sentinel data unavailable · r retry"
	}
	var b strings.Builder
	if caps.Freshness == m.Fresh {
		c := caps.Value
		if caps.Verification == m.Unverified {
			b.WriteString("! Unverified transport\n")
		}
		srcLabel := "LIVE · " + caps.Provenance.ProfileID
		if caps.Provenance.SourceKind == m.SourceDemo {
			srcLabel = "DEMO · Synthetic"
		}
		fmt.Fprintf(&b, "%s · %s · %s\n", console.FormatEdition(c.Identity.Product), c.Identity.ID, srcLabel)
		fmt.Fprintf(&b, "Capabilities: %s (Ledger: %t · Dynamic: %t)\n", strings.Join(c.Features, ", "), c.DurableLedger, c.DynamicTriggers)
	} else {
		b.WriteString("Capabilities: Unavailable\n")
	}

	if kit.Freshness == m.Fresh {
		k := kit.Value
		flowName := "Unavailable"
		if flow.Freshness == m.Fresh && flow.Value.Name != "" {
			flowName = flow.Value.Name
		}
		fmt.Fprintf(&b, "Kit & Flow:   %s %s / %s\n", k.Name, k.Revision, flowName)
		fmt.Fprintf(&b, "Origins:      %s\n", strings.Join(k.Origins, ", "))
		fmt.Fprintf(&b, "Secret:       %s\n", k.SecretRef)
		fmt.Fprintf(&b, "Triggers:     %s · Stores: %s\n", strings.Join(k.Triggers, ", "), strings.Join(k.Stores, ", "))
	} else if flow.Freshness == m.Fresh {
		fmt.Fprintf(&b, "Kit & Flow:   %s / %s\n", emptyDash(flow.Value.Kit), flow.Value.Name)
	} else {
		b.WriteString("Kit & Flow:   Unavailable\n")
	}

	if license.Freshness == m.Fresh {
		l := license.Value
		fmt.Fprintf(&b, "License:      %s", console.LicenseSummary(&l))
	} else {
		b.WriteString("License:      Unavailable (optional)")
	}

	if run.Freshness == m.Fresh {
		e := run.Value
		fmt.Fprintf(&b, "\nRun Details:  %s · Flow %s · Durable %t · %s\nExecution Logs:", e.ID, e.Flow, e.Durable, e.Status)
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var logs <-chan m.Observation[m.LogEntry]
		if live, ok := reader.(*sentinel.Client); ok {
			logs = live.LogsFor(ctx, e.ID)
		} else {
			logs = reader.Logs(ctx)
		}
		var lines []string
		for row := range logs {
			if row.Provenance == run.Provenance && row.Value.ExecutionID == e.ID {
				lines = append(lines, row.Value.Message)
				if len(lines) > 5 {
					lines = lines[1:]
				}
			}
		}
		if len(lines) == 0 {
			lines = []string{"Unavailable"}
		}
		b.WriteString("\n" + strings.Join(lines, "\n"))
	} else {
		b.WriteString("\nRun Details:  Unavailable")
	}
	return runView(b.String())
}

func (a *Model) effectiveFleetSnapshots() ([]sentinelSnapshot, []m.SentinelInstance) {
	var snaps []sentinelSnapshot
	var instances []m.SentinelInstance

	for _, inst := range a.options.FleetTargets {
		instances = append(instances, inst)
	}
	for _, snap := range a.liveSnapshots {
		snaps = append(snaps, snap)
		instances = append(instances, snap.Instance)
	}
	if len(instances) == 0 && a.source.Demo != nil && len(a.sentinelClients) == 0 {
		demoSnap := snapshotReader(a.source.Demo, "demo")
		demoSnap.Instance.Coverage = m.CoverageComplete
		snaps = append(snaps, demoSnap)
		instances = append(instances, demoSnap.Instance)
	}
	return snaps, instances
}

func (a *Model) fleetServersRows() (string, []tableRow, string) {
	header := "NDX Sentinel Fleet (:servers  :kits  :runs)"
	snaps, instances := a.effectiveFleetSnapshots()
	if len(instances) == 0 {
		if len(a.sentinelClients) > 0 {
			msg := a.supervision
			if msg == "" {
				msg = "Reading NDX Sentinel..."
			}
			return header, nil, msg
		}
		return header, nil, "No Sentinel targets configured. Use Demo Mode, --sentinel-profile, or FleetTargets."
	}

	snapByTarget := make(map[string]sentinelSnapshot, len(snaps))
	for _, s := range snaps {
		key := s.Instance.TargetID + "|" + s.Instance.Name
		snapByTarget[key] = s
	}

	rows := make([]tableRow, 0, len(instances))
	for _, inst := range instances {
		name := inst.Name
		if name == "" {
			name = inst.TargetID
		}
		ed := console.FormatEdition(inst.Edition)
		transport := emptyDash(inst.Transport)
		cov := inst.Coverage.Label()
		health := "degraded"
		if inst.Healthy && inst.Ready {
			health = "ready"
		} else if inst.Healthy {
			health = "healthy"
		} else if inst.Error != "" {
			health = "error"
		}
		summary := fmt.Sprintf("%-12s %-26s via=%-9s cov=%-10s kits=%d %s",
			name, ed, transport, cov, inst.KitCount, health)

		var detail strings.Builder
		if snap, ok := snapByTarget[inst.TargetID+"|"+inst.Name]; ok && snap.Report != "" {
			detail.WriteString(snap.Report)
		} else {
			fmt.Fprintf(&detail, "%s · Instance: %s (%s)\n", ed, name, emptyDash(inst.TargetID))
			fmt.Fprintf(&detail, "Transport: %s · Coverage: %s · Healthy: %t · Ready: %t\n", transport, cov, inst.Healthy, inst.Ready)
			fmt.Fprintf(&detail, "Ledger: %t · Mesh Ingress: %t · Kits: %d · Flows: %d · Load Errors: %d\n",
				inst.LedgerAvailable, inst.MeshIngress, inst.KitCount, inst.FlowCount, inst.LoadErrorCount)
			if inst.Version != "" || inst.Build != "" {
				fmt.Fprintf(&detail, "Version: %s (build %s)\n", emptyDash(inst.Version), emptyDash(inst.Build))
			}
			if inst.Principal != "" || inst.Harness != "" {
				fmt.Fprintf(&detail, "Principal: %s · Harness: %s\n", emptyDash(inst.Principal), emptyDash(inst.Harness))
			}
			if len(inst.Capabilities) > 0 {
				var caps []string
				for k, on := range inst.Capabilities {
					if on {
						caps = append(caps, k)
					}
				}
				fmt.Fprintf(&detail, "Capabilities: %s\n", strings.Join(caps, ", "))
			}
			fmt.Fprintf(&detail, "License: %s\n", console.LicenseSummary(inst.License))
			if inst.Error != "" {
				fmt.Fprintf(&detail, "Error: %s\n", inst.Error)
			}
		}

		search := strings.Join([]string{
			inst.TargetID, inst.Name, ed, inst.Edition, transport, cov, health,
			console.LicenseSummary(inst.License), inst.Principal, inst.Harness, inst.Error,
		}, " ")
		rows = append(rows, tableRow{
			ID:         inst.TargetID + "/" + name,
			Summary:    summary,
			Detail:     strings.TrimRight(detail.String(), "\n"),
			SearchText: search,
		})
	}

	footer := "Enter inspect  / filter"
	if a.source.Demo != nil {
		footer = "n advance demo step  Enter inspect  / filter"
	}
	// Show active supervision detail inline below the table when a single instance or selected snapshot is present.
	filtered := filterRows(rows, a.filter)
	if len(filtered) > 0 {
		sel := clampIndex(a.rowIdx, len(filtered))
		footer = filtered[sel].Detail + "\n" + footer
	} else if a.supervision != "" {
		footer = a.supervision + "\n" + footer
	}
	return header, rows, footer
}

func (a *Model) effectiveCatalogKits() []m.CatalogKit {
	var kits []m.CatalogKit
	kits = append(kits, a.options.CatalogKits...)
	for _, snap := range a.liveSnapshots {
		kits = append(kits, snap.Kits...)
	}
	if len(kits) == 0 && a.source.Demo != nil && len(a.sentinelClients) == 0 {
		snap := snapshotReader(a.source.Demo, "demo")
		kits = append(kits, snap.Kits...)
	}
	return kits
}

func (a *Model) fleetKitsRows() (string, []tableRow, string) {
	header := "NDX Sentinel Kit Catalog (:kits  :servers  :runs)"
	kits := a.effectiveCatalogKits()
	if len(kits) == 0 {
		return header, nil, "No kits discovered yet. Press r to refresh or check :servers."
	}
	rows := make([]tableRow, 0, len(kits))
	for _, k := range kits {
		name := k.DisplayName
		if name == "" {
			name = k.KitName
		}
		if k.Namespace != "" && !strings.Contains(name, ".") {
			name = k.Namespace + "." + name
		}
		state := "enabled"
		if k.LoadError != "" {
			state = "LOAD_ERROR"
		} else if !k.Enabled {
			state = "disabled"
		}
		rev := k.Revision
		if rev == "" {
			rev = k.Version
		}
		summary := fmt.Sprintf("%-22s rev=%-14s %-10s target=%s", name, emptyDash(rev), state, emptyDash(k.Ref.TargetID))
		var d strings.Builder
		fmt.Fprintf(&d, "Kit: %s (ID: %s)\n", name, emptyDash(k.Ref.ID))
		fmt.Fprintf(&d, "Target: %s · State: %s · Revision: %s\n", emptyDash(k.Ref.TargetID), state, emptyDash(rev))
		if k.Description != "" {
			fmt.Fprintf(&d, "Description: %s\n", k.Description)
		}
		fmt.Fprintf(&d, "Public: %t · Protected: %t · UI: %t (pages=%d forms=%d)\n", k.Public, k.Protected, k.HasUI, k.PageCount, k.FormCount)
		if len(k.Origins) > 0 {
			fmt.Fprintf(&d, "Origins: %s\n", strings.Join(k.Origins, ", "))
		}
		if len(k.SecretRefs) > 0 {
			fmt.Fprintf(&d, "Secret Refs: %s\n", strings.Join(k.SecretRefs, ", "))
		}
		if len(k.Triggers) > 0 || len(k.Stores) > 0 {
			fmt.Fprintf(&d, "Triggers: %s · Stores: %s\n", emptyDash(strings.Join(k.Triggers, ", ")), emptyDash(strings.Join(k.Stores, ", ")))
		}
		if k.LoadError != "" {
			fmt.Fprintf(&d, "Load Error: %s\n", k.LoadError)
		}
		search := strings.Join([]string{
			name, k.KitName, k.Namespace, k.DisplayName, rev, state, k.Ref.TargetID,
			strings.Join(k.Origins, " "), strings.Join(k.SecretRefs, " "), k.LoadError,
		}, " ")
		rows = append(rows, tableRow{
			ID:         k.Ref.TargetID + "/" + name,
			Summary:    summary,
			Detail:     strings.TrimRight(d.String(), "\n"),
			SearchText: search,
		})
	}
	return header, rows, "Enter inspect kit  / filter"
}

func (a *Model) effectiveExecutions() ([]m.ExecutionRecord, map[string][]m.ExecutionLogLine) {
	var runs []m.ExecutionRecord
	logs := map[string][]m.ExecutionLogLine{}
	runs = append(runs, a.options.Executions...)
	for id, lines := range a.options.ExecutionLogs {
		logs[id] = append([]m.ExecutionLogLine(nil), lines...)
	}
	for _, snap := range a.liveSnapshots {
		runs = append(runs, snap.Runs...)
		for id, lines := range snap.Logs {
			logs[id] = append([]m.ExecutionLogLine(nil), lines...)
		}
	}
	if len(runs) == 0 && a.source.Demo != nil && len(a.sentinelClients) == 0 {
		snap := snapshotReader(a.source.Demo, "demo")
		runs = append(runs, snap.Runs...)
		for id, lines := range snap.Logs {
			logs[id] = lines
		}
	}
	return runs, logs
}

func (a *Model) fleetRunsRows() (string, []tableRow, string) {
	runs, logs := a.effectiveExecutions()
	total := len(runs)
	if total == 0 {
		return "NDX Sentinel Executions (:runs  :servers  :kits)", nil, "No executions recorded yet. Press r to refresh."
	}

	allRows := make([]tableRow, 0, total)
	for _, r := range runs {
		summary := fmt.Sprintf("%-14s %-16s flow=%-12s status=%s", r.ExecutionID, emptyDash(r.Kit), emptyDash(r.Flow), emptyDash(r.Status))
		var d strings.Builder
		fmt.Fprintf(&d, "Execution: %s · Status: %s\n", r.ExecutionID, emptyDash(r.Status))
		fmt.Fprintf(&d, "Kit: %s (%s) · Flow: %s\n", emptyDash(r.Kit), emptyDash(r.Revision), emptyDash(r.Flow))
		if r.Principal != "" || r.Scope != "" {
			fmt.Fprintf(&d, "Principal: %s · Scope: %s\n", emptyDash(r.Principal), emptyDash(r.Scope))
		}
		if r.OperationID != "" || r.IntentDigest != "" {
			fmt.Fprintf(&d, "Operation ID: %s · Intent Digest: %s\n", emptyDash(r.OperationID), emptyDash(r.IntentDigest))
		}
		if r.ErrorCode != "" || r.ErrorMessage != "" {
			fmt.Fprintf(&d, "Error: %s %s\n", r.ErrorCode, r.ErrorMessage)
		}
		d.WriteString("Execution Logs:")
		if lines := logs[r.ExecutionID]; len(lines) > 0 {
			for _, ln := range lines {
				lvl := ln.Level
				if lvl == "" {
					lvl = "info"
				}
				fmt.Fprintf(&d, "\n  [%s] %s", lvl, ln.Message)
			}
		} else {
			d.WriteString("\n  No log snapshot available")
		}
		search := strings.Join([]string{r.ExecutionID, r.Kit, r.Flow, r.Status, r.Principal, r.OperationID, r.ErrorCode, r.ErrorMessage}, " ")
		allRows = append(allRows, tableRow{
			ID:         r.ExecutionID,
			Summary:    summary,
			Detail:     d.String(),
			SearchText: search,
		})
	}

	filtered := filterRows(allRows, a.filter)
	totalPages := max(1, (len(filtered)+runsPerPage-1)/runsPerPage)
	page := min(max(0, a.runPage), totalPages-1)
	start := page * runsPerPage
	end := min(len(filtered), start+runsPerPage)
	pageRows := filtered[start:end]

	header := fmt.Sprintf("NDX Sentinel Executions (:runs · page %d/%d · %d total)", page+1, totalPages, len(filtered))
	footer := "[ / ] page  Enter inspect logs  / filter"
	if a.source.Demo != nil {
		footer = "n advance demo step  " + footer
	}
	if len(pageRows) > 0 {
		sel := clampIndex(a.rowIdx, len(pageRows))
		footer = pageRows[sel].Detail + "\n" + footer
	}
	// Note: return pageRows as the displayed rows (already filtered) when paginated,
	// or return allRows when a.filter is applied in renderTable. Here we handle pagination
	// directly and return already-filtered rows by passing a marker via fleetRunsRender.
	return header, pageRows, footer
}

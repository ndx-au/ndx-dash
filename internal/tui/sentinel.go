package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
)

type runView string
type pollRun struct{}

func (a *Model) loadRun() tea.Cmd {
	if a.live == nil || a.loading {
		return nil
	}
	a.loading = true
	if a.supervision == "" {
		a.supervision = "Reading NDX Sentinel…"
	}
	client := a.live
	return func() tea.Msg { return renderRun(client) }
}

func renderRun(reader sentinel.Reader) runView {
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
	if caps.Freshness != m.Fresh || kit.Freshness != m.Fresh || flow.Freshness != m.Fresh || run.Freshness != m.Fresh || license.Freshness != m.Fresh {
		return "NDX Sentinel data unavailable · r retry"
	}
	c, k, e, l := caps.Value, kit.Value, run.Value, license.Value
	var b strings.Builder
	if caps.Verification == m.Unverified {
		b.WriteString("! Unverified transport\n")
	}
	srcLabel := "LIVE · " + caps.Provenance.ProfileID
	if caps.Provenance.SourceKind == m.SourceDemo {
		srcLabel = "DEMO · Synthetic"
	}
	fmt.Fprintf(&b, "%s  |  Instance: %s  |  Source: %s\n", m.EditionLabel(c.Identity.Product), c.Identity.ID, srcLabel)
	fmt.Fprintf(&b, "Capabilities: %s  (Ledger: %t · Dynamic triggers: %t)\n", strings.Join(c.Features, ", "), c.DurableLedger, c.DynamicTriggers)
	fmt.Fprintf(&b, "Kit & Flow:   %s %s / %s\n", k.Name, k.Revision, flow.Value.Name)
	fmt.Fprintf(&b, "Origins:      %s\n", strings.Join(k.Origins, ", "))
	fmt.Fprintf(&b, "Secret:       %s\n", k.SecretRef)
	fmt.Fprintf(&b, "Triggers:     %s · Stores: %s\n", strings.Join(k.Triggers, ", "), strings.Join(k.Stores, ", "))
	fmt.Fprintf(&b, "License:      %s / %s · %s", l.Tier, l.Edition, l.Status)
	if !l.Expires.IsZero() {
		fmt.Fprintf(&b, " · expires %s", l.Expires.Format(time.DateOnly))
	}
	if !l.Grace.IsZero() {
		fmt.Fprintf(&b, " · grace %s", l.Grace.Format(time.DateOnly))
	}
	fmt.Fprintf(&b, "\n\nRun Details:  %s · Flow %s · Durable %t · Status: %s\nExecution Logs:", e.ID, e.Flow, e.Durable, e.Status)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var logs <-chan m.Observation[m.LogEntry]
	if ok {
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
	return runView(b.String() + "\n" + strings.Join(lines, "\n"))
}

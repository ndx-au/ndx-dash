package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
)

type reviewResult struct {
	rows    []m.ApprovalRequest
	message string
	reload  bool
}

func (a *Model) reviewProvenance() m.Provenance {
	if a.hermesClient != nil {
		return a.hermesClient.Source()
	}
	if a.source.Demo != nil {
		return a.source.Demo.Source()
	}
	return a.obs.Provenance
}

func (a *Model) readReviews() tea.Cmd {
	c, ok := a.source.Reviewer.(*hermes.Client)
	if !ok || a.reviewing {
		return nil
	}
	a.reviewing = true
	return func() tea.Msg {
		rows, e := c.List()
		out := reviewResult{reload: true}
		if e != nil {
			out.message = e.Error()
			return out
		}
		for _, r := range rows {
			if r.Pending {
				out.rows = append(out.rows, r)
			}
		}
		return out
	}
}

func (a *Model) currentReview() (m.ApprovalRequest, time.Time) {
	if a.source.Demo != nil && a.hermesClient == nil {
		o := a.source.Demo.Request()
		return o.Value, o.ObservedAt
	}
	if a.selected < len(a.rows) {
		return a.rows[a.selected], time.Now()
	}
	return m.ApprovalRequest{}, time.Time{}
}

func (a *Model) reviewKey(key string) tea.Cmd {
	if a.reviewing {
		return nil
	}
	if key == "r" {
		a.confirm = ""
		return a.readReviews()
	}
	r, _ := a.currentReview()
	if r.ID == "" || r.Provenance != a.reviewProvenance() {
		return nil
	}
	if a.confirm != "" {
		yes := a.confirm == "approval"
		a.confirm = ""
		if key != "y" {
			return nil
		}
		reviewer := a.source.Reviewer
		submit := func() reviewResult {
			o, e := reviewer.Decide(r.Vote(yes))
			if e == demo.ErrReplay {
				return reviewResult{message: "ErrReplay · Decision already recorded. Execution has not started"}
			}
			if e != nil {
				return reviewResult{message: e.Error()}
			}
			if o.Value.Dispatched || o.Provenance != r.Provenance {
				return reviewResult{message: "Invalid receipt"}
			}
			return reviewResult{message: o.Value.Receipt()}
		}
		if a.source.Demo != nil && a.hermesClient == nil {
			a.receipt = submit().message
			return nil
		}
		a.reviewing = true
		return func() tea.Msg { return submit() }
	}
	a.offset = 0
	switch key {
	case "a":
		a.confirm = "approval"
	case "d":
		a.confirm = "denial"
	case "[", "]":
		if n := len(a.rows); n > 0 {
			delta := 1
			if key == "[" {
				delta = -1
			}
			a.selected = (a.selected + n + delta) % n
			a.receipt = ""
		}
	}
	return nil
}

func (a *Model) inbox() string {
	if a.reviewing {
		return "Contacting Hermes..."
	}
	r, now := a.currentReview()
	expectedProv := a.reviewProvenance()
	if r.ID == "" || r.Provenance != expectedProv {
		if len(a.options.Proposals) > 0 {
			return a.receipt
		}
		return "No pending C3 requests. Use --hermes-profile or Demo Mode.\n" + a.receipt
	}
	status := "Pending"
	if !r.Pending || a.receipt != "" {
		status = "Review"
	}
	mode := "LIVE decision"
	prompt := "a approve   d deny   [ ] select request"
	if a.source.Demo != nil && a.hermesClient == nil {
		mode = "SIMULATED decision (Demo)"
		prompt = "a simulate approval   d simulate denial   x reset   t advance clock"
	}
	if a.confirm != "" {
		prompt = "Confirm " + a.confirm + " for " + r.ID + "? y confirm / Esc cancel"
	}
	return fmt.Sprintf("%s C3 · Human approval required (%s) · %s %s\nC3 = high-impact action needing human sign-off. Approval records consent only and does not start execution.\n%s\nRequested by: %s   Target: %s\nAction: %s\nKit: %s   Allowed origin: %s   Secret: %s\nProfile: %s / %s · Generation %d\nIntent digest: %s\nExpires: %s (%s remaining)\n%s",
		status, mode, r.Issuer, r.ID, prompt, r.Requester, r.Target, r.Operation, r.KitRevision, r.AllowedOrigin, r.SecretRef, r.ProfileID, r.Provenance.InstanceID, r.Provenance.Generation, r.IntentDigest, r.Expires.Format(time.RFC3339), max(0, r.Expires.Sub(now).Round(time.Second)), a.receipt)
}

func (a *Model) reviewRows() (string, []tableRow, string) {
	header := a.inbox()
	if len(a.options.Proposals) == 0 {
		return header, nil, ""
	}
	rows := make([]tableRow, 0, len(a.options.Proposals))
	unknownCount := 0
	for _, p := range a.options.Proposals {
		statusLabel := p.Status
		recovery := ""
		if strings.EqualFold(p.Status, "unknown_outcome") {
			unknownCount++
			statusLabel = "UNKNOWN_OUTCOME (RECOVERY)"
			recovery = "RECOVERY REQUIRED: Submission outcome is unknown (timeout or transport drop). Do NOT blindly resubmit; verify operation_id / execution_id / intent_digest on target " + emptyDash(p.TargetID) + " before taking action."
		}
		summary := fmt.Sprintf("%-14s %-16s %-26s kit=%-14s target=%s",
			p.ProposalID, emptyDash(p.Consequence), statusLabel, emptyDash(p.Kit), emptyDash(p.TargetID))
		var d strings.Builder
		fmt.Fprintf(&d, "Proposal: %s · Status: %s · Consequence: %s\n", p.ProposalID, statusLabel, emptyDash(p.Consequence))
		if recovery != "" {
			fmt.Fprintf(&d, "! %s\n", recovery)
		}
		fmt.Fprintf(&d, "Target: %s · Kit: %s (%s) · Operation: %s\n", emptyDash(p.TargetID), emptyDash(p.Kit), emptyDash(p.Revision), emptyDash(p.Operation))
		if p.Principal != "" || p.Harness != "" {
			fmt.Fprintf(&d, "Principal: %s · Harness: %s · Scope: %s\n", emptyDash(p.Principal), emptyDash(p.Harness), emptyDash(p.Scope))
		}
		fmt.Fprintf(&d, "Operation ID: %s · Execution ID: %s\n", emptyDash(p.OperationID), emptyDash(p.ExecutionID))
		fmt.Fprintf(&d, "Intent Digest: %s\n", emptyDash(p.IntentDigest))
		if p.ErrorCode != "" || p.ErrorMessage != "" {
			fmt.Fprintf(&d, "Error: %s %s\n", p.ErrorCode, p.ErrorMessage)
		}
		if len(p.Effects) > 0 {
			var eff []string
			for _, e := range p.Effects {
				eff = append(eff, e.Kind+":"+e.Value)
			}
			fmt.Fprintf(&d, "Effects: %s\n", strings.Join(eff, ", "))
		}
		if p.DiffText != "" {
			fmt.Fprintf(&d, "Diff:\n%s\n", p.DiffText)
		}
		search := strings.Join([]string{
			p.ProposalID, p.TargetID, p.Kit, p.Operation, p.Status, statusLabel,
			p.Consequence, p.OperationID, p.ExecutionID, p.IntentDigest, p.ErrorCode, p.ErrorMessage, p.Principal,
		}, " ")
		rows = append(rows, tableRow{
			ID:         p.ProposalID,
			Summary:    summary,
			Detail:     strings.TrimRight(d.String(), "\n"),
			SearchText: search,
		})
	}
	pHeader := "Reviews & Proposals (:reviews)"
	if unknownCount > 0 {
		pHeader += fmt.Sprintf("  ! %d unknown_outcome recovery item(s)", unknownCount)
	}
	if strings.TrimSpace(header) != "" {
		pHeader = header + "\n" + pHeader
	}
	return pHeader, rows, "Enter inspect proposal & recovery details  / filter"
}

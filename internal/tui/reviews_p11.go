package tui

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
)

// OperatorReviewsMsg delivers an asynchronously loaded Sentinel Companion P23
// proposal snapshot to the Bubble Tea model.
type OperatorReviewsMsg struct {
	TargetID  string
	Items     []m.ProposalItem
	Truncated bool
	Err       error
}

// OperatorDecisionReceipt records a completed P23 operator approval or denial
// without ever caching the operator passphrase or dispatching execution.
type OperatorDecisionReceipt struct {
	Proposal   m.ProposalItem
	Decision   string
	Dispatched bool
	Message    string
}

// OperatorDecisionMsg delivers the result of an interactive P23 decision call.
type OperatorDecisionMsg struct {
	Receipt OperatorDecisionReceipt
	Err     error
}

// LoadOperatorReviewsCmd fetches operator proposals over the private Companion socket.
func LoadOperatorReviewsCmd(client *operator.Client) tea.Cmd {
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		res, err := client.ListProposals(ctx)
		if err != nil {
			return OperatorReviewsMsg{TargetID: client.TargetID(), Err: err}
		}
		return OperatorReviewsMsg{
			TargetID:  client.TargetID(),
			Items:     operator.ToModelProposals(client.TargetID(), res.Proposals),
			Truncated: res.Truncated,
		}
	}
}

// ExecuteOperatorDecision performs the P23 two-step challenge + passphrase decision
// flow directly against the private Companion operator socket without caching or
// logging the passphrase.
func ExecuteOperatorDecision(ctx context.Context, client *operator.Client, proposalID, action, passphrase, reason string) (OperatorDecisionReceipt, error) {
	if client == nil {
		return OperatorDecisionReceipt{}, operator.ErrInvalidConfig
	}
	if action != "approve" && action != "deny" {
		return OperatorDecisionReceipt{}, operator.ErrInvalidAction
	}
	if passphrase == "" {
		return OperatorDecisionReceipt{}, operator.ErrInvalidDecision
	}
	ch, err := client.BeginChallenge(ctx, proposalID, action)
	if err != nil {
		return OperatorDecisionReceipt{}, err
	}
	decision := operator.Decision{
		ChallengeID:  ch.ChallengeID,
		IntentDigest: ch.IntentDigest,
		Passphrase:   passphrase,
		Reason:       reason,
	}
	doc, err := client.Decide(ctx, proposalID, action, decision)
	decision.Passphrase = ""
	if err != nil {
		return OperatorDecisionReceipt{}, err
	}
	item := operator.ToModelProposal(client.TargetID(), doc)
	msg := "Denial recorded (" + operator.AuthorityCompanion + ") · Execution has not started"
	if action == "approve" {
		msg = "Approval recorded (" + operator.AuthorityCompanion + ") · Execution has not started (client must separately call /apply)"
	}
	return OperatorDecisionReceipt{
		Proposal:   item,
		Decision:   doc.Status,
		Dispatched: false,
		Message:    msg,
	}, nil
}

// SubmitOperatorDecisionCmd wraps ExecuteOperatorDecision in a Bubble Tea command.
func SubmitOperatorDecisionCmd(client *operator.Client, proposalID, action, passphrase, reason string) tea.Cmd {
	if client == nil {
		return nil
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		receipt, err := ExecuteOperatorDecision(ctx, client, proposalID, action, passphrase, reason)
		return OperatorDecisionMsg{Receipt: receipt, Err: err}
	}
}

// RenderOperatorReviewRows formats an operator.ListResult into TUI table rows,
// header alerts (truncation & unknown_outcome recovery), and footer guidance.
func RenderOperatorReviewRows(res operator.ListResult, targetID string, now time.Time) (string, []tableRow, string) {
	items := operator.ToModelProposals(targetID, res.Proposals)
	return RenderProposalReviewRows(items, res.Truncated, now)
}

// RenderProposalReviewRows renders P23 multi-file proposal diffs, declared effects,
// unknown_outcome recovery alerts, and truncation banners into TUI table rows.
func RenderProposalReviewRows(items []m.ProposalItem, truncated bool, now time.Time) (string, []tableRow, string) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rows := make([]tableRow, 0, len(items))
	pendingCount := 0
	unknownCount := 0
	for _, p := range items {
		if p.Status == "pending_review" {
			pendingCount++
		}
		statusLabel := formatProposalStatus(p.Status)
		recovery := ""
		if operator.IsUnknownOutcome(p.Status) {
			unknownCount++
			recovery = fmt.Sprintf("RECOVERY REQUIRED: Proposal %s has unknown_outcome. Do NOT blindly resubmit; verify operation_id=%s execution_id=%s intent_digest=%s on target %s.",
				SanitizeTerminalText(p.ProposalID),
				emptyDash(SanitizeTerminalText(p.OperationID)),
				emptyDash(SanitizeTerminalText(p.ExecutionID)),
				emptyDash(SanitizeTerminalText(p.IntentDigest)),
				emptyDash(SanitizeTerminalText(p.TargetID)))
		}
		summary := fmt.Sprintf("%-26s %-4s %-28s kit=%-16s files=%d target=%s",
			SanitizeTerminalText(p.ProposalID),
			emptyDash(SanitizeTerminalText(p.Consequence)),
			statusLabel,
			emptyDash(SanitizeTerminalText(p.Kit)),
			len(p.Files),
			emptyDash(SanitizeTerminalText(p.TargetID)))

		detail := RenderProposalDetail(p, recovery, now)
		searchParts := []string{
			p.ProposalID, p.TargetID, p.Kit, p.Operation, p.Status, statusLabel,
			p.Consequence, p.OperationID, p.ExecutionID, p.IntentDigest,
			p.ErrorCode, p.ErrorMessage, p.Principal, p.Harness, p.Authority,
		}
		for _, f := range p.Files {
			searchParts = append(searchParts, f.Path)
		}
		for _, e := range p.Effects {
			searchParts = append(searchParts, e.Kind, e.Value)
		}
		rows = append(rows, tableRow{
			ID:         p.ProposalID,
			Summary:    summary,
			Detail:     detail,
			SearchText: strings.Join(searchParts, " "),
		})
	}

	var hdr strings.Builder
	fmt.Fprintf(&hdr, "Sentinel Companion Operator Reviews (:reviews) · %d pending · %d total", pendingCount, len(items))
	if unknownCount > 0 {
		fmt.Fprintf(&hdr, "\n! RECOVERY ALERT: %d unknown_outcome proposal(s) require inspection before any retry", unknownCount)
	}
	if truncated {
		fmt.Fprintf(&hdr, "\n! TRUNCATED WINDOW: Operator returned %d proposals without a continuation cursor; older pending or recovery proposals may be hidden", operator.MaxOperatorListWindow)
	}
	footer := "Enter inspect multi-file diff & effects  a approve (interactive passphrase)  d deny  / filter"
	return hdr.String(), rows, footer
}

// RenderProposalDetail renders a sanitized multi-file diff, declared effects,
// authority badge, and recovery warning for a single P23 proposal.
func RenderProposalDetail(p m.ProposalItem, recovery string, now time.Time) string {
	var d strings.Builder
	authority := p.Authority
	if authority == "" {
		authority = operator.AuthorityCompanion
	}
	fmt.Fprintf(&d, "Proposal: %s · Status: %s · Consequence: %s\n",
		SanitizeTerminalText(p.ProposalID),
		formatProposalStatus(p.Status),
		emptyDash(SanitizeTerminalText(p.Consequence)))
	fmt.Fprintf(&d, "Authority: %s", SanitizeTerminalText(authority))
	if p.LegacyHermes {
		d.WriteString(" [LEGACY OPT-IN]")
	}
	d.WriteString("\n")
	if recovery != "" {
		fmt.Fprintf(&d, "! %s\n", recovery)
	}
	fmt.Fprintf(&d, "Target: %s · Kit: %s (%s) · Operation: %s\n",
		emptyDash(SanitizeTerminalText(p.TargetID)),
		emptyDash(SanitizeTerminalText(p.Kit)),
		emptyDash(SanitizeTerminalText(p.Revision)),
		emptyDash(SanitizeTerminalText(p.Operation)))
	fmt.Fprintf(&d, "Principal: %s · Harness: %s · Scope: %s\n",
		emptyDash(SanitizeTerminalText(p.Principal)),
		emptyDash(SanitizeTerminalText(p.Harness)),
		emptyDash(SanitizeTerminalText(p.Scope)))
	fmt.Fprintf(&d, "Operation ID: %s · Execution ID: %s\n",
		emptyDash(SanitizeTerminalText(p.OperationID)),
		emptyDash(SanitizeTerminalText(p.ExecutionID)))
	fmt.Fprintf(&d, "Intent Digest: %s\n", emptyDash(SanitizeTerminalText(p.IntentDigest)))
	if !p.ExpiresAt.IsZero() {
		rem := p.ExpiresAt.Sub(now).Round(time.Second)
		if rem < 0 {
			rem = 0
		}
		fmt.Fprintf(&d, "Expires: %s (%s remaining)\n", p.ExpiresAt.UTC().Format(time.RFC3339), rem)
	}
	if p.Approver != "" || p.ApprovalChannel != "" || p.DecisionReason != "" {
		fmt.Fprintf(&d, "Decision: approver=%s channel=%s reason=%s\n",
			emptyDash(SanitizeTerminalText(p.Approver)),
			emptyDash(SanitizeTerminalText(p.ApprovalChannel)),
			emptyDash(SanitizeTerminalText(p.DecisionReason)))
	}
	if p.ErrorCode != "" || p.ErrorMessage != "" {
		fmt.Fprintf(&d, "Error: %s %s\n",
			SanitizeTerminalText(p.ErrorCode),
			SanitizeTerminalText(p.ErrorMessage))
	}
	if len(p.Files) > 0 {
		fmt.Fprintf(&d, "Files (%d):\n", len(p.Files))
		for _, f := range p.Files {
			mode := "modify"
			if f.Absent {
				mode = "create (absent)"
			}
			fmt.Fprintf(&d, "  - %s [%s] etag=%s\n",
				SanitizeTerminalText(f.Path),
				mode,
				emptyDash(SanitizeTerminalText(f.ExpectedETag)))
		}
	}
	if len(p.Effects) > 0 {
		d.WriteString("Declared Effects:\n")
		for _, e := range p.Effects {
			fmt.Fprintf(&d, "  - %s: %s\n", SanitizeTerminalText(e.Kind), SanitizeTerminalText(e.Value))
		}
	} else {
		d.WriteString("Declared Effects: none\n")
	}
	if p.DiffText != "" {
		fmt.Fprintf(&d, "Unified Diff:\n%s\n", SanitizeTerminalText(p.DiffText))
	}
	return strings.TrimRight(d.String(), "\n")
}

// SanitizeTerminalText replaces non-printable control characters (other than \n and \t)
// so untrusted proposal content cannot inject terminal escape sequences.
func SanitizeTerminalText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' || unicode.IsPrint(r) {
			return r
		}
		return unicode.ReplacementChar
	}, s)
}

func formatProposalStatus(status string) string {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "pending_review":
		return "PENDING_REVIEW"
	case "unknown_outcome":
		return "UNKNOWN_OUTCOME (RECOVERY)"
	case "approved":
		return "APPROVED (NOT DISPATCHED)"
	case "denied":
		return "DENIED"
	default:
		if strings.TrimSpace(status) == "" {
			return "—"
		}
		return strings.ToUpper(strings.TrimSpace(status))
	}
}

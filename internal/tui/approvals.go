package tui

import (
	"fmt"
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
	if a.source.Demo != nil {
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
	if r.ID == "" || r.Provenance != a.obs.Provenance {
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
		if a.source.Demo != nil {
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
		return "Contacting Hermes…"
	}
	r, now := a.currentReview()
	if r.ID == "" || r.Provenance != a.obs.Provenance {
		return "No pending C3 requests. Use --hermes-profile or Demo Mode.\n" + a.receipt
	}
	status := "Pending"
	if !r.Pending || a.receipt != "" {
		status = "Review"
	}
	mode := "LIVE decision"
	prompt := "a approve   d deny   [ ] select request"
	if a.source.Demo != nil {
		mode = "SIMULATED decision (Demo)"
		prompt = "a simulate approval   d simulate denial   x reset   t advance clock"
	}
	if a.confirm != "" {
		prompt = "Confirm " + a.confirm + " for " + r.ID + "? y confirm / Esc cancel"
	}
	return fmt.Sprintf("%s C3 · Human approval required (%s) · %s %s\nC3 = high-impact action needing human sign-off. Approval records consent only and does not start execution.\n%s\nRequested by: %s   Target: %s\nAction: %s\nKit: %s   Allowed origin: %s   Secret: %s\nProfile: %s / %s · Generation %d\nIntent digest: %s\nExpires: %s (%s remaining)\n%s", status, mode, r.Issuer, r.ID, prompt, r.Requester, r.Target, r.Operation, r.KitRevision, r.AllowedOrigin, r.SecretRef, r.ProfileID, r.Provenance.InstanceID, r.Provenance.Generation, r.IntentDigest, r.Expires.Format(time.RFC3339), max(0, r.Expires.Sub(now).Round(time.Second)), a.receipt)
}

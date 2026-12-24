// Package tui presents read-only mesh observations in a Bubble Tea terminal.
package tui

import (
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/hints"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
)

type Options struct {
	Hermes         string
	Profile        string
	Clusters       []app.Cluster
	ASCII, NoColor bool
	Prefs          string
}
type Model struct {
	rows                               []m.ApprovalRequest
	selected                           int
	confirm, receipt                   string
	reviewing                          bool
	live                               *sentinel.Client
	clusters                           *app.ClusterRegistry
	activeCluster                      string
	supervision                        string
	loading                            bool
	source                             console.Source
	options                            Options
	store                              preferences.Store
	settings                           preferences.Settings
	obs                                ndxip.Observation
	width, height, page, offset, topic int
	help, editing                      bool
	input, notice                      string
	query                              *m.Query
}

func New(s console.Source, opt Options) (*Model, error) {
	opt.NoColor = opt.NoColor || os.Getenv("NO_COLOR") != ""
	a := &Model{source: s, options: opt, width: 80, height: 24, settings: preferences.Settings{HintsEnabled: true}}
	var err error
	if opt.Prefs != "" {
		a.store = preferences.Store{Path: opt.Prefs, Principal: "local"}
		a.settings, err = a.store.Load()
		if err != nil {
			return nil, err
		}
	}
	if len(opt.Clusters) > 0 {
		if opt.Hermes != "" || opt.Profile != "" || s.Demo != nil || s.Bundle != "" {
			return nil, fmt.Errorf("select a single source")
		}
		reg, e := app.NewClusterRegistry(events.New(64), opt.Clusters...)
		if e != nil {
			return nil, e
		}
		c, p, e := reg.Switch(opt.Clusters[0].ID)
		if e != nil {
			return nil, e
		}
		a.clusters = reg
		a.activeCluster = c.Name
		if c.BundlePath == "" || c.PinPath == "" {
			return nil, app.ErrUnsupportedCluster
		}
		a.source = console.Source{Bundle: c.BundlePath, Pin: c.PinPath}
		a.obs, err = a.source.Read(nil)
		if err != nil {
			return nil, err
		}
		a.obs.Provenance = p
		if err := a.clusters.SetSnapshot(p, a.obs); err != nil {
			return nil, err
		}
		rawPin, pinErr := os.ReadFile(c.PinPath)
		if pinErr != nil {
			return nil, pinErr
		}
		if err := a.clusters.SetPin(p, string(rawPin)); err != nil {
			return nil, err
		}
		return a, nil
	}
	if opt.Hermes != "" {
		if opt.Profile != "" || s.Demo != nil || s.Bundle != "" {
			return nil, fmt.Errorf("select a single source")
		}
		client, e := hermes.Load(opt.Hermes)
		if e != nil {
			return nil, e
		}
		a.source.Reviewer = client
		a.obs = m.Observe(client.Source(), time.Now(), m.Topology{})
		a.page = 4
		return a, nil
	}
	if opt.Profile != "" {
		if s.Demo != nil || s.Bundle != "" {
			return nil, fmt.Errorf("select a single source")
		}
		a.live, err = sentinel.Load(opt.Profile)
		if err != nil {
			return nil, err
		}
		a.obs = m.Observe(a.live.Source(), time.Now(), m.Topology{})
		a.page = 3
	} else {
		a.obs, err = s.Read(nil)
	}
	return a, err
}

type tick time.Time

func (a *Model) Init() tea.Cmd {
	if a.options.Hermes != "" {
		return a.readReviews()
	}
	if a.live != nil {
		return a.loadRun()
	}
	if a.source.Demo != nil {
		return nil
	}
	return tea.Tick(time.Second, func(t time.Time) tea.Msg { return tick(t) })
}

func (a *Model) refresh() {
	if a.live != nil {
		return
	}
	o, err := a.source.Read(a.query)
	if err != nil {
		a.notice = "Refresh failed: " + err.Error()
		if a.clusters != nil {
			_, p, _ := a.clusters.Active()
			failed := m.Observe(p, time.Now(), m.Topology{})
			failed.Freshness = m.Unknown
			failed.Verification = m.Failed
			failed.Detail = err.Error()
			failed.Value.Admission = m.Evidence{Freshness: m.Unknown}.Explain()
			a.obs = failed
			return
		}
		a.obs.Freshness = m.Stale
		a.obs.Value.Admission = m.Evidence{Freshness: m.Stale}.Explain()
		return
	}
	if a.clusters != nil {
		_, p, _ := a.clusters.Active()
		o.Provenance = p
		if a.query == nil {
			if err := a.clusters.SetSnapshot(p, o); err != nil {
				a.notice = "Snapshot cache failed: " + err.Error()
				failed := m.Observe(p, time.Now(), m.Topology{})
				failed.Freshness = m.Unknown
				failed.Verification = m.Failed
				failed.Detail = err.Error()
				failed.Value.Admission = m.Evidence{Freshness: m.Unknown}.Explain()
				a.obs = failed
				return
			}
		}
	}
	a.obs = o
	a.notice = ""
}

func (a *Model) edit(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEsc:
		a.editing = false
		a.notice = ""
	case tea.KeyBackspace:
		r := []rune(a.input)
		if len(r) > 0 {
			a.input = string(r[:len(r)-1])
		}
	case tea.KeySpace:
		a.input += " "
	case tea.KeyRunes:
		a.input += string(k.Runes)
	case tea.KeyEnter:
		words := strings.Fields(strings.TrimPrefix(a.input, ":"))
		if len(words) > 0 && words[0] == "why" {
			words = words[1:]
		}
		q, err := console.Parse(words)
		if err != nil {
			a.notice = err.Error()
			return
		}
		a.query = &q
		a.editing = false
		a.page = 5
		a.offset = 0
		a.refresh()
	}
}

func (a *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch k := msg.(type) {
	case reviewResult:
		a.reviewing = false
		a.confirm = ""
		a.receipt = k.message
		if k.reload {
			a.rows = k.rows
			a.selected = 0
		}
		return a, nil
	case runView:
		a.supervision = string(k)
		a.loading = false
		return a, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return pollRun{} })
	case pollRun:
		if a.page == 3 {
			return a, a.loadRun()
		}
	case tick:
		// A static archive cannot renew itself. Reverify at expiry or on explicit refresh.
		now := time.Time(k)
		a.obs.SnapshotAge += now.Sub(a.obs.ObservedAt)
		a.obs.ObservedAt = now
		if a.obs.Freshness == m.Fresh {
			for _, item := range a.obs.Value.Expiry {
				if !item.Expires.After(now) {
					a.refresh()
					break
				}
			}
		}
		return a, a.Init()
	case tea.WindowSizeMsg:
		a.width = max(1, k.Width)
		a.height = max(1, k.Height)
	case tea.KeyMsg:
		key := k.String()
		if key == "ctrl+c" {
			return a, tea.Quit
		}
		if a.page == 4 && k.Paste {
			return a, nil
		}
		if a.editing {
			a.edit(k)
			return a, nil
		}
		// Bubble Tea can batch successive runes into one message.
		if k.Type == tea.KeyRunes && len(k.Runes) > 1 && !k.Paste {
			for _, r := range k.Runes {
				_, cmd := a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
				// Confirmation must arrive after the prompt has been displayed.
				if cmd != nil || a.confirm != "" {
					return a, cmd
				}
			}
			return a, nil
		}
		d := a.source.Demo
		if a.page == 4 && !a.help && a.source.Reviewer != nil {
			if a.confirm != "" || key == "a" || key == "d" || key == "[" || key == "]" || key == "r" {
				return a, a.reviewKey(key)
			}
		}
		if a.options.Hermes != "" && key == "r" {
			return a, a.readReviews()
		}
		switch key {
		case "q":
			return a, tea.Quit
		case "?", "esc":
			a.help = key == "?" && !a.help
			a.topic = 0
			a.offset = 0
		case "H", "h":
			a.settings.HintsEnabled = !a.settings.HintsEnabled
			if a.options.Prefs != "" {
				if err := a.store.Save(a.settings); err != nil {
					a.notice = "Could not save preferences"
				}
			}
		case "1", "2", "3", "4", "5", "6", "tab":
			a.help = false
			a.offset = 0
			if key == "tab" {
				a.page = (a.page + 1) % 6
			} else {
				a.page = int(key[0] - '1')
			}
			if a.page == 4 && a.options.Hermes != "" && len(a.rows) == 0 {
				return a, a.readReviews()
			}
			if a.page == 3 && a.live != nil {
				return a, a.loadRun()
			}
		case "n":
			if a.page == 3 && d != nil {
				d.AdvanceExecution()
			}
		case "w", ":":
			a.help = false
			a.editing = true
			a.offset = 0
			a.page = 5
			a.input = ""
			if key == "w" {
				a.input = "why "
			}
		case "down", "up":
			delta := 1
			if key == "up" {
				delta = -1
			}
			if a.help {
				a.topic = (a.topic + delta + len(hints.Catalog())) % len(hints.Catalog())
			} else {
				a.offset = min(max(0, a.offset+delta), len(a.content()))
			}
		case "r":
			if a.live != nil {
				return a, a.loadRun()
			}
			a.refresh()
		case "c":
			if a.clusters != nil && a.clusters.Count() > 1 {
				c, p, err := a.clusters.Next()
				if err != nil {
					a.notice = "Cluster switch failed: " + err.Error()
					return a, nil
				}
				a.activeCluster = c.Name
				a.query = nil
				a.offset = 0
				a.receipt = ""
				a.confirm = ""
				a.selected = 0
				a.notice = ""
				// Immediately clear prior cluster's observation so failed loads can never leak cross-cluster data.
				cleared := m.Observe(p, time.Now(), m.Topology{})
				cleared.Freshness = m.Unknown
				cleared.Verification = m.Failed
				cleared.Value.Admission = m.Evidence{Freshness: m.Unknown}.Explain()
				a.obs = cleared
				a.source = console.Source{Bundle: c.BundlePath, Pin: c.PinPath}
				if c.BundlePath == "" || c.PinPath == "" {
					a.notice = "Refresh failed: " + app.ErrUnsupportedCluster.Error()
					a.obs.Detail = app.ErrUnsupportedCluster.Error()
					return a, nil
				}
				a.refresh()
				if a.obs.Verification != m.Failed {
					rawPin, pinErr := os.ReadFile(c.PinPath)
					if pinErr == nil {
						pinErr = a.clusters.SetPin(p, string(rawPin))
					}
					if pinErr != nil {
						a.notice = "Pin cache failed: " + pinErr.Error()
						failed := m.Observe(p, time.Now(), m.Topology{})
						failed.Freshness = m.Unknown
						failed.Verification = m.Failed
						failed.Detail = pinErr.Error()
						failed.Value.Admission = m.Evidence{Freshness: m.Unknown}.Explain()
						a.obs = failed
					}
				}
			}
		case "v", "s", "t", "x":
			if d != nil {
				var feedback string
				switch key {
				case "v":
					next := !a.obs.Value.Edges[0].Revoked
					d.SetRevoked(next)
					if next {
						feedback = "Demo: revoked laptop -> crm (DNS record still visible)"
					} else {
						feedback = "Demo: restored laptop -> crm grant"
					}
				case "s":
					next := a.obs.Freshness != m.Stale
					d.SetStale(next)
					if next {
						feedback = "Demo: snapshot marked Stale (verdicts fail closed)"
					} else {
						feedback = "Demo: snapshot restored to Fresh"
					}
				case "t":
					d.Advance(time.Second * 15)
					feedback = "Demo: clock advanced +15s"
				case "x":
					d.Reset()
					a.receipt = ""
					feedback = "Demo: sample data reset to initial state"
				}
				a.refresh()
				if a.notice == "" {
					a.notice = feedback
				}
			}
		}
	}
	return a, nil
}

func (a *Model) content() string {
	o := a.obs
	if a.options.Hermes != "" && a.page != 4 {
		return "Hermes review profile selected. Press 5 for Approvals."
	}
	if a.live != nil && a.page != 3 && a.page != 5 {
		return "No mesh source selected"
	}
	switch a.page {
	case 3:
		if a.source.Demo != nil {
			return string(renderRun(a.source.Demo)) + "\nn advance demo step"
		}
		if a.live == nil {
			return "Select Demo Mode or --sentinel-profile"
		}
		return a.supervision
	case 0:
		return console.Overview(o) + "\n\n" + console.Radar(o)
	case 1:
		return console.Peers(o.Value)
	case 2:
		return console.DNS(o.Value) + "\n" + console.Radar(o)
	case 4:
		return a.inbox()
	default:
		if a.editing {
			return "why --from PEER --to PEER --service NAME [--action ACT] [--class N]\nEnter  evaluate    Esc  cancel\n\n:" + a.input + "_"
		}
		if a.query == nil {
			return "Press w to explain access. Example:\n:why laptop crm https"
		}
		q := a.query
		return fmt.Sprintf("%s -> %s   %s %s\n%s", q.From, q.To, q.Service, q.Action, console.WhyFor(q.From, q.To, q.Service, o.Value.Admission))
	}
}

func (a *Model) clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' {
			return r
		}
		if unicode.IsControl(r) || a.options.ASCII && r > 126 {
			return '-'
		}
		return r
	}, s)
}

func (a *Model) View() string {
	o := a.obs
	badge := console.Status(o).Source
	if o.Banner != "" {
		badge = o.Banner
	}
	if o.Freshness == m.Stale {
		badge += "  ! Stale"
	}
	revoked := o.Value.Admission.Verdict == "Revoked"
	for _, g := range o.Value.Edges {
		revoked = revoked || g.Revoked
	}
	if revoked {
		badge += "  ! Revoked"
	}
	if a.activeCluster != "" {
		badge += "  [" + a.activeCluster + "]"
	}
	nav := []string{"1 Overview", "2 Peers", "3 DNS & Expiry", "4 NDX Sentinel", "5 Approvals", "6 :why"}
	nav[a.page] = "[" + nav[a.page] + "]"
	header := []string{"NDX Dash   " + badge, strings.Join(nav, "   ")}
	if a.notice != "" {
		header = append(header, a.notice)
	}
	footerText := "Tab views   w :why   H hints   ? help   r refresh   up/down scroll   q quit"
	if a.clusters != nil && a.clusters.Count() > 1 {
		footerText = "c cluster   " + footerText
	}
	footer := []string{footerText}
	h := console.Hint([]string{"mesh.quorum", "mesh.why", "mesh.relay", "sentinel.durable", "approval.c3", "mesh.why"}[a.page], o.Value.Admission)
	content := a.content()
	pane := ""
	width := a.width
	if a.help {
		topic := hints.Catalog()[a.topic]
		content = "Glossary   up/down browse   ? close\n" + topic.Title + "\n" + console.Learn(topic) + "\n\n1-5 views   6 / w / :why explain   H hints   ? help   r refresh   q quit"
		if a.source.Demo != nil {
			content += "\nv revoke/restore   s stale/fresh   t advance clock   x reset"
		}
	} else if a.settings.HintsEnabled {
		footer = append([]string{h.Short + "  Press ? to learn more"}, footer...)
		if width >= 110 {
			width -= 40
			pane = h.Title + "\n\n" + console.Learn(h)
		}
	}
	wrap := func(s string, w int) []string {
		return strings.Split(ansi.Hardwrap(ansi.Wordwrap(a.clean(s), w, ""), w, true), "\n")
	}
	lines := wrap(content, width)
	side := wrap(pane, 37)
	rows := max(0, a.height-len(header)-len(footer)-1)
	start := min(a.offset, max(0, len(lines)-rows))
	if a.editing {
		start = max(0, len(lines)-rows)
	}
	frame := append(header, "")
	for i := 0; i < rows; i++ {
		line := ""
		if i+start < len(lines) {
			line = lines[i+start]
		}
		if pane != "" {
			line = lipgloss.NewStyle().Width(width).Render(line) + " | "
			if i < len(side) {
				line += side[i]
			}
		}
		frame = append(frame, line)
	}
	frame = append(frame, footer...)
	frame = frame[:min(len(frame), a.height)]
	for i, s := range frame {
		frame[i] = ansi.Truncate(a.clean(s), a.width, "")
	}
	if !a.options.NoColor {
		frame[0] = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("6")).Render(frame[0])
	}
	return strings.Join(frame, "\n")
}

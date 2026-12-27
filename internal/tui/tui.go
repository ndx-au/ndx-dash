// Package tui presents read-only mesh, fleet, ops-base, and review observations in a Bubble Tea terminal.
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

const (
	pillarMesh = iota
	pillarFleet
	pillarOpsBase
	pillarReviews
)

const (
	subMeshOverview = iota
	subMeshDirectories
	subMeshRelays
	subMeshDNS
)

const (
	subFleetServers = iota
	subFleetKits
	subFleetRuns
)

type tableRow struct {
	ID         string
	Summary    string
	Detail     string
	SearchText string
}

// Options configures the Bubble Tea terminal session. All sources may be combined
// simultaneously in one unified 4-pillar TUI session.
type Options struct {
	Hermes         string
	Profile        string
	Clusters       []app.Cluster
	ASCII, NoColor bool
	Prefs          string

	FleetTargets    []m.SentinelInstance
	SentinelClients []*sentinel.Client
	CatalogKits     []m.CatalogKit
	Executions      []m.ExecutionRecord
	ExecutionLogs   map[string][]m.ExecutionLogLine
	OpsBaseKits     []m.OpsBaseKit
	Directories     []m.DirectoryObservation
	Relays          []m.RelayObservation
	TrustContinuity *m.TrustContinuity
	Proposals       []m.ProposalItem
}

type Model struct {
	rows                               []m.ApprovalRequest
	selected                           int
	confirm, receipt                   string
	reviewing                          bool
	live                               *sentinel.Client
	sentinelClients                    []*sentinel.Client
	liveSnapshots                      []sentinelSnapshot
	hermesClient                       *hermes.Client
	clusters                           *app.ClusterRegistry
	activeCluster                      string
	supervision                        string
	loading                            bool
	source                             console.Source
	options                            Options
	store                              preferences.Store
	settings                           preferences.Settings
	obs                                ndxip.Observation
	hasMeshSrc                         bool
	width, height, offset, topic       int
	pillar, meshSub, fleetSub, rowIdx  int
	runPage                            int
	help, editing, filtering, whyOpen  bool
	inspecting                         bool
	input, filter, notice              string
	query                              *m.Query
}

func New(s console.Source, opt Options) (*Model, error) {
	opt.NoColor = opt.NoColor || os.Getenv("NO_COLOR") != ""
	a := &Model{
		source:   s,
		options:  opt,
		width:    80,
		height:   24,
		settings: preferences.Settings{HintsEnabled: true},
	}
	var err error
	if opt.Prefs != "" {
		a.store = preferences.Store{Path: opt.Prefs, Principal: "local"}
		a.settings, err = a.store.Load()
		if err != nil {
			return nil, err
		}
	}

	// 1. Optional Fleet (Sentinel) sources: Profile + SentinelClients + FleetTargets.
	if opt.Profile != "" {
		c, e := sentinel.Load(opt.Profile)
		if e != nil {
			return nil, e
		}
		a.live = c
		a.sentinelClients = append(a.sentinelClients, c)
	}
	for _, c := range opt.SentinelClients {
		if c == nil {
			continue
		}
		if a.live == nil {
			a.live = c
		}
		a.sentinelClients = append(a.sentinelClients, c)
	}

	// 2. Optional Reviews (Hermes) source.
	if opt.Hermes != "" {
		client, e := hermes.Load(opt.Hermes)
		if e != nil {
			return nil, e
		}
		a.hermesClient = client
		a.source.Reviewer = client
	}

	// 3. Optional Mesh source: Clusters, or Demo/Live/Bundle.
	switch {
	case len(opt.Clusters) > 0:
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
		meshSrc := console.Source{Bundle: c.BundlePath, Pin: c.PinPath, Reviewer: a.source.Reviewer}
		a.source = meshSrc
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
		a.hasMeshSrc = true
	case s.Demo != nil || s.Live != nil || s.Bundle != "":
		a.obs, err = s.Read(nil)
		if err != nil {
			return nil, err
		}
		a.hasMeshSrc = true
	}

	// 4. Determine default active pillar & fallback provenance when no Mesh source is present.
	hasFleet := len(a.sentinelClients) > 0 || len(opt.FleetTargets) > 0 || len(opt.CatalogKits) > 0 || len(opt.Executions) > 0
	hasOpsBase := len(opt.OpsBaseKits) > 0
	hasReviews := a.hermesClient != nil || a.source.Reviewer != nil || len(opt.Proposals) > 0

	if !a.hasMeshSrc {
		switch {
		case hasFleet:
			if a.live != nil {
				a.obs = m.Observe(a.live.Source(), time.Now(), m.Topology{})
			}
			a.pillar = pillarFleet
		case hasOpsBase:
			a.pillar = pillarOpsBase
		case hasReviews:
			if a.hermesClient != nil {
				a.obs = m.Observe(a.hermesClient.Source(), time.Now(), m.Topology{})
			}
			a.pillar = pillarReviews
		case len(opt.Directories) > 0:
			a.pillar = pillarMesh
			a.meshSub = subMeshDirectories
		case len(opt.Relays) > 0:
			a.pillar = pillarMesh
			a.meshSub = subMeshRelays
		default:
			// No source configured at all; preserve legacy error behavior.
			a.obs, err = s.Read(nil)
			return a, err
		}
	}

	return a, nil
}

type tick time.Time

func (a *Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	if a.hermesClient != nil {
		cmds = append(cmds, a.readReviews())
	}
	if len(a.sentinelClients) > 0 {
		cmds = append(cmds, a.loadRun())
	}
	if a.hasMeshSrc && a.source.Demo == nil {
		cmds = append(cmds, tea.Tick(time.Second, func(t time.Time) tea.Msg { return tick(t) }))
	}
	switch len(cmds) {
	case 0:
		return nil
	case 1:
		return cmds[0]
	default:
		return tea.Batch(cmds...)
	}
}

func (a *Model) refresh() {
	if !a.hasMeshSrc {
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

func (a *Model) switchPillar(p int) {
	a.pillar = p
	a.whyOpen = false
	a.help = false
	a.inspecting = false
	a.filtering = false
	a.offset = 0
	a.rowIdx = 0
}

func (a *Model) executeCommand(raw string) tea.Cmd {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), ":"))
	words := strings.Fields(trimmed)
	if len(words) == 0 {
		a.editing = false
		a.notice = ""
		return nil
	}
	cmd := strings.ToLower(words[0])
	switch cmd {
	case "network", "mesh", "peers":
		a.switchPillar(pillarMesh)
		a.meshSub = subMeshOverview
		a.editing = false
		a.notice = ""
		return nil
	case "directories", "dirs":
		a.switchPillar(pillarMesh)
		a.meshSub = subMeshDirectories
		a.editing = false
		a.notice = ""
		return nil
	case "relays":
		a.switchPillar(pillarMesh)
		a.meshSub = subMeshRelays
		a.editing = false
		a.notice = ""
		return nil
	case "dns":
		a.switchPillar(pillarMesh)
		a.meshSub = subMeshDNS
		a.editing = false
		a.notice = ""
		return nil
	case "servers", "fleet":
		a.switchPillar(pillarFleet)
		a.fleetSub = subFleetServers
		a.editing = false
		a.notice = ""
		if len(a.sentinelClients) > 0 {
			return a.loadRun()
		}
		return nil
	case "kits":
		a.switchPillar(pillarFleet)
		a.fleetSub = subFleetKits
		a.editing = false
		a.notice = ""
		if len(a.sentinelClients) > 0 && len(a.liveSnapshots) == 0 {
			return a.loadRun()
		}
		return nil
	case "runs", "executions":
		a.switchPillar(pillarFleet)
		a.fleetSub = subFleetRuns
		a.runPage = 0
		a.editing = false
		a.notice = ""
		if len(a.sentinelClients) > 0 && len(a.liveSnapshots) == 0 {
			return a.loadRun()
		}
		return nil
	case "candidates", "opsbase", "ops-base":
		a.switchPillar(pillarOpsBase)
		a.editing = false
		a.notice = ""
		return nil
	case "reviews", "approvals":
		a.switchPillar(pillarReviews)
		a.editing = false
		a.notice = ""
		if a.hermesClient != nil && len(a.rows) == 0 {
			return a.readReviews()
		}
		return nil
	case "why":
		args := words[1:]
		if len(args) == 0 {
			a.editing = false
			a.whyOpen = true
			a.help = false
			a.inspecting = false
			a.offset = 0
			a.notice = ""
			return nil
		}
		q, err := console.Parse(args)
		if err != nil {
			a.notice = err.Error()
			return nil
		}
		a.query = &q
		a.editing = false
		a.whyOpen = true
		a.help = false
		a.inspecting = false
		a.offset = 0
		a.refresh()
		return nil
	default:
		// Backward-compatible direct :why arguments (e.g. ":laptop crm https" or ":--from ...").
		if strings.HasPrefix(words[0], "-") || len(words) >= 3 {
			q, err := console.Parse(words)
			if err != nil {
				a.notice = err.Error()
				return nil
			}
			a.query = &q
			a.editing = false
			a.whyOpen = true
			a.help = false
			a.inspecting = false
			a.offset = 0
			a.refresh()
			return nil
		}
		a.notice = "Unknown command :" + cmd + " (try :network, :directories, :relays, :dns, :servers, :kits, :runs, :candidates, :reviews, :why)"
		return nil
	}
}

func (a *Model) edit(k tea.KeyMsg) tea.Cmd {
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
		return a.executeCommand(a.input)
	}
	return nil
}

func (a *Model) editFilter(k tea.KeyMsg) {
	switch k.Type {
	case tea.KeyEsc:
		a.filtering = false
		a.filter = ""
		a.rowIdx = 0
		a.runPage = 0
		a.offset = 0
	case tea.KeyBackspace:
		r := []rune(a.filter)
		if len(r) > 0 {
			a.filter = string(r[:len(r)-1])
			a.rowIdx = 0
			a.runPage = 0
		}
	case tea.KeySpace:
		a.filter += " "
		a.rowIdx = 0
		a.runPage = 0
	case tea.KeyRunes:
		a.filter += string(k.Runes)
		a.rowIdx = 0
		a.runPage = 0
	case tea.KeyEnter:
		a.filtering = false
		a.rowIdx = 0
		a.runPage = 0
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
	case fleetResult:
		a.liveSnapshots = k.snapshots
		a.supervision = k.primary
		a.loading = false
		return a, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return pollRun{} })
	case runView:
		a.supervision = string(k)
		a.loading = false
		return a, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return pollRun{} })
	case pollRun:
		if a.pillar == pillarFleet && len(a.sentinelClients) > 0 {
			return a, a.loadRun()
		}
	case tick:
		// A static archive cannot renew itself. Reverify at expiry or on explicit refresh.
		now := time.Time(k)
		if a.hasMeshSrc {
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
		}
		if a.hasMeshSrc && a.source.Demo == nil {
			return a, tea.Tick(time.Second, func(t time.Time) tea.Msg { return tick(t) })
		}
		return a, nil
	case tea.WindowSizeMsg:
		a.width = max(1, k.Width)
		a.height = max(1, k.Height)
	case tea.KeyMsg:
		key := k.String()
		if key == "ctrl+c" {
			return a, tea.Quit
		}
		if a.pillar == pillarReviews && k.Paste {
			return a, nil
		}
		if a.editing {
			return a, a.edit(k)
		}
		if a.filtering {
			a.editFilter(k)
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
		if a.pillar == pillarReviews && !a.help && !a.whyOpen && !a.inspecting && a.source.Reviewer != nil {
			if a.confirm != "" || key == "a" || key == "d" || key == "[" || key == "]" || key == "r" {
				return a, a.reviewKey(key)
			}
		}
		switch key {
		case "q":
			return a, tea.Quit
		case "esc":
			switch {
			case a.inspecting:
				a.inspecting = false
				a.offset = 0
			case a.whyOpen:
				a.whyOpen = false
				a.offset = 0
			case a.help:
				a.help = false
				a.topic = 0
				a.offset = 0
			case a.filter != "":
				a.filter = ""
				a.rowIdx = 0
				a.runPage = 0
				a.offset = 0
			}
		case "?":
			a.help = !a.help
			a.topic = 0
			a.offset = 0
		case "H", "h":
			a.settings.HintsEnabled = !a.settings.HintsEnabled
			if a.options.Prefs != "" {
				if err := a.store.Save(a.settings); err != nil {
					a.notice = "Could not save preferences"
				}
			}
		case "1", "2", "3", "4", "tab":
			if key == "tab" {
				a.switchPillar((a.pillar + 1) % 4)
			} else {
				a.switchPillar(int(key[0] - '1'))
			}
			if a.pillar == pillarReviews && a.hermesClient != nil && len(a.rows) == 0 {
				return a, a.readReviews()
			}
			if a.pillar == pillarFleet && len(a.sentinelClients) > 0 {
				return a, a.loadRun()
			}
		case "left", "right":
			if !a.help && !a.whyOpen && !a.inspecting {
				delta := 1
				if key == "left" {
					delta = -1
				}
				switch a.pillar {
				case pillarMesh:
					a.meshSub = (a.meshSub + delta + 4) % 4
					a.rowIdx = 0
					a.offset = 0
				case pillarFleet:
					a.fleetSub = (a.fleetSub + delta + 3) % 3
					a.rowIdx = 0
					a.runPage = 0
					a.offset = 0
				}
			}
		case "[", "]":
			if a.pillar == pillarFleet && a.fleetSub == subFleetRuns && !a.help && !a.whyOpen && !a.inspecting {
				if key == "]" {
					a.runPage++
				} else if a.runPage > 0 {
					a.runPage--
				}
				a.rowIdx = 0
				a.offset = 0
			}
		case "/":
			if !a.help && !a.whyOpen {
				a.inspecting = false
				a.filtering = true
				a.offset = 0
			}
		case "enter":
			if !a.help && !a.whyOpen && !a.inspecting {
				_, rows, _, preFiltered := a.currentTable()
				vis := rows
				if !preFiltered {
					vis = filterRows(rows, a.filter)
				}
				if len(vis) > 0 {
					a.rowIdx = clampIndex(a.rowIdx, len(vis))
					a.inspecting = true
					a.offset = 0
				}
			}
		case "n":
			if a.pillar == pillarFleet && d != nil {
				d.AdvanceExecution()
			}
		case "w", ":":
			a.help = false
			a.inspecting = false
			a.filtering = false
			a.editing = true
			a.offset = 0
			a.input = ""
			if key == "w" {
				a.whyOpen = true
				a.input = "why "
			}
		case "down", "up":
			delta := 1
			if key == "up" {
				delta = -1
			}
			if a.help {
				a.topic = (a.topic + delta + len(hints.Catalog())) % len(hints.Catalog())
				return a, nil
			}
			if !a.whyOpen && !a.inspecting {
				_, rows, _, preFiltered := a.currentTable()
				vis := rows
				if !preFiltered {
					vis = filterRows(rows, a.filter)
				}
				if len(vis) > 0 {
					a.rowIdx = clampIndex(a.rowIdx+delta, len(vis))
					return a, nil
				}
			}
			a.offset = min(max(0, a.offset+delta), len(a.content()))
		case "r":
			var cmds []tea.Cmd
			if a.hasMeshSrc {
				a.refresh()
			}
			if len(a.sentinelClients) > 0 {
				if cmd := a.loadRun(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			if a.hermesClient != nil {
				if cmd := a.readReviews(); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			if len(cmds) == 1 {
				return a, cmds[0]
			}
			if len(cmds) > 1 {
				return a, tea.Batch(cmds...)
			}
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
				a.rowIdx = 0
				a.inspecting = false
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
				a.source = console.Source{Bundle: c.BundlePath, Pin: c.PinPath, Reviewer: a.source.Reviewer}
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

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

func clampIndex(idx, n int) int {
	if n <= 0 {
		return 0
	}
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func filterRows(rows []tableRow, query string) []tableRow {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return rows
	}
	var out []tableRow
	for _, r := range rows {
		hay := strings.ToLower(r.Summary + " " + r.Detail + " " + r.SearchText)
		if strings.Contains(hay, q) {
			out = append(out, r)
		}
	}
	return out
}

func (a *Model) effectiveDirectories() []m.DirectoryObservation {
	var dirs []m.DirectoryObservation
	dirs = append(dirs, a.options.Directories...)
	if a.source.Live != nil {
		for _, rep := range a.source.Live.Directories() {
			dirs = append(dirs, m.DirectoryObservation{
				Endpoint:         rep.Endpoint,
				Mode:             rep.Mode,
				Generation:       rep.Generation,
				RaftID:           rep.RaftID,
				RaftLeader:       rep.RaftLeader,
				AdminCount:       rep.AdminCount,
				ViewerCount:      rep.ViewerCount,
				CertNotAfterUnix: rep.CertNotAfterUnix,
				Reachable:        rep.Reachable,
				Authorized:       rep.Authorized,
				StatusCode:       rep.StatusCode,
				Latency:          rep.Latency,
			})
		}
	}
	if len(dirs) == 0 && a.source.Demo != nil {
		exp := a.obs.ObservedAt.Add(30 * 24 * time.Hour).Unix()
		dirs = []m.DirectoryObservation{
			{
				TargetID:         "demo-dir-1",
				Endpoint:         "demo-dir-1.example.invalid:443",
				Mode:             2,
				Generation:       a.obs.Value.Generation,
				RaftID:           1,
				RaftLeader:       1,
				AdminCount:       2,
				ViewerCount:      4,
				CertNotAfterUnix: exp,
				Reachable:        true,
				Authorized:       true,
				StatusCode:       200,
				Latency:          3 * time.Millisecond,
			},
			{
				TargetID:         "demo-dir-2",
				Endpoint:         "demo-dir-2.example.invalid:443",
				Mode:             2,
				Generation:       a.obs.Value.Generation,
				RaftID:           2,
				RaftLeader:       1,
				AdminCount:       2,
				ViewerCount:      4,
				CertNotAfterUnix: exp,
				Reachable:        true,
				Authorized:       true,
				StatusCode:       200,
				Latency:          5 * time.Millisecond,
			},
		}
	}
	return dirs
}

func (a *Model) effectiveRelays() []m.RelayObservation {
	if len(a.options.Relays) > 0 {
		return a.options.Relays
	}
	if a.source.Demo == nil {
		return nil
	}
	now := a.obs.ObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	return []m.RelayObservation{
		{
			TargetID:          "demo-relay-1",
			Endpoint:          "demo-relay-1.example.invalid:443",
			ActiveSessions:    2,
			ActiveConnections: 4,
			TrustRevision:     7,
			Draining:          false,
			CertExpires:       now.Add(24 * time.Hour),
			LastReloadAt:      now.Add(-5 * time.Minute),
			Reachable:         true,
			Authorized:        true,
		},
		{
			TargetID:          "demo-relay-2",
			Endpoint:          "demo-relay-2.example.invalid:443",
			ActiveSessions:    0,
			ActiveConnections: 0,
			TrustRevision:     7,
			Draining:          true,
			CertExpires:       now.Add(12 * time.Hour),
			LastReloadError:   "draining for maintenance",
			LastReloadAt:      now.Add(-2 * time.Minute),
			Reachable:         true,
			Authorized:        true,
		},
	}
}

func (a *Model) effectiveTrustContinuity() *m.TrustContinuity {
	if a.options.TrustContinuity != nil {
		return a.options.TrustContinuity
	}
	if a.source.Live != nil {
		st := a.source.Live.CollectorStatus()
		return &m.TrustContinuity{
			Generation:      st.Generation,
			ViewSequence:    st.ViewSequence,
			CheckpointID:    st.CheckpointID,
			SecurityProfile: string(st.SecurityProfile),
			PeerPQReadiness: string(st.PeerRuntimeReadiness),
			LastVerifiedAt:  a.obs.ObservedAt,
		}
	}
	if a.source.Demo != nil {
		return &m.TrustContinuity{
			Generation:      a.obs.Value.Generation,
			ViewSequence:    1,
			CheckpointID:    "demo-checkpoint-1",
			SecurityProfile: string(ndxip.SecurityProfilePQStrict),
			PeerPQReadiness: string(ndxip.PeerReadinessUnknown),
			LastVerifiedAt:  a.obs.ObservedAt,
		}
	}
	return nil
}

func (a *Model) meshOverviewRows() (string, []tableRow, string) {
	if !a.hasMeshSrc {
		return "Mesh Overview (:network  :directories  :relays  :dns)", nil, "No mesh source configured. Use --demo, --bundle/--pin, or --clusters."
	}
	o := a.obs
	v := o.Value
	header := console.Overview(o) + "\nSub-views: :network  :directories  :relays  :dns"
	var rows []tableRow

	for _, p := range v.Peers {
		label := p.DisplayName()
		if p.Name != "" && p.Name != p.ID {
			label = fmt.Sprintf("%s (%s)", p.Name, p.ShortID())
		}
		summary := fmt.Sprintf("Peer     Site %-8s %s", p.SiteID, label)
		detail := fmt.Sprintf("Peer: %s\nDevice ID: %s\nSite: %s\nDNS & Access: Use :dns for records and w / :why for directional authorization.", label, p.ID, p.SiteID)
		rows = append(rows, tableRow{
			ID:         "peer:" + p.ID,
			Summary:    summary,
			Detail:     detail,
			SearchText: "peer " + p.ID + " " + p.Name + " " + p.SiteID,
		})
	}
	for _, svc := range v.Services {
		provider := svc.Provider
		for _, p := range v.Peers {
			if p.ID == svc.Provider {
				provider = p.DisplayName()
				break
			}
		}
		summary := fmt.Sprintf("Service  %s:%d on %s", svc.Name, svc.Port, provider)
		detail := fmt.Sprintf("Service: %s\nPort: %d\nProvider: %s (%s)", svc.Name, svc.Port, provider, svc.Provider)
		rows = append(rows, tableRow{
			ID:         fmt.Sprintf("svc:%s:%s:%d", svc.Provider, svc.Name, svc.Port),
			Summary:    summary,
			Detail:     detail,
			SearchText: fmt.Sprintf("service %s %d %s %s", svc.Name, svc.Port, provider, svc.Provider),
		})
	}
	for _, g := range v.Edges {
		state := "recorded"
		if g.Revoked {
			state = "Revoked"
		}
		summary := fmt.Sprintf("Grant    %s -> %s  %s [%s]", g.FromDisplay(), g.ToDisplay(), g.Service, state)
		detail := fmt.Sprintf("Directional Grant: %s -> %s\nService: %s\nState: %s\nTip: Press w and run :why %s %s %s for current admission verdict.",
			g.FromDisplay(), g.ToDisplay(), g.Service, state, g.FromDisplay(), g.ToDisplay(), g.Service)
		rows = append(rows, tableRow{
			ID:         "grant:" + g.From + "->" + g.To + ":" + g.Service,
			Summary:    summary,
			Detail:     detail,
			SearchText: "grant " + g.From + " " + g.FromName + " " + g.To + " " + g.ToName + " " + g.Service + " " + state,
		})
	}
	footer := console.Radar(o)
	return header, rows, footer
}

func (a *Model) meshDirectoriesRows() (string, []tableRow, string) {
	header := "Mesh Directories · Raft Diagnostics (:directories · contact != authorization)"
	dirs := a.effectiveDirectories()
	if len(dirs) == 0 {
		return header, nil, "No directory diagnostics observed. Connect a live mesh or supply Directories."
	}
	now := a.obs.ObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	rows := make([]tableRow, 0, len(dirs))
	for _, d := range dirs {
		ep := d.Endpoint
		if ep == "" {
			ep = d.TargetID
		}
		ca := console.DirectoryContactAuth(d)
		var summary string
		if d.Authorized {
			summary = fmt.Sprintf("%-26s %-26s mode=%d raft=%d ldr=%d", ep, ca, d.Mode, d.RaftID, d.RaftLeader)
		} else {
			summary = fmt.Sprintf("%-26s %-32s lat=%s", ep, ca, d.Latency.Round(time.Millisecond))
		}
		cert := "n/a"
		if exp := d.CertExpires(); !exp.IsZero() {
			rem := exp.Sub(now).Round(time.Second)
			if rem <= 0 {
				cert = "EXPIRED"
			} else {
				cert = exp.Format(time.RFC3339) + " (" + rem.String() + ")"
			}
		}
		var det strings.Builder
		fmt.Fprintf(&det, "Directory: %s\n", ep)
		fmt.Fprintf(&det, "Contact / Auth: %s (Reachable=%t, Authorized=%t, HTTP=%d)\n", ca, d.Reachable, d.Authorized, d.StatusCode)
		fmt.Fprintf(&det, "Latency: %s\n", d.Latency.Round(time.Millisecond))
		if d.Authorized {
			fmt.Fprintf(&det, "Mode: %d · Generation: %d · Raft ID: %d · Raft Leader: %d\n", d.Mode, d.Generation, d.RaftID, d.RaftLeader)
			fmt.Fprintf(&det, "Admins: %d · Viewers: %d\n", d.AdminCount, d.ViewerCount)
			fmt.Fprintf(&det, "TLS Cert Expires: %s\n", cert)
		} else if d.Reachable {
			det.WriteString("Note: TLS contact succeeded, but authorization was rejected. No Raft fields or quorum claims are trusted.\n")
		} else {
			det.WriteString("Note: Directory could not be reached.\n")
		}
		search := fmt.Sprintf("%s %s %s mode=%d gen=%d raft=%d leader=%d http=%d",
			ep, d.TargetID, ca, d.Mode, d.Generation, d.RaftID, d.RaftLeader, d.StatusCode)
		rows = append(rows, tableRow{
			ID:         ep,
			Summary:    summary,
			Detail:     strings.TrimRight(det.String(), "\n"),
			SearchText: search,
		})
	}
	return header, rows, "Enter inspect Raft & auth details  / filter"
}

func (a *Model) meshRelaysRows() (string, []tableRow, string) {
	header := "Mesh Relays · Draining, Trust Revision & Reload Health (:relays)"
	relays := a.effectiveRelays()
	if len(relays) == 0 {
		return header, nil, "No relay diagnostics observed. Supply Relays or use Demo Mode."
	}
	now := a.obs.ObservedAt
	if now.IsZero() {
		now = time.Now()
	}
	rows := make([]tableRow, 0, len(relays))
	for _, r := range relays {
		ep := r.Endpoint
		if ep == "" {
			ep = r.TargetID
		}
		state := "ACTIVE"
		if !r.Reachable {
			state = "UNREACHABLE"
		} else if !r.Authorized {
			state = "UNAUTHORIZED"
		} else if r.Draining {
			state = "DRAINING"
		}
		reload := "ok"
		if r.LastReloadError != "" {
			reload = "err:" + r.LastReloadError
		}
		summary := fmt.Sprintf("%-26s %-12s sess=%d conn=%d trust=%d %s", ep, state, r.ActiveSessions, r.ActiveConnections, r.TrustRevision, reload)
		cert := "n/a"
		if !r.CertExpires.IsZero() {
			rem := r.CertExpires.Sub(now).Round(time.Second)
			if rem <= 0 {
				cert = "EXPIRED"
			} else {
				cert = r.CertExpires.Format(time.RFC3339) + " (" + rem.String() + ")"
			}
		}
		var det strings.Builder
		fmt.Fprintf(&det, "Relay: %s\n", ep)
		fmt.Fprintf(&det, "State: %s (Reachable=%t, Authorized=%t, Draining=%t)\n", state, r.Reachable, r.Authorized, r.Draining)
		fmt.Fprintf(&det, "Active Sessions: %d · Active Connections: %d\n", r.ActiveSessions, r.ActiveConnections)
		fmt.Fprintf(&det, "Trust Revision: %d\n", r.TrustRevision)
		fmt.Fprintf(&det, "Cert Expires: %s\n", cert)
		if !r.LastReloadAt.IsZero() {
			fmt.Fprintf(&det, "Last Reload: %s\n", r.LastReloadAt.Format(time.RFC3339))
		}
		if r.LastReloadError != "" {
			fmt.Fprintf(&det, "Last Reload Error: %s\n", r.LastReloadError)
		} else {
			det.WriteString("Last Reload Error: none\n")
		}
		search := fmt.Sprintf("%s %s %s trust=%d %s", ep, r.TargetID, state, r.TrustRevision, r.LastReloadError)
		rows = append(rows, tableRow{
			ID:         ep,
			Summary:    summary,
			Detail:     strings.TrimRight(det.String(), "\n"),
			SearchText: search,
		})
	}
	return header, rows, "Enter inspect relay details  / filter"
}

func (a *Model) meshDNSRows() (string, []tableRow, string) {
	tc := a.effectiveTrustContinuity()
	header := "Mesh DNS, Trust & Expiry (:dns)\n" + strings.TrimRight(console.TrustPosture(tc), "\n")
	if !a.hasMeshSrc && len(a.obs.Value.DNS) == 0 && len(a.obs.Value.Expiry) == 0 {
		return header, nil, "No mesh DNS or expiry records available."
	}
	o := a.obs
	var rows []tableRow
	for _, d := range o.Value.DNS {
		target := d.TargetDisplay()
		if d.TargetName != "" && d.Target != "" && d.TargetName != d.Target {
			target = fmt.Sprintf("%s (%s)", d.TargetName, m.ShortDeviceID(d.Target))
		}
		summary := fmt.Sprintf("DNS     %s -> %s", d.Name, target)
		detail := fmt.Sprintf("DNS Record: %s -> %s\nNote: Finding a peer via DNS does NOT grant service access. Press w for :why.", d.Name, target)
		rows = append(rows, tableRow{
			ID:         "dns:" + d.Name,
			Summary:    summary,
			Detail:     detail,
			SearchText: "dns " + d.Name + " " + d.Target + " " + d.TargetName,
		})
	}
	for _, e := range o.Value.Expiry {
		left := e.Remaining(o.ObservedAt).Round(time.Second)
		label := left.String()
		if left <= 0 {
			label = "EXPIRED"
		}
		summary := fmt.Sprintf("Expiry  %-18s %-26s %s", e.Name, emptyDash(e.Subject), label)
		detail := fmt.Sprintf("Expiry Item: %s\nSubject: %s\nAuthority: %s\nExpires: %s (%s)",
			e.Name, emptyDash(e.Subject), emptyDash(e.Authority), e.Expires.Format(time.RFC3339), label)
		rows = append(rows, tableRow{
			ID:         "exp:" + e.Name + ":" + e.Subject,
			Summary:    summary,
			Detail:     detail,
			SearchText: "expiry " + e.Name + " " + e.Subject + " " + e.Authority + " " + label,
		})
	}
	return header, rows, "DNS discovery does NOT grant service access · Enter inspect · / filter"
}

func (a *Model) currentTable() (header string, rows []tableRow, footer string, preFiltered bool) {
	switch a.pillar {
	case pillarMesh:
		switch a.meshSub {
		case subMeshDirectories:
			h, r, f := a.meshDirectoriesRows()
			return h, r, f, false
		case subMeshRelays:
			h, r, f := a.meshRelaysRows()
			return h, r, f, false
		case subMeshDNS:
			h, r, f := a.meshDNSRows()
			return h, r, f, false
		default:
			h, r, f := a.meshOverviewRows()
			return h, r, f, false
		}
	case pillarFleet:
		switch a.fleetSub {
		case subFleetKits:
			h, r, f := a.fleetKitsRows()
			return h, r, f, false
		case subFleetRuns:
			h, r, f := a.fleetRunsRows()
			return h, r, f, true
		default:
			h, r, f := a.fleetServersRows()
			return h, r, f, false
		}
	case pillarOpsBase:
		h, r, f := a.opsBaseRows()
		return h, r, f, false
	case pillarReviews:
		h, r, f := a.reviewRows()
		return h, r, f, false
	}
	return "", nil, "", false
}

func (a *Model) content() string {
	if a.editing {
		return "Command (:network :directories :relays :dns :servers :kits :runs :candidates :reviews :why)\nwhy --from PEER --to PEER --service NAME [--action ACT] [--class 1-3]\nEnter  run    Esc  cancel\n\n:" + a.input + "_"
	}
	if a.whyOpen {
		if a.query == nil {
			return "Press w to explain access. Example:\n:why laptop crm https\n\nEsc close :why"
		}
		q := a.query
		return fmt.Sprintf("%s -> %s   %s %s\n%s\nEsc close :why", q.From, q.To, q.Service, q.Action, console.WhyFor(q.From, q.To, q.Service, a.obs.Value.Admission))
	}

	header, rows, footer, preFiltered := a.currentTable()
	vis := rows
	if !preFiltered {
		vis = filterRows(rows, a.filter)
	}

	if a.inspecting && len(vis) > 0 {
		sel := clampIndex(a.rowIdx, len(vis))
		return "Inspector (Esc close)\n\n" + vis[sel].Detail
	}

	var b strings.Builder
	if header != "" {
		b.WriteString(header)
	}
	if a.filtering || a.filter != "" {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		if a.filtering {
			fmt.Fprintf(&b, "Filter: /%s_  (%d matches · Enter apply · Esc clear)", a.filter, len(vis))
		} else {
			fmt.Fprintf(&b, "Filter: /%s  (%d matches · Esc clear)", a.filter, len(vis))
		}
	}
	if len(vis) > 0 {
		sel := clampIndex(a.rowIdx, len(vis))
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		for i, r := range vis {
			prefix := "  "
			if i == sel {
				prefix = "> "
			}
			b.WriteString(prefix + r.Summary)
			if i < len(vis)-1 {
				b.WriteByte('\n')
			}
		}
	} else if a.filter != "" && len(rows) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("No matching rows for filter \"" + a.filter + "\" (Esc to clear)")
	}
	if footer != "" {
		if b.Len() > 0 {
			b.WriteString("\n\n")
		}
		b.WriteString(footer)
	}
	return b.String()
}

func (a *Model) activeHintID() string {
	if a.whyOpen {
		return "mesh.why"
	}
	switch a.pillar {
	case pillarMesh:
		switch a.meshSub {
		case subMeshRelays, subMeshDNS:
			return "mesh.relay"
		default:
			return "mesh.quorum"
		}
	case pillarFleet:
		return "sentinel.durable"
	case pillarOpsBase:
		return "sentinel.secret"
	case pillarReviews:
		return "approval.c3"
	default:
		return "mesh.quorum"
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
	} else if !a.hasMeshSrc && badge == "Unknown" {
		badge = "LIVE"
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
	nav := []string{"1 Mesh", "2 Fleet", "3 Ops-Base", "4 Reviews"}
	if a.whyOpen {
		nav = append(nav, "[:why]")
	} else {
		nav[a.pillar] = "[" + nav[a.pillar] + "]"
		nav = append(nav, "w :why", ": cmd")
	}
	header := []string{"NDX Dash   " + badge, strings.Join(nav, "   ")}
	if a.notice != "" {
		header = append(header, a.notice)
	}
	footerText := "Tab pillars  : cmd  / filter  w :why  H hints  ? help  q quit"
	if a.clusters != nil && a.clusters.Count() > 1 {
		footerText = "c cluster  " + footerText
	}
	footer := []string{footerText}
	h := console.Hint(a.activeHintID(), o.Value.Admission)
	content := a.content()
	pane := ""
	width := a.width
	if a.help {
		topic := hints.Catalog()[a.topic]
		content = "Glossary   up/down browse   ? close\n" + topic.Title + "\n" + console.Learn(topic) + "\n\n1-4 pillars   : commands   / filter   Enter inspect   w :why   H hints   ? help   q quit"
		if a.source.Demo != nil {
			content += "\nv revoke/restore   s stale/fresh   t advance clock   x reset   n advance run"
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

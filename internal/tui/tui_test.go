package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

func key(a *Model, s string) { a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

func runCmd(a *Model, cmd string) tea.Cmd {
	key(a, ":")
	key(a, cmd)
	_, c := a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return c
}

func TestLayout(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 140, Height: 40}} {
		for _, ascii := range []bool{true, false} {
			a, err := New(console.Practice(), Options{ASCII: ascii})
			if err != nil {
				t.Fatal(err)
			}
			a.Update(size)
			checks := []struct {
				action func()
				text   string
				isHelp bool
			}{
				{func() { key(a, "1") }, "Verified Quorum", false},
				{func() { key(a, "2") }, "NDX Sentinel Fleet", false},
				{func() { key(a, "3") }, "Ops-Base", false},
				{func() { key(a, "4") }, "Pending C3", false},
				{func() { runCmd(a, "why") }, ":why laptop", false},
				{func() { key(a, "?") }, "Glossary", true},
			}
			for _, tc := range checks {
				tc.action()
				v := a.View()
				if !strings.Contains(v, tc.text) || strings.Contains(v, "\x1b") || lipgloss.Width(v) > size.Width || lipgloss.Height(v) != size.Height {
					t.Fatalf("size=%+v ascii=%v want %q:\n%s", size, ascii, tc.text, v)
				}
				if ascii && strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 {
					t.Fatalf("non-ASCII rune found in ASCII mode:\n%s", v)
				}
				if !ascii && !strings.Contains(v, model.DemoBanner) {
					t.Fatalf("missing DemoBanner:\n%s", v)
				}
				if (size.Width >= 110 || tc.isHelp) != strings.Contains(v, "What is this?") {
					t.Fatalf("unexpected hints pane presence at size=%+v help=%v:\n%s", size, tc.isHelp, v)
				}
				if tc.isHelp {
					for _, s := range []string{"Why does it matter?", "What can I do?", "x reset"} {
						if !strings.Contains(v, s) {
							t.Fatalf("glossary missing %q:\n%s", s, v)
						}
					}
				}
			}
		}
	}
}

func TestWarningsAndPreferences(t *testing.T) {
	opt := Options{Prefs: filepath.Join(t.TempDir(), "prefs")}
	a, err := New(console.Practice(), opt)
	if err != nil {
		t.Fatal(err)
	}
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	key(a, "t")
	if !strings.Contains(a.View(), "45s") {
		t.Fatal(a.View())
	}
	key(a, "v")
	key(a, "s")
	if !strings.Contains(a.View(), "Press ? to learn more") {
		t.Fatal(a.View())
	}
	key(a, "H")
	v := a.View()
	for _, s := range []string{model.DemoBanner, "Revoked", "Stale"} {
		if !strings.Contains(v, s) {
			t.Fatalf("expected warning %q after H toggle:\n%s", s, v)
		}
	}
	for _, s := range []string{"Press ?", "What is this?", "This snapshot is old.", " | "} {
		if strings.Contains(v, s) {
			t.Fatalf("unexpected hint text %q after H toggle:\n%s", s, v)
		}
	}
	b, err := New(console.Practice(), opt)
	if err != nil || b.settings.HintsEnabled {
		t.Fatal(err)
	}
	key(a, "x")
	if !strings.Contains(a.View(), "1m0s") || strings.Contains(a.View(), "Revoked") || strings.Contains(a.View(), "Stale") {
		t.Fatal(a.View())
	}
	key(a, "w")
	key(a, "H")
	if a.settings.HintsEnabled || a.input != "why H" {
		t.Fatal(a.input)
	}
}

func TestPalette(t *testing.T) {
	cases := []struct{ keys, query, want string }{
		{"", "laptop crm https", "Allowed"},
		{"", "laptop crm https read 1", "Allowed"},
		{"", "laptop crm https write 3", "Denied"},
		{"", "crm laptop https", "Denied"},
		{"v", "laptop crm https", "Revoked"},
		{"s", "laptop crm https", "Stale"},
		{"", "unknown crm https", "Unknown / Out of Scope"},
	}
	for _, c := range cases {
		a, err := New(console.Practice(), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if c.keys != "" {
			key(a, c.keys)
		}
		key(a, ":")
		key(a, "why "+c.query)
		a.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if a.obs.Value.Admission.Verdict != c.want || !strings.Contains(a.View(), c.want) {
			t.Fatalf("query=%q want=%q:\n%s", c.query, c.want, a.View())
		}
		// Esc closes the :why overlay back to pillar view.
		a.Update(tea.KeyMsg{Type: tea.KeyEsc})
		if a.whyOpen {
			t.Fatal("expected Esc to close :why overlay")
		}
	}
}

func TestSentinelView(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 140, Height: 40}} {
		a, err := New(console.Practice(), Options{ASCII: true})
		if err != nil {
			t.Fatal(err)
		}
		a.Update(size)
		key(a, "2")
		key(a, "nnn")
		key(a, "H")
		view := a.View()
		for _, s := range []string{"DEMO", "NDX Sentinel", "Sentinel Server Edition", "Customer Sync", "crm-sync@3", "sn.secret.ref:demo-crm", "Read customer records", "Record completion", "Community / Demo"} {
			if !strings.Contains(view, s) {
				t.Fatalf("size=%+v missing %q:\n%s", size, s, view)
			}
		}
		if strings.Contains(view, "\x1b") || lipgloss.Width(view) > size.Width || lipgloss.Height(view) != size.Height {
			t.Fatalf("bounds violated at %+v:\n%s", size, view)
		}
	}
}

func TestHumanReview(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, width := range []int{80, 140} {
		a, e := New(console.Practice(), Options{ASCII: width == 80})
		if e != nil {
			t.Fatal(e)
		}
		a.Update(tea.WindowSizeMsg{Width: width, Height: map[int]int{80: 24, 140: 40}[width]})
		key(a, "4H")
		see := func(s string) {
			t.Helper()
			v := a.View()
			if !strings.Contains(v, s) || !strings.Contains(v, "DEMO") || !strings.Contains(v, "Human approval required") || strings.Contains(v, "\x1b") || lipgloss.Width(v) > width {
				t.Fatalf("missing %q at width=%d:\n%s", s, width, v)
			}
		}
		for _, s := range []string{"crm-sync@3", "Update customer email", "sn.secret.ref:demo-crm", "Intent digest", "Expires", "CRM Companion", "Demo sales assistant"} {
			see(s)
		}
		// Paste events must be ignored on Reviews pillar.
		a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("ay"), Paste: true})
		if a.confirm != "" || !a.source.Demo.Request().Value.Pending {
			t.Fatal("paste should be ignored on Reviews pillar")
		}
		key(a, "ay")
		see("Confirm approval")
		if !a.source.Demo.Request().Value.Pending {
			t.Fatal("missing confirmation")
		}
		key(a, "n")
		key(a, "d")
		see("Confirm denial")
		key(a, "y")
		see("Denial recorded")
		key(a, "a")
		key(a, "y")
		see("ErrReplay")
		key(a, "x")
		key(a, "a")
		key(a, "y")
		see("Approval recorded")
		see("Execution has not started")
	}
}

func makeTUICluster(t *testing.T, id, name string, peers ...string) app.Cluster {
	t.Helper()
	at := uint64(time.Now().Unix() - 2)
	n, err := enrollment.Init(at)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range peers {
		if _, err := n.Enroll("default", wire.Token(p), at); err != nil {
			t.Fatal(err)
		}
	}
	if len(peers) >= 2 {
		if err := n.Grant(wire.Token(peers[0]), wire.Token(peers[1]), at); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	bPath := filepath.Join(dir, "bundle-"+id+".ndx")
	pPath := filepath.Join(dir, "pin.json")
	data, err := n.Build(at)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := json.Marshal(n.Pin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pPath, pin, 0600); err != nil {
		t.Fatal(err)
	}
	return app.Cluster{
		ID:         id,
		Name:       name,
		Kind:       "offline",
		BundlePath: bPath,
		PinPath:    pPath,
		Provenance: model.Provenance{SourceKind: model.SourceOffline, ProfileID: id, InstanceID: name, Generation: 1},
	}
}

func TestMultiClusterSwitching(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	cA := makeTUICluster(t, "cluster-a", "Alpha", "alpha-edge", "alpha-db")
	cB := makeTUICluster(t, "cluster-b", "Beta", "beta-edge", "beta-db")

	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 140, Height: 40}} {
		a, err := New(console.Source{}, Options{Clusters: []app.Cluster{cA, cB}, ASCII: true})
		if err != nil {
			t.Fatal(err)
		}
		a.Update(size)
		key(a, "1") // Mesh pillar shows overview + peers + grants
		vA := a.View()
		if !strings.Contains(vA, "[Alpha]") || !strings.Contains(vA, "alpha-edge") || strings.Contains(vA, "beta-edge") {
			t.Fatalf("expected Alpha cluster view, got:\n%s", vA)
		}
		if strings.Contains(vA, "\x1b") || lipgloss.Width(vA) > size.Width || lipgloss.Height(vA) != size.Height {
			t.Fatalf("layout bounds violated at %+v:\n%s", size, vA)
		}
		_, provA, _ := a.clusters.Active()

		// Switch cluster with 'c'
		key(a, "c")
		vB := a.View()
		if !strings.Contains(vB, "[Beta]") || !strings.Contains(vB, "beta-edge") || strings.Contains(vB, "alpha-edge") {
			t.Fatalf("expected Beta cluster view after 'c', got:\n%s", vB)
		}
		if strings.Contains(vB, "\x1b") || lipgloss.Width(vB) > size.Width || lipgloss.Height(vB) != size.Height {
			t.Fatalf("layout bounds violated after switch at %+v:\n%s", size, vB)
		}
		// Late event from Cluster A must be rejected.
		if err := a.clusters.PublishEvent(events.Event{Provenance: provA, Topic: "snapshot", Payload: "late"}); !errors.Is(err, events.ErrSource) {
			t.Fatalf("expected ErrSource for late cluster-a event, got %v", err)
		}
		// Toggle hints OFF and verify cluster badge remains visible.
		key(a, "H")
		vNoHints := a.View()
		if !strings.Contains(vNoHints, "[Beta]") || strings.Contains(vNoHints, "Press ?") {
			t.Fatalf("unexpected hints-off view:\n%s", vNoHints)
		}

		// Verify per-cluster isolated Snapshot and Pin caches across Beta -> Alpha round-trip.
		pinB, okPinB := a.clusters.Pin()
		snapB, okSnapB := a.clusters.Snapshot()
		if !okPinB || pinB == "" || !okSnapB {
			t.Fatalf("expected isolated Beta snapshot & pin cache, got pin=%v snap=%v", okPinB, okSnapB)
		}
		key(a, "c") // Back to Alpha
		pinA, okPinA := a.clusters.Pin()
		snapA, okSnapA := a.clusters.Snapshot()
		if !okPinA || !okSnapA || pinA == pinB || snapA == nil || snapB == nil {
			t.Fatalf("expected distinct isolated Alpha snapshot & pin cache")
		}
	}
}

func TestMultiClusterSwitchFailureZeroesObservation(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	cA := makeTUICluster(t, "cluster-a", "Alpha", "alpha-edge", "alpha-db")
	cB := app.Cluster{
		ID:         "cluster-b",
		Name:       "BrokenBeta",
		Kind:       "offline",
		BundlePath: filepath.Join(t.TempDir(), "bundle-missing.ndx"),
		PinPath:    filepath.Join(t.TempDir(), "pin.json"),
		Provenance: model.Provenance{SourceKind: model.SourceOffline, ProfileID: "cluster-b", InstanceID: "BrokenBeta", Generation: 1},
	}

	a, err := New(console.Source{}, Options{Clusters: []app.Cluster{cA, cB}, ASCII: true})
	if err != nil {
		t.Fatal(err)
	}
	a.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	key(a, "1")
	if !strings.Contains(a.View(), "alpha-edge") {
		t.Fatalf("expected alpha-edge before switch:\n%s", a.View())
	}

	// Switch to broken Cluster B -> ZERO Cluster A peers/data may survive!
	key(a, "c")
	v := a.View()
	if len(a.obs.Value.Peers) != 0 || len(a.obs.Value.Edges) != 0 || a.obs.Freshness != model.Unknown || a.obs.Verification != model.Failed || a.obs.Provenance.ProfileID != "cluster-b" {
		t.Fatalf("expected zeroed failed observation for cluster-b, got %+v", a.obs)
	}
	if strings.Contains(v, "alpha-edge") || strings.Contains(v, "alpha-db") {
		t.Fatalf("cross-cluster contamination detected after failed switch:\n%s", v)
	}
	if !strings.Contains(v, "Refresh failed") || !strings.Contains(v, "[BrokenBeta]") {
		t.Fatalf("expected explicit refresh error and destination cluster badge:\n%s", v)
	}
}

func TestFourPillarNavigationAndCommands(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := time.Now().UTC()
	runs := make([]model.ExecutionRecord, 10)
	runLogs := map[string][]model.ExecutionLogLine{}
	for i := range runs {
		id := fmt.Sprintf("run-%02d", i+1)
		runs[i] = model.ExecutionRecord{
			ExecutionID: id,
			Kit:         "billing-sync",
			Flow:        "reconcile",
			Status:      "succeeded",
			UpdatedAt:   now,
		}
		runLogs[id] = []model.ExecutionLogLine{{Level: "info", Message: "completed " + id, Time: now}}
	}

	opt := Options{
		ASCII: true,
		Directories: []model.DirectoryObservation{
			{
				TargetID: "dir-1", Endpoint: "dir-1.example.invalid:443",
				Mode: 2, Generation: 9, RaftID: 1, RaftLeader: 1, AdminCount: 2, ViewerCount: 6,
				CertNotAfterUnix: now.Add(48 * time.Hour).Unix(),
				Reachable:        true, Authorized: true, StatusCode: 200, Latency: 4 * time.Millisecond,
			},
			{
				// Known-bad contact-vs-auth control: HTTP 403 proves TLS contact, NOT authorization.
				TargetID: "dir-2", Endpoint: "dir-2.example.invalid:443",
				Reachable: true, Authorized: false, StatusCode: 403, Latency: 7 * time.Millisecond,
			},
		},
		Relays: []model.RelayObservation{
			{
				TargetID: "relay-1", Endpoint: "relay-1.example.invalid:443",
				ActiveSessions: 5, ActiveConnections: 12, TrustRevision: 11,
				Draining: false, CertExpires: now.Add(24 * time.Hour), Reachable: true, Authorized: true,
			},
			{
				TargetID: "relay-2", Endpoint: "relay-2.example.invalid:443",
				ActiveSessions: 0, ActiveConnections: 0, TrustRevision: 10,
				Draining: true, LastReloadError: "bundle signature mismatch", Reachable: true, Authorized: true,
			},
		},
		TrustContinuity: &model.TrustContinuity{
			Generation:      9,
			ViewSequence:    44,
			CheckpointID:    "chk-9900112233445566778899",
			SecurityProfile: "PQ_STRICT",
			PeerPQReadiness: "unknown",
		},
		FleetTargets: []model.SentinelInstance{
			{
				TargetID: "srv-1", Name: "srv-prod", Edition: "server", Transport: "https",
				Healthy: true, Ready: true, LedgerAvailable: true, Coverage: model.CoverageComplete,
				KitCount: 3, FlowCount: 5,
			},
			{
				TargetID: "cmp-1", Name: "dev-laptop", Edition: "companion", Transport: "unix",
				Healthy: true, Ready: true, Coverage: model.CoveragePrincipalOnly,
				KitCount: 1, FlowCount: 2,
			},
		},
		CatalogKits: []model.CatalogKit{
			{
				Ref: model.ResourceRef{TargetID: "srv-1", Kind: "kit", ID: "ops.billing"}, Namespace: "ops",
				KitName: "billing", Revision: "v2", Enabled: true,
				Origins: []string{"https://billing.example.invalid"}, SecretRefs: []string{"sn.secret.ref:billing"},
			},
			{
				Ref: model.ResourceRef{TargetID: "srv-1", Kind: "kit", ID: "ops.broken"}, Namespace: "ops",
				KitName: "broken-kit", LoadError: "invalid manifest schema",
			},
		},
		Executions:    runs,
		ExecutionLogs: runLogs,
		OpsBaseKits: []model.OpsBaseKit{
			{
				ID: "kit-ops-1", Name: "Payroll Export", Namespace: "finance", Stage: model.StageShared,
				Revision: "payroll@4", TestedRevision: "payroll@4", TestsMatchRevision: true,
				Demand: model.DemandHigh, Readiness: model.ReadinessReady, Risk: model.RiskMedium,
				Candidate: &model.MigrationCandidate{
					ID: "cand-pay-1", KitID: "kit-ops-1", KitName: "Payroll Export",
					Revision: "payroll@4", DestinationTarget: "srv-prod", State: model.MigrationNominated,
				},
			},
		},
		Proposals: []model.ProposalItem{
			{
				ProposalID: "prop-rec-1", TargetID: "srv-prod", Kit: "billing", Operation: "deploy",
				Consequence: "C3", Status: "unknown_outcome", OperationID: "op-7788",
				IntentDigest: "deadbeef1234", ErrorCode: "timeout", ErrorMessage: "gateway timeout after write",
			},
		},
	}

	a, err := New(console.Practice(), opt)
	if err != nil {
		t.Fatal(err)
	}
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	key(a, "H") // turn off hints for clean full-width assertions

	// Verify Tab cycles through all 4 canonical pillars and wraps back to 1 Mesh.
	wantNav := []string{"[1 Mesh]", "[2 Fleet]", "[3 Ops-Base]", "[4 Reviews]", "[1 Mesh]"}
	for i, w := range wantNav {
		if i > 0 {
			a.Update(tea.KeyMsg{Type: tea.KeyTab})
		}
		if !strings.Contains(a.View(), w) {
			t.Fatalf("step %d: expected nav %q in:\n%s", i, w, a.View())
		}
	}

	// :directories (check Raft fields AND HTTP 403 contact-vs-auth distinction)
	runCmd(a, "directories")
	v := a.View()
	for _, s := range []string{"dir-1.example.invalid:443", "raft=1", "ldr=1", "dir-2.example.invalid:443", "contacted (HTTP 403)", "unauthorized"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":directories missing %q:\n%s", s, v)
		}
	}

	// :relays (check active + draining + reload error)
	runCmd(a, "relays")
	v = a.View()
	for _, s := range []string{"relay-1.example.invalid:443", "ACTIVE", "trust=11", "relay-2.example.invalid:443", "DRAINING", "bundle signature mismatch"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":relays missing %q:\n%s", s, v)
		}
	}

	// :dns (check PQ_STRICT policy + DNS + Expiry)
	runCmd(a, "dns")
	v = a.View()
	for _, s := range []string{"PQ_STRICT", "View Sequence: 44", "crm.example", "RelayGrant"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":dns missing %q:\n%s", s, v)
		}
	}

	// :network / :mesh returns to Mesh Overview
	runCmd(a, "network")
	if !strings.Contains(a.View(), "Verified Quorum") || !strings.Contains(a.View(), "laptop -> crm") {
		t.Fatalf(":network view unexpected:\n%s", a.View())
	}

	// :servers / :fleet (check Server Edition + Companion Edition + Coverage + optional license)
	runCmd(a, "servers")
	v = a.View()
	for _, s := range []string{"srv-prod", "Sentinel Server Edition", "Complete", "dev-laptop", "Sentinel Companion Edition", "Principal Only", "Unavailable (optional)"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":servers missing %q:\n%s", s, v)
		}
	}

	// :kits (check full kit catalog including LOAD_ERROR)
	runCmd(a, "kits")
	v = a.View()
	for _, s := range []string{"ops.billing", "enabled", "ops.broken-kit", "LOAD_ERROR"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":kits missing %q:\n%s", s, v)
		}
	}

	// :runs (check pagination page 1/2 -> ']' -> page 2/2 and log snapshot)
	runCmd(a, "runs")
	v = a.View()
	if !strings.Contains(v, "page 1/2") || !strings.Contains(v, "run-01") || !strings.Contains(v, "completed run-01") {
		t.Fatalf(":runs page 1 unexpected:\n%s", v)
	}
	key(a, "]")
	v = a.View()
	if !strings.Contains(v, "page 2/2") || !strings.Contains(v, "run-09") || !strings.Contains(v, "completed run-09") {
		t.Fatalf(":runs page 2 unexpected:\n%s", v)
	}

	// :candidates / :opsbase
	runCmd(a, "candidates")
	v = a.View()
	for _, s := range []string{"Payroll Export", "stage=shared", "demand=high", "nominated->srv-prod"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":candidates missing %q:\n%s", s, v)
		}
	}

	// :reviews (check unknown_outcome recovery item + inspector)
	runCmd(a, "reviews")
	v = a.View()
	for _, s := range []string{"prop-rec-1", "UNKNOWN_OUTCOME (RECOVERY)", "unknown_outcome recovery"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":reviews missing %q:\n%s", s, v)
		}
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	v = a.View()
	for _, s := range []string{"Inspector (Esc close)", "RECOVERY REQUIRED", "op-7788", "deadbeef1234"} {
		if !strings.Contains(v, s) {
			t.Fatalf(":reviews inspector missing %q:\n%s", s, v)
		}
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.inspecting {
		t.Fatal("expected Esc to close inspector")
	}

	// :why from Reviews pillar evaluates inline overlay and Esc returns cleanly
	runCmd(a, "why laptop crm https")
	if !a.whyOpen || !strings.Contains(a.View(), "Allowed") {
		t.Fatalf(":why failed:\n%s", a.View())
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.whyOpen || a.pillar != pillarReviews {
		t.Fatalf("expected Esc to return to pillarReviews, got whyOpen=%v pillar=%d", a.whyOpen, a.pillar)
	}
}

type mockSentinelReader struct {
	prov    model.Provenance
	caps    model.Observation[model.SentinelCapabilities]
	kit     model.Observation[model.KitSummary]
	flow    model.Observation[model.FlowSummary]
	exec    model.Observation[model.ExecutionSummary]
	license model.Observation[model.LicenseStatus]
	logs    []string
}

func (r mockSentinelReader) Capabilities() model.Observation[model.SentinelCapabilities] { return r.caps }
func (r mockSentinelReader) Kit() model.Observation[model.KitSummary]                   { return r.kit }
func (r mockSentinelReader) Flow() model.Observation[model.FlowSummary]                 { return r.flow }
func (r mockSentinelReader) Execution() model.Observation[model.ExecutionSummary]       { return r.exec }
func (r mockSentinelReader) License() model.Observation[model.LicenseStatus]            { return r.license }
func (r mockSentinelReader) Logs(ctx context.Context) <-chan model.Observation[model.LogEntry] {
	ch := make(chan model.Observation[model.LogEntry], len(r.logs))
	for _, msg := range r.logs {
		o := model.Observe(r.prov, time.Now(), model.LogEntry{ExecutionID: r.exec.Value.ID, Message: msg})
		o.Freshness = model.Fresh
		ch <- o
	}
	close(ch)
	return ch
}

func TestSentinelMissingLicenseControl(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	now := time.Now()
	prov := model.Provenance{SourceKind: model.SourceLive, ProfileID: "srv-nolic", InstanceID: "sentinel-1", Generation: 1}

	caps := model.Observe(prov, now, model.SentinelCapabilities{
		Identity:        model.SentinelIdentity{ID: "sentinel-1", Product: "server"},
		DurableLedger:   true,
		DynamicTriggers: true,
		Features:        []string{"kits", "flows", "executions"},
	})
	caps.Freshness = model.Fresh
	kit := model.Observe(prov, now, model.KitSummary{
		Name: "Customer Sync", Revision: "crm-sync@9",
		Origins: []string{"https://crm.example.invalid"}, SecretRef: "sn.secret.ref:crm",
		Triggers: []string{"schedule"}, Stores: []string{"customers"},
	})
	kit.Freshness = model.Fresh
	flow := model.Observe(prov, now, model.FlowSummary{Kit: "Customer Sync", Name: "sync"})
	flow.Freshness = model.Fresh
	exec := model.Observe(prov, now, model.ExecutionSummary{ID: "run-42", Flow: "sync", Durable: true, Status: "running"})
	exec.Freshness = model.Fresh

	// Known-bad control: License is UNAVAILABLE (Freshness: Unknown, as when /v2/license returns 404).
	missingLic := model.Observe(prov, now, model.LicenseStatus{})
	missingLic.Freshness = model.Unknown
	missingLic.Verification = model.Failed

	reader := mockSentinelReader{
		prov: prov, caps: caps, kit: kit, flow: flow, exec: exec, license: missingLic,
		logs: []string{"step 1 synced", "step 2 verified"},
	}

	got := string(renderRun(reader))
	if strings.Contains(got, "NDX Sentinel data unavailable") {
		t.Fatalf("missing optional license must NOT hide Sentinel data:\n%s", got)
	}
	for _, want := range []string{
		"Sentinel Server Edition",
		"sentinel-1",
		"Capabilities: kits, flows, executions",
		"Customer Sync crm-sync@9 / sync",
		"sn.secret.ref:crm",
		"License:      Unavailable (optional)",
		"run-42",
		"step 1 synced",
		"step 2 verified",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q when license unavailable:\n%s", want, got)
		}
	}

	// End-to-end HTTP control with a real *sentinel.Client where /v2/license returns 404!
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/capabilities":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"product": "companion", "instance_id": "cmp-nolic",
				"durable_ledger": true, "dynamic_triggers": false,
				"features": []string{"kits", "flows", "logs"},
			})
		case "/v2/kits":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"kits": []map[string]any{{
					"Name": "Customer Sync", "Revision": "local@1",
					"Origins": []string{"https://crm.example.invalid"},
					"secret_ref": "sn.secret.ref:local-crm",
					"Triggers": []string{"manual"}, "Stores": []string{"cache"},
					"Flows": []map[string]any{{"Kit": "Customer Sync", "Name": "sync"}},
				}},
			})
		case "/v2/executions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"executions": []map[string]any{{"ID": "run-99", "Flow": "sync", "Status": "completed", "Durable": true}},
			})
		case "/v2/executions/run-99/logs":
			fmt.Fprintln(w, `data:{"execution_id":"run-99","Message":"companion log ok"}`)
		case "/v2/license":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client, err := sentinel.New(sentinel.Config{
		Transport:  sentinel.TransportCompanionLocal,
		URL:        srv.URL,
		ProfileID:  "local-cmp",
		InstanceID: "cmp-nolic",
		Generation: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(console.Source{}, Options{SentinelClients: []*sentinel.Client{client}, ASCII: true})
	if err != nil {
		t.Fatal(err)
	}
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	key(a, "H")
	cmd := a.Init()
	if cmd == nil {
		t.Fatal("expected Init to return loadRun cmd")
	}
	a.Update(cmd())
	v := a.View()
	for _, want := range []string{"Sentinel Companion Edition", "cmp-nolic", "Customer Sync", "Unavailable (optional)", "run-99", "companion log ok"} {
		if !strings.Contains(v, want) {
			t.Fatalf("live companion without /v2/license missing %q:\n%s", want, v)
		}
	}

	// True all-unavailable control: when caps, kit, flow, AND execution are all unavailable, return unavailable notice.
	allBad := mockSentinelReader{prov: prov}
	if got := string(renderRun(allBad)); !strings.Contains(got, "NDX Sentinel data unavailable") {
		t.Fatalf("expected unavailable fallback when all endpoints fail, got:\n%s", got)
	}
}

func TestMultiSourceSimultaneousSession(t *testing.T) {
	t.Setenv("NO_COLOR", "1")

	// 1. Offline Mesh cluster
	cA := makeTUICluster(t, "cluster-a", "Alpha", "alpha-edge", "alpha-db")

	// 2. Live Companion Sentinel server (without /v2/license)
	sentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/capabilities":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"product": "companion", "instance_id": "multi-cmp",
				"durable_ledger": true, "features": []string{"kits", "flows"},
			})
		case "/v2/kits":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"kits": []map[string]any{{
					"Name": "Customer Sync", "Revision": "sync@5",
					"Origins": []string{"https://api.example.invalid"},
					"secret_ref": "sn.secret.ref:multi",
					"Triggers": []string{"manual"}, "Stores": []string{"crm"},
					"Flows": []map[string]any{{"Kit": "Customer Sync", "Name": "push"}},
				}},
			})
		case "/v2/executions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"executions": []map[string]any{{"ID": "run-multi", "Flow": "push", "Status": "ok", "Durable": true}},
			})
		case "/v2/executions/run-multi/logs":
			fmt.Fprintln(w, `data:{"execution_id":"run-multi","Message":"multi-source log line"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer sentSrv.Close()

	// 3. Live Hermes approval server
	hermesProv := model.Provenance{SourceKind: model.SourceLive, ProfileID: "hermes-live", InstanceID: "hermes-1", Generation: 1}
	pendingReq := model.ApprovalRequest{
		ID: "req-multi-1", Nonce: "nonce-1", Issuer: "Hermes", Class: model.C3, Pending: true,
		Provenance: hermesProv, ProfileID: "hermes-live", Requester: "ops-agent", Target: "multi-cmp",
		Operation: "Rotate webhook", KitRevision: "sync@5", AllowedOrigin: "https://api.example.invalid",
		SecretRef: "sn.secret.ref:multi", Expires: time.Now().Add(10 * time.Minute),
	}
	pendingReq.IntentDigest = pendingReq.Digest()
	pendingReq.Intent = pendingReq.IntentDigest

	hermesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token-123" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/approvals" {
			_ = json.NewEncoder(w).Encode([]model.ApprovalRequest{pendingReq})
			return
		}
		http.NotFound(w, r)
	}))
	defer hermesSrv.Close()

	// Write private 0700/0600 profile files for both Sentinel Profile and Hermes Profile.
	privDir := filepath.Join(t.TempDir(), "profiles")
	if err := os.Mkdir(privDir, 0700); err != nil {
		t.Fatal(err)
	}
	sentProfile := filepath.Join(privDir, "sentinel.json")
	hermesProfile := filepath.Join(privDir, "hermes.json")
	sentCfg, _ := json.Marshal(map[string]any{
		"Transport": "companion", "URL": sentSrv.URL,
		"ProfileID": "sent-prof", "InstanceID": "multi-cmp",
	})
	hermesCfg, _ := json.Marshal(map[string]any{
		"URL": hermesSrv.URL, "Bearer": "test-token-123",
		"ProfileID": "hermes-live", "InstanceID": "hermes-1",
	})
	if err := os.WriteFile(sentProfile, sentCfg, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hermesProfile, hermesCfg, 0600); err != nil {
		t.Fatal(err)
	}

	// Construct ONE unified TUI Model with ALL 4 sources active simultaneously!
	a, err := New(console.Source{}, Options{
		Clusters: []app.Cluster{cA},
		Profile:  sentProfile,
		Hermes:   hermesProfile,
		OpsBaseKits: []model.OpsBaseKit{{
			ID: "ops-multi", Name: "Order Router", Stage: model.StagePersonal,
			Demand: model.DemandHigh, Readiness: model.ReadinessReady, Risk: model.RiskLow,
			Revision: "router@1",
		}},
		ASCII: true,
	})
	if err != nil {
		t.Fatalf("multi-source New() must not reject simultaneous sources: %v", err)
	}
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	key(a, "H")

	// Execute async loaders from Init() (both Sentinel & Hermes).
	if cmd := a.loadRun(); cmd != nil {
		a.Update(cmd())
	}
	if cmd := a.readReviews(); cmd != nil {
		a.Update(cmd())
	}

	// Pillar 1: Mesh cluster Alpha is visible
	key(a, "1")
	if v := a.View(); !strings.Contains(v, "[Alpha]") || !strings.Contains(v, "alpha-edge") {
		t.Fatalf("multi-source Mesh missing Alpha:\n%s", v)
	}

	// Pillar 2: Fleet Sentinel Companion is visible
	key(a, "2")
	if v := a.View(); !strings.Contains(v, "multi-cmp") || !strings.Contains(v, "multi-source log line") {
		t.Fatalf("multi-source Fleet missing Sentinel Companion:\n%s", v)
	}

	// Pillar 3: Ops-Base kit is visible
	key(a, "3")
	if v := a.View(); !strings.Contains(v, "Order Router") || !strings.Contains(v, "stage=personal") {
		t.Fatalf("multi-source Ops-Base missing Order Router:\n%s", v)
	}

	// Pillar 4: Hermes C3 review is visible despite Mesh cluster having distinct provenance!
	key(a, "4")
	if v := a.View(); !strings.Contains(v, "req-multi-1") || !strings.Contains(v, "Rotate webhook") {
		t.Fatalf("multi-source Reviews missing Hermes request:\n%s", v)
	}
}

func TestLiveFilterAndInspector(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	a, err := New(console.Practice(), Options{
		ASCII: true,
		FleetTargets: []model.SentinelInstance{
			{TargetID: "s1", Name: "alpha-server", Edition: "server", Transport: "https", Healthy: true, Ready: true, Coverage: model.CoverageComplete, KitCount: 2},
			{TargetID: "c1", Name: "beta-companion", Edition: "companion", Transport: "unix", Healthy: true, Ready: true, Coverage: model.CoveragePrincipalOnly, KitCount: 1},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	key(a, "H")

	// Filter Mesh peers/grants with '/'
	key(a, "1")
	key(a, "/")
	key(a, "crm")
	v := a.View()
	if !strings.Contains(v, "Filter: /crm_") || !strings.Contains(v, "crm") {
		t.Fatalf("expected live mesh filter:\n%s", v)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnter}) // lock filter
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})   // clear filter
	if a.filter != "" {
		t.Fatalf("expected Esc to clear filter, got %q", a.filter)
	}

	// Filter Fleet servers with '/' -> only beta-companion matches -> Enter inspects -> Esc closes inspector
	key(a, "2")
	key(a, "/")
	key(a, "companion")
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	v = a.View()
	if !strings.Contains(v, "beta-companion") || strings.Contains(v, "alpha-server") {
		t.Fatalf("expected Fleet filter to keep only beta-companion:\n%s", v)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	v = a.View()
	if !strings.Contains(v, "Inspector (Esc close)") || !strings.Contains(v, "Sentinel Companion Edition") {
		t.Fatalf("expected Fleet inspector for beta-companion:\n%s", v)
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if a.inspecting {
		t.Fatal("expected Esc to close Fleet inspector")
	}
	a.Update(tea.KeyMsg{Type: tea.KeyEsc}) // clear filter

	// Filter Ops-Base candidates with '/'
	key(a, "3")
	key(a, "/")
	key(a, "invoice")
	a.Update(tea.KeyMsg{Type: tea.KeyEnter})
	v = a.View()
	if !strings.Contains(v, "Invoice Triage") || strings.Contains(v, "Weekly Digest") {
		t.Fatalf("expected Ops-Base filter to keep only Invoice Triage:\n%s", v)
	}
}

func countProcessSockets(t *testing.T) int {
	t.Helper()
	files, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", os.Getpid()))
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range files {
		dest, err := os.Readlink(filepath.Join(fmt.Sprintf("/proc/%d/fd", os.Getpid()), f.Name()))
		if err == nil && strings.HasPrefix(dest, "socket:") {
			n++
		}
	}
	return n
}

func TestZeroListeningSockets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux /proc fd check only")
	}
	// Known-bad control: verify socket counter detects a real listener.
	baseline := countProcessSockets(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	if countProcessSockets(t) <= baseline {
		ln.Close()
		t.Fatal("control check failed: did not detect open listening socket")
	}
	ln.Close()

	before := countProcessSockets(t)
	a, err := New(console.Practice(), Options{
		ASCII: true,
		FleetTargets: []model.SentinelInstance{{
			TargetID: "srv-1", Name: "srv-1", Edition: "server", Transport: "https", Healthy: true, Ready: true, Coverage: model.CoverageComplete,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = a.Init()
	a.Update(tea.WindowSizeMsg{Width: 140, Height: 40})
	for _, cmd := range []string{"network", "directories", "relays", "dns", "servers", "kits", "runs", "candidates", "reviews", "why laptop crm https"} {
		runCmd(a, cmd)
		_ = a.View()
	}
	if after := countProcessSockets(t); after > before {
		t.Fatalf("TUI opened %d unexpected socket(s) (before=%d after=%d)", after-before, before, after)
	}
}

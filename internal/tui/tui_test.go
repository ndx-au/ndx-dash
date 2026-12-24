package tui

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

func key(a *Model, s string) { a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}) }

func TestLayout(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	for _, size := range []tea.WindowSizeMsg{{Width: 80, Height: 24}, {Width: 140, Height: 40}} {
		for _, ascii := range []bool{true, false} {
			a, err := New(console.Practice(), Options{ASCII: ascii})
			if err != nil {
				t.Fatal(err)
			}
			a.Update(size)
			for i, text := range []string{"Verified Quorum", "laptop -> crm", "RelayGrant", "Pending C3", ":why laptop", "Glossary"} {
				key(a, string("12356?"[i]))
				v := a.View()
				if !strings.Contains(v, text) || strings.Contains(v, "\x1b") || lipgloss.Width(v) > size.Width || lipgloss.Height(v) != size.Height {
					t.Fatal(v)
				}
				if ascii && strings.IndexFunc(v, func(r rune) bool { return r > 127 }) >= 0 {
					t.Fatal(v)
				}
				if !ascii && !strings.Contains(v, model.DemoBanner) {
					t.Fatal(v)
				}
				if (size.Width >= 110 || i == 5) != strings.Contains(v, "What is this?") {
					t.Fatal(v)
				}
				if i == 5 {
					for _, s := range []string{"Why does it matter?", "What can I do?", "x reset"} {
						if !strings.Contains(v, s) {
							t.Fatal(v)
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
			t.Fatal(v)
		}
	}
	for _, s := range []string{"Press ?", "What is this?", "This snapshot is old.", " | "} {
		if strings.Contains(v, s) {
			t.Fatal(v)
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
	for _, c := range []struct{ keys, query, want string }{{"", "laptop crm https", "Allowed"}, {"", "crm laptop https", "Denied"}, {"v", "laptop crm https", "Revoked"}, {"s", "laptop crm https", "Stale"}, {"", "unknown crm https", "Unknown / Out of Scope"}} {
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
			t.Fatal(a.View())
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
		key(a, "4")
		key(a, "nnn")
		key(a, "H")
		view := a.View()
		for _, s := range []string{"DEMO", "NDX Sentinel", "Customer Sync", "crm-sync@3", "sn.secret.ref:demo-crm", "Read customer records", "Record completion", "Community / Demo"} {
			if !strings.Contains(view, s) {
				t.Fatal(s, view)
			}
		}
		if strings.Contains(view, "\x1b") || lipgloss.Width(view) > size.Width || lipgloss.Height(view) != size.Height {
			t.Fatal(view)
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
		key(a, "5H")
		see := func(s string) {
			t.Helper()
			v := a.View()
			if !strings.Contains(v, s) || !strings.Contains(v, "DEMO") || !strings.Contains(v, "Human approval required") || strings.Contains(v, "\x1b") || lipgloss.Width(v) > width {
				t.Fatal(v)
			}
		}
		for _, s := range []string{"crm-sync@3", "Update customer email", "sn.secret.ref:demo-crm", "Intent digest", "Expires", "CRM Companion", "Demo sales assistant"} {
			see(s)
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
		key(a, "2") // Peers view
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

		// B09: Verify per-cluster isolated Snapshot and Pin caches across Beta -> Alpha round-trip.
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
	key(a, "2") // Peers view
	if !strings.Contains(a.View(), "alpha-edge") {
		t.Fatalf("expected alpha-edge before switch:\n%s", a.View())
	}

	// B06: Switch to broken Cluster B -> ZERO Cluster A peers/data may survive!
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

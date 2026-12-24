package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/model"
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

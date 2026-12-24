package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/ndx-au/ndx-dash/internal/console"
	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/tui"
)

func TestParity(t *testing.T) {
	for _, c := range []struct{ peer, service, flag, key, want string }{
		{"laptop", "https", "", "", "Allowed"}, {"laptop", "smtp", "", "", "Denied"}, {"laptop", "https", "--revoke-demo", "v", "Revoked"}, {"laptop", "https", "--stale-demo", "s", "Stale"}, {"missing", "https", "", "", "Unknown / Out of Scope"},
	} {
		query := "--from " + c.peer + " --to crm --service " + c.service
		var out bytes.Buffer
		if err := run(context.Background(), strings.Fields("why --demo --json "+query+" "+c.flag), &out); err != nil {
			t.Fatal(err)
		}
		var result struct {
			model.AdmissionExplain
			console.Report
		}
		if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Verdict != c.want || result.Allowed != (c.want == "Allowed") || result.Banner != model.DemoBanner || !result.Provenance.Valid() {
			t.Fatal(out.String())
		}
		if len(result.Checks) != 6 || result.Checks[4].Name != "Revocation" || result.Checks[4].Passed != (c.want != "Revoked") {
			t.Fatal(result)
		}
		a, err := tui.New(console.Practice(), tui.Options{NoColor: true})
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{c.key, "w", query} {
			if k != "" {
				a.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)})
			}
		}
		a.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if !strings.Contains(a.View(), "\n"+result.Verdict+"\n") {
			t.Fatal(a.View())
		}
		t.Log(c.want, result.Allowed, result.Checks[4])
	}
}

func TestExports(t *testing.T) {
	for _, cmd := range []string{"peers", "status", "events --follow --count 9"} {
		var out bytes.Buffer
		if err := run(context.Background(), strings.Fields(cmd+" --demo --json"), &out); err != nil {
			t.Fatal(err)
		}
		d := json.NewDecoder(&out)
		n := 0
		for d.More() {
			var e events.Event
			n++
			if err := d.Decode(&e); err != nil || e.Banner != model.DemoBanner || !e.Provenance.Valid() || strings.HasPrefix(cmd, "events") && e.ID != uint64(n) {
				t.Fatal(e, err)
			}
		}
		if n == 0 || strings.HasPrefix(cmd, "events") && n != 9 {
			t.Fatal(n)
		}
	}
	for _, cmd := range []string{"status --demo --pin pin.json", "why --demo --class 4 --from laptop --to crm --service https", "events --demo --count -1", "peers --bundle state.json --pin pin.json"} {
		if run(context.Background(), strings.Fields(cmd), new(bytes.Buffer)) == nil {
			t.Fatal(cmd)
		}
	}
}

func TestStatusLabels(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"status", "--demo", "--json"}, &out); err != nil {
		t.Fatal(err)
	}
	var r console.Report
	if err := json.Unmarshal(out.Bytes(), &r); err != nil || r.Verification != "N/A" || r.VerifiedQuorum != "Verified" || !r.DirectoryReachable || r.Freshness != "Fresh" || r.ServiceCount != 1 || r.PeerCount != 2 {
		t.Fatal(out.String(), err)
	}
}

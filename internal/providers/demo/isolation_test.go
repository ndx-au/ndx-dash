package demo_test

import (
	"context"
	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestImportIsolation(t *testing.T) {
	files, e := filepath.Glob("*.go")
	if e != nil || len(files) == 0 {
		t.Fatal(e)
	}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		f, e := parser.ParseFile(token.NewFileSet(), file, nil, parser.ImportsOnly)
		if e != nil {
			t.Fatal(e)
		}
		for _, i := range f.Imports {
			path, e := strconv.Unquote(i.Path.Value)
			if e != nil {
				t.Fatal(e)
			}
			switch file {
			case "demo.go":
				switch path {
				case "sync", "context", "time", "errors", "strconv", "github.com/ndx-au/ndx-dash/internal/model", "github.com/ndx-au/ndx-dash/internal/events", "github.com/ndx-au/ndx-dash/internal/capabilities":
				default:
					t.Errorf("%s: unexpected demo dependency %s", file, path)
				}
			case "showcase.go":
				// Anti-Drift Rule 2: showcase.go decodes synthetic payloads through real
				// production decoders while still forbidding all network/OS/filesystem/
				// database/credential packages (net, net/http, os, os/exec, syscall,
				// database/sql, internal/profiles, internal/privatefile).
				switch path {
				case "bytes", "encoding/json", "errors", "fmt", "maps", "slices", "strings", "sync", "time",
					"github.com/ndx-au/ndx-dash/internal/events",
					"github.com/ndx-au/ndx-dash/internal/model",
					"github.com/ndx-au/ndx-dash/internal/providers/ndxip",
					"github.com/ndx-au/ndx-dash/internal/providers/opsbase",
					"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog",
					"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control",
					"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator",
					"github.com/ndx-au/ndx-dash/internal/pulse",
					"github.com/ndx-au/ndx-ip/core/wire":
				default:
					t.Errorf("%s: unexpected showcase dependency %s", file, path)
				}
			default:
				t.Errorf("unexpected demo source file %s importing %s", file, path)
			}
		}
	}
}
func check[T any](t *testing.T, o m.Observation[T], p m.Provenance) T {
	t.Helper()
	if o.Provenance != p || p.SourceKind != m.SourceDemo || o.Banner != m.DemoBanner || o.ObservedAt.IsZero() {
		t.Fatal(o)
	}
	return o.Value
}
func TestScenarios(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	for _, name := range []string{"pin.json", "profile.json"} {
		if e := os.WriteFile(name, []byte("unchanged"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	b := events.New(32)
	d := demo.New(1, b)
	p := d.Source()
	if e := b.SwitchSource(p); e != nil {
		t.Fatal(e)
	}
	r := d.Registry()
	if len(r.Available().Negotiate(capabilities.Approvals, capabilities.License, "missing")) != 2 {
		t.Fatal()
	}
	if !check(t, r.Topology(), p).Admission.Allowed {
		t.Fatal()
	}
	d.SetQuorum(false)
	q := check(t, r.Topology(), p).Quorum
	if !q.Reachable || q.Verification == m.Verified {
		t.Fatal(q)
	}
	d.SetQuorum(true)
	d.Advance(time.Minute)
	if r.Topology().Value.Admission.Allowed {
		t.Fatal("expired")
	}
	d.Renew()
	if !r.Topology().Value.Admission.Allowed {
		t.Fatal("renewal")
	}
	d.Revoke()
	v := check(t, r.Topology(), p)
	if v.Admission.Allowed || len(v.DNS) == 0 || !v.Edges[0].Revoked {
		t.Fatal(v)
	}
	check(t, r.Capabilities(), p)
	check(t, r.Kit(), p)
	check(t, r.Flow(), p)
	check(t, r.License(), p)
	d.AdvanceExecution()
	before := check(t, r.Execution(), p)
	count := 0
	for o := range r.Logs(context.Background()) {
		if check(t, o, p).ExecutionID != before.ID {
			t.Fatal()
		}
		count++
	}
	if count != 2 {
		t.Fatal(count)
	}
	for _, approve := range []bool{true, false} {
		req := check(t, r.Request(), p)
		vote := m.ApprovalDecision{ID: req.ID, Intent: req.Intent, Approve: approve, Provenance: p}
		bad := vote
		bad.Intent += " changed"
		if _, e := r.Decide(bad); e == nil {
			t.Fatal("wrong intent")
		}
		result, e := r.Decide(vote)
		if e != nil {
			t.Fatal(e)
		}
		record := check(t, result, p)
		if record.Provenance != p || record.Banner != m.DemoBanner || record.Approve != approve || r.Request().Value.Pending {
			t.Fatal(record)
		}
		if _, e = r.Decide(vote); e != demo.ErrReplay {
			t.Fatal(e)
		}
		if r.Execution().Value != before {
			t.Fatal("auto-dispatch")
		}
		d.Reset()
		if _, e = r.Decide(vote); e == nil {
			t.Fatal("pre-reset decision")
		}
		before = r.Execution().Value
	}
	stream, e := b.Replay(p, 0)
	if e != nil || len(stream) == 0 {
		t.Fatal(e)
	}
	for _, ev := range stream {
		if ev.Provenance != p || ev.Banner != m.DemoBanner || ev.Topic == "dispatch" {
			t.Fatal(ev)
		}
	}
	files, e := os.ReadDir(dir)
	if e != nil || len(files) != 2 {
		t.Fatal(files, e)
	}
	for _, name := range []string{"pin.json", "profile.json"} {
		data, e := os.ReadFile(name)
		if e != nil || string(data) != "unchanged" {
			t.Fatal(name, e)
		}
	}
}

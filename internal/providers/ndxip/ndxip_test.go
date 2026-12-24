package ndxip

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"github.com/ndx-au/ndx-ip/core/crypto"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/snapshot"
	"github.com/ndx-au/ndx-ip/directory/state"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/service"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func network(t *testing.T) (*enrollment.Network, w.ID, service.ServiceRef) {
	at := uint64(time.Now().Unix() - 5)
	n, e := enrollment.Init(at)
	must(t, e)
	a, e := n.Enroll("default", "laptop", at)
	must(t, e)
	b, e := n.Enroll("default", "crm", at)
	must(t, e)
	must(t, n.Grant("laptop", "crm", at))
	return n, w.ID(a), service.ServiceRef{Provider: w.ID(b), Name: "inventory", Port: 443, Action: "read", Protocol: 6, Class: 1}
}
func TestBundleAndWhy(t *testing.T) {
	n, src, ref := network(t)
	now := time.Now()
	pin := n.Pin
	b, e := n.Build(uint64(now.Unix()))
	must(t, e)
	d := t.TempDir()
	path, p := filepath.Join(d, "bundle-test.ndx"), filepath.Join(d, "pin.json")
	write := func(path string, v []byte) { must(t, os.WriteFile(path, v, 0600)) }
	data, e := json.Marshal(pin)
	must(t, e)
	write(p, data)
	write(path, b)
	o, e := InspectBundle(path, p, now)
	must(t, e)
	if o.Provenance.SourceKind != m.SourceOffline || o.Verification != m.Verified || o.Freshness != m.Fresh || len(o.Value.Peers) != 2 || len(o.Value.Services) < 1 || len(o.Value.Edges) != 1 || len(o.Value.DNS) != 2 || !o.Value.Admission.Allowed {
		t.Fatal(o)
	}
	o, e = InspectBundle(path, p, now.Add(25*time.Hour))
	must(t, e)
	if o.Freshness != m.Stale || o.Value.Admission.Allowed || len(o.Value.Warnings) == 0 {
		t.Fatal(o)
	}
	a, e := WhyBundle(path, p, src, ref, now)
	must(t, e)
	if !a.Allowed {
		t.Fatal(a)
	}
	a, e = WhyBundle(path, p, src, ref, now.Add(25*time.Hour))
	must(t, e)
	if a.Allowed || a.Verdict != "Stale" {
		t.Fatal(a)
	}
	table, e := admission.Compile(&pin, b, src, uint64(now.Unix()))
	must(t, e)
	check := func(want string) {
		t.Helper()
		a := Why(table, src, ref, true, m.Fresh, now)
		if a.Verdict != want || a.Allowed != (want == "Allowed") || len(a.Checks) != 6 {
			t.Fatal(a)
		}
	}
	check("Allowed")
	ref.Action = "write"
	check("Denied")
	ref.Action = "read"
	now = now.Add(25 * time.Hour)
	check("Stale")
	now = now.Add(-25 * time.Hour)
	ref.Provider = w.ID{}
	check("Unknown / Out of Scope")
	bad := func(path, reason string) {
		t.Helper()
		o, e := InspectBundle(path, p, now)
		if e == nil || !strings.Contains(e.Error(), reason) || o.Verification != m.Failed || len(o.Value.Peers) > 0 {
			t.Fatal(o, e)
		}
		t.Log(e)
	}
	bad(filepath.Join(d, "state.json"), "private")
	link := filepath.Join(d, "bundle-link.ndx")
	must(t, os.Symlink(path, link))
	bad(link, "")
	write(p, []byte(`{"nested":{"RelaySeed":"private"}}`))
	bad(path, "private")
	write(p, data)
	write(path, []byte(`{"nested":{"PrivateKey":"x"}}`))
	bad(path, "private")
	b[len(b)-1] ^= 1
	write(path, b)
	bad(path, "")
	b[len(b)-1] ^= 1
	write(path, b)
	pin.Authority.Root[0] ^= 1
	data, e = json.Marshal(pin)
	must(t, e)
	write(p, data)
	bad(path, "")
}
func TestObserver(t *testing.T) {
	for _, mode := range []string{"observer", "fallback", "nonce", "call", "uid"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "s")
			l, e := net.Listen("unix", path)
			must(t, e)
			srv := http.Server{Handler: http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error(r.Method)
				}
				switch {
				case mode == "nonce" && r.URL.Path == "/broker/v1/identity":
					out.Header().Set("Ndx-Request-Id", "x")
				case mode == "call" && r.URL.Path == "/broker/v1/call":
					out.WriteHeader(405)
				case r.URL.Path == "/broker/v1/diagnostics" || mode != "fallback" && r.URL.Path == "/observer/v1/diagnostics":
					fmt.Fprint(out, `{"count":1}`)
				default:
					http.NotFound(out, r)
				}
			})}
			go srv.Serve(l)
			defer srv.Close()
			uid := uint32(os.Geteuid())
			if mode == "uid" {
				uid++
			}
			b, e := ObserverDiagnostics(t.Context(), path, uid)
			if (e == nil) != (mode == "observer" || mode == "fallback") {
				t.Fatal(string(b), e)
			}
			t.Log(e)
		})
	}
}
func TestCollector(t *testing.T) {
	n, src, ref := network(t)
	at := uint64(time.Now().Unix())
	pin := n.Pin
	pin.OnlineMode = 1
	key, e := crypto.NewEd25519FromSeed(n.Offline)
	must(t, e)
	store, e := state.Open(filepath.Join(t.TempDir(), "zone"), pin, key)
	must(t, e)
	defer store.Close()
	raw, e := n.OnlineRecords(1, 1, w.ID{}, nil, at)
	must(t, e)
	must(t, store.Commit(state.Mutation{At: at, Records: raw}))
	view, _, _, e := store.View(src, 1, at, enrollment.Cursor{})
	must(t, e)
	var tamper atomic.Bool
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v3/diagnostics" {
			fmt.Fprintf(out, `{"raft_leader":1,"cert_not_after_unix":%d}`, at+900)
			return
		}
		payload := view
		if tamper.Load() {
			payload = append([][]byte{}, view...)
			last := len(payload) - 1
			payload[last] = append([]byte{}, view[last]...)
			payload[last][len(payload[last])-1] ^= 1
		}
		if err := snapshot.Write(out, payload); err != nil {
			return
		}
		out.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "test", InstanceID: "viewer", Generation: 4}
	bus := events.New(10)
	must(t, bus.SwitchSource(p))
	cfg := Config{ProfileID: p.ProfileID, Pin: pin, Viewer: src, Store: profiles.PinStore{Target: p, Path: filepath.Join(t.TempDir(), "pins")}, Client: srv.Client(), Bus: bus, StallTimeout: time.Second}
	if _, e := NewCollector(cfg); e == nil {
		t.Fatal("empty")
	}
	stream := srv.URL + "/v3/stream"
	cfg.Streams = []string{stream, stream}
	if _, e := NewCollector(cfg); e == nil {
		t.Fatal("duplicate")
	}
	down := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	down.EnableHTTP2 = true
	down.StartTLS()
	defer down.Close()
	cfg.Streams = []string{down.URL + "/v3/stream", stream}
	c, e := NewCollector(cfg)
	must(t, e)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	wait := func(f m.Freshness) Observation {
		t.Helper()
		for {
			o := c.Topology()
			if o.Freshness == f && o.Verification == m.Verified && strings.Contains(fmt.Sprint(o.Value.Expiry), "Directory certificate") {
				return o
			}
			select {
			case err := <-done:
				t.Fatalf("collector stopped %v %+v", err, o)
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	o := wait(m.Fresh)
	if !o.Value.Quorum.Reachable || o.Value.Quorum.Verification == m.Verified || !c.Why(src, ref, time.Now()).Allowed || o.Value.Generation != 1 || o.Provenance != p {
		t.Fatal(o)
	}
	if len(o.Value.Edges) == 0 {
		t.Fatal("expected live edges")
	}
	edge := o.Value.Edges[0]
	explained := c.Explain(m.Query{From: edge.From, To: edge.To, Service: edge.Service}, time.Now())
	if !explained.Value.Admission.Allowed || explained.Value.Admission.Verdict != "Allowed" {
		t.Fatalf("expected live Explain Allowed, got %+v", explained.Value.Admission)
	}
	if c.supervisor.Diagnostics().Failovers == 0 {
		t.Fatal("expected failover")
	}
	for _, name := range []string{"Snapshot", "ServiceGrant", "IPCapability", "SiteAuthorityCert"} {
		found := false
		for _, item := range o.Value.Expiry {
			if item.Name == name && item.Remaining(o.ObservedAt) > 0 {
				found = true
			}
		}
		if !found {
			t.Fatal("missing countdown", name)
		}
	}
	wait(m.Stale)
	if c.Why(src, ref, time.Now()).Allowed {
		t.Fatal("stale allowed")
	}
	cancel()
	must(t, <-done)
	ev, e := bus.Replay(p, 0)
	must(t, e)
	if len(ev) == 0 {
		t.Fatal("no event")
	}
	saved, e := cfg.Store.Get()
	must(t, e)
	for _, mode := range []string{"root", "rollback"} {
		bad := cfg
		if mode == "root" {
			bad.Pin.Authority.Root[0] ^= 1
		} else {
			bad.Pin.Generation++
		}
		c, e := NewCollector(bad)
		must(t, e)
		if e = c.Run(t.Context()); e == nil || c.Topology().Verification != m.Failed || len(c.Topology().Value.Peers) != 0 {
			t.Fatal(mode, e)
		}
		t.Log(mode, e)
	}
	// A clean replay succeeds against the same persisted floor.
	retry, e := NewCollector(cfg)
	must(t, e)
	restored, e := retry.restore()
	must(t, e)
	if _, e = enrollment.VerifyView(&restored, view, src, uint64(time.Now().Unix())); e != nil {
		t.Fatal("valid replay", e)
	}
	tamper.Store(true)
	cfg.Streams = []string{stream}
	rejected, e := NewCollector(cfg)
	must(t, e)
	limited, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	if err := rejected.Run(limited); err == nil || rejected.Topology().Verification != m.Failed || len(rejected.Topology().Value.Peers) != 0 {
		t.Fatal("tampered update accepted", err)
	} else {
		t.Log("tamper", err)
	}
	after, e := cfg.Store.Get()
	must(t, e)
	if after != saved {
		t.Fatal("pin overwritten")
	}
}

func TestRevokedTable(t *testing.T) {
	n, src, ref := network(t)
	at := uint64(time.Now().Unix())
	pin := n.Pin
	b, err := n.Build(at)
	must(t, err)
	_, err = admission.Compile(&pin, b, src, at)
	must(t, err)
	must(t, n.Revoke(ref.Provider))
	b, err = n.Build(at + 1)
	must(t, err)
	table, err := admission.Compile(&pin, b, src, at+1)
	must(t, err)
	a := Why(table, src, ref, true, m.Fresh, time.Unix(int64(at+1), 0))
	if a.Allowed || a.Verdict != "Revoked" || !strings.Contains(a.Reason, "still find") {
		t.Fatal(a)
	}
}

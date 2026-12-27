package web

import (
	"crypto/x509"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

func TestTrackTwo(t *testing.T) {
	for _, mode := range []string{"demo", "verified", "unverified"} {
		t.Run(mode, func(t *testing.T) {
			cfg := config{demo: mode == "demo"}
			if !cfg.demo {
				h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer example" {
						t.Error("unexpected upstream request")
						w.WriteHeader(403)
						return
					}
					routes := map[string]string{
						"/v2/capabilities":          `{"product":"server","operations":["logs"],"durable_ledger":true}`,
						"/v2/kits":                  `[{"name":"Customer Sync","revision":"crm-sync@3","origins":["https://crm.example.invalid"],"secret_ref":"sn.secret.ref:demo-crm"}]`,
						"/v2/flows":                 `[{"kit":"Customer Sync","name":"sync"}]`,
						"/v2/executions":            `[{"id":"run-1","flow":"sync","durable":true,"status":"running"}]`,
						"/v2/executions/run-1/logs": `{"message":"Read customer records"}`,
						"/v2/license":               `{"status":"active","tier":"Community","lease":"hidden-value"}`,
					}
					if routes[r.URL.Path] == "" {
						t.Error(r.URL.Path)
					}
					fmt.Fprintln(w, routes[r.URL.Path])
				})
				server := httptest.NewUnstartedServer(h)
				roots := x509.NewCertPool()
				if mode == "verified" {
					server.StartTLS()
					roots.AddCert(server.Certificate())
				} else {
					server.Start()
				}
				defer server.Close()
				var err error
				cfg.targetClient, err = sentinel.New(sentinel.Config{Transport: sentinel.TransportServerHTTP, ProfileID: "control", InstanceID: "crm", Generation: 1, URL: server.URL, Bearer: "example", RootCAs: roots})
				if err != nil {
					t.Fatal(err)
				}
			}
			b := openBrowser(t, cfg)
			const prefix = "/api/sentinel/"
			b.call(prefix+"license", "")
			if b.states["license"] == onboarding.Completed {
				t.Fatal("out of order completion")
			}
			b.call(prefix+"overview", "")
			kits := b.call(prefix+"kits", "")
			for _, s := range []string{"Customer Sync", "crm-sync@3", "crm.example.invalid", "sn.secret.ref:demo-crm"} {
				if !strings.Contains(kits, s) {
					t.Fatal(kits)
				}
			}
			b.call(prefix+"executions", "")
			if b.states["execution"] == onboarding.Completed {
				t.Fatal("missing log evidence")
			}
			b.check(b.request(prefix+"executions/other/logs", ""), 404)
			if cfg.demo {
				for range 3 {
					b.call("/api/demo/action", `{"action":"execution"}`)
				}
			}
			logs := b.call(prefix+"executions/run-1/logs", "")
			if !strings.Contains(logs, "Read customer records") || cfg.demo && (!strings.Contains(logs, "Record completion") || strings.Count(logs, "\n") != 4) {
				t.Fatal(logs)
			}
			if body := b.call(prefix+"license", ""); strings.Contains(body, "hidden-value") {
				t.Fatal("leaked lease")
			}
			var d dashboard
			if err := json.Unmarshal([]byte(b.call("/api/onboarding", "")), &d); err != nil {
				t.Fatal(err)
			}
			demo, verified := len(d.SentinelProgress.DemoCompleted), len(d.SentinelProgress.RealVerified)
			if cfg.demo && (demo != 4 || verified != 0) || mode == "verified" && (verified != 4 || demo != 0) || mode == "unverified" && demo+verified != 0 {
				t.Fatal(d.States, d.SentinelProgress)
			}
			if !cfg.demo {
				b.check(b.request("/api/demo/action", `{"action":"execution"}`), 400)
			}
		})
	}
}

func TestCompanionBFF(t *testing.T) {
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"product":"companion","operations":["logs"]}`)
	}))
	defer server.Close()
	c, err := sentinel.New(sentinel.Config{URL: server.URL, Transport: sentinel.TransportCompanionLocal, ProfileID: "local", InstanceID: "crm", Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{targetClient: c})
	for _, path := range []string{"overview", "kits", "executions", "executions/run-1/logs", "license"} {
		r := b.request("/api/sentinel/"+path, "")
		r.RemoteAddr = "192.0.2.1:443"
		r.Header.Set("X-Forwarded-For", "127.0.0.1")
		b.check(r, 403)
	}
	if hits.Load() != 0 {
		t.Fatal("remote request reached Companion")
	}
	r := b.request("/api/sentinel/overview", "")
	r.RemoteAddr = "[::1]:5432"
	b.check(r, 200)
	if hits.Load() != 1 {
		t.Fatal("missing local request")
	}
}

func TestRemoteUnixCompanion(t *testing.T) {
	c, err := sentinel.New(sentinel.Config{Socket: filepath.Join(t.TempDir(), "missing.sock"), Transport: sentinel.TransportCompanionLocal, ProfileID: "local", InstanceID: "crm", Generation: 1})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{targetClient: c})
	r := b.request("/api/sentinel/overview", "")
	r.RemoteAddr = "192.0.2.1:443"
	b.check(r, 403)
	r.RemoteAddr = "127.0.0.1:443"
	b.check(r, 502)
}

func TestMultiInstanceFleetAPI(t *testing.T) {
	t.Run("demo", func(t *testing.T) {
		b := openBrowser(t, config{demo: true})
		var list FleetListResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Instances) != 3 {
			t.Fatalf("expected 3 demo fleet instances, got %d", len(list.Instances))
		}
		// Operations server has nil License; executions must still be accessible.
		var opsFound bool
		for _, inst := range list.Instances {
			if inst.TargetID == "ops-server" {
				opsFound = true
				if inst.License != nil {
					t.Fatal("expected ops-server demo license to be optional/nil")
				}
			}
		}
		if !opsFound {
			t.Fatal("missing ops-server")
		}
		// Finance Automation kits include a load_error row.
		var kits FleetKitsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/fin-server/kits", "")), &kits); err != nil {
			t.Fatal(err)
		}
		var sawLoadErr bool
		for _, k := range kits.Kits {
			if k.LoadError != "" {
				sawLoadErr = true
			}
		}
		if !sawLoadErr || len(kits.Flows) == 0 {
			t.Fatalf("expected load_error kit and flows, got %+v", kits)
		}
		// Pagination with blobs=0.
		var page1 FleetExecutionsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/fin-server/executions?limit=2", "")), &page1); err != nil {
			t.Fatal(err)
		}
		if page1.Blobs != 0 || len(page1.Executions) != 2 || page1.NextCursor != 2 {
			t.Fatalf("unexpected page1: %+v", page1)
		}
		// JSON log snapshot.
		var logs FleetLogsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/fin-server/executions/exec-fin-104/logs", "")), &logs); err != nil {
			t.Fatal(err)
		}
		if len(logs.Logs) == 0 {
			t.Fatal("expected demo execution log lines")
		}
		// Operations server executions work cleanly with no license.
		var opsExecs FleetExecutionsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/ops-server/executions", "")), &opsExecs); err != nil {
			t.Fatal(err)
		}
		if len(opsExecs.Executions) == 0 {
			t.Fatal("missing executions when license is absent")
		}
	})

	t.Run("live_control_and_companion_guard", func(t *testing.T) {
		var companionHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok-live" {
				w.WriteHeader(403)
				return
			}
			switch r.URL.Path {
			case "/v2/identity":
				fmt.Fprint(w, `{"ok":true,"edition":"server","product":"sentinel","version":"2.5.0","build":"abc","principal":"ops"}`)
			case "/v2/capabilities":
				fmt.Fprint(w, `{"ok":true,"edition":"server","api_version":"2","control.v2":true,"ledger.durable":true}`)
			case "/v2/health/live", "/v2/health/ready":
				fmt.Fprint(w, `{"ok":true}`)
			case "/v2/diagnostics":
				fmt.Fprint(w, `{"ok":true,"ledger":true}`)
			case "/hl/kt":
				fmt.Fprint(w, `{"ok":true,"kits":[{"namespace":"ops","kit_name":"sync","name":"Sync","on":true},{"dir_name":"bad-kit","load_error":"invalid manifest"}]}`)
			case "/fl":
				fmt.Fprint(w, `{"flows":[{"id":"f1","name":"run-sync","kit":"ops.sync"}]}`)
			case "/v2/executions":
				if r.URL.Query().Get("blobs") != "0" {
					t.Errorf("expected blobs=0, got %q", r.URL.RawQuery)
				}
				fmt.Fprint(w, `{"ok":true,"executions":[{"execution_id":"ex-1","kit":"ops.sync","flow":"run-sync","status":"succeeded"}]}`)
			case "/v2/executions/ex-1/logs":
				fmt.Fprint(w, `{"ok":true,"logs":[{"level":"info","msg":"started"},{"level":"info","msg":"Authorization: Bearer tok-live"}]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer srv.Close()

		compSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			companionHits.Add(1)
			fmt.Fprint(w, `{"ok":true,"edition":"companion","product":"sentinel","version":"2.5.0","build":"abc","principal":"me"}`)
		}))
		defer compSrv.Close()

		ctrlSrv, err := control.New(control.Config{Transport: control.TransportServerHTTP, URL: srv.URL, Bearer: "tok-live"})
		if err != nil {
			t.Fatal(err)
		}
		catSrv, err := catalog.New(ctrlSrv)
		if err != nil {
			t.Fatal(err)
		}
		ctrlComp, err := control.New(control.Config{Transport: control.TransportCompanionLocal, URL: compSrv.URL})
		if err != nil {
			t.Fatal(err)
		}
		catComp, err := catalog.New(ctrlComp)
		if err != nil {
			t.Fatal(err)
		}

		b := openBrowser(t, config{
			fleet: []FleetTarget{
				{ID: "srv-1", Name: "Primary Server", Edition: "server", Transport: "https", Control: ctrlSrv, Catalog: catSrv},
				{ID: "comp-1", Name: "Local Companion", Edition: "companion", Transport: "local", Control: ctrlComp, Catalog: catComp},
			},
		})

		// Non-loopback caller must get 403 on Companion fleet drill-downs without hitting upstream.
		remReq := b.request("/api/fleet/comp-1/kits", "")
		remReq.RemoteAddr = "192.0.2.9:443"
		b.check(remReq, 403)
		if companionHits.Load() != 0 {
			t.Fatal("remote request reached Companion fleet endpoint")
		}

		// Generation mismatch -> 409.
		stale := b.request("/api/fleet", "")
		stale.Header.Set("X-Generation", "999")
		b.check(stale, 409)

		// Server fleet summary + kits + executions (blobs=0) + redacted logs.
		var list FleetListResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Instances) != 2 || list.Instances[0].LoadErrorCount != 1 || list.Instances[0].License != nil {
			t.Fatalf("unexpected live fleet list: %+v", list.Instances)
		}
		var kits FleetKitsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/srv-1/kits", "")), &kits); err != nil {
			t.Fatal(err)
		}
		if len(kits.Kits) != 2 || kits.Kits[0].LoadError == "" {
			t.Fatalf("expected load_error kit preserved in sorted live kits: %+v", kits.Kits)
		}
		var logs FleetLogsResponse
		if err := json.Unmarshal([]byte(b.call("/api/fleet/srv-1/executions/ex-1/logs", "")), &logs); err != nil {
			t.Fatal(err)
		}
		if len(logs.Logs) != 2 || strings.Contains(logs.Logs[1].Message, "tok-live") || logs.Logs[1].Message != "[redacted]" {
			t.Fatalf("expected redacted log snapshot, got %+v", logs.Logs)
		}
	})
}

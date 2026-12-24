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

package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

func TestFleetSignalsExplicitStates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/identity":
			fmt.Fprint(w, `{"ok":true,"edition":"server","product":"sentinel","version":"2.5.0","build":"abc","principal":"ops"}`)
		case "/v2/capabilities":
			fmt.Fprint(w, `{"ok":true,"edition":"server","api_version":"2","ledger.durable":true}`)
		case "/v2/health/live":
			fmt.Fprint(w, `{"ok":true}`)
		case "/v2/health/ready":
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"code":"POLICY_DENIED","msg":"principal not permitted"}`)
		case "/v2/diagnostics":
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"code":"NOT_FOUND"}`)
		case "/v2/executions":
			fmt.Fprint(w, `{"ok":true,"executions":[]}`)
		case "/hl/kt":
			fmt.Fprint(w, `{"ok":true,"kits":[{"namespace":"ops","kit_name":"sync","name":"Sync","on":true}]}`)
		case "/fl":
			fmt.Fprint(w, `{"flows":[{"id":"f1","name":"run-sync","kit":"ops.sync"}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctrl, err := control.New(control.Config{
		Transport: control.TransportServerHTTP,
		URL:       srv.URL,
		Bearer:    "tok",
		Scope:     m.CredentialScopeFleetObserver,
	})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.New(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{fleet: []FleetTarget{{ID: "srv-1", Name: "Primary", Edition: "server", Control: ctrl, Catalog: cat}}})

	var list FleetListResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 {
		t.Fatalf("instances = %d", len(list.Instances))
	}
	s := list.Instances[0]
	if s.CredentialScope != m.CredentialScopeFleetObserver {
		t.Fatalf("credential scope = %q", s.CredentialScope)
	}
	want := m.FleetSignals{
		HealthLive:   m.SignalOK,
		HealthReady:  m.SignalPolicyDenied,
		Identity:     m.SignalOK,
		Capabilities: m.SignalOK,
		Diagnostics:  m.SignalUnavailable,
		Kits:         m.SignalOK,
		Flows:        m.SignalOK,
		Executions:   m.SignalOK,
	}
	if s.Signals != want {
		t.Fatalf("signals = %+v, want %+v", s.Signals, want)
	}
	if s.KitCount != 1 || s.FlowCount != 1 || !s.Healthy || s.Ready {
		t.Fatalf("summary mismatch: %+v", s)
	}
}

func TestFleetKitScopedCredentialNoGlobalRequests(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	ctrl, err := control.New(control.Config{
		Transport: control.TransportServerHTTP,
		URL:       srv.URL,
		Bearer:    "tok-scoped",
		Scope:     m.CredentialScopeKitScoped,
	})
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.New(ctrl)
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{fleet: []FleetTarget{{ID: "scoped-1", Name: "Scoped", Edition: "server", Control: ctrl, Catalog: cat}}})

	var list FleetListResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
		t.Fatal(err)
	}
	s := list.Instances[0]
	if s.CredentialScope != m.CredentialScopeKitScoped {
		t.Fatalf("credential scope = %q", s.CredentialScope)
	}
	denied := m.SignalPolicyDenied
	want := m.FleetSignals{
		HealthLive:   denied,
		HealthReady:  denied,
		Identity:     denied,
		Capabilities: denied,
		Diagnostics:  denied,
		Kits:         denied,
		Flows:        denied,
		Executions:   denied,
	}
	if s.Signals != want {
		t.Fatalf("signals = %+v, want %+v", s.Signals, want)
	}
	if hits.Load() != 0 {
		t.Fatalf("kit-scoped credential reached upstream %d times, want 0", hits.Load())
	}
}

func TestFleetSignalsUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	addr := srv.URL
	srv.Close()

	ctrl, err := control.New(control.Config{
		Transport:         control.TransportServerHTTP,
		URL:               addr,
		Bearer:            "tok",
		Scope:             m.CredentialScopeFleetObserver,
		AllowInsecureHTTP: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{fleet: []FleetTarget{{ID: "down-1", Name: "Down", Edition: "server", Control: ctrl}}})

	var list FleetListResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
		t.Fatal(err)
	}
	s := list.Instances[0]
	for name, state := range map[string]m.SignalState{
		"health_live":  s.Signals.HealthLive,
		"health_ready": s.Signals.HealthReady,
		"identity":     s.Signals.Identity,
		"capabilities": s.Signals.Capabilities,
		"diagnostics":  s.Signals.Diagnostics,
		"executions":   s.Signals.Executions,
	} {
		if state != m.SignalUnreachable {
			t.Errorf("%s = %q, want %q", name, state, m.SignalUnreachable)
		}
	}
	if s.Error == "" {
		t.Fatal("expected error text for unreachable target")
	}
}

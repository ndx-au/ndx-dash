package web

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/mesh"
)

type fabricBrokerCall struct {
	TargetDeviceID string `json:"target_device_id"`
	Name           string `json:"name"`
	ServiceName    string `json:"service_name"`
	Action         string `json:"action"`
	Consequence    int    `json:"consequence"`
	Method         string `json:"method"`
	Path           string `json:"path"`
}

func startFabricBroker(t *testing.T, deny bool) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(dir, "broker.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sock, 0600); err != nil {
		l.Close()
		t.Fatal(err)
	}
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/broker/v1/identity":
			w.Header().Set("Ndx-Request-Id", "nonce-1")
			fmt.Fprint(w, `{"identity":"ndi:node"}`)
		case "/broker/v1/call":
			if deny {
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, "DENIED\n")
				return
			}
			var call fabricBrokerCall
			if err := json.NewDecoder(r.Body).Decode(&call); err != nil {
				t.Errorf("decode call: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if call.TargetDeviceID != "ndi:0123456789abcdef" || call.Action != "read" || call.Consequence != 1 || call.Method != "GET" {
				t.Errorf("unexpected broker call: %+v", call)
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, "POLICY")
				return
			}
			var body string
			switch {
			case call.ServiceName == "health-read" && call.Path == "/ops/v1/health":
				body = `{"identity":"ndi:srv1","generation":12}`
			case call.ServiceName == "inventory-read" && call.Path == "/ops/v1/inventory":
				body = `{"identity":"ndi:srv1","generation":12,"name":"prod-sre","kits":["acme.crm","ops.triage"],"flows":[{"name":"sync","flow":"acme.crm/sync","capability":"flow.invoke","consequence":"C2","timeout":"30s"}]}`
			case call.ServiceName == "flow-list" && call.Path == "/ops/v1/flows":
				body = `[{"name":"sync","flow":"acme.crm/sync","capability":"flow.invoke","consequence":"C2","timeout":"30s"}]`
			default:
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, "DENIED")
				return
			}
			_ = json.NewEncoder(w).Encode(struct {
				Status int    `json:"status"`
				Body   []byte `json:"body"`
			}{Status: 200, Body: []byte(body)})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(l)
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestFleetFabricTargetSignals(t *testing.T) {
	sock := startFabricBroker(t, false)
	c, err := mesh.New(mesh.Config{Socket: sock, Target: "ndi:0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{fleet: []FleetTarget{{
		ID: "fabric-1", Name: "Sentinel over fabric", Edition: "server", Transport: "ndx-mesh", Mesh: c,
	}}})

	var list FleetListResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Instances) != 1 {
		t.Fatalf("instances = %d", len(list.Instances))
	}
	s := list.Instances[0]
	if s.CredentialScope != m.CredentialScopeFabricGrant {
		t.Fatalf("credential scope = %q", s.CredentialScope)
	}
	want := m.FleetSignals{
		HealthLive:   m.SignalOK,
		HealthReady:  m.SignalUnsupportedOverFabric,
		Identity:     m.SignalOK,
		Capabilities: m.SignalUnsupportedOverFabric,
		Diagnostics:  m.SignalUnsupportedOverFabric,
		Kits:         m.SignalOK,
		Flows:        m.SignalOK,
		Executions:   m.SignalUnsupportedOverFabric,
	}
	if s.Signals != want {
		t.Fatalf("signals = %+v, want %+v", s.Signals, want)
	}
	if !s.Healthy || s.KitCount != 2 || s.FlowCount != 1 || s.Coverage != m.CoveragePartial {
		t.Fatalf("summary mismatch: %+v", s)
	}

	var kits FleetKitsResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet/fabric-1/kits", "")), &kits); err != nil {
		t.Fatal(err)
	}
	if len(kits.Kits) != 2 || len(kits.Flows) != 1 {
		t.Fatalf("kits=%+v flows=%+v", kits.Kits, kits.Flows)
	}
	b.check(b.request("/api/fleet/fabric-1/executions", ""), http.StatusNotImplemented)
	b.check(b.request("/api/fleet/fabric-1/executions/ex-1/logs", ""), http.StatusNotImplemented)
}

func TestFleetFabricTargetPolicyDenied(t *testing.T) {
	sock := startFabricBroker(t, true)
	c, err := mesh.New(mesh.Config{Socket: sock, Target: "ndi:0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{fleet: []FleetTarget{{
		ID: "fabric-denied", Name: "Denied fabric", Edition: "server", Transport: "ndx-mesh", Mesh: c,
	}}})

	var list FleetListResponse
	if err := json.Unmarshal([]byte(b.call("/api/fleet", "")), &list); err != nil {
		t.Fatal(err)
	}
	s := list.Instances[0]
	if s.Signals.HealthLive != m.SignalPolicyDenied || s.Signals.Identity != m.SignalPolicyDenied ||
		s.Signals.Kits != m.SignalPolicyDenied || s.Signals.Flows != m.SignalPolicyDenied {
		t.Fatalf("expected policy_denied signals, got %+v", s.Signals)
	}
	if s.Signals.Capabilities != m.SignalUnsupportedOverFabric || s.Signals.Executions != m.SignalUnsupportedOverFabric {
		t.Fatalf("unsupported-over-fabric signals altered: %+v", s.Signals)
	}
	if s.Error == "" {
		t.Fatal("expected error text")
	}
}

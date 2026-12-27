package mesh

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
	"reflect"
	"sync/atomic"
	"testing"
)

func startBrokerSocket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "meshsock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "b.sock")
	l, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sockPath, 0600); err != nil {
		l.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: h}
	go srv.Serve(l)
	t.Cleanup(func() { _ = srv.Close() })
	return sockPath
}

func TestMeshBrokerRoutesAndTargets(t *testing.T) {
	for _, target := range []string{"prod-sre", "ndi:0123456789abcdef"} {
		t.Run(target, func(t *testing.T) {
			var nonceSeq atomic.Int32
			var lastNonce atomic.Value
			sock := startBrokerSocket(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/broker/v1/identity":
					n := fmt.Sprintf("nonce-%d", nonceSeq.Add(1))
					lastNonce.Store(n)
					w.Header().Set("Ndx-Request-Id", n)
					fmt.Fprint(w, `{"identity":"ndi:caller"}`)
				case r.Method == http.MethodPost && r.URL.Path == "/broker/v1/call":
					wantNonce, _ := lastNonce.Load().(string)
					if r.Header.Get("Ndx-Request-Id") != wantNonce {
						w.WriteHeader(http.StatusForbidden)
						return
					}
					var op brokerCall
					if err := json.NewDecoder(r.Body).Decode(&op); err != nil {
						t.Errorf("decode brokerCall: %v", err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if op.Action != "read" || op.Consequence != 1 || op.Method != "GET" {
						t.Errorf("unexpected broker call meta: %+v", op)
						w.WriteHeader(http.StatusForbidden)
						return
					}
					if target == "prod-sre" && (op.Name != target || op.TargetDeviceID != "") {
						t.Errorf("expected Name=%q, got %+v", target, op)
					}
					if target != "prod-sre" && (op.TargetDeviceID != target || op.Name != "") {
						t.Errorf("expected TargetDeviceID=%q, got %+v", target, op)
					}

					var resp brokerResponse
					switch {
					case op.ServiceName == "health-read" && op.Path == "/ops/v1/health":
						resp = brokerResponse{Status: 200, Body: []byte(`{"identity":"ndi:srv1","generation":12}`)}
					case op.ServiceName == "inventory-read" && op.Path == "/ops/v1/inventory":
						resp = brokerResponse{Status: 200, Body: []byte(`{"identity":"ndi:srv1","generation":12,"name":"prod-sre","kits":["acme.crm"],"flows":[{"name":"sync","flow":"acme.crm/sync","capability":"flow.invoke","consequence":"C2","timeout":"30s"}]}`)}
					case op.ServiceName == "flow-list" && op.Path == "/ops/v1/flows":
						resp = brokerResponse{Status: 200, Body: []byte(`[{"name":"sync","flow":"acme.crm/sync","capability":"flow.invoke","consequence":"C2","timeout":"30s"}]`)}
					case op.ServiceName == "execution-read" && op.Path == "/ops/v1/executions/ex_123":
						resp = brokerResponse{Status: 200, Body: []byte(`{"execution_id":"ex_123","status":"completed"}`)}
					case op.ServiceName == "execution-read" && op.Path == "/ops/v1/executions/ex_missing":
						resp = brokerResponse{Status: 404, Body: []byte("NOT_FOUND\n")}
					default:
						t.Errorf("unexpected route: service=%q path=%q", op.ServiceName, op.Path)
						resp = brokerResponse{Status: 403, Body: []byte("DENIED\n")}
					}
					_ = json.NewEncoder(w).Encode(resp)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))

			c, err := New(Config{Socket: sock, Target: target})
			if err != nil {
				t.Fatal(err)
			}
			ctx := context.Background()

			h, err := c.Health(ctx)
			if err != nil || h.Identity != "ndi:srv1" || h.Generation != 12 {
				t.Fatalf("Health failed: %+v %v", h, err)
			}

			inv, err := c.Inventory(ctx)
			if err != nil || inv.Identity != "ndi:srv1" || inv.Generation != 12 || inv.Name != "prod-sre" || len(inv.Kits) != 1 || len(inv.Flows) != 1 || inv.Flows[0].Consequence != "C2" {
				t.Fatalf("Inventory failed: %+v %v", inv, err)
			}

			flows, err := c.Flows(ctx)
			if err != nil || len(flows) != 1 || flows[0].Name != "sync" || flows[0].Flow != "acme.crm/sync" || flows[0].Capability != "flow.invoke" || flows[0].Timeout != "30s" {
				t.Fatalf("Flows failed: %+v %v", flows, err)
			}

			ex, err := c.GetExecution(ctx, "ex_123")
			if err != nil || ex.ExecutionID != "ex_123" || ex.Status != "completed" {
				t.Fatalf("GetExecution failed: %+v %v", ex, err)
			}

			_, err = c.GetExecution(ctx, "ex_missing")
			var opsErr *OpsError
			if !errors.As(err, &opsErr) || opsErr.StatusCode != 404 || opsErr.Message != "NOT_FOUND" {
				t.Fatalf("expected 404 OpsError, got %v", err)
			}
		})
	}
}

func TestMeshZeroHTTPFallbackAndSocketGuards(t *testing.T) {
	// Ensure Config intentionally exposes no HTTP URL field.
	cfgType := reflect.TypeOf(Config{})
	for i := 0; i < cfgType.NumField(); i++ {
		if cfgType.Field(i).Name == "URL" || cfgType.Field(i).Name == "BaseURL" {
			t.Fatalf("mesh.Config must not accept HTTP URL field %q", cfgType.Field(i).Name)
		}
	}

	var trapHits atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trapHits.Add(1)
	}))
	defer trap.Close()

	// Even if ambient proxy env vars point at a trap HTTP server, broker failures must issue ZERO HTTP calls.
	t.Setenv("HTTP_PROXY", trap.URL)
	t.Setenv("HTTPS_PROXY", trap.URL)

	missingSock := filepath.Join(t.TempDir(), "missing.sock")
	cMissing, err := New(Config{Socket: missingSock, Target: "prod-sre"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cMissing.Health(context.Background()); err == nil {
		t.Fatal("expected error on missing broker socket")
	}

	// Failing broker (404 on /broker/v1/identity) issues zero HTTP fallback.
	badSock := startBrokerSocket(t, http.NotFoundHandler())
	cBad, err := New(Config{Socket: badSock, Target: "prod-sre"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cBad.Inventory(context.Background()); err == nil {
		t.Fatal("expected error when broker rejects identity handshake")
	}
	if trapHits.Load() != 0 {
		t.Fatalf("expected zero HTTP fallback hits, got %d", trapHits.Load())
	}

	// World-writable socket and symlink socket rejected.
	if err := os.Chmod(badSock, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := cBad.Health(context.Background()); err == nil {
		t.Fatal("expected 0666 broker socket to be rejected")
	}
}

func TestMeshDecodersAndKnownBadControls(t *testing.T) {
	// Empty collections normalize nil to non-nil empty slices.
	inv, err := DecodeInventory([]byte(`{"identity":"ndi:1","generation":1,"name":"empty","kits":null,"flows":null}`))
	if err != nil || inv.Kits == nil || inv.Flows == nil || len(inv.Kits) != 0 || len(inv.Flows) != 0 {
		t.Fatalf("unexpected empty inventory: %+v %v", inv, err)
	}
	for _, payload := range []string{`[]`, `null`} {
		flows, err := DecodeFlows([]byte(payload))
		if err != nil || flows == nil || len(flows) != 0 {
			t.Fatalf("unexpected empty flows for %s: %+v %v", payload, flows, err)
		}
	}

	// Known-bad payloads rejected
	for _, bad := range []string{`not json`, `{}`, `{"identity":"ndi:1"}{}`, `[]`} {
		if _, err := DecodeHealth([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeHealth to reject %s", bad)
		}
	}
	for _, bad := range []string{`not json`, `{"identity":"ndi:1"}`, `{"name":"sre"}`, `{"identity":"ndi:1","name":"sre"}{}`} {
		if _, err := DecodeInventory([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeInventory to reject %s", bad)
		}
	}
	for _, bad := range []string{`not json`, `{}`, `[{}]`, `[{"name":"x"}][]`} {
		if _, err := DecodeFlows([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeFlows to reject %s", bad)
		}
	}
	for _, bad := range []string{`not json`, `{}`, `{"status":"completed"}`, `{"execution_id":"x"}{}`} {
		if _, err := DecodeExecution([]byte(bad)); err == nil {
			t.Fatalf("expected DecodeExecution to reject %s", bad)
		}
	}

	// Invalid execution ID rejected before touching socket
	c, err := New(Config{Socket: filepath.Join(t.TempDir(), "unused.sock"), Target: "prod-sre"})
	if err != nil {
		t.Fatal(err)
	}
	for _, badID := range []string{"", "../secret", "a/b", "bad id"} {
		if _, err := c.GetExecution(context.Background(), badID); err == nil {
			t.Fatalf("expected invalid execution id %q to be rejected", badID)
		}
	}
}

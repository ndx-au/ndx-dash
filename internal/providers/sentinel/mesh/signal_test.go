package mesh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

func brokerReplySocket(t *testing.T, callStatus int, callBody string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "meshsig-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "b.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0600); err != nil {
		l.Close()
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/broker/v1/identity":
			w.Header().Set("Ndx-Request-Id", "nonce-1")
			fmt.Fprint(w, `{"identity":"ndi:node"}`)
		case "/broker/v1/call":
			w.WriteHeader(callStatus)
			fmt.Fprint(w, callBody)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go srv.Serve(l)
	t.Cleanup(func() { _ = srv.Close() })
	return path
}

func TestMeshBrokerErrorClassification(t *testing.T) {
	cases := []struct {
		name       string
		status     int
		body       string
		wantCode   string
		wantSignal m.SignalState
	}{
		{"denied", http.StatusForbidden, "DENIED\n", "DENIED", m.SignalPolicyDenied},
		{"scope", http.StatusForbidden, "SCOPE", "SCOPE", m.SignalPolicyDenied},
		{"revoked", http.StatusForbidden, "REVOKED", "REVOKED", m.SignalPolicyDenied},
		{"trust", http.StatusForbidden, "TRUST", "TRUST", m.SignalPolicyDenied},
		{"replay", http.StatusForbidden, "REPLAY", "REPLAY", m.SignalPolicyDenied},
		{"unknown-403", http.StatusForbidden, "nope", "", m.SignalPolicyDenied},
		{"stale", http.StatusServiceUnavailable, "STALE\n", "STALE", m.SignalStale},
		{"unavailable", http.StatusServiceUnavailable, "UNAVAILABLE", "UNAVAILABLE", m.SignalUnavailable},
		{"limit-429", http.StatusTooManyRequests, "LIMIT", "LIMIT", m.SignalUnavailable},
		{"limit-413", http.StatusRequestEntityTooLarge, "LIMIT", "LIMIT", m.SignalUnavailable},
		{"upstream-502", http.StatusBadGateway, "upstream failure", "", m.SignalUnavailable},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sock := brokerReplySocket(t, tc.status, tc.body)
			c, err := New(Config{Socket: sock, Target: "ndi:0123456789abcdef"})
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.Health(context.Background())
			if err == nil {
				t.Fatal("expected broker error")
			}
			var be *BrokerError
			if !errors.As(err, &be) {
				t.Fatalf("expected *BrokerError, got %T: %v", err, err)
			}
			if be.Code != tc.wantCode {
				t.Errorf("code = %q, want %q", be.Code, tc.wantCode)
			}
			if got := SignalStateOf(err); got != tc.wantSignal {
				t.Errorf("SignalStateOf = %q, want %q", got, tc.wantSignal)
			}
		})
	}
}

func TestMeshOpsAndTransportErrorClassification(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want m.SignalState
	}{
		{"nil", nil, m.SignalOK},
		{"upstream-401", &OpsError{StatusCode: 401}, m.SignalAuthFailed},
		{"upstream-403", &OpsError{StatusCode: 403}, m.SignalPolicyDenied},
		{"upstream-404", &OpsError{StatusCode: 404}, m.SignalUnavailable},
		{"upstream-503", &OpsError{StatusCode: 503}, m.SignalUnavailable},
		{"upstream-500", &OpsError{StatusCode: 500}, m.SignalError},
		{"context", context.DeadlineExceeded, m.SignalUnreachable},
		{"decode", errors.New("sentinel mesh: decode health: bad json"), m.SignalDecodeError},
	}
	for _, tc := range cases {
		if got := SignalStateOf(tc.err); got != tc.want {
			t.Errorf("%s: SignalStateOf(%v) = %q, want %q", tc.name, tc.err, got, tc.want)
		}
	}

	// Unreachable broker socket -> unreachable.
	missing := filepath.Join(t.TempDir(), "missing.sock")
	c, err := New(Config{Socket: missing, Target: "ndi:0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Health(context.Background()); err == nil || SignalStateOf(err) != m.SignalUnreachable {
		t.Fatalf("unreachable socket: err=%v state=%q", err, SignalStateOf(err))
	}

	// Malformed broker success payload -> decode_error.
	sock := brokerReplySocket(t, http.StatusOK, `{"status":200,"body":"bm90LWpzb24="}`)
	c2, err := New(Config{Socket: sock, Target: "ndi:0123456789abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Health(context.Background()); err == nil || SignalStateOf(err) != m.SignalDecodeError {
		t.Fatalf("malformed body: err=%v state=%q", err, SignalStateOf(err))
	}
}

func TestBrokerErrorParsing(t *testing.T) {
	err := brokerError(http.StatusForbidden, []byte("  DENIED \n"))
	var be *BrokerError
	if !errors.As(err, &be) || be.Code != "DENIED" || !strings.Contains(err.Error(), "DENIED") {
		t.Fatalf("unexpected broker error: %#v %v", be, err)
	}
	long := brokerError(http.StatusBadGateway, []byte(strings.Repeat("x", 400)))
	be = nil
	if !errors.As(long, &be) || be.Code != "" || len(be.Message) != 256 {
		t.Fatalf("unexpected long broker error: %#v", be)
	}
}

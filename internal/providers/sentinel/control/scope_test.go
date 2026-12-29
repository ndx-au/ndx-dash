package control

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/model"
)

func TestIsGlobalObservationPath(t *testing.T) {
	global := []string{
		"/v2/identity",
		"/v2/capabilities",
		"/v2/health/live",
		"/v2/health/ready",
		"/v2/diagnostics",
		"/v2/license",
		"/v2/executions",
		"/v2/executions?limit=1&blobs=0",
		"/v2/executions/ex-1",
		"/v2/executions/ex-1/logs",
		"/hl/kt",
		"/hl/runtime",
		"/fl",
		"/src",
		"/ex",
		"/lg",
		"/git",
		"/fs",
	}
	for _, p := range global {
		if !IsGlobalObservationPath(p) {
			t.Errorf("IsGlobalObservationPath(%q) = false, want true", p)
		}
	}
	scoped := []string{
		"/v2/events",
		"/v2/proposals",
		"/v2/proposals/p-1",
		"/v2/kits/ops.sync",
		"/v2/clients/heartbeat",
		"/v2",
		"/flx",
	}
	for _, p := range scoped {
		if IsGlobalObservationPath(p) {
			t.Errorf("IsGlobalObservationPath(%q) = true, want false", p)
		}
	}
}

func TestKitScopedCredentialDeniesGlobalWithoutRequest(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	c, err := New(Config{
		Transport: TransportServerHTTP,
		URL:       srv.URL,
		Bearer:    "tok",
		Scope:     model.CredentialScopeKitScoped,
	})
	if err != nil {
		t.Fatal(err)
	}
	if c.Scope() != model.CredentialScopeKitScoped {
		t.Fatalf("Scope() = %q", c.Scope())
	}

	_, err = c.Identity(context.Background())
	if err == nil {
		t.Fatal("expected global endpoint to be denied for kit-scoped credential")
	}
	if !errors.Is(err, ErrScopeDenied) {
		t.Fatalf("expected ErrScopeDenied, got %v", err)
	}
	if got := SignalStateOf(err); got != model.SignalPolicyDenied {
		t.Fatalf("SignalStateOf(scope denial) = %q, want %q", got, model.SignalPolicyDenied)
	}
	if hits.Load() != 0 {
		t.Fatalf("kit-scoped credential reached upstream %d times, want 0", hits.Load())
	}

	// Scoped routes are still allowed through.
	if _, status, err := c.Get(context.Background(), "/v2/events"); err != nil || status != http.StatusOK {
		t.Fatalf("scoped path denied: status=%d err=%v", status, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("scoped path hits = %d, want 1", hits.Load())
	}
}

func TestFleetObserverCredentialAllowsGlobalObservation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		fmt.Fprint(w, `{"ok":true,"edition":"server","product":"sentinel","version":"2.5.0","principal":"ops"}`)
	}))
	defer srv.Close()

	c, err := New(Config{
		Transport: TransportServerHTTP,
		URL:       srv.URL,
		Bearer:    "tok",
		Scope:     model.CredentialScopeFleetObserver,
	})
	if err != nil {
		t.Fatal(err)
	}
	doc, err := c.Identity(context.Background())
	if err != nil || doc.Version != "2.5.0" {
		t.Fatalf("identity = %+v, err = %v", doc, err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
}

func TestInvalidCredentialScopeRejected(t *testing.T) {
	_, err := New(Config{Transport: TransportServerHTTP, URL: "https://example.invalid", Bearer: "t", Scope: "bogus"})
	if !errors.Is(err, ErrInvalidConfig) {
		t.Fatalf("expected ErrInvalidConfig, got %v", err)
	}
}

func TestSignalStateOf(t *testing.T) {
	cases := []struct {
		err  error
		want model.SignalState
	}{
		{nil, model.SignalOK},
		{&APIError{StatusCode: 401}, model.SignalAuthFailed},
		{&APIError{StatusCode: 403}, model.SignalPolicyDenied},
		{&APIError{StatusCode: 404}, model.SignalUnavailable},
		{&APIError{StatusCode: 405}, model.SignalUnavailable},
		{&APIError{StatusCode: 501}, model.SignalUnavailable},
		{&APIError{StatusCode: 500}, model.SignalError},
		{fmt.Errorf("wrap: %w", ErrScopeDenied), model.SignalPolicyDenied},
		{context.DeadlineExceeded, model.SignalUnreachable},
		{errors.New("sentinel control: decode identity: bad json"), model.SignalDecodeError},
	}
	for _, tc := range cases {
		if got := SignalStateOf(tc.err); got != tc.want {
			t.Errorf("SignalStateOf(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}

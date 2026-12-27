package control

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNoDatabaseImports(t *testing.T) {
	paths, err := filepath.Glob("*.go")
	if err != nil || len(paths) == 0 {
		t.Fatal(err)
	}
	for _, path := range paths {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			name := strings.ToLower(imp.Path.Value)
			if strings.Contains(name, "database/sql") || strings.Contains(name, "sqlite") {
				t.Fatalf("forbidden database import %s in %s", name, path)
			}
		}
	}
}

func startPrivateSocket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ctlsock-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sockPath := filepath.Join(dir, "c.sock")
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

func testCertPool(t *testing.T, srv *httptest.Server) *x509.CertPool {
	t.Helper()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return pool
}

func TestServerHTTPSAndCompanionTransports(t *testing.T) {
	identityBody := `{"ok":true,"edition":"server","product":"server","version":"1.4.0","build":"prod","principal":"key:ops-reader","harness":"dash"}`
	capsBody := `{"ok":true,"edition":"server","api_version":"2","execution.history.durable":true,"execution.idempotency":true,"triggers.dynamic":true,"transport.unix":false,"outbound.http":true,"outbound.secrets":true,"mesh.ingress":true,"approval.server_validation":true,"approval.legacy_evidence":true,"approval.native_review":false,"mcp.stdio":false,"mcp.remote":false,"proposal.durable":false,"proposal.apply":false}`
	diagBody := `{"ok":true,"mesh":{"identity":"ndi:peer1","generation":4},"ledger":true,"metrics":{"requests":9}}`

	handler := func(expectedBearer string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if expectedBearer != "" && r.Header.Get("Authorization") != "Bearer "+expectedBearer {
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"ok":false,"err":"AUTH.INVALID","msg":"bearer token required"}`)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v2/identity":
				fmt.Fprint(w, identityBody)
			case "/v2/capabilities":
				fmt.Fprint(w, capsBody)
			case "/v2/health/live":
				fmt.Fprint(w, `{"ok":true}`)
			case "/v2/health/ready":
				fmt.Fprint(w, `{"ok":true}`)
			case "/v2/diagnostics":
				fmt.Fprint(w, diagBody)
			default:
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"ok":false,"err":"NOT_FOUND","code":"NOT_FOUND","msg":"NOT_FOUND"}`)
			}
		})
	}

	t.Run("server-https-bearer", func(t *testing.T) {
		srv := httptest.NewTLSServer(handler("srv-token"))
		defer srv.Close()
		c, err := New(Config{
			Transport: TransportServerHTTP,
			URL:       srv.URL,
			Bearer:    "srv-token",
			RootCAs:   testCertPool(t, srv),
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		id, err := c.Identity(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !id.OK || id.Edition != "server" || id.Product != "server" || id.Version != "1.4.0" || id.Build != "prod" || id.Principal != "key:ops-reader" || id.Harness != "dash" {
			t.Fatalf("unexpected identity: %+v", id)
		}
		caps, err := c.Capabilities(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if !caps.OK || caps.APIVersion != "2" || caps.Edition != "server" || !caps.Has("execution.history.durable") || !caps.Has("mesh.ingress") || caps.Has("transport.unix") {
			t.Fatalf("unexpected capabilities: %+v", caps)
		}
		live, err := c.HealthLive(ctx)
		if err != nil || !live.OK {
			t.Fatalf("unexpected health/live: %+v %v", live, err)
		}
		ready, err := c.HealthReady(ctx)
		if err != nil || !ready.OK {
			t.Fatalf("unexpected health/ready: %+v %v", ready, err)
		}
		diag, err := c.Diagnostics(ctx)
		if err != nil || !diag.OK || !diag.Ledger || len(diag.Mesh) == 0 || len(diag.Metrics) == 0 {
			t.Fatalf("unexpected diagnostics: %+v %v", diag, err)
		}
	})

	t.Run("companion-unix-socket-bearer", func(t *testing.T) {
		sock := startPrivateSocket(t, handler("cmp-token"))
		c, err := New(Config{
			Transport: TransportCompanionLocal,
			Socket:    sock,
			Bearer:    "cmp-token",
		})
		if err != nil {
			t.Fatal(err)
		}
		id, err := c.Identity(context.Background())
		if err != nil || !id.OK {
			t.Fatalf("unix companion identity failed: %+v %v", id, err)
		}
	})

	t.Run("companion-loopback-http", func(t *testing.T) {
		srv := httptest.NewServer(handler(""))
		defer srv.Close()
		c, err := New(Config{
			Transport: TransportCompanionLocal,
			URL:       srv.URL,
		})
		if err != nil {
			t.Fatal(err)
		}
		live, err := c.HealthLive(context.Background())
		if err != nil || !live.OK {
			t.Fatalf("loopback companion health failed: %+v %v", live, err)
		}
	})
}

func TestEd25519CanonicalSigningV2(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	expectedFP := FingerprintPublicKey(pub)
	emptyDigest := sha256.Sum256(nil)
	expectedDigest := hex.EncodeToString(emptyDigest[:])

	var tamper atomic.Bool
	var verified atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected Authorization header on Ed25519 signed request")
		}
		sigHdr := r.Header.Get("X-Sn-Sig")
		tsHdr := r.Header.Get("X-Sn-Time")
		parts := strings.Split(sigHdr, ":")
		if len(parts) != 5 || parts[0] != "v2" || parts[1] != expectedFP || len(parts[2]) != 22 || parts[3] != expectedDigest {
			t.Errorf("malformed X-Sn-Sig header: %q", sigHdr)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		sig, err := base64.StdEncoding.Strict().DecodeString(parts[4])
		if err != nil || len(sig) != ed25519.SignatureSize {
			t.Errorf("invalid base64 signature")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if tamper.Load() {
			sig[0] ^= 0xff
		}
		canonical, err := json.Marshal([]string{
			"sentinel-request-v2",
			parts[1],
			parts[2],
			tsHdr,
			r.Method,
			strings.ToLower(r.Host),
			r.URL.RequestURI(),
			"", "", "", "",
			parts[3],
		})
		if err != nil {
			t.Fatal(err)
		}
		if !ed25519.Verify(pub, canonical, sig) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"ok":false,"err":"DENIED","code":"DENIED","msg":"invalid signature"}`)
			return
		}
		verified.Add(1)
		fmt.Fprint(w, `{"ok":true,"edition":"server","product":"server","version":"1.0","build":"prod","principal":"key:ed"}`)
	}))
	defer srv.Close()

	c, err := New(Config{
		Transport: TransportServerHTTP,
		URL:       srv.URL,
		Key:       priv,
		RootCAs:   testCertPool(t, srv),
	})
	if err != nil {
		t.Fatal(err)
	}
	id, err := c.Identity(context.Background())
	if err != nil || id.Principal != "key:ed" || verified.Load() != 1 {
		t.Fatalf("signed request failed: %+v %v", id, err)
	}

	tamper.Store(true)
	_, err = c.Identity(context.Background())
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusUnauthorized || apiErr.Code != "DENIED" {
		t.Fatalf("expected 401 DENIED APIError on tampered signature, got %v", err)
	}
}

func TestConfigAndCompanionAccessGuards(t *testing.T) {
	// Companion remote BFF access guard
	for _, bad := range []string{"", "192.0.2.5:1234", "203.0.113.1", "example.invalid:8080", "not-an-ip"} {
		if err := ValidateCompanionAccess(bad); !errors.Is(err, ErrRemoteCompanion) {
			t.Fatalf("expected ErrRemoteCompanion for %q, got %v", bad, err)
		}
	}
	for _, good := range []string{"127.0.0.1:4321", "127.0.0.1", "[::1]:4321", "::1"} {
		if err := ValidateCompanionAccess(good); err != nil {
			t.Fatalf("expected loopback %q to pass, got %v", good, err)
		}
	}

	// Non-loopback Companion targets rejected
	for _, badURL := range []string{"https://example.invalid", "http://192.0.2.10:8080", "http://localhost:8080"} {
		if _, err := New(Config{Transport: TransportCompanionLocal, URL: badURL}); err == nil {
			t.Fatalf("expected non-literal-loopback Companion URL %q to be rejected", badURL)
		}
	}

	// Remote plaintext HTTP rejected for Server transport
	if _, err := New(Config{Transport: TransportServerHTTP, URL: "http://example.invalid", Bearer: "tok"}); err == nil {
		t.Fatal("expected plaintext remote HTTP server URL to be rejected")
	}

	// Server transport requires exclusively Bearer or Ed25519 key
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if _, err := New(Config{Transport: TransportServerHTTP, URL: "https://example.invalid"}); err == nil {
		t.Fatal("expected missing auth to fail")
	}
	if _, err := New(Config{Transport: TransportServerHTTP, URL: "https://example.invalid", Bearer: "tok", Key: priv}); err == nil {
		t.Fatal("expected dual auth to fail")
	}
	if _, err := New(Config{Transport: TransportCompanionLocal, URL: "http://127.0.0.1:8080", Key: priv}); err == nil {
		t.Fatal("expected Ed25519 key on Companion to fail")
	}

	// Private socket security checks: symlink and world-writable socket rejected
	sock := startPrivateSocket(t, http.NotFoundHandler())
	link := sock + ".lnk"
	if err := os.Symlink(sock, link); err != nil {
		t.Fatal(err)
	}
	cLink, err := New(Config{Transport: TransportCompanionLocal, Socket: link})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cLink.HealthLive(context.Background()); err == nil {
		t.Fatal("expected symlink socket to be rejected")
	}

	if err := os.Chmod(sock, 0666); err != nil {
		t.Fatal(err)
	}
	cWorld, err := New(Config{Transport: TransportCompanionLocal, Socket: sock})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cWorld.HealthLive(context.Background()); err == nil {
		t.Fatal("expected 0666 socket to be rejected")
	}
}

func TestRedirectsBlockedAndBodyBounded(t *testing.T) {
	var redirectTargetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectTargetHits.Add(1)
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer target.Close()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/health/live":
			http.Redirect(w, r, target.URL, http.StatusFound)
		case "/v2/diagnostics":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("a"), int(MaxBodyBytes)+16))
		}
	}))
	defer srv.Close()

	c, err := New(Config{Transport: TransportCompanionLocal, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.HealthLive(context.Background()); !errors.Is(err, ErrRedirectBlocked) {
		t.Fatalf("expected ErrRedirectBlocked, got %v", err)
	}
	if redirectTargetHits.Load() != 0 {
		t.Fatalf("redirect target was contacted %d times", redirectTargetHits.Load())
	}
	if _, err := c.Diagnostics(context.Background()); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("expected ErrBodyTooLarge, got %v", err)
	}
}

func TestAPIErrorVsEmptyCollectionVsDecodeError(t *testing.T) {
	// HTTP 200 {ok:false} application error -> *APIError
	_, err := DecodeExecutionPage([]byte(`{"ok":false,"err":"DENIED","code":"DENIED","msg":"DENIED"}`))
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 200 || apiErr.Code != "DENIED" || apiErr.Message != "DENIED" {
		t.Fatalf("expected HTTP 200 DENIED APIError, got %v", err)
	}

	// Companion localapi HTTP 200 {ok:false, err:..., msg:...} (no "code" field) -> *APIError
	_, err = DecodeIdentity([]byte(`{"ok":false,"err":"AUTH.INVALID","msg":"bearer token required"}`))
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.StatusCode != 200 || apiErr.Code != "AUTH.INVALID" || apiErr.Message != "bearer token required" {
		t.Fatalf("expected AUTH.INVALID APIError, got %v", err)
	}

	// Healthy empty collections -> non-nil empty slice, nil error
	page, err := DecodeExecutionPage([]byte(`{"ok":true,"executions":[]}`))
	if err != nil || page.Executions == nil || len(page.Executions) != 0 || page.NextCursor != 0 {
		t.Fatalf("expected empty healthy execution page, got %+v %v", page, err)
	}
	props, err := DecodeProposalList([]byte(`{"ok":true,"proposals":[]}`))
	if err != nil || props == nil || len(props) != 0 {
		t.Fatalf("expected empty healthy proposal list, got %+v %v", props, err)
	}
	logs, err := DecodeExecutionLogs([]byte(`{"ok":true,"logs":[]}`))
	if err != nil || logs == nil || len(logs) != 0 {
		t.Fatalf("expected empty healthy logs, got %+v %v", logs, err)
	}

	// HealthReady bare {"ok":false} is unready (not APIError), whereas error code is APIError
	h, err := DecodeHealth([]byte(`{"ok":false}`))
	if err != nil || h.OK {
		t.Fatalf("expected HealthDoc{OK:false}, nil; got %+v %v", h, err)
	}
	_, err = DecodeHealth([]byte(`{"ok":false,"err":"STALE_AUTHORITY","code":"STALE_AUTHORITY","msg":"STALE_AUTHORITY"}`))
	apiErr = nil
	if !errors.As(err, &apiErr) || apiErr.Code != "STALE_AUTHORITY" {
		t.Fatalf("expected STALE_AUTHORITY APIError, got %v", err)
	}

	// Malformed JSON and trailing garbage -> decode error (NOT *APIError)
	for _, bad := range []string{`not json`, `{"ok":true,"executions":[]}{}`, `[]`, `null`, `{"executions":[]}`} {
		_, err := DecodeExecutionPage([]byte(bad))
		if err == nil {
			t.Fatalf("expected error for malformed payload %q", bad)
		}
		var ae *APIError
		if errors.As(err, &ae) {
			t.Fatalf("malformed payload %q must not return *APIError, got %+v", bad, ae)
		}
	}
}

func TestCapabilitiesRejectsLegacyFeaturesShape(t *testing.T) {
	legacyPayloads := []string{
		`{"product":"server","features":["logs","executions"],"operations":["logs"]}`,
		`{"ok":true,"edition":"server","features":["logs"]}`,
		`{"ok":true,"edition":"server","api_version":"1","execution.history.durable":true}`,
		`{"ok":true,"edition":"server","api_version":"2","features":["logs"]}`,
		`{"ok":true,"edition":"server","api_version":"2","execution.history.durable":"yes"}`,
	}
	for _, payload := range legacyPayloads {
		if _, err := DecodeCapabilities([]byte(payload)); err == nil {
			t.Fatalf("expected legacy/invalid capability payload to be rejected: %s", payload)
		}
	}
}

func TestExecutionsPaginationLoopDetectionAndFailedRecord(t *testing.T) {
	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/executions":
			if r.URL.Query().Get("blobs") != "0" {
				t.Errorf("expected blobs=0, got %q", r.URL.RawQuery)
			}
			cur := r.URL.Query().Get("cursor")
			switch mode.Load() {
			case 0: // healthy 2-page pagination
				if cur == "" {
					fmt.Fprint(w, `{"ok":true,"executions":[{"principal":"p1","scope":"companion","operation_id":"op-2","kit":"acme.crm","flow":"sync","revision":"rev2","causation_id":"c2","intent_digest":"d2","execution_id":"ex-2","attempt_id":"a2","status":"completed","error_code":"","error_message":"","created_unix":200,"updated_unix":201}],"next_cursor":42}`)
				} else if cur == "42" {
					fmt.Fprint(w, `{"ok":true,"executions":[{"principal":"p1","scope":"companion","operation_id":"op-1","kit":"acme.crm","flow":"sync","revision":"rev1","causation_id":"c1","intent_digest":"d1","execution_id":"ex-1","attempt_id":"a1","status":"failed","error_code":"FLOW.FAILED","error_message":"boom","created_unix":100,"updated_unix":101}]}`)
				} else {
					t.Errorf("unexpected cursor %q", cur)
				}
			case 1: // immediate repeated cursor loop
				fmt.Fprint(w, `{"ok":true,"executions":[],"next_cursor":42}`)
			case 2: // multi-page cycle 42 -> 17 -> 42
				if cur == "" {
					fmt.Fprint(w, `{"ok":true,"executions":[{"execution_id":"e1"}],"next_cursor":42}`)
				} else if cur == "42" {
					fmt.Fprint(w, `{"ok":true,"executions":[{"execution_id":"e2"}],"next_cursor":17}`)
				} else {
					fmt.Fprint(w, `{"ok":true,"executions":[{"execution_id":"e3"}],"next_cursor":42}`)
				}
			}
		case "/v2/executions/ex-failed":
			// Real Control v2 reply() for a stored failed execution returns ok:false with execution object.
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"ok":false,"err":"RESOURCE_BUSY","code":"RESOURCE_BUSY","operation":{"operation_id":"op-f"},"execution":{"principal":"p1","scope":"server","operation_id":"op-f","kit":"acme.crm","flow":"sync","revision":"r1","causation_id":"c1","intent_digest":"dg","execution_id":"ex-failed","attempt_id":"att-1","status":"failed","error_code":"RESOURCE_BUSY","error_message":"busy","created_unix":10,"updated_unix":11},"receipt":{"execution_id":"ex-failed","status":"failed","intent_digest":"dg","error_code":"RESOURCE_BUSY"}}`)
		case "/v2/executions/ex-missing":
			fmt.Fprint(w, `{"ok":false,"err":"NOT_FOUND","code":"NOT_FOUND","msg":"NOT_FOUND"}`)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Transport: TransportCompanionLocal, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	all, err := c.ListAllExecutions(ctx, 1, 10, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 2 || all[0].ExecutionID != "ex-2" || all[0].AttemptID != "a2" || all[0].CausationID != "c2" || all[0].IntentDigest != "d2" || all[1].ExecutionID != "ex-1" || all[1].ErrorCode != "FLOW.FAILED" || all[1].ErrorMessage != "boom" {
		t.Fatalf("unexpected executions: %+v", all)
	}

	// Direct repeated cursor rejected
	mode.Store(1)
	if _, err := c.ListExecutions(ctx, 1, 42, false); !errors.Is(err, ErrCursorLoop) {
		t.Fatalf("expected ErrCursorLoop on direct repeat, got %v", err)
	}

	// Multi-page cycle rejected
	mode.Store(2)
	if _, err := c.ListAllExecutions(ctx, 1, 10, false); !errors.Is(err, ErrCursorLoop) {
		t.Fatalf("expected ErrCursorLoop on multi-page cycle, got %v", err)
	}

	// Stored failed execution retrieved cleanly
	ex, err := c.GetExecution(ctx, "ex-failed")
	if err != nil || ex.ExecutionID != "ex-failed" || ex.Status != "failed" || ex.ErrorCode != "RESOURCE_BUSY" {
		t.Fatalf("expected stored failed execution, got %+v %v", ex, err)
	}

	// Missing execution returns typed APIError
	_, err = c.GetExecution(ctx, "ex-missing")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "NOT_FOUND" {
		t.Fatalf("expected NOT_FOUND APIError, got %v", err)
	}
}

func TestExecutionLogsRedaction(t *testing.T) {
	const clientBearer = "my-unique-session-val-99"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/executions/ex-1/logs" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprintf(w, `{"ok":true,"logs":[
			{"level":"INFO","msg":"flow started cleanly"},
			{"level":"WARN","msg":"Authorization: Bearer abc123"},
			{"level":"INFO","msg":"password=hunter2"},
			{"level":"INFO","msg":"leaked %s here"},
			{"level":"INFO","msg":"jwt eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.sig"},
			{"level":"INFO","msg":"completed 12 items"}
		]}`, clientBearer)
	}))
	defer srv.Close()

	c, err := New(Config{Transport: TransportCompanionLocal, URL: srv.URL, Bearer: clientBearer})
	if err != nil {
		t.Fatal(err)
	}
	logs, err := c.GetExecutionLogs(context.Background(), "ex-1")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"flow started cleanly",
		"[redacted]",
		"[redacted]",
		"[redacted]",
		"[redacted]",
		"completed 12 items",
	}
	if len(logs) != len(want) {
		t.Fatalf("got %d logs, want %d: %+v", len(logs), len(want), logs)
	}
	for i, w := range want {
		if logs[i].Message != w {
			t.Fatalf("log[%d] = %q, want %q", i, logs[i].Message, w)
		}
	}
}

func TestProposalsListAndGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/proposals":
			if r.URL.Query().Get("limit") != "25" {
				t.Errorf("expected limit=25, got %q", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"ok":true,"proposals":[{"proposal_id":"pr-1","principal":"agent-1","harness":"codex","scope":"companion","operation_id":"op-1","operation":"source.write","kit":"acme.crm","revision":"rev-1","consequence":"C3","intent_digest":"abcd","diff_text":"--- a/fl/sync.lua\n+++ b/fl/sync.lua\n","effects":{"outbound.origins":["https://api.example.invalid"],"sn.secret.ref":["crm_key"]},"status":"pending_review","approver":"","approval_channel":"","approved_unix":0,"decision_reason":"","execution_id":"","error_code":"","error_message":"","created_unix":1000,"updated_unix":1001,"expires_unix":1900}]}`)
		case "/v2/proposals/pr-1":
			fmt.Fprint(w, `{"ok":true,"proposal":{"proposal_id":"pr-1","principal":"agent-1","harness":"codex","scope":"companion","operation_id":"op-1","operation":"source.write","kit":"acme.crm","revision":"rev-1","consequence":"C3","intent_digest":"abcd","diff_text":"--- a/fl/sync.lua\n+++ b/fl/sync.lua\n","effects":{"outbound.origins":["https://api.example.invalid"],"sn.secret.ref":["crm_key"]},"files":[{"path":"fl/sync.lua","absent":false,"expected_etag":"etag1","content":"return function() end\n"}],"status":"approved","approver":"owner","approval_channel":"cli","approved_unix":1050,"decision_reason":"looks good","execution_id":"ex-9","error_code":"","error_message":"","created_unix":1000,"updated_unix":1050,"expires_unix":1900}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Transport: TransportCompanionLocal, URL: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	list, err := c.ListProposals(ctx, 25)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ProposalID != "pr-1" || list[0].Consequence != "C3" || list[0].Status != "pending_review" || list[0].ExpiresUnix != 1900 {
		t.Fatalf("unexpected proposal list: %+v", list)
	}

	prop, err := c.GetProposal(ctx, "pr-1")
	if err != nil {
		t.Fatal(err)
	}
	if prop.ProposalID != "pr-1" || prop.Approver != "owner" || prop.ApprovalChannel != "cli" || prop.ApprovedUnix != 1050 || prop.DecisionReason != "looks good" || prop.ExecutionID != "ex-9" || len(prop.Files) != 1 || prop.Files[0].Path != "fl/sync.lua" || prop.Files[0].ExpectedETag != "etag1" {
		t.Fatalf("unexpected proposal detail: %+v", prop)
	}
}

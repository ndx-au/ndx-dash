// Package qualify implements M5 cutover qualification tests:
// browser/API regression parity, absence of retired sentinel-dash surfaces,
// and forked-client server-side commercial license enforcement.
package qualify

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
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/migrate"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-dash/internal/web"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/service"
)

type browserSession struct {
	t       *testing.T
	handler http.Handler
	host    string
	cookie  *http.Cookie
	csrf    string
	gen     string
	token   string
}

func openWebSession(t *testing.T, opt web.Options) *browserSession {
	t.Helper()
	if opt.Host == "" {
		opt.Host = "127.0.0.1:8787"
	}
	if opt.PrefsDir == "" {
		opt.PrefsDir = filepath.Join(t.TempDir(), "prefs")
	}
	h, err := web.NewHandler(opt)
	if err != nil {
		t.Fatalf("web.NewHandler: %v", err)
	}
	req := httptest.NewRequest("GET", "http://"+opt.Host+"/", nil)
	req.Host = opt.Host
	req.RemoteAddr = "127.0.0.1:43210"
	if opt.Token != "" {
		req.Header.Set("Authorization", "Bearer "+opt.Token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status=%d body=%s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("missing session cookie")
	}
	body := rec.Body.String()
	csrf := extractAttr(t, body, "data-token")
	gen := extractAttr(t, body, "data-generation")
	return &browserSession{
		t:       t,
		handler: h,
		host:    opt.Host,
		cookie:  cookies[0],
		csrf:    csrf,
		gen:     gen,
		token:   opt.Token,
	}
}

func extractAttr(t *testing.T, html, attr string) string {
	t.Helper()
	re := regexp.MustCompile(attr + `="([^"]+)"`)
	match := re.FindStringSubmatch(html)
	if len(match) != 2 {
		t.Fatalf("attribute %s not found in HTML", attr)
	}
	return match[1]
}

func (b *browserSession) do(method, path string, body string) *httptest.ResponseRecorder {
	b.t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "http://"+b.host+path, reader)
	req.Host = b.host
	req.RemoteAddr = "127.0.0.1:43210"
	req.AddCookie(b.cookie)
	req.Header.Set("X-CSRF-Token", b.csrf)
	req.Header.Set("X-Generation", b.gen)
	if method != "GET" {
		req.Header.Set("Origin", "http://"+b.host)
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Content-Type", "application/json")
	}
	if b.token != "" {
		req.Header.Set("Authorization", "Bearer "+b.token)
	}
	rec := httptest.NewRecorder()
	b.handler.ServeHTTP(rec, req)
	return rec
}

func verifySentinelV2Sig(r *http.Request, pub ed25519.PublicKey) bool {
	fields := strings.Split(r.Header.Get("X-Sn-Sig"), ":")
	if len(fields) != 5 || fields[0] != "v2" {
		return false
	}
	hash := sha256.Sum256(pub)
	if fields[1] != base64.StdEncoding.EncodeToString(hash[:]) {
		return false
	}
	emptyDigest := fmt.Sprintf("%x", sha256.Sum256(nil))
	if fields[3] != emptyDigest {
		return false
	}
	sig, err := base64.StdEncoding.DecodeString(fields[4])
	if err != nil {
		return false
	}
	envelope, _ := json.Marshal([]string{
		"sentinel-request-v2",
		fields[1],
		fields[2],
		r.Header.Get("X-Sn-Time"),
		r.Method,
		strings.ToLower(r.Host),
		r.URL.RequestURI(),
		"", "", "", "",
		fields[3],
	})
	return ed25519.Verify(pub, envelope, sig)
}

func TestBrowserAndAPIParity(t *testing.T) {
	// 1. Multi-profile attachment & isolated credential storage via migrate + internal/profiles.
	pubA, privA, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pubB, privB, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fpA := sha256.Sum256(pubA)
	fpB := sha256.Sum256(pubB)

	var signedHitsA atomic.Int32
	srvA := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifySentinelV2Sig(r, pubA) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		signedHitsA.Add(1)
		routes := map[string]string{
			"/v2/identity":               `{"id":"srv-a","product":"server"}`,
			"/v2/capabilities":           `{"product":"server","instance_id":"srv-a","operations":["logs","kits"],"durable_ledger":true,"dynamic_triggers":true}`,
			"/v2/kits":                   `{"kits":[{"name":"Customer Sync","revision":"crm-sync@4","triggers":["manual","webhook"],"stores":["customers"],"secret_ref":"sn.secret.ref:crm-prod","origins":["https://crm.example.invalid"]}]}`,
			"/v2/flows":                  `[{"kit":"Customer Sync","name":"sync"}]`,
			"/v2/executions":             `{"executions":[{"id":"run-42","flow":"sync","durable":true,"status":"running"}]}`,
			"/v2/executions/run-42/logs": "data: {\"execution_id\":\"run-42\",\"message\":\"Synced 12 records\"}\ndata: {\"execution_id\":\"run-42\",\"message\":\"Authorization: Bearer supersecret\"}\n",
			"/v2/license":                `{"product":"server","edition":"Standard","tier":"Pro","status":"active","lease":"private-lease-secret"}`,
		}
		body, ok := routes[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		fmt.Fprint(w, body)
	}))
	defer srvA.Close()

	srvB := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifySentinelV2Sig(r, pubB) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		fmt.Fprint(w, `{"id":"srv-b","product":"server"}`)
	}))
	defer srvB.Close()

	srcDir := t.TempDir()
	if err := os.Chmod(srcDir, 0700); err != nil {
		t.Fatal(err)
	}
	exportPath := filepath.Join(srcDir, "export.json")
	exportPayload, _ := json.Marshal(migrate.LegacyExport{
		Instances: []migrate.LegacyInstance{
			{ID: "srv-a", Name: "Primary", Addr: srvA.URL, Transport: "server"},
			{ID: "srv-b", Name: "Secondary", Addr: srvB.URL, Transport: "server"},
		},
		Keypairs: []migrate.LegacyKeypair{
			{ID: "srv-a", PublicKey: base64.StdEncoding.EncodeToString(pubA), PrivateKey: base64.StdEncoding.EncodeToString(privA), Fingerprint: hex.EncodeToString(fpA[:])},
			{ID: "srv-b", PublicKey: base64.StdEncoding.EncodeToString(pubB), PrivateKey: base64.StdEncoding.EncodeToString(privB), Fingerprint: hex.EncodeToString(fpB[:])},
		},
	})
	if err := os.WriteFile(exportPath, exportPayload, 0600); err != nil {
		t.Fatal(err)
	}
	profileDir := filepath.Join(t.TempDir(), "profiles")
	if _, err := migrate.Migrate(migrate.Options{From: exportPath, To: profileDir}); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}

	store := profiles.Store{Path: profileDir}
	_, credA, err := migrate.LoadMigratedCredential(store, "srv-a")
	if err != nil {
		t.Fatal(err)
	}
	_, credB, err := migrate.LoadMigratedCredential(store, "srv-b")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(credA.PrivateKey, credB.PrivateKey) {
		t.Fatal("credentials leaked across profiles")
	}

	// 2. Attach migrated Ed25519 profiles to providers/sentinel and verify server-side signing.
	roots := x509.NewCertPool()
	roots.AddCert(srvA.Certificate())
	roots.AddCert(srvB.Certificate())

	clientA, err := sentinel.New(sentinel.Config{
		Transport:  sentinel.TransportServerHTTP,
		URL:        credA.Endpoint,
		ProfileID:  "srv-a",
		InstanceID: "srv-a",
		Key:        credA.PrivateKey,
		Generation: 1,
		RootCAs:    roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	clientB, err := sentinel.New(sentinel.Config{
		Transport:  sentinel.TransportServerHTTP,
		URL:        credB.Endpoint,
		ProfileID:  "srv-b",
		InstanceID: "srv-b",
		Key:        credB.PrivateKey,
		Generation: 1,
		RootCAs:    roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	if clientB.Identity().Value.ID != "srv-b" {
		t.Fatal("secondary profile Ed25519 identity failed")
	}

	// 3. Exercise internal/web BFF for kits, flows, triggers, stores, live executions, logs, and sanitized license.
	sess := openWebSession(t, web.Options{TargetClient: clientA})

	ovRec := sess.do("GET", "/api/sentinel/overview", "")
	if ovRec.Code != http.StatusOK || !strings.Contains(ovRec.Body.String(), `"durable_ledger":true`) {
		t.Fatalf("overview failed: %d %s", ovRec.Code, ovRec.Body.String())
	}

	kitRec := sess.do("GET", "/api/sentinel/kits", "")
	if kitRec.Code != http.StatusOK {
		t.Fatalf("kits failed: %d %s", kitRec.Code, kitRec.Body.String())
	}
	for _, want := range []string{"Customer Sync", "crm-sync@4", "manual", "webhook", "customers", "sn.secret.ref:crm-prod", "sync"} {
		if !strings.Contains(kitRec.Body.String(), want) {
			t.Fatalf("kits response missing %q: %s", want, kitRec.Body.String())
		}
	}

	execRec := sess.do("GET", "/api/sentinel/executions", "")
	if execRec.Code != http.StatusOK || !strings.Contains(execRec.Body.String(), "run-42") {
		t.Fatalf("executions failed: %d %s", execRec.Code, execRec.Body.String())
	}

	logRec := sess.do("GET", "/api/sentinel/executions/run-42/logs", "")
	if logRec.Code != http.StatusOK || !strings.Contains(logRec.Body.String(), "Synced 12 records") || !strings.Contains(logRec.Body.String(), "[redacted]") || strings.Contains(logRec.Body.String(), "supersecret") {
		t.Fatalf("logs parity/redaction failed: %d %s", logRec.Code, logRec.Body.String())
	}

	licRec := sess.do("GET", "/api/sentinel/license", "")
	if licRec.Code != http.StatusOK || !strings.Contains(licRec.Body.String(), `"Status":"active"`) || strings.Contains(licRec.Body.String(), "private-lease-secret") {
		t.Fatalf("sanitized license failed: %d %s", licRec.Code, licRec.Body.String())
	}
	if signedHitsA.Load() < 5 {
		t.Fatalf("expected >=5 Ed25519-verified requests to primary server, got %d", signedHitsA.Load())
	}

	// 4. Exercise providers/hermes C3 single-use approval parity (no auto-dispatch, replay rejected).
	var decided atomic.Bool
	prov := m.Provenance{SourceKind: m.SourceLive, ProfileID: "hermes-1", InstanceID: "gw-1", Generation: 1}
	reqItem := m.ApprovalRequest{
		ID:            "req-1",
		Issuer:        "Hermes",
		Requester:     "agent-1",
		Target:        "crm",
		Operation:     "update-contact",
		KitRevision:   "crm-sync@4",
		AllowedOrigin: "https://crm.example.invalid",
		SecretRef:     "sn.secret.ref:crm-prod",
		ProfileID:     "hermes-1",
		Nonce:         "nonce-1",
		Provenance:    prov,
		Expires:       time.Now().Add(5 * time.Minute).UTC().Truncate(time.Second),
		Class:         m.C3,
		Pending:       true,
	}
	reqItem.IntentDigest = reqItem.Digest()
	reqItem.Intent = reqItem.IntentDigest

	hermesSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer hermes-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/v1/approvals" {
			cur := reqItem
			cur.Pending = !decided.Load()
			json.NewEncoder(w).Encode([]m.ApprovalRequest{cur})
			return
		}
		if r.Method == "POST" && r.URL.Path == "/v1/approvals/req-1/decide" {
			if decided.Swap(true) {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.Write([]byte(`{"dispatched":false,"decision":"approved","requestID":"req-1"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer hermesSrv.Close()

	hc, err := hermes.New(hermes.Config{URL: hermesSrv.URL, Bearer: "hermes-token", ProfileID: "hermes-1", InstanceID: "gw-1"})
	if err != nil {
		t.Fatal(err)
	}
	vote := reqItem.Vote(true)
	obsDec, err := hc.Decide(vote)
	if err != nil || obsDec.Value.Dispatched {
		t.Fatalf("hermes decide failed: obs=%+v err=%v", obsDec, err)
	}
	if _, err := hc.Decide(vote); !errors.Is(err, hermes.ErrReplay) {
		t.Fatalf("expected ErrReplay on second decide, got %v", err)
	}

	// 5. Exercise providers/ndxip offline public bundle inspection & :why parity.
	bundlePath, pinPath, srcID, svcRef := writeTestBundle(t)
	now := time.Now()
	obsBundle, err := ndxip.InspectBundle(bundlePath, pinPath, now)
	if err != nil || obsBundle.Verification != m.Verified || len(obsBundle.Value.Peers) != 2 {
		t.Fatalf("ndxip InspectBundle failed: obs=%+v err=%v", obsBundle, err)
	}
	verdict, err := ndxip.WhyBundle(bundlePath, pinPath, srcID, svcRef, now)
	if err != nil || verdict.Verdict != "Allowed" || !verdict.Allowed {
		t.Fatalf("expected Allowed :why verdict, got %+v err=%v", verdict, err)
	}
}

func TestRetiredSurfacesAbsent(t *testing.T) {
	sess := openWebSession(t, web.Options{Demo: true})

	// Probe retired sentinel-dash routes and assert none return 200.
	retiredRoutes := []string{
		"/api/editor",
		"/api/files",
		"/api/rag",
		"/api/docker",
		"/api/cms",
		"/api/library",
		"/api/proxy",
		"/editor",
		"/rag",
		"/docker",
		"/cms",
	}
	for _, route := range retiredRoutes {
		rec := sess.do("GET", route, "")
		if rec.Code == http.StatusOK {
			t.Fatalf("retired sentinel-dash route %s returned 200 OK", route)
		}
	}

	// Verify strict CSP and zero retired authoring/jQuery/CDN strings in rendered HTML and embedded assets.
	rootRec := sess.do("GET", "/", "")
	if rootRec.Code != http.StatusOK {
		t.Fatalf("GET / failed: %d", rootRec.Code)
	}
	csp := rootRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") || !strings.Contains(csp, "script-src 'self'") {
		t.Fatalf("weak CSP header: %q", csp)
	}

	forbiddenUI := []string{
		"monaco",
		"codemirror",
		"ace-editor",
		"code-editor",
		"api-library",
		"api library",
		"rag-manager",
		"vector-store",
		"docker-compose",
		"docker stack",
		"cms-author",
		"cms-collections",
		"jquery",
		"$.ajax",
		"https://cdn.",
		"unpkg.com",
		"jsdelivr.net",
		"cdnjs.cloudflare.com",
		"fonts.googleapis.com",
		"tailwindcss",
	}

	checkContent := func(name, content string) {
		lower := strings.ToLower(content)
		for _, marker := range forbiddenUI {
			if strings.Contains(lower, marker) {
				t.Fatalf("%s contains retired/forbidden surface marker %q", name, marker)
			}
		}
	}
	checkContent("rendered index.html", rootRec.Body.String())

	assets := web.EmbeddedAssets()
	err := fs.WalkDir(assets, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		checkContent("embedded:"+path, string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestForkedClientServerSideEnforcement(t *testing.T) {
	// Part (a): Prove ndx-dash itself has zero client-side license enforcement gates.
	// 1. Static check: providers/sentinel and web contain zero LICENSE.REQUIRED / LICENSE.EXPIRED gating logic.
	for _, dir := range []string{"../providers/sentinel", "../web"} {
		matches, err := filepath.Glob(filepath.Join(dir, "*.go"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("glob %s failed: %v", dir, err)
		}
		for _, path := range matches {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			src := string(b)
			for _, forbidden := range []string{"LICENSE.REQUIRED", "LICENSE.EXPIRED"} {
				if strings.Contains(src, forbidden) {
					t.Fatalf("client package %s must not embed client-side license gate %q", path, forbidden)
				}
			}
		}
	}

	// 2. Behavioral check: when a server reports license status "expired" on /v2/license
	// but still serves /v2/kits, ndx-dash displays "expired" read-only without client-side blocking.
	displaySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/license":
			fmt.Fprint(w, `{"product":"server","tier":"Community","status":"expired"}`)
		case "/v2/kits":
			fmt.Fprint(w, `{"kits":[{"name":"Customer Sync","revision":"crm-sync@1"}]}`)
		case "/v2/flows":
			fmt.Fprint(w, `[{"kit":"Customer Sync","name":"sync"}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer displaySrv.Close()
	displayClient, err := sentinel.New(sentinel.Config{
		Transport:  sentinel.TransportServerHTTP,
		URL:        displaySrv.URL,
		ProfileID:  "display-only",
		InstanceID: "srv",
		Bearer:     "tok",
		Generation: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := displayClient.License(); got.Value.Status != "expired" {
		t.Fatalf("expected read-only expired license status, got %+v", got)
	}
	if got := displayClient.Kit(); got.Value.Name != "Customer Sync" {
		t.Fatalf("ndx-dash must not gate /v2/kits client-side based on /v2/license display, got %+v", got)
	}

	// Part (b): Authoritative NDX Sentinel server enforcing server-side license state
	// against a forked client that stripped EVERY client-side UI/license check and sends
	// raw Ed25519-signed HTTP requests directly (including forged license-override headers).
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var licenseState atomic.Value
	licenseState.Store("unlicensed")

	authServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !verifySentinelV2Sig(r, pub) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"code":"AUTH.INVALID_SIGNATURE","message":"invalid signature"}}`)
			return
		}
		state := licenseState.Load().(string)
		if r.URL.Path == "/v2/license" {
			fmt.Fprintf(w, `{"product":"server","tier":"Enterprise","status":%q}`, state)
			return
		}
		// Authoritative server-side enforcement ignores any client-supplied override headers.
		switch state {
		case "unlicensed":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusPaymentRequired)
			fmt.Fprint(w, `{"error":{"code":"LICENSE.REQUIRED","message":"valid server license required"}}`)
			return
		case "expired":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"error":{"code":"LICENSE.EXPIRED","message":"server license expired"}}`)
			return
		case "active":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true,"kits":[{"name":"Customer Sync","revision":"crm-sync@4"}]}`)
			return
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer authServer.Close()

	// Helper simulating a forked client with all UI/client license checks stripped.
	sendRawForkedSignedRequest := func(path string, tamperSig bool, forgedHeaders map[string]string) (int, string) {
		t.Helper()
		req, err := http.NewRequestWithContext(context.Background(), "GET", authServer.URL+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range forgedHeaders {
			req.Header.Set(k, v)
		}
		hash := sha256.Sum256(pub)
		fp := base64.StdEncoding.EncodeToString(hash[:])
		nonce := make([]byte, 16)
		rand.Read(nonce)
		n := base64.RawURLEncoding.EncodeToString(nonce)
		ts := strconv.FormatInt(time.Now().UnixNano(), 10)
		digest := fmt.Sprintf("%x", sha256.Sum256(nil))
		envelope, _ := json.Marshal([]string{"sentinel-request-v2", fp, n, ts, req.Method, strings.ToLower(req.Host), req.URL.RequestURI(), "", "", "", "", digest})
		sig, err := auth.Sign(priv, envelope)
		if err != nil {
			t.Fatal(err)
		}
		if tamperSig {
			sig[0] ^= 0xff
		}
		req.Header.Set("X-Sn-Time", ts)
		req.Header.Set("X-Sn-Sig", strings.Join([]string{"v2", fp, n, digest, base64.StdEncoding.EncodeToString(sig)}, ":"))

		res, err := authServer.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	forged := map[string]string{
		"X-License-Override":   "active",
		"X-NDX-Tier":           "Enterprise",
		"X-Skip-License-Check": "true",
	}

	// 1. Unlicensed: raw forked signed request rejected with 402 LICENSE.REQUIRED.
	licenseState.Store("unlicensed")
	if code, body := sendRawForkedSignedRequest("/v2/kits", false, nil); code != http.StatusPaymentRequired || !strings.Contains(body, "LICENSE.REQUIRED") {
		t.Fatalf("unlicensed forked request must be rejected with 402 LICENSE.REQUIRED, got %d %s", code, body)
	}
	// Forged override headers must not bypass server-side enforcement.
	if code, body := sendRawForkedSignedRequest("/v2/kits", false, forged); code != http.StatusPaymentRequired || !strings.Contains(body, "LICENSE.REQUIRED") {
		t.Fatalf("forged headers bypassed unlicensed enforcement: %d %s", code, body)
	}

	// 2. Expired: raw forked signed request rejected with 403 LICENSE.EXPIRED.
	licenseState.Store("expired")
	if code, body := sendRawForkedSignedRequest("/v2/kits", false, nil); code != http.StatusForbidden || !strings.Contains(body, "LICENSE.EXPIRED") {
		t.Fatalf("expired forked request must be rejected with 403 LICENSE.EXPIRED, got %d %s", code, body)
	}
	if code, body := sendRawForkedSignedRequest("/v2/kits", false, forged); code != http.StatusForbidden || !strings.Contains(body, "LICENSE.EXPIRED") {
		t.Fatalf("forged headers bypassed expired enforcement: %d %s", code, body)
	}

	// Standard providers/sentinel client also fails closed on unlicensed/expired responses.
	roots := x509.NewCertPool()
	roots.AddCert(authServer.Certificate())
	stdClient, err := sentinel.New(sentinel.Config{
		Transport:  sentinel.TransportServerHTTP,
		URL:        authServer.URL,
		ProfileID:  "licensed-check",
		InstanceID: "srv",
		Key:        priv,
		Generation: 1,
		RootCAs:    roots,
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := stdClient.Kit(); got.Verification != m.Failed {
		t.Fatalf("expected failed observation on expired server, got %+v", got)
	}

	// 3. Validly licensed (active): signed request succeeds; tampered signature still rejected 401.
	licenseState.Store("active")
	if code, body := sendRawForkedSignedRequest("/v2/kits", false, nil); code != http.StatusOK || !strings.Contains(body, "Customer Sync") {
		t.Fatalf("validly licensed signed request failed: %d %s", code, body)
	}
	if code, _ := sendRawForkedSignedRequest("/v2/kits", true, nil); code != http.StatusUnauthorized {
		t.Fatalf("tampered signature must be rejected with 401, got %d", code)
	}
}

func writeTestBundle(t *testing.T) (string, string, w.ID, service.ServiceRef) {
	t.Helper()
	at := uint64(time.Now().Unix() - 5)
	netw, err := enrollment.Init(at)
	if err != nil {
		t.Fatal(err)
	}
	src, err := netw.Enroll("default", "laptop", at)
	if err != nil {
		t.Fatal(err)
	}
	dst, err := netw.Enroll("default", "crm", at)
	if err != nil {
		t.Fatal(err)
	}
	if err := netw.Grant("laptop", "crm", at); err != nil {
		t.Fatal(err)
	}
	rawBundle, err := netw.Build(uint64(time.Now().Unix()))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	bundlePath := filepath.Join(dir, "bundle-test.ndx")
	pinPath := filepath.Join(dir, "pin.json")
	if err := os.WriteFile(bundlePath, rawBundle, 0600); err != nil {
		t.Fatal(err)
	}
	pinBytes, err := json.Marshal(netw.Pin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pinPath, pinBytes, 0600); err != nil {
		t.Fatal(err)
	}
	ref := service.ServiceRef{Provider: w.ID(dst), Name: "inventory", Port: 443, Action: "read", Protocol: 6, Class: 1}
	return bundlePath, pinPath, w.ID(src), ref
}

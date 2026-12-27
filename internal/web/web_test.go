package web

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/events"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

type browser struct {
	*testing.T
	*server
	*session
	cookie *http.Cookie
}

func openBrowser(t *testing.T, c config) *browser {
	s := &server{config: c, host: "localhost", store: preferences.Store{Path: filepath.Join(t.TempDir(), "prefs"), Principal: "local"}, sessions: map[string]*session{}}
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/", nil))
	if w.Code != 200 || !strings.Contains(w.Body.String(), "What is this?") {
		t.Fatal(w.Code, w.Body.String())
	}
	cookie := w.Result().Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode || cookie.Path != "/" {
		t.Fatal("unsafe cookie")
	}
	return &browser{t, s, s.sessions[cookie.Value], cookie}
}
func (b *browser) request(path, body string) *http.Request {
	method := "GET"
	if body != "" {
		method = "POST"
	}
	r := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	r.AddCookie(b.cookie)
	r.Header.Set("Origin", "http://localhost")
	r.Header.Set("X-CSRF-Token", b.csrf)
	return r
}
func (b *browser) check(r *http.Request, status int) string {
	b.Helper()
	w := httptest.NewRecorder()
	b.ServeHTTP(w, r)
	if w.Code != status || w.Header().Get("Content-Security-Policy") != policy || w.Header().Get("Cache-Control") != "no-store" || w.Header().Get("Referrer-Policy") != "no-referrer" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		b.Fatal(r.URL.Path, w.Code, w.Body.String())
	}
	return w.Body.String()
}
func (b *browser) call(path, body string) string {
	b.Helper()
	return b.check(b.request(path, body), 200)
}

func TestBind(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:8787", "[::]:8787", "192.0.2.1:8787"} {
		for _, c := range []config{{listen: addr}, {listen: addr, token: "example"}, {listen: addr, cert: "cert", key: "key"}} {
			if l, err := c.bind(); err == nil {
				l.Close()
				t.Fatal("unsafe bind")
			} else if !strings.Contains(err.Error(), "requires TLS") {
				t.Fatal(err)
			}
		}
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	c := config{socket: filepath.Join(dir, "s")}
	l, err := c.bind()
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if st, err := os.Stat(c.socket); err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	c.socket += "2"
	if l, err := c.bind(); err == nil {
		l.Close()
		t.Fatal("unsafe socket parent")
	}
}

func TestSecurity(t *testing.T) {
	b := openBrowser(t, config{demo: true})
	for _, path := range []string{"/", "/static/app.js", "/static/app.css"} {
		data := b.call(path, "")
		if len(data) < 100 || strings.Contains(data, "http://") || strings.Contains(data, "https://") {
			t.Fatal(path)
		}
	}
	for _, bad := range []string{"host", "origin", "fetch", "missing", "wrong"} {
		r := b.request("/api/demo/action", `{"action":"revoke"}`)
		switch bad {
		case "host":
			r.Host = "spoof.invalid"
		case "origin":
			r.Header.Set("Origin", "http://spoof.invalid")
		case "fetch":
			r.Header.Set("Sec-Fetch-Site", "cross-site")
		case "missing":
			r.Header.Del("X-CSRF-Token")
		case "wrong":
			r.Header.Set("X-CSRF-Token", strings.Repeat("a", 43))
		}
		b.check(r, 403)
	}
	b.check(b.request("/api/source/switch", `{"source":"real"}`), 403)
	b.token = "test"
	b.check(b.request("/", ""), 401)
	r := b.request("/", "")
	r.SetBasicAuth("operator", b.token)
	b.check(r, 200)
}

const direction = `{"from":"laptop","to":"crm","service":"https"}`

func (b *browser) why(want string) {
	b.Helper()
	var a model.AdmissionExplain
	if err := json.Unmarshal([]byte(b.call("/api/why", direction)), &a); err != nil || a.Verdict != want || a.Reason == "" || len(a.Checks) < 6 {
		b.Fatal(want, a, err)
	}
}
func (b *browser) action(action string) {
	b.Helper()
	b.call("/api/demo/action", fmt.Sprintf(`{"action":%q}`, action))
}

func TestMeshAndWarnings(t *testing.T) {
	b := openBrowser(t, config{demo: true})
	b.check(b.request("/api/onboarding/step", `{"step":"expiry"}`), 400)
	b.call("/api/onboarding/step", `{"step":"source"}`)
	if !strings.Contains(b.call("/api/topology", ""), "laptop") {
		t.Fatal("missing peer")
	}
	b.why("Allowed")
	b.action("revoke")
	b.why("Revoked")
	if !strings.Contains(b.call("/api/dns", ""), "crm.example") {
		t.Fatal("DNS disappeared")
	}
	var d dashboard
	if err := json.Unmarshal([]byte(b.call("/api/onboarding", "")), &d); err != nil {
		t.Fatal(err)
	}
	for _, step := range onboarding.Steps("mesh") {
		if d.States[step] != onboarding.Completed || !d.Progress.DemoCompleted[step] || len(d.Progress.RealVerified) != 0 {
			t.Fatal(d.States, d.Progress)
		}
	}
	b.action("stale")
	b.why("Stale")
	b.call("/api/preferences/hints", `{"enabled":false}`)
	html := b.call("/", "")
	for _, want := range []string{"Hints [OFF]", model.DemoBanner, "Revoked ·", "Stale ·"} {
		if !strings.Contains(html, want) {
			t.Fatal(want)
		}
	}
	if strings.Contains(html, `class="hint"`) {
		t.Fatal("hint still rendered")
	}
	b.action("reset")
	b.action("quorum")
	b.why("Unknown / Out of Scope")
	b.action("quorum")
	b.action("advance")
	b.action("advance")
	b.why("Denied")
	b.action("renew")
	b.why("Allowed")
}

func fixture(t *testing.T) config {
	at := uint64(time.Now().Unix() - 2)
	n, err := enrollment.Init(at)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"laptop", "crm"} {
		if _, err = n.Enroll("default", wire.Token(name), at); err != nil {
			t.Fatal(err)
		}
	}
	if err = n.Grant("laptop", "crm", at); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	c := config{bundle: filepath.Join(dir, "bundle-public.ndx"), pin: filepath.Join(dir, "pin.json")}
	data, err := n.Build(at)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := json.Marshal(n.Pin)
	if err != nil {
		t.Fatal(err)
	}
	for p, v := range map[string][]byte{c.bundle: data, c.pin: pin} {
		if err = os.WriteFile(p, v, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return c
}
func TestInspector(t *testing.T) {
	c := fixture(t)
	b := openBrowser(t, c)
	for _, name := range []string{"state.json", "bundle-private.ndx", "bundle-public.ndx"} {
		var data bytes.Buffer
		mw := multipart.NewWriter(&data)
		for field, p := range map[string]string{"bundle": c.bundle, "pin": c.pin} {
			file := filepath.Base(p)
			if field == "bundle" {
				file = name
			}
			part, err := mw.CreateFormFile(field, file)
			if err != nil {
				t.Fatal(err)
			}
			contents, err := os.ReadFile(p)
			if err != nil {
				t.Fatal(err)
			}
			if field == "bundle" && name != "bundle-public.ndx" {
				contents = []byte(`{"private_key":"reject"}`)
			}
			if _, err = part.Write(contents); err != nil {
				t.Fatal(err)
			}
		}
		if err := mw.Close(); err != nil {
			t.Fatal(err)
		}
		r := b.request("/api/inspect", data.String())
		r.Header.Set("Content-Type", mw.FormDataContentType())
		if name == "bundle-public.ndx" {
			if !strings.Contains(b.check(r, 200), "laptop") {
				t.Fatal("public inspection failed")
			}
		} else if !strings.Contains(b.check(r, 400), "state.json") {
			t.Fatal("missing guidance")
		}
	}
}

func TestResumeAndSourceIsolation(t *testing.T) {
	b := openBrowser(t, fixture(t))
	b.call("/api/source/switch", `{"source":"demo"}`)
	b.call("/api/onboarding/step", `{"step":"source"}`)
	b.why("Allowed")
	b.action("revoke")
	old := b.target
	ts := httptest.NewServer(b.server)
	defer ts.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	subscribe := func(id string) *http.Response {
		r, err := http.NewRequest("GET", ts.URL+"/api/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Host = b.host
		r.AddCookie(b.cookie)
		r.Header.Set("Last-Event-ID", id)
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "text/event-stream" {
			t.Fatal(resp.Status)
		}
		return resp
	}
	resp := subscribe("2")
	defer resp.Body.Close()
	reader := bufio.NewReader(resp.Body)
	for _, prefix := range []string{"id: 3", "event: grant", "data: {", "\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || !strings.HasPrefix(line, prefix) {
			t.Fatal(line, err)
		}
	}
	b.call("/api/source/switch", `{"source":"real"}`)
	if rest, err := io.ReadAll(reader); err != nil || len(rest) != 0 {
		t.Fatal("old stream not cancelled", err)
	}
	if err := b.bus.Publish(events.Event{Provenance: old, Topic: "grant"}); err != events.ErrSource {
		t.Fatal("late demo accepted", err)
	}
	if b.target.SourceKind != model.SourceOffline || b.target.Generation <= old.Generation {
		t.Fatal(b.target)
	}
	gap := subscribe("3")
	defer gap.Body.Close()
	data, err := io.ReadAll(gap.Body)
	if err != nil || !strings.Contains(string(data), "event: resync") {
		t.Fatal(string(data), err)
	}
	html := b.call("/", "")
	if strings.Contains(html, model.DemoBanner) || !strings.Contains(html, "Practised in demo · 4/4") || !strings.Contains(html, "Verified on real target · 0/4") {
		t.Fatal("source leak")
	}
}

func TestPublicHostAndStreamsFlags(t *testing.T) {
	// --public-host must fail closed without TLS and auth token.
	if err := Run([]string{"--demo", "--public-host", "dash.example.invalid"}); err == nil || !strings.Contains(err.Error(), "requires --tls-cert") {
		t.Fatalf("expected TLS+auth requirement for --public-host, got %v", err)
	}
	if err := Run([]string{"--demo", "--public-host", "https://dash.example.invalid", "--tls-cert", "c", "--tls-key", "k", "--auth-token", "tok"}); err == nil || !strings.Contains(err.Error(), "invalid --public-host") {
		t.Fatalf("expected invalid --public-host error, got %v", err)
	}
	// --streams requires pin, ca, client cert/key, and viewer.
	if err := Run([]string{"--streams", "https://127.0.0.1:9443/v3/stream"}); err == nil || !strings.Contains(err.Error(), "--streams requires") {
		t.Fatalf("expected --streams dependency error, got %v", err)
	}
}

func TestWalkthroughLegibilityChecks(t *testing.T) {
	// Start from offline real bundle so Exit demo points to a real target.
	b := openBrowser(t, fixture(t))
	htmlLive := b.call("/", "")
	for _, want := range []string{
		"GUIDED TUTORIAL 1 OF 3",
		"Sentinel Server Edition",
		"Data source",
		"View source details",
		"Directory consensus (Raft) history",
		"Scope &amp; trust authority:",
		"bundle-*.ndx",
		"pin.json",
		"What is C3?",
	} {
		if !strings.Contains(htmlLive, want) {
			t.Fatalf("missing expected legibility copy %q", want)
		}
	}
	// Check peer names resolved in bundle topology (not raw ndi: only).
	if !strings.Contains(htmlLive, "<strong>laptop</strong>") || !strings.Contains(htmlLive, "<strong>crm</strong>") {
		t.Fatal("expected human peer names laptop and crm in topology")
	}
	// Enter demo mode, test immediate action feedback and Exit demo button.
	b.call("/api/source/switch", `{"source":"demo"}`)
	b.action("advance")
	htmlDemo := b.call("/", "")
	for _, want := range []string{"Exit demo", "Reset sample data", "Demo clock advanced by 30s", "RelayGrant has 30s remaining"} {
		if !strings.Contains(htmlDemo, want) {
			t.Fatalf("missing demo orientation/feedback %q", want)
		}
	}
	// Verify plain-English Why response.
	whyRaw := b.call("/api/why", direction)
	for _, want := range []string{"PlainEnglish", "laptop is allowed to reach https on crm", "CheckDetails"} {
		if !strings.Contains(whyRaw, want) {
			t.Fatalf("missing plain-English Why payload %q in %s", want, whyRaw)
		}
	}
}

func TestMobileOverview(t *testing.T) {
	b := openBrowser(t, fixture(t))
	page := b.call("/", "")
	for _, want := range []string{
		`data-home="mesh"`,
		`href="#mesh"`,
		`href="#fleet"`,
		`href="#opsbase"`,
		`href="#reviews"`,
		"Not probed",
		"Topology",
		"Infrastructure",
		"Trust",
		`id="services"`,
		`id="grants"`,
		`<dialog id="drawer"`,
		`id="inspector"`,
		`id="attention-popover"`,
	} {
		if !strings.Contains(page, want) {
			t.Errorf("missing %q", want)
		}
	}
	b.call("/api/source/switch", `{"source":"demo"}`)
	demoHTML := b.call("/", "")
	for _, want := range []string{
		"RelayGrant expires in 60s",
		"Leader reports are per-directory local claims and do not prove verified quorum.",
		"PQ_STRICT",
		"Not reported by node",
		"syd-dir-01.acme.example:9443",
		"syd-dir-02.acme.example:9443",
		"mel-dir-01.acme.example:9443",
		"403 Rejected",
		"syd-relay-01.acme.example:9444",
		"syd-relay-02.acme.example:9444",
		"Draining",
	} {
		if !strings.Contains(demoHTML, want) {
			t.Fatalf("missing demo 4-pillar infrastructure/trust copy %q", want)
		}
	}
	b.action("quorum")
	if !strings.Contains(b.call("/", ""), "<dt>Trust</dt><dd>Unverified</dd>") {
		t.Fatal("reachable directory masked quorum failure")
	}
}

func TestMeshInfrastructureAndOpsBaseAPI(t *testing.T) {
	b := openBrowser(t, config{demo: true})
	var infra MeshInfrastructure
	if err := json.Unmarshal([]byte(b.call("/api/mesh/infrastructure", "")), &infra); err != nil {
		t.Fatal(err)
	}
	if len(infra.Directories) != 3 || !infra.Directories[0].Authorized || !infra.Directories[1].Authorized || infra.Directories[2].Authorized || infra.Directories[2].StatusCode != 403 {
		t.Fatalf("unexpected demo directories: %+v", infra.Directories)
	}
	if len(infra.Relays) != 2 || infra.Relays[0].Draining || !infra.Relays[1].Draining {
		t.Fatalf("unexpected demo relays: %+v", infra.Relays)
	}
	if infra.SecurityProfile != "PQ_STRICT" || infra.PeerReadinessLabel != "Not reported by node" {
		t.Fatalf("unexpected security posture: %+v", infra)
	}
	// Generation mismatch must fail closed with 409.
	staleInfra := b.request("/api/mesh/infrastructure", "")
	staleInfra.Header.Set("X-Generation", "999")
	b.check(staleInfra, 409)

	// Ops-Base demo catalog and Flag for Server Migration hook.
	var ops OpsBaseResponse
	if err := json.Unmarshal([]byte(b.call("/api/opsbase", "")), &ops); err != nil {
		t.Fatal(err)
	}
	if !ops.Configured || len(ops.Kits) < 4 {
		t.Fatalf("unexpected demo opsbase: %+v", ops)
	}
	badFlag := b.request("/api/opsbase/flag", `{"kit_id":"personal.daily-brief","generation":1}`)
	badFlag.Header.Del("X-CSRF-Token")
	b.check(badFlag, 403)
	b.check(b.request("/api/opsbase/flag", `{"kit_id":"personal.daily-brief","generation":999}`), 409)
	flagResp := b.call("/api/opsbase/flag", `{"kit_id":"personal.daily-brief","destination_target":"Operations","generation":1}`)
	if !strings.Contains(flagResp, "draft candidate only") || !strings.Contains(flagResp, "nominated") {
		t.Fatalf("unexpected flag response: %s", flagResp)
	}
}

func TestApprovalCountDoesNotReview(t *testing.T) {
	b := openBrowser(t, config{demo: true})
	const path = "/api/approvals?count=1"
	r := b.request(path, "")
	r.Header.Set("X-Generation", "999")
	b.check(r, 409)
	if got := strings.TrimSpace(b.call(path, "")); got != `{"pending":1}` {
		t.Fatal(got)
	}
	if len(b.reviewed) != 0 || b.states["review"] == onboarding.Completed {
		t.Fatal("counting requests must not record a review")
	}
	request := b.source.Demo.Request().Value
	vote, _ := json.Marshal(request.Vote(false))
	decide := "/api/approvals/" + request.ID + "/decide"
	b.check(b.request(decide, string(vote)), 409)
	b.call("/api/approvals", "")
	b.call(path, "")
	b.call(decide, string(vote))
	if got := strings.TrimSpace(b.call(path, "")); got != `{"pending":0}` {
		t.Fatal(got)
	}
}

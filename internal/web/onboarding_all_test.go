package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/onboarding"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
)

type offlineTransport struct{ calls atomic.Int32 }

func (o *offlineTransport) RoundTrip(*http.Request) (*http.Response, error) {
	o.calls.Add(1)
	return nil, errors.New("offline")
}

func TestAllTracksOffline(t *testing.T) {
	start := time.Now()
	old := http.DefaultTransport
	guard := new(offlineTransport)
	http.DefaultTransport = guard
	defer func() { http.DefaultTransport = old }()
	b := openBrowser(t, config{demo: true})
	b.call("/api/onboarding/step", `{"step":"source"}`)
	b.call("/api/topology", "")
	b.why("Allowed")
	b.action("revoke")
	b.why("Revoked")
	b.call("/api/dns", "")
	b.call("/api/sentinel/overview", "")
	b.call("/api/sentinel/kits", "")
	b.call("/api/sentinel/executions", "")
	for range 3 {
		b.action("execution")
	}
	b.call("/api/sentinel/executions/run-1/logs", "")
	b.call("/api/sentinel/license", "")
	b.call("/api/preferences/hints", `{"enabled":false}`)
	html := b.call("/", "")
	for _, s := range []string{m.DemoBanner, "C3 · Human approval required", "Hints [OFF]", "Yin-Yang Fleet", "Approval does not start execution"} {
		if !strings.Contains(html, s) {
			t.Fatal(s)
		}
	}
	const api = "/api/approvals"
	for _, step := range []string{"companion", "origins"} {
		b.call(api+"/"+step, `{"generation":1}`)
	}
	var box inbox
	if json.Unmarshal([]byte(b.call(api, "")), &box) != nil || len(box.Requests) != 1 || box.Banner != m.DemoBanner {
		t.Fatal(box)
	}
	r := box.Requests[0]
	if r.IntentDigest != r.Digest() || r.SecretRef != "sn.secret.ref:demo-crm" || r.Operation != "Update customer email" || r.Target != "CRM Companion" || r.Requester != "Demo sales assistant" || r.KitRevision != "crm-sync@3" || r.AllowedOrigin != "https://crm.example.invalid" || r.Class != m.C3 || !box.Now.Before(r.Expires) {
		t.Fatal(r)
	}
	path := api + "/" + r.ID + "/"
	before := b.source.Demo.Execution().Value
	encode := func(d m.ApprovalDecision) string { raw, _ := json.Marshal(d); return string(raw) }
	bad := r.Vote(true)
	bad.Provenance.SourceKind = m.SourceLive
	b.check(b.request(path+"decide", encode(bad)), 409)
	vote := encode(r.Vote(true))
	req := b.request(path+"decide", vote)
	req.Header.Del("X-CSRF-Token")
	b.check(req, 403)
	if result := b.call(path+"decide", vote); !strings.Contains(result, "Execution has not started") || !strings.Contains(result, "Approval recorded") {
		t.Fatal(result)
	}
	if !strings.Contains(b.call(path+"replay-test", vote), "ErrReplay") {
		t.Fatal("replay")
	}
	b.check(b.request(path+"decide", vote), 409)
	if after := b.source.Demo.Execution().Value; after.ID != before.ID || after.Status != before.Status || b.last.Dispatched {
		t.Fatal("execution changed")
	}
	prefs, err := b.store.Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, track := range []string{"mesh", "sentinel", "yinyang"} {
		for _, step := range onboarding.Steps(track) {
			if b.states[step] != onboarding.Completed || !prefs.Tutorials[track].DemoCompleted[step] {
				t.Fatal(track, step, b.states)
			}
		}
	}
	if elapsed := time.Since(start); elapsed >= 180*time.Second || guard.calls.Load() != 0 {
		t.Fatal(elapsed, guard.calls.Load())
	} else {
		t.Log("12/12 steps", elapsed, "outbound HTTP", guard.calls.Load())
	}
	b.action("reset")
	b.call(api, "")
	b.check(b.request(path+"decide", vote), 409)
}

func TestDemoVoteCannotReachLive(t *testing.T) {
	c, err := hermes.New(hermes.Config{URL: "https://example.invalid", ProfileID: "review", InstanceID: "crm", Bearer: "example"})
	if err != nil {
		t.Fatal(err)
	}
	b := openBrowser(t, config{review: c})
	b.call("/api/source/switch", `{"source":"demo"}`)
	b.call("/api/approvals", "")
	r := b.source.Demo.Request().Value
	vote, _ := json.Marshal(r.Vote(false))
	b.call("/api/source/switch", `{"source":"real"}`)
	b.check(b.request("/api/approvals/"+r.ID+"/decide", string(vote)), 409)
	b.check(b.request("/api/approvals/"+r.ID+"/replay-test", string(vote)), 404)
}

func TestLiveReview(t *testing.T) {
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "sales", InstanceID: "crm", Generation: 1}
	r := m.ApprovalRequest{ID: "request-1", Nonce: "once", ProfileID: p.ProfileID, Provenance: p, Class: m.C3, Issuer: "Hermes", Requester: "Sales", Target: "CRM Companion", Operation: "Update customer email", AllowedOrigin: "https://crm.example.invalid", KitRevision: "crm-sync@3", SecretRef: "sn.secret.ref:crm", Pending: true, Expires: time.Now().UTC().Add(time.Hour)}
	r.IntentDigest = r.Digest()
	var posts atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer example" {
			t.Error("unauthenticated")
		}
		switch req.Method + " " + req.URL.Path {
		case "GET /v1/approvals":
			json.NewEncoder(w).Encode([]m.ApprovalRequest{r})
		case "POST /v1/approvals/request-1/decide":
			var body struct{ RequestID, Decision string }
			if json.NewDecoder(req.Body).Decode(&body) != nil || body.RequestID != r.ID || body.Decision != "denied" {
				t.Error("incorrect binding")
			}
			posts.Add(1)
			w.WriteHeader(204)
		default:
			t.Error("unexpected request", req.URL.Path)
			w.WriteHeader(403)
		}
	}))
	defer upstream.Close()
	client, e := hermes.New(hermes.Config{URL: upstream.URL, Bearer: "example", ProfileID: p.ProfileID, InstanceID: p.InstanceID})
	if e != nil {
		t.Fatal(e)
	}
	b := openBrowser(t, config{review: client})
	if count := b.call("/api/approvals?count=1", ""); strings.TrimSpace(count) != `{"pending":1}` || len(b.reviewed) != 0 {
		t.Fatal("live counts must not prepare a vote", count)
	}
	if !strings.Contains(b.call("/api/approvals", ""), r.IntentDigest) {
		t.Fatal("missing intent")
	}
	const path = "/api/approvals/request-1/decide"
	bad := r.Vote(false)
	bad.Provenance.SourceKind = m.SourceDemo
	raw, _ := json.Marshal(bad)
	b.check(b.request(path, string(raw)), 409)
	raw, _ = json.Marshal(r.Vote(false))
	if !strings.Contains(b.call(path, string(raw)), "Denial recorded") {
		t.Fatal("missing receipt")
	}
	b.check(b.request(path, string(raw)), 409)
	if posts.Load() != 1 || b.states["decision"] == onboarding.Completed {
		t.Fatal("wrong decision count or real tutorial credit")
	}
}

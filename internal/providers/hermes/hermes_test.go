package hermes

import (
	"encoding/json"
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
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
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
				t.Fatal(path, name)
			}
		}
	}
}

func socket(t *testing.T, h http.Handler) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "p")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "s")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	server := http.Server{Handler: h}
	go server.Serve(l)
	t.Cleanup(func() { server.Close() })
	return path
}

func TestReview(t *testing.T) {
	for _, transport := range []string{"http", "unix"} {
		t.Run(transport, func(t *testing.T) {
			p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "review", InstanceID: "companion", Generation: 1}
			var rows []m.ApprovalRequest
			for _, name := range []string{"approve", "deny", "expired", "control"} {
				r := m.ApprovalRequest{ID: name, Nonce: "nonce-" + name, ProfileID: p.ProfileID, Provenance: p, Class: m.C3, Issuer: "Hermes", Requester: "Sales assistant", Target: "CRM Companion", Operation: "Update customer email", AllowedOrigin: "https://crm.example.invalid", KitRevision: "crm-sync@3", SecretRef: "sn.secret.ref:crm", Pending: true, Expires: time.Now().UTC().Add(time.Hour)}
				if name == "expired" {
					r.Expires = time.Now().Add(-time.Hour).UTC()
				}
				r.IntentDigest = r.Digest()
				rows = append(rows, r)
			}
			var posts, execution atomic.Int32
			var corrupt atomic.Bool
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer example" {
					t.Error("missing authentication")
					w.WriteHeader(403)
					return
				}
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/approvals":
					list := append([]m.ApprovalRequest{}, rows...)
					if corrupt.Load() {
						list[0].Target = "Changed"
					}
					json.NewEncoder(w).Encode(list)
				case "POST /v1/approvals/approve/decide", "POST /v1/approvals/deny/decide":
					var d submission
					yes := r.URL.Path == "/v1/approvals/approve/decide"
					i := 0
					if !yes {
						i = 1
					}
					if json.NewDecoder(r.Body).Decode(&d) != nil || d != (submission{rows[i].ID, p.ProfileID, rows[i].IntentDigest, rows[i].Vote(yes).Decision, rows[i].Nonce, p}) {
						t.Error("unbound decision")
					}
					posts.Add(1)
					if yes {
						json.NewEncoder(w).Encode(map[string]any{"RequestID": d.RequestID, "Decision": d.Decision, "Dispatched": false})
					} else {
						w.WriteHeader(204)
					}
				default:
					execution.Add(1)
					w.WriteHeader(403)
				}
			})
			cfg := Config{ProfileID: p.ProfileID, InstanceID: p.InstanceID, Bearer: "example"}
			if transport == "http" {
				s := httptest.NewServer(h)
				defer s.Close()
				cfg.URL = s.URL
			} else {
				cfg.Socket = socket(t, h)
			}
			c, e := New(cfg)
			if e != nil {
				t.Fatal(e)
			}
			if o := c.Request(); o.Value.ID != "approve" || o.Provenance != p || o.Value.Intent != rows[0].IntentDigest {
				t.Fatal(o)
			}
			check := func(d m.ApprovalDecision, want error) {
				t.Helper()
				o, e := c.Decide(d)
				if e != want || o.Value.Dispatched || e == nil && o.Value != d {
					t.Fatal(o, e, want)
				}
				t.Log(d.ID, want, e)
			}
			d := rows[3].Vote(true)
			d.Provenance.SourceKind = m.SourceDemo
			check(d, ErrSourceMismatch)
			d = rows[3].Vote(true)
			d.ProfileID = "wrong"
			check(d, ErrProfileMismatch)
			d = rows[3].Vote(true)
			d.IntentDigest += "x"
			check(d, ErrIntentMismatch)
			d = rows[3].Vote(true)
			d.Nonce += "x"
			check(d, ErrIntentMismatch)
			check(rows[2].Vote(true), ErrExpired)
			corrupt.Store(true)
			if _, e = c.List(); e != ErrIntentMismatch {
				t.Fatal(e)
			}
			corrupt.Store(false)
			for i := range 2 {
				d = rows[i].Vote(i == 0)
				check(d, nil)
				check(d, ErrReplay)
			}
			if posts.Load() != 2 || execution.Load() != 0 {
				t.Fatal(posts.Load(), execution.Load())
			}
			// Prove that an illicit dispatch would be detected by this same route counter.
			w := httptest.NewRecorder()
			bad := httptest.NewRequest("POST", "/v2/operations", nil)
			bad.Header.Set("Authorization", "Bearer example")
			h.ServeHTTP(w, bad)
			if execution.Load() != 1 || w.Code != 403 {
				t.Fatal("dispatch escaped guard")
			}
		})
	}
}

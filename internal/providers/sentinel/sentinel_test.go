package sentinel

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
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
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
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

func client(t *testing.T, cfg Config) *Client {
	t.Helper()
	cfg.Generation = 3
	cfg.ProfileID = "profile"
	cfg.InstanceID = "demo"
	c, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func fixture(product, path string) string {
	routes := map[string]string{
		"identity":           `{"id":"demo","product":"` + product + `"}`,
		"capabilities":       `{"product":"` + product + `","operations":["logs"],"durable_ledger":true}`,
		"operations":         `{"operations":["logs"]}`,
		"diagnostics":        `{"status":"ready"}`,
		"kits":               `{"kits":[{"name":"Customer Sync","revision":"crm-sync@3","triggers":["manual"],"stores":["customers"],"secret_ref":"raw-value","origins":["https://crm.example.invalid"]}]}`,
		"flows":              `[{"kit":"Customer Sync","name":"sync"}]`,
		"executions":         `{"executions":[{"id":"r1","flow":"sync","durable":true,"status":"running"}]}`,
		"executions/r1/logs": "event: log\ndata: {\"execution_id\":\"r1\",\"message\":\"first\"}\n\n{\"message\":\"token=sensitive\"}\n",
		"license":            `{"status":"active","tier":"Community","lease":"private-data","key":"private-data"}`,
	}
	return routes[path]
}

func exercise(t *testing.T, c *Client) {
	t.Helper()
	cap := c.Capabilities()
	if cap.Provenance != c.Source() || cap.Provenance.SourceKind != m.SourceLive || cap.Provenance.Generation != 3 || cap.Freshness != m.Fresh || !cap.Value.DurableLedger || c.Identity().Value.ID != "demo" || c.Diagnostics().Value != "ready" || len(c.Operations().Value) != 1 {
		t.Fatal(cap)
	}
	k := c.Kit()
	if len(k.Value.Stores) != 1 || len(k.Value.Triggers) != 1 || k.Value.Name != "Customer Sync" || k.Value.SecretRef != "" || c.Flow().Value.Name != "sync" || !c.Execution().Value.Durable {
		t.Fatal(k)
	}
	var messages []string
	for line := range c.Logs(context.Background()) {
		if line.Provenance != cap.Provenance || line.Value.ExecutionID != "r1" {
			t.Fatal(line)
		}
		messages = append(messages, line.Value.Message)
	}
	if strings.Join(messages, " ") != "first [redacted]" {
		t.Fatal(messages)
	}
	lic := c.License()
	raw, _ := json.Marshal(lic)
	if lic.Value.Tier != "Community" || strings.Contains(string(raw), "private-data") {
		t.Fatal(lic)
	}
}

func TestTransports(t *testing.T) {
	for _, mode := range []string{"server", "unix", "loopback", "mesh"} {
		t.Run(mode, func(t *testing.T) {
			cfg := Config{Transport: TransportCompanionLocal}
			product := "companion"
			if mode == "mesh" || mode == "server" {
				product = "server"
			}
			h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == "mesh" {
					if r.URL.Path == "/broker/v1/identity" && r.Method == "GET" {
						w.Header().Set("Ndx-Request-Id", "fresh")
						fmt.Fprint(w, "{}")
						return
					}
					var op brokerRead
					if r.Method != "POST" || r.URL.Path != "/broker/v1/call" || r.Header.Get("Ndx-Request-Id") != "fresh" || json.NewDecoder(r.Body).Decode(&op) != nil || op.Name != "demo" || op.Action != "read" || op.Consequence != 1 || op.Method != "GET" || !strings.HasPrefix(op.Path, "/ops/v1/") {
						t.Error("bad broker request")
						w.WriteHeader(403)
						return
					}
					json.NewEncoder(w).Encode(brokerResponse{Status: 200, Body: []byte(fixture(product, strings.TrimPrefix(op.Path, "/ops/v1/")))})
					return
				}
				if r.Method != "GET" || mode == "server" && r.Header.Get("Authorization") != "Bearer sample" {
					w.WriteHeader(403)
					return
				}
				fmt.Fprint(w, fixture(product, strings.TrimPrefix(r.URL.Path, "/v2/")))
			})
			if mode == "unix" || mode == "mesh" {
				cfg.Socket = socket(t, h)
				if mode == "mesh" {
					cfg.Transport = TransportMesh
				}
			} else {
				srv := httptest.NewServer(h)
				defer srv.Close()
				cfg.URL = srv.URL
				if mode == "server" {
					cfg.Transport = TransportServerHTTP
					cfg.Bearer = "sample"
				}
			}
			exercise(t, client(t, cfg))
		})
	}
}

func TestCompatibilityOnlyOn404(t *testing.T) {
	var status atomic.Int32
	status.Store(404)
	var legacy atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/kits":
			w.WriteHeader(int(status.Load()))
		case "/hl/kt":
			legacy.Add(1)
			fmt.Fprint(w, fixture("server", "kits"))
		case "/fl":
			legacy.Add(1)
			fmt.Fprint(w, fixture("server", "flows"))
		default:
			t.Error(r.URL.Path)
		}
	}))
	defer s.Close()
	c := client(t, Config{Transport: TransportServerHTTP, URL: s.URL, Bearer: "sample"})
	k, f := c.Catalog()
	if !k.CompatMode || !f.CompatMode || f.Value.Name != "sync" || k.Value.Name != "Customer Sync" {
		t.Fatal(k, f)
	}
	status.Store(403)
	if c.Kit().Verification != m.Failed || legacy.Load() != 2 {
		t.Fatal("fallback after forbidden response")
	}
}

func TestRemoteCompanion(t *testing.T) {
	if ValidateCompanionAccess("192.0.2.5:123") == nil || ValidateCompanionAccess("[::1]:123") != nil {
		t.Fatal("bad caller guard")
	}
	cfg := Config{Transport: TransportCompanionLocal, URL: "https://example.invalid", Generation: 1, ProfileID: "a", InstanceID: "b"}
	if _, err := New(cfg); err == nil {
		t.Fatal("remote target accepted")
	}
	path := socket(t, http.NotFoundHandler())
	if err := os.Symlink(path, path+"x"); err != nil {
		t.Fatal(err)
	}
	if _, err := privatefile.DialSocket(context.Background(), path+"x"); err == nil {
		t.Fatal("socket symlink accepted")
	}
	if err := os.Chmod(path, 0666); err != nil {
		t.Fatal(err)
	}
	if _, err := privatefile.DialSocket(context.Background(), path); err == nil {
		t.Fatal("public socket accepted")
	}
}

func TestUnavailableMeshNoFallback(t *testing.T) {
	var count atomic.Int32
	trap := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { count.Add(1) }))
	defer trap.Close()
	for _, path := range []string{filepath.Join(t.TempDir(), "missing"), socket(t, http.NotFoundHandler())} {
		c := client(t, Config{Transport: TransportMesh, Socket: path})
		c.cfg.URL = trap.URL // Detect any attempt to recover via the HTTP target.
		if c.Capabilities().Verification != m.Failed || count.Load() != 0 {
			t.Fatal("unexpected fallback", count.Load())
		}
	}
}

func TestTamperedSignature(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	var tamper atomic.Bool
	var denied atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := strings.Split(r.Header.Get("X-Sn-Sig"), ":")
		hash := sha256.Sum256(pub)
		if len(fields) != 5 || fields[0] != "v2" || fields[1] != base64.StdEncoding.EncodeToString(hash[:]) || fields[3] != fmt.Sprintf("%x", sha256.Sum256(nil)) {
			t.Error("bad envelope")
			w.WriteHeader(403)
			return
		}
		sig, _ := base64.StdEncoding.DecodeString(fields[4])
		if tamper.Load() {
			sig[0] ^= 1
		}
		raw, _ := json.Marshal([]string{"sentinel-request-v2", fields[1], fields[2], r.Header.Get("X-Sn-Time"), r.Method, r.Host, r.RequestURI, "", "", "", "", fields[3]})
		if !ed25519.Verify(pub, raw, sig) {
			denied.Add(1)
			w.WriteHeader(401)
			return
		}
		fmt.Fprint(w, fixture("server", "identity"))
	}))
	defer s.Close()
	c := client(t, Config{Transport: TransportServerHTTP, URL: s.URL, Key: key})
	if c.Identity().Value.ID != "demo" {
		t.Fatal("valid signature rejected")
	}
	tamper.Store(true)
	if c.Identity().Verification != m.Failed || denied.Load() != 1 {
		t.Fatal("tampered signature accepted")
	}
}

func TestLiveStreamBeforeEOF(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintln(w, `data: {"message":"first","execution_id":"r1"}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer s.Close()
	c := client(t, Config{Transport: TransportServerHTTP, URL: s.URL, Bearer: "example"})
	ch := c.LogsFor(ctx, "r1")
	if row := <-ch; row.Value.Message != "first" || ctx.Err() != nil {
		t.Fatal("stream buffered until EOF")
	}
	cancel()
	if _, ok := <-ch; ok {
		t.Fatal("stream survived cancellation")
	}
}

func TestPrivateProfileAndInvalidResponses(t *testing.T) {
	var status atomic.Int32
	responses := []string{`{"status":"active","tier":"Community","key":"private"}`, `{"status":"active"}{}`, `{"status":"active","stale":true}`, `{"status":"Bearer password"}`, `{"status":"active","ok":false}`}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, responses[status.Load()]) }))
	defer s.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "profile.json")
	data, _ := json.Marshal(Config{Transport: TransportServerHTTP, URL: s.URL, ProfileID: "read", InstanceID: "crm", Bearer: "example"})
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil || c.License().Value.Status != "active" {
		t.Fatal(err)
	}
	for i := 1; i < len(responses); i++ {
		status.Store(int32(i))
		if got := c.License(); got.Verification != m.Failed || got.Value.Status != "" {
			t.Fatal(got)
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("public profile accepted")
	}
}

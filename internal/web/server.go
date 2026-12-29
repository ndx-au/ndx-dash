// Package web serves the embedded single-principal operator console.
package web

import (
	"context"
	"crypto/subtle"
	"crypto/x509"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"github.com/ndx-au/ndx-dash/internal/providers/hermes"
	"html/template"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/app"
	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/events"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/preferences"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/profiles"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/mesh"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
	"github.com/ndx-au/ndx-dash/internal/pulse"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
)

//go:embed static/* index.html
var assets embed.FS
var page = template.Must(template.New("index.html").Funcs(template.FuncMap{
	"formatUnix": func(u int64) string {
		if u <= 0 {
			return "—"
		}
		return time.Unix(u, 0).UTC().Format("2006-01-02 15:04 UTC")
	},
	"formatMs": func(d time.Duration) string {
		if d <= 0 {
			return "—"
		}
		return fmt.Sprintf("%dms", d.Milliseconds())
	},
}).ParseFS(assets, "index.html"))

// EmbeddedAssets returns the embedded static Web UI filesystem.
func EmbeddedAssets() embed.FS { return assets }

// Options configures an embedded NDX Dash HTTP handler without binding a socket.
type Options struct {
	Host           string
	PrefsDir       string
	Demo           bool
	Bundle         string
	Pin            string
	Token          string
	TargetClient   *sentinel.Client
	FleetTargets   []FleetTarget
	RelayClients   []*ndxip.RelayClient
	ReviewClient   *hermes.Client
	LegacyHermes   *hermes.LegacyAdapter
	OperatorClient *operator.Client
	OpsBase        *OpsBaseBackend
	Live           *ndxip.Collector
	Clusters       []app.Cluster
}

// NewHandler builds the NDX Dash Web BFF handler for direct HTTP invocation.
func NewHandler(opt Options) (http.Handler, error) {
	if opt.Host == "" {
		opt.Host = "127.0.0.1:8787"
	}
	s := &server{
		config: config{
			review:         opt.ReviewClient,
			legacyHermes:   opt.LegacyHermes,
			operatorClient: opt.OperatorClient,
			opsBase:        opt.OpsBase,
			targetClient:   opt.TargetClient,
			fleet:          opt.FleetTargets,
			relays:         opt.RelayClients,
			live:           opt.Live,
			clusters:       opt.Clusters,
			token:          opt.Token,
			bundle:         opt.Bundle,
			pin:            opt.Pin,
			prefs:          opt.PrefsDir,
			demo:           opt.Demo,
		},
		host:     opt.Host,
		store:    preferences.Store{Path: opt.PrefsDir, Principal: "local"},
		sessions: make(map[string]*session),
	}
	if _, err := s.store.Load(); err != nil {
		return nil, err
	}
	if _, err := s.start(); err != nil {
		return nil, err
	}
	return s, nil
}

const policy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'"

type config struct {
	review                                                                         *hermes.Client
	legacyHermes                                                                   *hermes.LegacyAdapter
	operatorClient                                                                 *operator.Client
	opsBase                                                                        *OpsBaseBackend
	targetClient                                                                   *sentinel.Client
	fleet                                                                          []FleetTarget
	relays                                                                         []*ndxip.RelayClient
	live                                                                           *ndxip.Collector
	clusters                                                                       []app.Cluster
	listen, socket, cert, key, token, publicHost, bundle, pin, prefs, eventLog     string
	streams, caFile, clientCert, clientKey, viewerID, pinStoreDir, liveProfileName string
	operatorSocket, opsBaseRepo, pulseDataDir, nominationsDir                      string
	demo                                                                           bool
}

func Run(args []string) error {
	var c config
	f := flag.NewFlagSet("web", flag.ContinueOnError)
	hp := f.String("hermes-profile", "", "absolute private Hermes review JSON profile")
	profile := f.String("sentinel-profile", "", "absolute private NDX Sentinel JSON profile")
	meshSocket := f.String("sentinel-mesh-socket", "", "absolute private ndx-netd broker Unix socket for fabric-gated Sentinel observation")
	meshTarget := f.String("sentinel-mesh-target", "", "Sentinel Server ndi: device id or DNS name reached through --sentinel-mesh-socket")
	clustersFile := f.String("clusters", "", "optional absolute private JSON cluster list")
	f.BoolVar(&c.demo, "demo", false, "isolated synthetic dashboard")
	f.StringVar(&c.listen, "listen", "127.0.0.1:8787", "TCP address")
	f.StringVar(&c.socket, "unix", "", "absolute private socket path (Host localhost)")
	f.StringVar(&c.cert, "tls-cert", "", "TLS certificate")
	f.StringVar(&c.key, "tls-key", "", "TLS private key")
	f.StringVar(&c.token, "auth-token", "", "bearer token or HTTP Basic password")
	f.StringVar(&c.publicHost, "public-host", "", "explicit external Host name for TLS+auth reverse-proxy setups")
	f.StringVar(&c.bundle, "bundle", "", "public bundle-*.ndx")
	f.StringVar(&c.pin, "pin", "", "independent pin.json")
	f.StringVar(&c.streams, "streams", "", "comma-separated live ndx-ip directory https://.../v3/stream URLs")
	f.StringVar(&c.caFile, "ca", "", "directory CA PEM file for live --streams")
	f.StringVar(&c.clientCert, "client-cert", "", "client TLS certificate PEM for live --streams")
	f.StringVar(&c.clientKey, "client-key", "", "client TLS key PEM for live --streams")
	f.StringVar(&c.viewerID, "viewer", "", "viewer device ID (ndi:...) for live --streams")
	f.StringVar(&c.pinStoreDir, "pin-store", "", "private 0700 directory for durable live collector pins")
	f.StringVar(&c.liveProfileName, "profile-id", "live", "profile identifier for live --streams")
	f.StringVar(&c.prefs, "prefs", "", "private preferences directory")
	f.StringVar(&c.eventLog, "event-log", "", "optional absolute private JSONL event history path")
	f.StringVar(&c.operatorSocket, "operator-socket", "", "optional private Sentinel Companion P23 operator.sock path")
	f.StringVar(&c.opsBaseRepo, "opsbase-repo", "", "optional local Corporate Ops-Base Git repository path")
	f.StringVar(&c.pulseDataDir, "pulse-data-dir", "", "optional private Pulse Receiver data directory")
	f.StringVar(&c.nominationsDir, "nominations-dir", "", "optional private directory for local migration nomination drafts")
	if err := f.Parse(args); err != nil {
		return err
	}
	if !c.demo {
		if c.operatorSocket != "" {
			oc, err := operator.New(operator.Config{Socket: c.operatorSocket, TargetID: "local-companion", Channel: "operator_ui"})
			if err != nil {
				return err
			}
			c.operatorClient = oc
		}
		if c.opsBaseRepo != "" || c.pulseDataDir != "" || c.nominationsDir != "" {
			var nomStore *opsbase.NominationStore
			if c.nominationsDir != "" {
				nomStore = opsbase.NewNominationStore(c.nominationsDir)
			}
			var pStore *pulse.Store
			if c.pulseDataDir != "" {
				var err error
				pStore, err = pulse.OpenStore(pulse.StoreConfig{DataDir: c.pulseDataDir})
				if err != nil {
					return err
				}
			}
			c.opsBase = &OpsBaseBackend{
				Store:   nomStore,
				RepoDir: c.opsBaseRepo,
				GetPulses: func(context.Context) ([]m.KitPulse, error) {
					if pStore == nil {
						return nil, nil
					}
					rows, err := pStore.ListActive(time.Now().UTC())
					if err != nil {
						return nil, err
					}
					out := make([]m.KitPulse, 0, len(rows))
					for _, row := range rows {
						out = append(out, pulse.ToModelPulse(row.Observation))
					}
					return out, nil
				},
			}
		}
	}
	if f.NArg() != 0 {
		return errors.New("unexpected positional arguments")
	}
	if c.streams == "" {
		if (c.bundle == "") != (c.pin == "") || c.demo && c.bundle != "" {
			return errors.New("supply --bundle and --pin together outside --demo")
		}
	} else {
		if c.demo || c.bundle != "" || *clustersFile != "" || *hp != "" || *profile != "" {
			return errors.New("select a single source")
		}
		if c.pin == "" || c.caFile == "" || c.clientCert == "" || c.clientKey == "" || c.viewerID == "" {
			return errors.New("--streams requires --pin, --ca, --client-cert, --client-key, and --viewer")
		}
	}
	if c.publicHost != "" {
		if strings.ContainsAny(c.publicHost, " \t\r\n/@") || strings.Contains(c.publicHost, "://") {
			return errors.New("invalid --public-host")
		}
		if c.cert == "" || c.key == "" || strings.TrimSpace(c.token) == "" {
			return errors.New("--public-host requires --tls-cert, --tls-key, and --auth-token")
		}
	}
	if c.eventLog != "" && c.demo {
		return errors.New("--event-log is forbidden in --demo mode")
	}
	if *clustersFile != "" {
		if c.demo || c.bundle != "" || *hp != "" || *profile != "" {
			return errors.New("select a single source")
		}
		list, err := app.LoadClustersFile(*clustersFile)
		if err != nil {
			return err
		}
		c.clusters = list
	}
	if *hp != "" {
		if c.demo || c.bundle != "" || *profile != "" || c.token == "" {
			return errors.New("Hermes requires --auth-token and a single source")
		}
		client, err := hermes.Load(*hp)
		if err != nil {
			return err
		}
		c.review = client
	}
	if *profile != "" {
		if c.demo || c.bundle != "" {
			return errors.New("select a single source")
		}
		client, err := sentinel.Load(*profile)
		if err != nil {
			return err
		}
		c.targetClient = client
	}
	if *meshSocket != "" || *meshTarget != "" {
		if c.demo {
			return errors.New("--sentinel-mesh-socket requires live mode")
		}
		if *meshSocket == "" || *meshTarget == "" {
			return errors.New("--sentinel-mesh-socket and --sentinel-mesh-target must be given together")
		}
		mc, err := mesh.New(mesh.Config{Socket: *meshSocket, Target: *meshTarget})
		if err != nil {
			return err
		}
		c.fleet = append(c.fleet, FleetTarget{ID: *meshTarget, Name: *meshTarget, Edition: "server", Transport: "ndx-mesh", Mesh: mc})
		if c.targetClient != nil {
			name := c.targetClient.Source().InstanceID
			if name == "" {
				name = "NDX Sentinel"
			}
			edition, transport := "server", "https"
			if c.targetClient.Companion() {
				edition, transport = "companion", "local"
			}
			c.fleet = append(c.fleet, FleetTarget{ID: name, Name: name, Edition: edition, Transport: transport, Legacy: c.targetClient})
		}
	}
	var history *events.HistoryStore
	if c.eventLog != "" {
		var err error
		history, err = events.OpenHistory(c.eventLog)
		if err != nil {
			return err
		}
	}
	if c.prefs == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return err
		}
		c.prefs = filepath.Join(dir, "ndx-dash")
	}
	var liveCancel context.CancelFunc
	if c.streams != "" {
		pinRaw, err := os.ReadFile(c.pin)
		if err != nil {
			return err
		}
		var pin enrollment.Pin
		if err := json.Unmarshal(pinRaw, &pin); err != nil {
			return fmt.Errorf("parse live pin: %w", err)
		}
		dev, err := identity.ParseDeviceID(strings.TrimSpace(c.viewerID))
		if err != nil {
			return fmt.Errorf("parse viewer device id: %w", err)
		}
		caPEM, err := os.ReadFile(c.caFile)
		if err != nil {
			return err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(caPEM) {
			return errors.New("invalid --ca PEM")
		}
		pinDir := c.pinStoreDir
		if pinDir == "" {
			pinDir = filepath.Join(c.prefs, "pins")
		}
		if err := os.MkdirAll(pinDir, 0700); err != nil {
			return err
		}
		if err := os.Chmod(pinDir, 0700); err != nil {
			return err
		}
		var urls []string
		for _, part := range strings.Split(c.streams, ",") {
			if s := strings.TrimSpace(part); s != "" {
				urls = append(urls, s)
			}
		}
		prov := m.Provenance{SourceKind: m.SourceLive, ProfileID: c.liveProfileName, InstanceID: "directory", Generation: 1}
		col, err := ndxip.NewCollector(ndxip.Config{
			Streams:   urls,
			ProfileID: c.liveProfileName,
			Viewer:    w.ID(dev),
			Pin:       pin,
			Store:     profiles.PinStore{Path: pinDir, Target: prov},
			Cert:      c.clientCert,
			Key:       c.clientKey,
			Roots:     roots,
		})
		if err != nil {
			return err
		}
		c.live = col
		ctx, cancel := context.WithCancel(context.Background())
		liveCancel = cancel
		go func() {
			if runErr := col.Run(ctx); runErr != nil && ctx.Err() == nil {
				fmt.Fprintln(os.Stderr, "live collector stopped:", runErr)
			}
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if col.Topology().Verification == m.Verified {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if liveCancel != nil {
		defer liveCancel()
	}
	l, err := c.bind()
	if err != nil {
		return err
	}
	defer l.Close()
	host := l.Addr().String()
	if c.publicHost != "" {
		host = c.publicHost
	} else if c.socket != "" {
		host = "localhost"
	} else if l.Addr().(*net.TCPAddr).IP.IsUnspecified() {
		host = ""
	}
	s := &server{config: c, host: host, store: preferences.Store{Path: c.prefs, Principal: "local"}, history: history, sessions: make(map[string]*session)}
	if _, err = s.store.Load(); err != nil {
		return err
	}
	if _, err = s.start(); err != nil {
		return err
	}
	h := http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: time.Minute}
	fmt.Fprintln(os.Stderr, "NDX Dash listening on", l.Addr())
	if c.cert != "" {
		return h.ServeTLS(l, c.cert, c.key)
	}
	return h.Serve(l)
}

func (c config) bind() (net.Listener, error) {
	if (c.cert == "") != (c.key == "") {
		return nil, errors.New("TLS requires both certificate and key")
	}
	if c.socket != "" {
		if !filepath.IsAbs(c.socket) || filepath.Clean(c.socket) != c.socket {
			return nil, os.ErrInvalid
		}
		dir, err := filepath.EvalSymlinks(filepath.Dir(c.socket))
		if err != nil {
			return nil, err
		}
		d, err := privatefile.Open(dir)
		if err != nil {
			return nil, err
		}
		d.Close()
		path := filepath.Join(dir, filepath.Base(c.socket))
		l, err := net.Listen("unix", path)
		if err != nil {
			return nil, err
		}
		if err = os.Chmod(path, 0600); err != nil {
			l.Close()
			return nil, err
		}
		return l, nil
	}
	addr, err := net.ResolveTCPAddr("tcp", c.listen)
	if err != nil {
		return nil, err
	}
	if !addr.IP.IsLoopback() && (c.cert == "" || strings.TrimSpace(c.token) == "") {
		return nil, errors.New("non-loopback requires TLS and authentication")
	}
	return net.ListenTCP("tcp", addr)
}

type server struct {
	config
	host        string
	store       preferences.Store
	history     *events.HistoryStore
	mu, prefsMu sync.Mutex
	sessions    map[string]*session
}

func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Security-Policy", policy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	deny := func() { http.Error(w, "Forbidden", 403) }
	// A wildcard listener accepts only the concrete destination of this connection.
	host := s.host
	if host == "" {
		addr, ok := r.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
		if !ok {
			deny()
			return
		}
		host = addr.String()
	}
	if r.Host != host {
		deny()
		return
	}
	if s.token != "" {
		_, pass, _ := r.BasicAuth()
		if v, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
			pass = v
		}
		if subtle.ConstantTimeCompare([]byte(pass), []byte(s.token)) != 1 {
			h.Set("WWW-Authenticate", `Basic realm="NDX Dash"`)
			http.Error(w, "Authentication required", 401)
			return
		}
	}
	if r.Method == "GET" && (r.URL.Path == "/static/app.js" || r.URL.Path == "/static/app.css") {
		http.ServeFileFS(w, r, assets, r.URL.Path[1:])
		return
	}
	s.mu.Lock()
	cookie, _ := r.Cookie("ndx")
	var a *session
	if cookie != nil {
		a = s.sessions[cookie.Value]
	}
	if a != nil && time.Since(a.used) > time.Hour {
		delete(s.sessions, cookie.Value)
		a = nil
	}
	if a == nil && r.Method == "GET" && r.URL.Path == "/" {
		for id, v := range s.sessions {
			if time.Since(v.used) > time.Hour {
				delete(s.sessions, id)
			}
		}
		if len(s.sessions) < 256 {
			var err error
			a, err = s.start()
			if err != nil {
				s.mu.Unlock()
				if errors.Is(err, errHistoryPersist) {
					http.Error(w, "Event history persistence failed", 500)
					return
				}
				http.Error(w, "Target unavailable", 503)
				return
			}
			id := auth.Token()
			s.sessions[id] = a
			http.SetCookie(w, &http.Cookie{Name: "ndx", Value: id, HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode, Path: "/"})
		}
	}
	if a != nil {
		a.used = time.Now()
	}
	s.mu.Unlock()
	if a == nil {
		deny()
		return
	}
	if r.Method != "GET" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		site := r.Header.Get("Sec-Fetch-Site")
		if len(r.Header.Values("Origin")) != 1 || r.Header.Get("Origin") != scheme+"://"+host || site != "" && site != "same-origin" || !auth.Equal(a.csrf, r.Header.Get("X-CSRF-Token")) {
			deny()
			return
		}
		if r.Method != "POST" {
			http.Error(w, "POST required", 405)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 66<<20)
	}
	if r.Method == "GET" && r.URL.Path == "/api/events" {
		a.stream(w, r)
		return
	}
	s.handle(w, r, a)
}

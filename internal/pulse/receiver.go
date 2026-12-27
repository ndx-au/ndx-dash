package pulse

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// KitObservationsRoute is the single HTTP endpoint served by the isolated Pulse Receiver.
const KitObservationsRoute = "/pulse/v1/kit-observations"

// ReceiverConfig configures the strictly isolated Pulse Receiver HTTP listener.
type ReceiverConfig struct {
	ListenAddr   string
	Store        *Store
	TLSCertFile  string
	TLSKeyFile   string
	TLSConfig    *tls.Config
	MaxBodyBytes int64
	Now          func() time.Time
}

// Receiver serves ONLY POST /pulse/v1/kit-observations on its own http.ServeMux,
// isolated from the Web BFF, browser sessions, cookies, and operator credentials.
type Receiver struct {
	cfg      ReceiverConfig
	mux      *http.ServeMux
	maxBytes int64
	now      func() time.Time
}

// ValidateListenAddr ensures non-loopback or wildcard bindings require TLS.
func ValidateListenAddr(listenAddr, certFile, keyFile string, tlsCfg *tls.Config) error {
	if strings.TrimSpace(listenAddr) == "" {
		return errors.New("pulse receiver: listen address is required")
	}
	host, port, err := net.SplitHostPort(listenAddr)
	if err != nil || strings.TrimSpace(port) == "" {
		return fmt.Errorf("pulse receiver: invalid listen address %q", listenAddr)
	}
	hasCert := strings.TrimSpace(certFile) != ""
	hasKey := strings.TrimSpace(keyFile) != ""
	if hasCert != hasKey {
		return errors.New("pulse receiver: both --tls-cert and --tls-key are required for TLS")
	}
	hasTLS := (hasCert && hasKey) || tlsCfg != nil
	if !isLoopbackHost(host) && !hasTLS {
		return fmt.Errorf("%w: refusing plaintext bind on non-loopback address %q", ErrTLSRequired, listenAddr)
	}
	return nil
}

func isLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// NewReceiver constructs an isolated Pulse Receiver after enforcing store and TLS guards.
func NewReceiver(cfg ReceiverConfig) (*Receiver, error) {
	if cfg.Store == nil {
		return nil, errors.New("pulse receiver: store is required")
	}
	if cfg.ListenAddr != "" {
		if err := ValidateListenAddr(cfg.ListenAddr, cfg.TLSCertFile, cfg.TLSKeyFile, cfg.TLSConfig); err != nil {
			return nil, err
		}
	} else if (cfg.TLSCertFile != "") != (cfg.TLSKeyFile != "") {
		return nil, errors.New("pulse receiver: both --tls-cert and --tls-key are required for TLS")
	}

	maxBytes := cfg.MaxBodyBytes
	if maxBytes <= 0 {
		maxBytes = MaxObservationBytes
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	r := &Receiver{
		cfg:      cfg,
		mux:      http.NewServeMux(),
		maxBytes: maxBytes,
		now:      nowFn,
	}
	r.mux.HandleFunc(KitObservationsRoute, r.handleKitObservation)
	r.mux.HandleFunc("/", r.handleNotFound)
	return r, nil
}

// Handler returns the receiver's isolated http.Handler (with no Web BFF routes).
func (r *Receiver) Handler() http.Handler {
	return r.mux
}

// Serve listens on cfg.ListenAddr (enforcing TLS for non-loopback addresses)
// and serves until ctx is canceled.
func (r *Receiver) Serve(ctx context.Context) error {
	if err := ValidateListenAddr(r.cfg.ListenAddr, r.cfg.TLSCertFile, r.cfg.TLSKeyFile, r.cfg.TLSConfig); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", r.cfg.ListenAddr)
	if err != nil {
		return err
	}
	return r.ServeListener(ctx, ln)
}

// ServeListener serves the isolated receiver on an already-bound net.Listener.
func (r *Receiver) ServeListener(ctx context.Context, ln net.Listener) error {
	srv := &http.Server{
		Handler:           r.mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
		MaxHeaderBytes:    8 << 10,
	}
	if r.cfg.TLSConfig != nil {
		tlsCfg := r.cfg.TLSConfig.Clone()
		if tlsCfg.MinVersion < tls.VersionTLS12 {
			tlsCfg.MinVersion = tls.VersionTLS12
		}
		srv.TLSConfig = tlsCfg
	} else if r.cfg.TLSCertFile != "" && r.cfg.TLSKeyFile != "" {
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}

	errCh := make(chan error, 1)
	go func() {
		var err error
		if r.cfg.TLSCertFile != "" && r.cfg.TLSKeyFile != "" {
			err = srv.ServeTLS(ln, r.cfg.TLSCertFile, r.cfg.TLSKeyFile)
		} else if srv.TLSConfig != nil {
			err = srv.Serve(tls.NewListener(ln, srv.TLSConfig))
		} else {
			err = srv.Serve(ln)
		}
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		errCh <- err
	}()

	select {
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(shutCtx)
		return <-errCh
	case err := <-errCh:
		return err
	}
}

func (r *Receiver) handleNotFound(w http.ResponseWriter, req *http.Request) {
	writeReceiverJSON(w, http.StatusNotFound, map[string]any{
		"ok":    false,
		"error": "not_found",
	})
}

func (r *Receiver) handleKitObservation(w http.ResponseWriter, req *http.Request) {
	if req.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeReceiverJSON(w, http.StatusMethodNotAllowed, map[string]any{
			"ok":    false,
			"error": "method_not_allowed",
		})
		return
	}

	raw, err := io.ReadAll(io.LimitReader(req.Body, r.maxBytes+1))
	if err != nil {
		writeReceiverJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "read_failed",
		})
		return
	}
	if int64(len(raw)) > r.maxBytes {
		writeReceiverJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
			"ok":    false,
			"error": "payload_too_large",
		})
		return
	}

	token, ok := extractBearerToken(req.Header.Get("Authorization"))
	if !ok {
		writeReceiverJSON(w, http.StatusForbidden, map[string]any{
			"ok":    false,
			"error": "unauthorized",
		})
		return
	}

	keys, err := peekTopLevelKeys(raw, int(r.maxBytes))
	if err != nil {
		writeReceiverJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": "invalid_payload",
		})
		return
	}
	var pubID string
	if pubRaw, exists := keys["publisher_id"]; exists {
		_ = json.Unmarshal(pubRaw, &pubID)
	}
	if _, err := r.cfg.Store.VerifyPublisher(pubID, token); err != nil {
		writeReceiverJSON(w, http.StatusForbidden, map[string]any{
			"ok":    false,
			"error": "unauthorized",
		})
		return
	}

	docs, err := DecodeObservations(raw)
	if err != nil {
		status := http.StatusBadRequest
		code := "invalid_observation"
		switch {
		case errors.Is(err, ErrPayloadTooLarge):
			status = http.StatusRequestEntityTooLarge
			code = "payload_too_large"
		case errors.Is(err, ErrForbiddenContent):
			code = "forbidden_content"
		}
		writeReceiverJSON(w, status, map[string]any{
			"ok":    false,
			"error": code,
		})
		return
	}

	now := r.now().UTC()
	for _, doc := range docs {
		if err := r.cfg.Store.RecordObservation(now, doc); err != nil {
			switch {
			case errors.Is(err, ErrReplay):
				writeReceiverJSON(w, http.StatusConflict, map[string]any{
					"ok":    false,
					"error": "replayed_sequence",
				})
			case errors.Is(err, ErrCapacityExceeded):
				writeReceiverJSON(w, http.StatusInsufficientStorage, map[string]any{
					"ok":    false,
					"error": "capacity_exceeded",
				})
			case errors.Is(err, ErrPayloadTooLarge):
				writeReceiverJSON(w, http.StatusRequestEntityTooLarge, map[string]any{
					"ok":    false,
					"error": "payload_too_large",
				})
			default:
				writeReceiverJSON(w, http.StatusBadRequest, map[string]any{
					"ok":    false,
					"error": "invalid_observation",
				})
			}
			return
		}
	}

	resp := map[string]any{
		"ok":           true,
		"publisher_id": docs[0].PublisherID,
		"kit_id":       docs[0].KitID,
		"sequence":     docs[0].Sequence,
	}
	if len(docs) > 1 {
		ids := make([]string, len(docs))
		for i, d := range docs {
			ids[i] = d.KitID
		}
		resp["kit_ids"] = ids
		resp["count"] = len(docs)
	}
	writeReceiverJSON(w, http.StatusAccepted, resp)
}

func extractBearerToken(header string) (string, bool) {
	if len(header) < 8 {
		return "", false
	}
	if !strings.EqualFold(header[:7], "Bearer ") {
		return "", false
	}
	tok := strings.TrimSpace(header[7:])
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", false
	}
	return tok, true
}

func writeReceiverJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

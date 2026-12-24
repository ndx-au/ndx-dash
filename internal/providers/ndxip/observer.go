package ndxip

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"
)

// ObserverDiagnostics probes and reads on the same authenticated connection.
// A reconnect must repeat every probe. Never send a mutation or a nonce.
func ObserverDiagnostics(ctx context.Context, path string, uid uint32) (json.RawMessage, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("absolute observer path required")
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := new(net.Dialer).DialContext(ctx, "unix", path)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	raw, err := conn.(*net.UnixConn).SyscallConn()
	if err != nil {
		return nil, err
	}
	matched := false
	if err = raw.Control(func(fd uintptr) { matched = peerMatches(int(fd), uid) }); err != nil || !matched {
		return nil, errors.New("observer peer UID mismatch")
	}
	reader := bufio.NewReader(io.LimitReader(conn, 2<<20))
	for _, route := range []string{"/broker/v1/identity", "/broker/v1/call", "/observer/v1/diagnostics", "/broker/v1/diagnostics"} {
		req, err := http.NewRequestWithContext(ctx, "GET", "http://localhost"+route, nil)
		if err != nil {
			return nil, err
		}
		if err = req.Write(conn); err != nil {
			return nil, err
		}
		resp, err := http.ReadResponse(reader, req)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil || len(b) >= 1<<20 {
			return nil, errors.New("invalid observer response")
		}
		resp.Body.Close()
		if resp.Header.Values("Ndx-Request-Id") != nil || resp.Trailer.Values("Ndx-Request-Id") != nil {
			return nil, errors.New("broker nonce refused")
		}
		if resp.StatusCode == 404 && resp.Header.Get("Allow") == "" {
			continue
		}
		if route == "/broker/v1/identity" || route == "/broker/v1/call" {
			return nil, errors.New("broker surface refused")
		}
		var obj map[string]json.RawMessage
		if resp.StatusCode != 200 || json.Unmarshal(b, &obj) != nil || obj == nil {
			return nil, errors.New("invalid diagnostics")
		}
		return b, nil
	}
	return nil, errors.New("observer diagnostics unavailable")
}

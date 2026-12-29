package mesh

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/ndx-au/ndx-dash/internal/model"
)

// BrokerError is a canonical ndx-netd broker failure: an HTTP status plus the
// deterministic wire error code (DENIED, SCOPE, REVOKED, STALE, UNAVAILABLE,
// LIMIT, ...) when the broker returned one. The broker does not rewrite
// upstream Sentinel HTTP statuses into this error; those come back as OpsError.
type BrokerError struct {
	Status  int
	Code    string
	Message string
}

func (e *BrokerError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("sentinel mesh: broker rejected call (status %d, code %s)", e.Status, e.Code)
	}
	if e.Message != "" {
		return fmt.Sprintf("sentinel mesh: broker call failed (status %d): %s", e.Status, e.Message)
	}
	return fmt.Sprintf("sentinel mesh: broker call failed (status %d)", e.Status)
}

var brokerWireCode = regexp.MustCompile(`^[A-Z][A-Z0-9_]{1,31}$`)

// brokerError parses a non-200 broker response body into a BrokerError.
// A plain-text canonical wire code is preserved; unknown text is kept as the
// message only, with no code (fail closed as policy-denied for 403 at classify).
func brokerError(status int, raw []byte) error {
	text := strings.TrimSpace(string(raw))
	code := ""
	if brokerWireCode.MatchString(text) {
		code = text
	}
	msg := text
	if len(msg) > 256 {
		msg = msg[:256]
	}
	return &BrokerError{Status: status, Code: code, Message: msg}
}

// SignalStateOf classifies a Sentinel Mesh / ndx-netd broker error into an
// explicit observation state. Broker errors carry wire codes distinct from
// upstream Sentinel handler HTTP statuses (OpsError).
func SignalStateOf(err error) model.SignalState {
	if err == nil {
		return model.SignalOK
	}
	var be *BrokerError
	if errors.As(err, &be) {
		switch be.Code {
		case "DENIED", "POLICY", "REVOKED", "TRUST", "EQUIVOCATION", "SCOPE", "REPLAY":
			return model.SignalPolicyDenied
		case "STALE":
			return model.SignalStale
		case "UNAVAILABLE", "LIMIT":
			return model.SignalUnavailable
		}
		switch be.Status {
		case http.StatusForbidden:
			// Unknown 403 body falls back to DENIED at the broker.
			return model.SignalPolicyDenied
		case http.StatusServiceUnavailable, http.StatusBadGateway,
			http.StatusRequestEntityTooLarge, http.StatusTooManyRequests:
			return model.SignalUnavailable
		default:
			return model.SignalError
		}
	}
	var oe *OpsError
	if errors.As(err, &oe) {
		switch oe.StatusCode {
		case http.StatusUnauthorized:
			return model.SignalAuthFailed
		case http.StatusForbidden:
			return model.SignalPolicyDenied
		case http.StatusNotFound, http.StatusMethodNotAllowed,
			http.StatusNotImplemented, http.StatusServiceUnavailable:
			return model.SignalUnavailable
		default:
			return model.SignalError
		}
	}
	for _, known := range []error{ErrInvalidConfig, ErrBodyTooLarge, ErrRedirectBlocked} {
		if errors.Is(err, known) {
			return model.SignalError
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return model.SignalUnreachable
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return model.SignalUnreachable
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return model.SignalUnreachable
	}
	return model.SignalDecodeError
}

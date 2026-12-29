package control

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/ndx-au/ndx-dash/internal/model"
)

// ErrScopeDenied indicates a credential is not scoped for the requested endpoint.
// A kit-scoped credential must never be sent to a global observation endpoint,
// and the client must never fall back to another credential or endpoint.
var ErrScopeDenied = errors.New("sentinel control: endpoint denied for credential scope")

// globalObservationPaths are the fleet-wide observation endpoints that only an
// unscoped fleet observer credential may read. A kit-scoped credential is
// refused client-side for these paths without sending a request.
var globalObservationPaths = []string{
	"/v2/identity",
	"/v2/capabilities",
	"/v2/health/live",
	"/v2/health/ready",
	"/v2/diagnostics",
	"/v2/license",
	"/v2/executions",
}

// globalLegacyPrefixes are the legacy global APIs that scoped credentials are
// not authorized to use.
var globalLegacyPrefixes = []string{"/ex", "/lg", "/fl", "/src", "/hl", "/git", "/fs"}

// IsGlobalObservationPath reports whether path addresses fleet-wide observation
// data that a kit-scoped credential may not read. Scoped kit routes (for example
// /v2/events and authorized kit operations) are not matched.
func IsGlobalObservationPath(path string) bool {
	p := path
	if i := strings.IndexAny(p, "?#"); i >= 0 {
		p = p[:i]
	}
	for _, g := range globalObservationPaths {
		if p == g || strings.HasPrefix(p, g+"/") {
			return true
		}
	}
	for _, prefix := range globalLegacyPrefixes {
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// scopeDenied is the error Get returns for a scoped credential on a denied path.
func scopeDenied(path string) error {
	return fmt.Errorf("%w: %w", ErrScopeDenied, &APIError{
		StatusCode: http.StatusForbidden,
		Code:       "scope_denied",
		Message:    "kit-scoped credential may not read global endpoint " + path,
	})
}

// SignalStateOf classifies an observation error into an explicit model.SignalState.
// It distinguishes policy-denied, auth-failed, API-unavailable, unreachable, and
// decode failures so operators see why a signal is missing.
func SignalStateOf(err error) model.SignalState {
	if err == nil {
		return model.SignalOK
	}
	if errors.Is(err, ErrScopeDenied) {
		return model.SignalPolicyDenied
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusUnauthorized:
			return model.SignalAuthFailed
		case http.StatusForbidden:
			return model.SignalPolicyDenied
		case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
			return model.SignalUnavailable
		default:
			return model.SignalError
		}
	}
	for _, known := range []error{ErrRedirectBlocked, ErrBodyTooLarge, ErrCursorLoop, ErrInvalidConfig, ErrRemoteCompanion} {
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
	// Anything else from a Control request is a payload/schema decode failure.
	return model.SignalDecodeError
}

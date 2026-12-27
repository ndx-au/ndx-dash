package ndxip

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/directory/consensus"
)

const maxDiagnosticsBytes = 64 << 10

// SecurityProfile represents the root-signed NetworkManifest security profile policy.
type SecurityProfile string

const (
	SecurityProfileUnknown  SecurityProfile = "unknown"
	SecurityProfileStandard SecurityProfile = "STANDARD"
	SecurityProfilePQStrict SecurityProfile = "PQ_STRICT"
)

// FormatSecurityProfile converts a wire Profile enum to its display label.
func FormatSecurityProfile(p w.Profile) SecurityProfile {
	switch p {
	case w.ProfileStandard:
		return SecurityProfileStandard
	case w.ProfilePQStrict:
		return SecurityProfilePQStrict
	default:
		return SecurityProfileUnknown
	}
}

// PeerReadinessState separates signed manifest policy from unobserved peer runtime state.
type PeerReadinessState string

const (
	PeerReadinessUnknown PeerReadinessState = "unknown"
)

// DirectoryDiagnostics mirrors the 7-field JSON payload returned by ndx-ipd GET /v3/diagnostics.
type DirectoryDiagnostics struct {
	Mode             uint8  `json:"mode"`
	Generation       uint64 `json:"generation"`
	RaftID           uint64 `json:"raft_id"`
	RaftLeader       uint64 `json:"raft_leader"`
	AdminCount       int    `json:"admin_count"`
	ViewerCount      int    `json:"viewer_count"`
	CertNotAfterUnix int64  `json:"cert_not_after_unix"`
}

// DirectoryReport records one per-directory /v3/diagnostics observation.
// Reachable and Authorized are explicitly separated: HTTP 403 proves the
// endpoint responded over TLS but rejected our credential, so Authorized stays
// false and no diagnostics fields or quorum claims are populated.
type DirectoryReport struct {
	Endpoint         string        `json:"endpoint"`
	Reachable        bool          `json:"reachable"`
	Authorized       bool          `json:"authorized"`
	StatusCode       int           `json:"status_code"`
	Latency          time.Duration `json:"latency"`
	ObservedAt       time.Time     `json:"observed_at"`
	Error            string        `json:"error,omitempty"`
	Mode             uint8         `json:"mode"`
	Generation       uint64        `json:"generation"`
	RaftID           uint64        `json:"raft_id"`
	RaftLeader       uint64        `json:"raft_leader"`
	AdminCount       int           `json:"admin_count"`
	ViewerCount      int           `json:"viewer_count"`
	CertNotAfterUnix int64         `json:"cert_not_after_unix"`
}

// CollectorStatus exposes post-P13 verified stream metadata alongside per-directory
// diagnostics without altering the backward-compatible Topology() observation shape.
type CollectorStatus struct {
	Generation           uint64             `json:"generation"`
	ViewSequence         uint64             `json:"view_sequence"`
	ObservationRevision  uint64             `json:"observation_revision"`
	CheckpointID         string             `json:"checkpoint_id,omitempty"`
	CheckpointFloor      uint64             `json:"checkpoint_floor"`
	SecurityProfile      SecurityProfile    `json:"security_profile"`
	ProfileCode          w.Profile          `json:"profile_code"`
	PeerRuntimeReadiness PeerReadinessState `json:"peer_runtime_readiness"`
	ActiveStream         string             `json:"active_stream,omitempty"`
	Stale                bool               `json:"stale"`
	Failovers            uint64             `json:"failovers"`
	Directories          []DirectoryReport  `json:"directories,omitempty"`
}

func formatIDHex(id w.ID) string {
	if id == (w.ID{}) {
		return ""
	}
	return hex.EncodeToString(id[:])
}

func decodeStrictBoundedJSON(r io.Reader, limit int64, dst any) error {
	if r == nil {
		return errors.New("empty response body")
	}
	raw, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) > limit {
		return fmt.Errorf("response exceeds %d bytes", limit)
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return errors.New("trailing data in JSON response")
	}
	return nil
}

// DecodeDirectoryDiagnostics strictly decodes a bounded ndx-ipd /v3/diagnostics payload.
func DecodeDirectoryDiagnostics(r io.Reader) (DirectoryDiagnostics, error) {
	var d DirectoryDiagnostics
	if err := decodeStrictBoundedJSON(r, maxDiagnosticsBytes, &d); err != nil {
		return DirectoryDiagnostics{}, err
	}
	return d, nil
}

func normalizeDirectoryDiagnosticsURL(endpoint string) (host, target string, err error) {
	u, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" {
		return "", "", errors.New("invalid directory endpoint")
	}
	switch u.Path {
	case "", "/", "/v3/stream", "/v3/diagnostics":
	default:
		return "", "", errors.New("unsupported directory path")
	}
	return u.Host, "https://" + u.Host + "/v3/diagnostics", nil
}

// ProbeDirectory queries one ndx-ipd /v3/diagnostics endpoint and records
// reachability separately from credential authorization (200 vs 403).
func ProbeDirectory(ctx context.Context, client *http.Client, endpoint string) DirectoryReport {
	start := time.Now()
	report := DirectoryReport{
		Endpoint:   endpoint,
		ObservedAt: start,
	}
	host, target, err := normalizeDirectoryDiagnosticsURL(endpoint)
	if err != nil {
		report.Error = err.Error()
		return report
	}
	report.Endpoint = host
	if client == nil {
		report.Error = "missing HTTP client"
		return report
	}

	probeClient := *client
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	probeCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		probeCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}

	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, target, nil)
	if err != nil {
		report.Latency = time.Since(start)
		report.Error = err.Error()
		return report
	}
	resp, err := probeClient.Do(req)
	report.Latency = time.Since(start)
	report.ObservedAt = time.Now()
	if err != nil {
		report.Error = err.Error()
		return report
	}
	defer resp.Body.Close()

	report.Reachable = true
	report.StatusCode = resp.StatusCode

	if resp.TLS == nil || consensus.Hybrid(*resp.TLS) != nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		report.Error = "authenticated hybrid HTTP/2 required"
		return report
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		report.Error = fmt.Sprintf("directory authorization rejected (HTTP %d)", resp.StatusCode)
		return report
	}
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDiagnosticsBytes))
		report.Error = fmt.Sprintf("directory diagnostics HTTP %d", resp.StatusCode)
		return report
	}

	d, err := DecodeDirectoryDiagnostics(resp.Body)
	if err != nil {
		report.Error = "invalid directory diagnostics: " + err.Error()
		return report
	}
	report.Authorized = true
	report.Mode = d.Mode
	report.Generation = d.Generation
	report.RaftID = d.RaftID
	report.RaftLeader = d.RaftLeader
	report.AdminCount = d.AdminCount
	report.ViewerCount = d.ViewerCount
	report.CertNotAfterUnix = d.CertNotAfterUnix
	return report
}

// Package admin implements the isolated high-assurance ndx-ip admin publication boundary.
package admin

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/auth"
	"github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/privatefile"
)

// Role distinguishes read-only observer credentials from isolated admin credentials.
type Role string

const (
	RoleObserver Role = "observer"
	RoleAdmin    Role = "admin"
)

const (
	HeaderAdminSPKI      = "X-NDX-Admin-SPKI"
	HeaderAdminSignature = "X-NDX-Admin-Signature"
)

var (
	ErrObserverCredential     = errors.New("observer credential cannot perform admin operations")
	ErrSharedSPKI             = errors.New("admin credential must not share SPKI with observer")
	ErrDemoForbidden          = errors.New("admin operations are forbidden in demo mode")
	ErrInvalidCredential      = errors.New("invalid admin credential")
	ErrInsecureEndpoint       = errors.New("admin endpoint must use HTTPS or loopback HTTP")
	ErrNonMonotonicGeneration = errors.New("generation must increase strictly monotonically")
	ErrUnconfirmed            = errors.New("revocation requires explicit confirmation digest")
	ErrNonMonotonicRollback   = errors.New("rollback generation must be strictly greater than current generation")
	ErrTombstoneDropped       = errors.New("rollback must preserve all existing revocation tombstones")
	ErrInvalidEnvelope        = errors.New("pre-authorized record envelope is incomplete")
)

// AdminCredential holds an isolated Ed25519 credential bound to a role and SPKI digest.
type AdminCredential struct {
	ID         string             `json:"id"`
	Role       Role               `json:"role"`
	Provenance model.Provenance   `json:"provenance"`
	SPKIDigest string             `json:"spki_digest"`
	PrivateKey ed25519.PrivateKey `json:"private_key"`
}

// SPKIDigest computes the SHA-256 hex digest of the RFC 8410 SubjectPublicKeyInfo for pub.
func SPKIDigest(pub ed25519.PublicKey) (string, error) {
	if len(pub) != ed25519.PublicKeySize {
		return "", ErrInvalidCredential
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:]), nil
}

// NewAdminCredential creates an AdminCredential with derived SPKI digest.
func NewAdminCredential(id string, role Role, prov model.Provenance, priv ed25519.PrivateKey) (AdminCredential, error) {
	if id == "" || len(priv) != ed25519.PrivateKeySize {
		return AdminCredential{}, ErrInvalidCredential
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return AdminCredential{}, ErrInvalidCredential
	}
	digest, err := SPKIDigest(pub)
	if err != nil {
		return AdminCredential{}, err
	}
	return AdminCredential{
		ID:         id,
		Role:       role,
		Provenance: prov,
		SPKIDigest: digest,
		PrivateKey: priv,
	}, nil
}

// SaveCredential persists an admin credential in an isolated 0700/0600 privatefile location.
func SaveCredential(path string, cred AdminCredential) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return os.ErrInvalid
	}
	if len(cred.PrivateKey) != ed25519.PrivateKeySize {
		return ErrInvalidCredential
	}
	pub, ok := cred.PrivateKey.Public().(ed25519.PublicKey)
	if !ok {
		return ErrInvalidCredential
	}
	derived, err := SPKIDigest(pub)
	if err != nil {
		return err
	}
	if cred.SPKIDigest == "" {
		cred.SPKIDigest = derived
	} else if !strings.EqualFold(cred.SPKIDigest, derived) {
		return ErrInvalidCredential
	}
	d, err := privatefile.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	data, err := json.Marshal(cred)
	if err != nil {
		return err
	}
	return d.Write(filepath.Base(path), data)
}

// LoadCredential reads and validates a credential from an isolated 0700/0600 privatefile location.
func LoadCredential(path string) (AdminCredential, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return AdminCredential{}, os.ErrInvalid
	}
	d, err := privatefile.Open(filepath.Dir(path))
	if err != nil {
		return AdminCredential{}, err
	}
	defer d.Close()
	data, err := d.Read(filepath.Base(path))
	if err != nil {
		return AdminCredential{}, err
	}
	var cred AdminCredential
	if err := json.Unmarshal(data, &cred); err != nil {
		return AdminCredential{}, err
	}
	if len(cred.PrivateKey) != ed25519.PrivateKeySize {
		return AdminCredential{}, ErrInvalidCredential
	}
	pub, ok := cred.PrivateKey.Public().(ed25519.PublicKey)
	if !ok {
		return AdminCredential{}, ErrInvalidCredential
	}
	derived, err := SPKIDigest(pub)
	if err != nil {
		return AdminCredential{}, err
	}
	if cred.SPKIDigest == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(cred.SPKIDigest)), []byte(derived)) != 1 {
		return AdminCredential{}, ErrInvalidCredential
	}
	cred.SPKIDigest = derived
	return cred, nil
}

// RequireAdmin enforces the isolated admin credential and SPKI boundary.
func RequireAdmin(cred AdminCredential, observerSPKI string) error {
	if cred.Provenance.SourceKind == model.SourceDemo {
		return ErrDemoForbidden
	}
	if cred.Role == RoleObserver {
		return ErrObserverCredential
	}
	if cred.Role != RoleAdmin {
		return ErrInvalidCredential
	}
	if len(cred.PrivateKey) != ed25519.PrivateKeySize {
		return ErrInvalidCredential
	}
	pub, ok := cred.PrivateKey.Public().(ed25519.PublicKey)
	if !ok {
		return ErrInvalidCredential
	}
	derived, err := SPKIDigest(pub)
	if err != nil {
		return err
	}
	if cred.SPKIDigest == "" || subtle.ConstantTimeCompare([]byte(strings.ToLower(cred.SPKIDigest)), []byte(derived)) != 1 {
		return ErrInvalidCredential
	}
	obs := strings.ToLower(strings.TrimSpace(observerSPKI))
	if obs == "" {
		return ErrSharedSPKI
	}
	if subtle.ConstantTimeCompare([]byte(derived), []byte(obs)) == 1 {
		return ErrSharedSPKI
	}
	return nil
}

// RecordEnvelope represents a pre-authorized signed record ready for admin publication.
type RecordEnvelope struct {
	NetworkID      string `json:"network_id"`
	Generation     uint64 `json:"generation"`
	PrevGeneration uint64 `json:"prev_generation"`
	Payload        []byte `json:"payload"`
	PreAuthSig     []byte `json:"pre_auth_sig"`
}

// PublishRequest describes a pre-authorized record publication call.
type PublishRequest struct {
	Endpoint          string         `json:"endpoint"`
	Envelope          RecordEnvelope `json:"envelope"`
	CurrentGeneration uint64         `json:"current_generation"`
	Now               time.Time      `json:"now"`
}

// Tombstone records a permanent revocation entry that must never be dropped on rollback.
type Tombstone struct {
	TombstoneID string    `json:"tombstone_id"`
	Generation  uint64    `json:"generation"`
	TargetID    string    `json:"target_id"`
	RevokedAt   time.Time `json:"revoked_at"`
}

// RevokeRequest describes an explicitly confirmed revocation operation.
type RevokeRequest struct {
	Endpoint          string    `json:"endpoint"`
	TargetID          string    `json:"target_id"`
	CurrentGeneration uint64    `json:"current_generation"`
	ConfirmDigest     string    `json:"confirm_digest"`
	Reason            string    `json:"reason,omitempty"`
	Now               time.Time `json:"now"`
}

// ClusterState captures generation and permanent tombstones for forward-only rollback verification.
type ClusterState struct {
	Generation uint64      `json:"generation"`
	Tombstones []Tombstone `json:"tombstones"`
}

// RollbackRequest describes a forward-only rollback preserving all existing tombstones.
type RollbackRequest struct {
	Endpoint      string       `json:"endpoint"`
	CurrentState  ClusterState `json:"current_state"`
	RollbackState ClusterState `json:"rollback_state"`
	TargetGen     uint64       `json:"target_generation"`
	NewGeneration uint64       `json:"new_generation"`
	Reason        string       `json:"reason,omitempty"`
	Now           time.Time    `json:"now"`
}

// AdminResponse is returned by directory /v3/admin/* endpoints.
type AdminResponse struct {
	OK         bool       `json:"ok"`
	Action     string     `json:"action"`
	Generation uint64     `json:"generation"`
	Digest     string     `json:"digest,omitempty"`
	Tombstone  *Tombstone `json:"tombstone,omitempty"`
}

// SignedAdminRequest is the JSON wire body signed with the distinct Admin Ed25519 key.
type SignedAdminRequest struct {
	Action    string          `json:"action"`
	AdminSPKI string          `json:"admin_spki"`
	Timestamp time.Time       `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

// RevokeConfirmDigest computes the deterministic confirmation digest for revoking targetID at generation.
func RevokeConfirmDigest(targetID string, generation uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("ndx-admin-revoke:%s:%d", targetID, generation)))
	return hex.EncodeToString(sum[:])
}

// VerifyAdminRequest verifies the Ed25519 signature header over the raw request body.
func VerifyAdminRequest(pub ed25519.PublicKey, body []byte, sigHeader string) bool {
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(sigHeader))
	if err != nil {
		return false
	}
	return auth.Verify(pub, body, sig)
}

func validateEndpoint(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return nil, ErrInsecureEndpoint
	}
	switch u.Scheme {
	case "https":
		return u, nil
	case "http":
		host := u.Hostname()
		if strings.EqualFold(host, "localhost") {
			return u, nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return u, nil
		}
		return nil, ErrInsecureEndpoint
	default:
		return nil, ErrInsecureEndpoint
	}
}

// Client executes high-assurance admin operations against a directory endpoint.
type Client struct {
	HTTP *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Client) postSigned(ctx context.Context, base *url.URL, path, action string, cred AdminCredential, now time.Time, payload any) (AdminResponse, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	rawPayload, err := json.Marshal(payload)
	if err != nil {
		return AdminResponse{}, err
	}
	reqBody, err := json.Marshal(SignedAdminRequest{
		Action:    action,
		AdminSPKI: strings.ToLower(cred.SPKIDigest),
		Timestamp: now.UTC(),
		Payload:   rawPayload,
	})
	if err != nil {
		return AdminResponse{}, err
	}
	sig, err := auth.Sign(cred.PrivateKey, reqBody)
	if err != nil {
		return AdminResponse{}, err
	}
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + path
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(reqBody))
	if err != nil {
		return AdminResponse{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set(HeaderAdminSPKI, strings.ToLower(cred.SPKIDigest))
	httpReq.Header.Set(HeaderAdminSignature, base64.StdEncoding.EncodeToString(sig))

	resp, err := c.httpClient().Do(httpReq)
	if err != nil {
		return AdminResponse{}, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return AdminResponse{}, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return AdminResponse{}, fmt.Errorf("admin %s failed (%d): %s", action, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var out AdminResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return AdminResponse{}, err
	}
	return out, nil
}

// Publish submits a pre-authorized signed record envelope to /v3/admin/publish.
func (c *Client) Publish(ctx context.Context, cred AdminCredential, observerSPKI string, req PublishRequest) (AdminResponse, error) {
	if err := RequireAdmin(cred, observerSPKI); err != nil {
		return AdminResponse{}, err
	}
	base, err := validateEndpoint(req.Endpoint)
	if err != nil {
		return AdminResponse{}, err
	}
	if req.Envelope.NetworkID == "" || len(req.Envelope.Payload) == 0 || len(req.Envelope.PreAuthSig) == 0 {
		return AdminResponse{}, ErrInvalidEnvelope
	}
	if req.Envelope.Generation <= req.CurrentGeneration || req.Envelope.Generation <= req.Envelope.PrevGeneration {
		return AdminResponse{}, ErrNonMonotonicGeneration
	}
	return c.postSigned(ctx, base, "/v3/admin/publish", "publish", cred, req.Now, struct {
		Envelope          RecordEnvelope `json:"envelope"`
		CurrentGeneration uint64         `json:"current_generation"`
	}{
		Envelope:          req.Envelope,
		CurrentGeneration: req.CurrentGeneration,
	})
}

// Revoke requires an explicit confirmation digest, records a permanent tombstone, and submits to /v3/admin/revoke.
func (c *Client) Revoke(ctx context.Context, cred AdminCredential, observerSPKI string, req RevokeRequest) (AdminResponse, error) {
	if err := RequireAdmin(cred, observerSPKI); err != nil {
		return AdminResponse{}, err
	}
	base, err := validateEndpoint(req.Endpoint)
	if err != nil {
		return AdminResponse{}, err
	}
	if req.TargetID == "" || req.CurrentGeneration == 0 {
		return AdminResponse{}, ErrUnconfirmed
	}
	expected := RevokeConfirmDigest(req.TargetID, req.CurrentGeneration)
	got := strings.ToLower(strings.TrimSpace(req.ConfirmDigest))
	if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(expected)) != 1 {
		return AdminResponse{}, ErrUnconfirmed
	}
	now := req.Now
	if now.IsZero() {
		now = time.Now().UTC()
	}
	newGen := req.CurrentGeneration + 1
	tombSum := sha256.Sum256([]byte(fmt.Sprintf("tombstone:%s:%d", req.TargetID, newGen)))
	tombstone := Tombstone{
		TombstoneID: "tomb-" + hex.EncodeToString(tombSum[:8]),
		Generation:  newGen,
		TargetID:    req.TargetID,
		RevokedAt:   now.UTC(),
	}
	res, err := c.postSigned(ctx, base, "/v3/admin/revoke", "revoke", cred, now, struct {
		TargetID          string    `json:"target_id"`
		CurrentGeneration uint64    `json:"current_generation"`
		ConfirmDigest     string    `json:"confirm_digest"`
		Reason            string    `json:"reason,omitempty"`
		Tombstone         Tombstone `json:"tombstone"`
	}{
		TargetID:          req.TargetID,
		CurrentGeneration: req.CurrentGeneration,
		ConfirmDigest:     expected,
		Reason:            req.Reason,
		Tombstone:         tombstone,
	})
	if err != nil {
		return AdminResponse{}, err
	}
	if res.Tombstone == nil {
		res.Tombstone = &tombstone
	}
	return res, nil
}

// Rollback enforces forward-only monotonic generation and strict tombstone preservation before POSTing to /v3/admin/rollback.
func (c *Client) Rollback(ctx context.Context, cred AdminCredential, observerSPKI string, req RollbackRequest) (AdminResponse, error) {
	if err := RequireAdmin(cred, observerSPKI); err != nil {
		return AdminResponse{}, err
	}
	base, err := validateEndpoint(req.Endpoint)
	if err != nil {
		return AdminResponse{}, err
	}
	newGen := req.NewGeneration
	if newGen == 0 {
		newGen = req.RollbackState.Generation
	}
	if newGen <= req.CurrentState.Generation {
		return AdminResponse{}, ErrNonMonotonicRollback
	}
	if req.RollbackState.Generation != 0 && req.RollbackState.Generation != newGen {
		if req.RollbackState.Generation <= req.CurrentState.Generation {
			return AdminResponse{}, ErrNonMonotonicRollback
		}
	}
	preservedByID := make(map[string]Tombstone, len(req.RollbackState.Tombstones))
	preservedByTarget := make(map[string]bool, len(req.RollbackState.Tombstones))
	for _, t := range req.RollbackState.Tombstones {
		preservedByID[t.TombstoneID] = t
		if t.TargetID != "" {
			preservedByTarget[t.TargetID] = true
		}
	}
	for _, existing := range req.CurrentState.Tombstones {
		got, ok := preservedByID[existing.TombstoneID]
		if !ok || got.TargetID != existing.TargetID || !preservedByTarget[existing.TargetID] {
			return AdminResponse{}, ErrTombstoneDropped
		}
	}
	req.RollbackState.Generation = newGen
	return c.postSigned(ctx, base, "/v3/admin/rollback", "rollback", cred, req.Now, struct {
		TargetGeneration uint64       `json:"target_generation"`
		NewGeneration    uint64       `json:"new_generation"`
		CurrentState     ClusterState `json:"current_state"`
		RollbackState    ClusterState `json:"rollback_state"`
		Reason           string       `json:"reason,omitempty"`
	}{
		TargetGeneration: req.TargetGen,
		NewGeneration:    newGen,
		CurrentState:     req.CurrentState,
		RollbackState:    req.RollbackState,
		Reason:           req.Reason,
	})
}

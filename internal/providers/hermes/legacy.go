package hermes

import (
	"errors"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

// AuthorityLegacyHermes labels approval items sourced from the explicitly opted-in
// legacy Hermes /v1/approvals service rather than Sentinel-native P23 operator review.
const AuthorityLegacyHermes = "Hermes (Legacy Opt-In)"

// ErrLegacyDisabled is returned whenever the legacy Hermes review adapter is invoked
// without explicit opt-in, preventing silent substitution for Sentinel-native review.
var ErrLegacyDisabled = errors.New("hermes legacy review adapter disabled: explicit opt-in required")

// LegacyAdapter gates legacy Hermes /v1/approvals access behind an explicit OptIn flag
// so legacy review workflows never silently substitute for Sentinel Companion P23 review.
type LegacyAdapter struct {
	client   *Client
	OptIn    bool
	TargetID string
}

// NewLegacyAdapter wraps an optional Hermes *Client with an explicit opt-in gate.
func NewLegacyAdapter(client *Client, optIn bool) *LegacyAdapter {
	targetID := ""
	if client != nil {
		targetID = client.Source().InstanceID
	}
	return &LegacyAdapter{
		client:   client,
		OptIn:    optIn,
		TargetID: targetID,
	}
}

// Enabled reports whether legacy Hermes review is explicitly opted in and configured.
func (a *LegacyAdapter) Enabled() bool {
	return a != nil && a.OptIn && a.client != nil
}

// Source returns the wrapped client provenance, or a zero Provenance when unavailable.
func (a *LegacyAdapter) Source() m.Provenance {
	if a == nil || a.client == nil {
		return m.Provenance{}
	}
	return a.client.Source()
}

// Client returns the underlying Hermes client only when explicitly opted in.
func (a *LegacyAdapter) Client() (*Client, error) {
	if a == nil || !a.OptIn {
		return nil, ErrLegacyDisabled
	}
	if a.client == nil {
		return nil, invalid
	}
	return a.client, nil
}

// List fetches legacy Hermes /v1/approvals requests only when OptIn is true.
func (a *LegacyAdapter) List() ([]m.ApprovalRequest, error) {
	c, err := a.Client()
	if err != nil {
		return nil, err
	}
	return c.List()
}

// ListProposalItems converts legacy Hermes approval requests into clearly marked
// model.ProposalItem entries (LegacyHermes: true) only when OptIn is true.
func (a *LegacyAdapter) ListProposalItems() ([]m.ProposalItem, error) {
	rows, err := a.List()
	if err != nil {
		return nil, err
	}
	out := make([]m.ProposalItem, 0, len(rows))
	for _, r := range rows {
		targetID := a.TargetID
		if targetID == "" {
			targetID = r.Target
		}
		status := "decided"
		if r.Pending {
			status = "pending_review"
		}
		var effects []m.ProposalEffect
		if r.AllowedOrigin != "" {
			effects = append(effects, m.ProposalEffect{Kind: "outbound.origins", Value: r.AllowedOrigin})
		}
		if r.SecretRef != "" {
			effects = append(effects, m.ProposalEffect{Kind: "sn.secret.ref", Value: r.SecretRef})
		}
		out = append(out, m.ProposalItem{
			ProposalID:   r.ID,
			TargetID:     targetID,
			Principal:    r.Requester,
			Operation:    r.Operation,
			Kit:          r.KitRevision,
			Consequence:  string(r.Class),
			IntentDigest: r.IntentDigest,
			Effects:      effects,
			Status:       status,
			ExpiresAt:    r.Expires.UTC(),
			Authority:    AuthorityLegacyHermes,
			LegacyHermes: true,
		})
	}
	return out, nil
}

// Request returns the next pending legacy approval observation when opted in,
// or a non-fresh empty observation when disabled.
func (a *LegacyAdapter) Request() m.Observation[m.ApprovalRequest] {
	if !a.Enabled() {
		return m.Observe(a.Source(), time.Now(), m.ApprovalRequest{})
	}
	return a.client.Request()
}

// Decide submits a legacy Hermes approval vote only when OptIn is true.
func (a *LegacyAdapter) Decide(d m.ApprovalDecision) (m.Observation[m.ApprovalDecision], error) {
	c, err := a.Client()
	if err != nil {
		return m.Observe(a.Source(), time.Now(), m.ApprovalDecision{}), err
	}
	return c.Decide(d)
}

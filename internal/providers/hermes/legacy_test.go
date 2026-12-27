package hermes

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
)

func TestLegacyAdapterDisabledByDefaultAndExplicitOptIn(t *testing.T) {
	p := m.Provenance{SourceKind: m.SourceLive, ProfileID: "legacy-prof", InstanceID: "companion-1", Generation: 1}
	req := m.ApprovalRequest{
		ID:            "req-1",
		Nonce:         "nonce-1",
		ProfileID:     p.ProfileID,
		Provenance:    p,
		Class:         m.C3,
		Issuer:        "Hermes",
		Requester:     "Sales assistant",
		Target:        "CRM Companion",
		Operation:     "Update customer email",
		AllowedOrigin: "https://crm.example.invalid",
		KitRevision:   "crm-sync@3",
		SecretRef:     "sn.secret.ref:crm",
		Pending:       true,
		Expires:       time.Now().UTC().Add(time.Hour),
	}
	req.IntentDigest = req.Digest()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/approvals":
			_ = json.NewEncoder(w).Encode([]m.ApprovalRequest{req})
		case "POST /v1/approvals/req-1/decide":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"RequestID":  "req-1",
				"Decision":   "approved",
				"Dispatched": false,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	client, err := New(Config{
		URL:        srv.URL,
		Bearer:     "legacy-token",
		ProfileID:  p.ProfileID,
		InstanceID: p.InstanceID,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Disabled by default (OptIn: false) MUST refuse all calls without hitting Hermes.
	disabled := NewLegacyAdapter(client, false)
	if disabled.Enabled() {
		t.Fatal("expected disabled legacy adapter to report Enabled()==false")
	}
	if _, err := disabled.Client(); !errors.Is(err, ErrLegacyDisabled) {
		t.Fatalf("Client() = %v, want ErrLegacyDisabled", err)
	}
	if _, err := disabled.List(); !errors.Is(err, ErrLegacyDisabled) {
		t.Fatalf("List() = %v, want ErrLegacyDisabled", err)
	}
	if _, err := disabled.ListProposalItems(); !errors.Is(err, ErrLegacyDisabled) {
		t.Fatalf("ListProposalItems() = %v, want ErrLegacyDisabled", err)
	}
	if _, err := disabled.Decide(req.Vote(true)); !errors.Is(err, ErrLegacyDisabled) {
		t.Fatalf("Decide() = %v, want ErrLegacyDisabled", err)
	}
	if obs := disabled.Request(); obs.Freshness == m.Fresh || obs.Value.ID != "" {
		t.Fatalf("expected non-fresh empty Request when disabled, got %+v", obs)
	}
	if hits.Load() != 0 {
		t.Fatalf("disabled LegacyAdapter contacted Hermes %d times (want 0)", hits.Load())
	}

	// Explicit opt-in (OptIn: true) forwards cleanly and marks items as LegacyHermes.
	enabled := NewLegacyAdapter(client, true)
	if !enabled.Enabled() {
		t.Fatal("expected opted-in legacy adapter to report Enabled()==true")
	}
	items, err := enabled.ListProposalItems()
	if err != nil {
		t.Fatalf("ListProposalItems(opt-in): %v", err)
	}
	if len(items) != 1 || !items[0].LegacyHermes || items[0].Authority != AuthorityLegacyHermes {
		t.Fatalf("unexpected legacy proposal items: %+v", items)
	}
	dec, err := enabled.Decide(req.Vote(true))
	if err != nil || dec.Value.Dispatched || !dec.Value.Approve {
		t.Fatalf("Decide(opt-in): %+v err=%v", dec, err)
	}
}

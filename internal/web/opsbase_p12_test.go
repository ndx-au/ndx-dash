package web

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
)

func setupOpsBaseRepoForWebTest(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	kitDir := filepath.Join(repo, "acme.crm_sync")
	if err := os.MkdirAll(filepath.Join(kitDir, "fl"), 0755); err != nil {
		t.Fatalf("mkdir fl: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(kitDir, "test"), 0755); err != nil {
		t.Fatalf("mkdir test: %v", err)
	}
	kitYAML := `
id: acme.crm_sync
name: CRM Sync
revision: rev-2
tested_revision: rev-2
validation_status: pass
test_status: pass
publisher_id: ops-team
scheduled_demand: true
shared_demand: true
origins:
  - https://api.crm.example.com
secret_refs:
  - crm.api_token
`
	if err := os.WriteFile(filepath.Join(kitDir, "kit.yaml"), []byte(kitYAML), 0644); err != nil {
		t.Fatalf("write kit.yaml: %v", err)
	}
	if err := os.WriteFile(filepath.Join(kitDir, "fl", "sync.lua"), []byte("-- flow\n"), 0644); err != nil {
		t.Fatalf("write flow: %v", err)
	}
	if err := os.WriteFile(filepath.Join(kitDir, "test", "sync_test.lua"), []byte("-- test\n"), 0644); err != nil {
		t.Fatalf("write test: %v", err)
	}
	return repo
}

func TestOpsBaseBackend_ListFlagPreflightAndPublishLifecycle(t *testing.T) {
	repo := setupOpsBaseRepoForWebTest(t)
	privDir := filepath.Join(t.TempDir(), "priv")
	store := opsbase.NewNominationStore(privDir)
	now := time.Date(2026, 12, 27, 10, 30, 0, 0, time.UTC)

	allowGrant := true
	backend := &OpsBaseBackend{
		Store:   store,
		RepoDir: repo,
		Demo:    false,
		GetPulses: func(context.Context) ([]m.KitPulse, error) {
			return []m.KitPulse{
				{
					Schema:           "ndx.kit-pulse.v1",
					PublisherID:      "workstation-bob",
					KitID:            "bob.crm-sync",
					Sequence:         2,
					ObservedAt:       now,
					Name:             "CRM Sync",
					Revision:         "bob-rev-1",
					TestedRevision:   "bob-rev-1",
					UsageKnown:       true,
					Runs:             15,
					Successful:       15,
					ActiveDays:       6,
					ValidationStatus: "pass",
					TestStatus:       "pass",
					OriginCount:      1,
					SecretRefCount:   1,
					ScheduledDemand:  true,
				},
			}, nil
		},
		GetDeployed: func(context.Context) ([]opsbase.DeployedKitRef, error) {
			return []opsbase.DeployedKitRef{
				{
					TargetID:         "srv-fin-1",
					TargetName:       "Finance Server",
					KitID:            "finance.invoice_sync",
					DisplayName:      "Invoice Sync",
					Revision:         "inv-4",
					TestedRevision:   "inv-4",
					ValidationStatus: "pass",
					TestStatus:       "pass",
				},
			}, nil
		},
		GetFleet: func(context.Context) ([]m.SentinelInstance, error) {
			return []m.SentinelInstance{
				{
					TargetID:        "ops-server-eu",
					Name:            "Operations EU",
					Edition:         "server",
					Healthy:         true,
					Ready:           true,
					LedgerAvailable: true,
					Capabilities: map[string]bool{
						"triggers.dynamic":          true,
						"outbound.http":             true,
						"outbound.secrets":          true,
						"execution.history.durable": true,
					},
				},
			}, nil
		},
		WhyEval: func(from, to, service string) m.AdmissionExplain {
			return m.Evidence{
				Peer:       true,
				DNS:        true,
				Grant:      allowGrant,
				Capability: true,
				Authorized: allowGrant,
				Freshness:  m.Fresh,
			}.Explain()
		},
	}

	// 1. GET /api/opsbase correlates Stage 1, Stage 2, and Stage 3 kits with honest provenance.
	rec := httptest.NewRecorder()
	backend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodGet, "/api/opsbase", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/opsbase status = %d: %s", rec.Code, rec.Body.String())
	}
	var listResp OpsBaseV2Response
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("decode list response: %v", err)
	}
	if !listResp.Configured || !listResp.RepoConfigured || len(listResp.Kits) != 3 {
		t.Fatalf("unexpected list response: %+v", listResp)
	}
	if listResp.Provenance.Stage2 != opsbase.SourceLabelGitReviewed || listResp.Provenance.Stage3 != opsbase.SourceLabelLiveServer {
		t.Fatalf("unexpected provenance labels: %+v", listResp.Provenance)
	}

	// 2. POST /api/opsbase/preflight passes when grant is active, blocks when grant is missing.
	pfBody := `{"kit_id":"acme.crm_sync","destination_target_id":"ops-server-eu"}`
	rec = httptest.NewRecorder()
	backend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/preflight", strings.NewReader(pfBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/opsbase/preflight status = %d: %s", rec.Code, rec.Body.String())
	}
	var pfResp OpsBasePreflightResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pfResp); err != nil {
		t.Fatalf("decode preflight response: %v", err)
	}
	if !pfResp.ReadOnly || !pfResp.Preflight.Ready {
		t.Fatalf("expected ready read-only preflight, got %+v", pfResp)
	}

	allowGrant = false
	rec = httptest.NewRecorder()
	backend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/preflight", strings.NewReader(pfBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/opsbase/preflight (denied grant) status = %d: %s", rec.Code, rec.Body.String())
	}
	pfResp = OpsBasePreflightResponse{}
	if err := json.Unmarshal(rec.Body.Bytes(), &pfResp); err != nil {
		t.Fatalf("decode denied preflight response: %v", err)
	}
	if pfResp.Preflight.Ready {
		t.Fatalf("expected Ready=false when NDX-IP grant is missing")
	}

	// 3. POST /api/opsbase/flag saves LOCAL DRAFT only (DraftOnly=true; Git repo untouched).
	flagBody := `{"id":"MC-2026-0100","kit_id":"acme.crm_sync","destination_target":"ops-server-eu","reason":"Promote CRM Sync to Operations EU"}`
	rec = httptest.NewRecorder()
	backend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/flag", strings.NewReader(flagBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/opsbase/flag status = %d: %s", rec.Code, rec.Body.String())
	}
	var flagResp OpsBaseFlagResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &flagResp); err != nil {
		t.Fatalf("decode flag response: %v", err)
	}
	if !flagResp.DraftOnly || !flagResp.Candidate.DraftOnly || flagResp.Candidate.State != m.MigrationDraft {
		t.Fatalf("expected DraftOnly=true local draft, got %+v", flagResp)
	}
	if _, err := os.Stat(filepath.Join(repo, ".ops-base", "nominations", "MC-2026-0100.json")); !os.IsNotExist(err) {
		t.Fatalf("flag must NEVER silently write into Git repo")
	}

	// 4. POST /api/opsbase/publish explicitly writes .ops-base/nominations/MC-2026-0100.json.
	pubBody := `{"candidate_id":"MC-2026-0100"}`
	rec = httptest.NewRecorder()
	backend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/publish", strings.NewReader(pubBody)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /api/opsbase/publish status = %d: %s", rec.Code, rec.Body.String())
	}
	var pubResp OpsBasePublishResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &pubResp); err != nil {
		t.Fatalf("decode publish response: %v", err)
	}
	if pubResp.DraftOnly || pubResp.RepoPath != ".ops-base/nominations/MC-2026-0100.json" || pubResp.Candidate.State != m.MigrationNominated {
		t.Fatalf("unexpected publish response: %+v", pubResp)
	}
	if _, err := os.Stat(filepath.Join(repo, pubResp.RepoPath)); err != nil {
		t.Fatalf("expected published nomination file in Git repo: %v", err)
	}
}

func TestOpsBaseBackend_PublishGuardsDemoUnconfiguredAndStaleRevision(t *testing.T) {
	privDir := filepath.Join(t.TempDir(), "priv")
	store := opsbase.NewNominationStore(privDir)
	_, err := store.Flag(opsbase.FlagRequest{
		ID:          "MC-2026-0200",
		PublisherID: "ops-team",
		KitID:       "acme.crm_sync",
		Revision:    "rev-1",
		Reason:      "Ready for graduation",
	})
	if err != nil {
		t.Fatalf("flag draft: %v", err)
	}

	body := []byte(`{"candidate_id":"MC-2026-0200"}`)

	// 1. Demo Mode -> 403 Forbidden.
	demoBackend := &OpsBaseBackend{Store: store, RepoDir: t.TempDir(), Demo: true}
	rec := httptest.NewRecorder()
	demoBackend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/publish", bytes.NewReader(body)))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 in Demo Mode, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 2. Unconfigured RepoDir -> 409 Conflict.
	noRepoBackend := &OpsBaseBackend{Store: store, RepoDir: "", Demo: false}
	rec = httptest.NewRecorder()
	noRepoBackend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/publish", bytes.NewReader(body)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when RepoDir unconfigured, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 3. Stale revision (kit is now at rev-2 while draft was bound to rev-1) -> 409 Conflict.
	repo := setupOpsBaseRepoForWebTest(t) // kit is at rev-2
	staleBackend := &OpsBaseBackend{Store: store, RepoDir: repo, Demo: false}
	rec = httptest.NewRecorder()
	staleBackend.HandleOpsBaseAPI(rec, httptest.NewRequest(http.MethodPost, "/api/opsbase/publish", bytes.NewReader(body)))
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when kit revision changed since draft, got %d (%s)", rec.Code, rec.Body.String())
	}
}

package contracts_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/mesh"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/operator"
	"github.com/ndx-au/ndx-dash/internal/pulse"
)

func loadFixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	p := filepath.Join(append([]string{"testdata"}, parts...)...)
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read fixture %s: %v", p, err)
	}
	return b
}

func TestProducerFixturePacksDecodeCleanly(t *testing.T) {
	t.Run("ndxip/842faee", func(t *testing.T) {
		dirDiag, err := ndxip.DecodeDirectoryDiagnostics(bytes.NewReader(loadFixture(t, "ndxip", "842faee", "directory-diagnostics.json")))
		if err != nil {
			t.Fatalf("DecodeDirectoryDiagnostics: %v", err)
		}
		if dirDiag.Generation == 0 || dirDiag.RaftID == 0 || dirDiag.CertNotAfterUnix <= 0 {
			t.Fatalf("unexpected directory diagnostics: %+v", dirDiag)
		}

		relayDiag, err := ndxip.DecodeRelayDiagnostics(bytes.NewReader(loadFixture(t, "ndxip", "842faee", "relay-diagnostics.json")))
		if err != nil {
			t.Fatalf("DecodeRelayDiagnostics: %v", err)
		}
		if relayDiag.TrustRevision == 0 || relayDiag.CertNotAfterUnix <= 0 {
			t.Fatalf("unexpected relay diagnostics: %+v", relayDiag)
		}

		for _, tc := range []struct {
			file  string
			allow map[string]ndxip.MetricKind
		}{
			{"directory-metrics.prom", ndxip.DirectoryMetricsAllowlist()},
			{"relay-metrics.prom", ndxip.RelayMetricsAllowlist()},
			{"node-metrics.prom", ndxip.NodeMetricsAllowlist()},
		} {
			snap, err := ndxip.ParseMetrics(bytes.NewReader(loadFixture(t, "ndxip", "842faee", tc.file)), tc.allow, 1<<20)
			if err != nil {
				t.Fatalf("ParseMetrics(%s): %v", tc.file, err)
			}
			if len(snap.Samples) == 0 {
				t.Fatalf("ParseMetrics(%s): expected non-empty samples", tc.file)
			}
		}
	})

	t.Run("sentinel/7dfb59f", func(t *testing.T) {
		for _, edition := range []string{"companion", "server"} {
			idDoc, err := control.DecodeIdentity(loadFixture(t, "sentinel", "7dfb59f", edition+"-identity.json"))
			if err != nil {
				t.Fatalf("DecodeIdentity(%s): %v", edition, err)
			}
			if idDoc.Edition != edition || idDoc.Principal == "" {
				t.Fatalf("unexpected %s identity: %+v", edition, idDoc)
			}

			capDoc, err := control.DecodeCapabilities(loadFixture(t, "sentinel", "7dfb59f", edition+"-capabilities.json"))
			if err != nil {
				t.Fatalf("DecodeCapabilities(%s): %v", edition, err)
			}
			if capDoc.Edition != edition || capDoc.APIVersion != "2" || len(capDoc.Flags) == 0 {
				t.Fatalf("unexpected %s capabilities: %+v", edition, capDoc)
			}

			kits, err := catalog.DecodeKits(loadFixture(t, "sentinel", "7dfb59f", edition+"-kits.json"))
			if err != nil {
				t.Fatalf("DecodeKits(%s): %v", edition, err)
			}
			if len(kits) == 0 {
				t.Fatalf("DecodeKits(%s): expected kits", edition)
			}

			flows, err := catalog.DecodeFlows(loadFixture(t, "sentinel", "7dfb59f", edition+"-flows.json"))
			if err != nil {
				t.Fatalf("DecodeFlows(%s): %v", edition, err)
			}
			if len(flows) == 0 {
				t.Fatalf("DecodeFlows(%s): expected flows", edition)
			}
		}

		diag, err := control.DecodeDiagnostics(loadFixture(t, "sentinel", "7dfb59f", "companion-diagnostics.json"))
		if err != nil || !diag.OK {
			t.Fatalf("DecodeDiagnostics: %+v err=%v", diag, err)
		}

		page, err := control.DecodeExecutionPage(loadFixture(t, "sentinel", "7dfb59f", "executions-page.json"))
		if err != nil || len(page.Executions) == 0 || page.Executions[0].ExecutionID == "" {
			t.Fatalf("DecodeExecutionPage: %+v err=%v", page, err)
		}

		detail, err := control.DecodeExecution(loadFixture(t, "sentinel", "7dfb59f", "execution-detail.json"))
		if err != nil || detail.ExecutionID == "" {
			t.Fatalf("DecodeExecution: %+v err=%v", detail, err)
		}

		logs, err := control.DecodeExecutionLogs(loadFixture(t, "sentinel", "7dfb59f", "execution-logs.json"), "")
		if err != nil || len(logs) == 0 || logs[0].Message == "" {
			t.Fatalf("DecodeExecutionLogs: %+v err=%v", logs, err)
		}

		props, err := control.DecodeProposalList(loadFixture(t, "sentinel", "7dfb59f", "proposals-client.json"))
		if err != nil || len(props) == 0 || props[0].ProposalID == "" {
			t.Fatalf("DecodeProposalList: %+v err=%v", props, err)
		}

		opList, err := operator.DecodeOperatorProposalList(loadFixture(t, "sentinel", "7dfb59f", "operator-proposals.json"))
		if err != nil || len(opList.Proposals) == 0 || opList.Proposals[0].ProposalID == "" {
			t.Fatalf("DecodeOperatorProposalList: %+v err=%v", opList, err)
		}

		// Known-bad error envelope must decode as typed *control.APIError.
		_, err = control.DecodeIdentity(loadFixture(t, "sentinel", "7dfb59f", "error-envelope.json"))
		var apiErr *control.APIError
		if !errors.As(err, &apiErr) || apiErr.Code == "" {
			t.Fatalf("expected typed *control.APIError for error-envelope.json, got %v", err)
		}

		// Mesh fixtures.
		mh, err := mesh.DecodeHealth(loadFixture(t, "sentinel", "7dfb59f", "mesh-health.json"))
		if err != nil || mh.Identity == "" {
			t.Fatalf("mesh.DecodeHealth: %+v err=%v", mh, err)
		}
		mi, err := mesh.DecodeInventory(loadFixture(t, "sentinel", "7dfb59f", "mesh-inventory.json"))
		if err != nil || mi.Identity == "" {
			t.Fatalf("mesh.DecodeInventory: %+v err=%v", mi, err)
		}
		mf, err := mesh.DecodeFlows(loadFixture(t, "sentinel", "7dfb59f", "mesh-flows.json"))
		if err != nil || len(mf) == 0 || mf[0].Name == "" {
			t.Fatalf("mesh.DecodeFlows: %+v err=%v", mf, err)
		}
	})

	t.Run("pulse/v1", func(t *testing.T) {
		obsRaw := loadFixture(t, "pulse", "v1", "kit-observation.json")
		var obs map[string]any
		if err := json.Unmarshal(obsRaw, &obs); err != nil {
			t.Fatalf("kit-observation.json: %v", err)
		}
		if obs["schema"] != "ndx.kit-pulse.v1" {
			t.Fatalf("unexpected pulse schema: %v", obs["schema"])
		}
		if _, err := pulse.DecodeObservation(obsRaw); err != nil {
			if _, berr := pulse.DecodeBatchObservation(obsRaw); berr != nil {
				t.Fatalf("pulse decoder failed on kit-observation.json: single=%v batch=%v", err, berr)
			}
		}
		candRaw := loadFixture(t, "pulse", "v1", "migration-candidate.json")
		cand, err := pulse.DecodeMigrationCandidate(candRaw)
		if err != nil || cand.Schema != "ndx.migration-candidate.v1" {
			t.Fatalf("DecodeMigrationCandidate: %+v err=%v", cand, err)
		}
	})
}

// TestContractDriftKnownBadControls verifies that corrupting canonical producer wire keys
// (matching the real P04/P07 drift defects caught during the P09 audit) fails closed.
func TestContractDriftKnownBadControls(t *testing.T) {
	t.Run("execution_id_renamed_to_id", func(t *testing.T) {
		corrupted := strings.ReplaceAll(string(loadFixture(t, "sentinel", "7dfb59f", "executions-page.json")), `"execution_id"`, `"id"`)
		page, err := control.DecodeExecutionPage([]byte(corrupted))
		if err == nil && len(page.Executions) > 0 && page.Executions[0].ExecutionID != "" {
			t.Fatalf("expected corrupted execution_id->id to fail or lose ExecutionID, got %+v", page.Executions[0])
		}
	})

	t.Run("log_msg_renamed_to_Message", func(t *testing.T) {
		corrupted := strings.ReplaceAll(string(loadFixture(t, "sentinel", "7dfb59f", "execution-logs.json")), `"msg"`, `"Message"`)
		logs, err := control.DecodeExecutionLogs([]byte(corrupted), "")
		if err == nil && len(logs) > 0 && logs[0].Message != "" {
			t.Fatalf("expected corrupted msg->Message to fail or lose Message, got %+v", logs[0])
		}
	})

	t.Run("kit_name_renamed_to_Name", func(t *testing.T) {
		corrupted := strings.ReplaceAll(string(loadFixture(t, "sentinel", "7dfb59f", "companion-kits.json")), `"kit_name"`, `"Name"`)
		kits, err := catalog.DecodeKits([]byte(corrupted))
		if err == nil && len(kits) > 0 && kits[0].KitName != "" {
			t.Fatalf("expected corrupted kit_name->Name to fail or lose KitName, got %+v", kits[0])
		}
	})

	t.Run("obsolete_feature_array_capabilities_rejected", func(t *testing.T) {
		obsolete := []byte(`{"durable_ledger":true,"dynamic_triggers":false,"Operations":["run"],"Features":["run"],"Identity":{"ID":"cmp-1","Product":"companion"}}`)
		if _, err := control.DecodeCapabilities(obsolete); err == nil {
			t.Fatalf("expected obsolete Features[] capabilities shape to be rejected")
		}
	})

	t.Run("pulse_forbidden_secret_and_unknown_field_rejected", func(t *testing.T) {
		badSecret := []byte(`{"schema":"ndx.kit-pulse.v1","publisher_id":"pub-1","kit_id":"kit-1","sequence":1,"observed_at":"2026-12-27T08:00:00Z","window_days":30,"kit":{"name":"agent.x","revision":"sha256:abc","namespace":"agent","development_state":"active"},"quality":{"validation":"pass","tests":"pass","test_count":1,"tested_revision":"sha256:abc"},"dependencies":{"origin_count":0,"secret_ref_count":0,"store_count":0},"demand":{"scheduled_execution":false,"shared_execution":false},"publication":{"state":"local_commit"},"source_code":"return function(ctx) end"}`)
		if _, err := pulse.DecodeObservation(badSecret); err == nil {
			t.Fatalf("expected unknown/source_code field in pulse observation to be rejected")
		}
	})
}

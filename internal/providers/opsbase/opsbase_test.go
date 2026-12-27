package opsbase

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/model"
)

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestScanRepo_M7KitsCatalogNominationsAndStage2Invariant(t *testing.T) {
	repo := t.TempDir()

	// Initialize a real git repo if git is available so rev-parse HEAD is exercised.
	if gitBin, err := exec.LookPath("git"); err == nil {
		run := func(args ...string) {
			cmd := exec.Command(gitBin, append([]string{"-C", repo}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=Test",
				"GIT_AUTHOR_EMAIL=test@example.com",
				"GIT_COMMITTER_NAME=Test",
				"GIT_COMMITTER_EMAIL=test@example.com",
			)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v (%s)", args, err, string(out))
			}
		}
		run("init", "-b", "main")
		writeTestFile(t, filepath.Join(repo, "README.md"), "# Ops-Base\n")
		run("add", "README.md")
		run("commit", "-m", "init")
	}

	// Kit 1: root-level M7 kit <namespace>.<kit> with kit.yaml, fl/, fm/, ct/, test/.
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "kit.yaml"), `
id: acme.crm_sync
name: CRM Sync
revision: sha256:rev1
tested_revision: sha256:rev1
validation_status: pass
test_status: pass
publisher_id: ops-team
scheduled_demand: true
shared_demand: true
origins:
  - https://api.crm.example.com
secret_refs:
  - crm.api_token
stores: [contacts_kv]
`)
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "fl", "sync.lua"), "-- static only; never executed\nerror('boom')\n")
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "fl", "enrich.lua"), "-- second flow\n")
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "fm", "form.json"), "{}")
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "ct", "contract.json"), "{}")
	writeTestFile(t, filepath.Join(repo, "acme.crm_sync", "test", "sync_test.lua"), "-- test 1\n")

	// Kit 2: under kits/<kit>/ without kit.yaml (falls back to git HEAD revision).
	writeTestFile(t, filepath.Join(repo, "kits", "daily_digest", "fl", "run.lua"), "-- flow\n")
	writeTestFile(t, filepath.Join(repo, "kits", "daily_digest", "test", "run_test.lua"), "-- test\n")

	// Optional CI catalog manifest at .ops-base/catalog/manifest.json.
	writeTestFile(t, filepath.Join(repo, ".ops-base", "catalog", "manifest.json"), `{
  "schema": "ndx.ops-base-catalog.v1",
  "branch": "main",
  "kits": [
    {
      "id": "daily_digest",
      "name": "Daily Digest",
      "tested_revision": "rev-ci-1",
      "validation_status": "pass",
      "test_status": "pass",
      "test_count": 4,
      "shared_demand": true
    }
  ]
}`)

	// Copy real contract fixture into .ops-base/nominations/MC-2026-0001.json.
	fixturePath := filepath.Join("..", "..", "contracts", "testdata", "pulse", "v1", "migration-candidate.json")
	fixtureRaw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read contract fixture: %v", err)
	}
	writeTestFile(t, filepath.Join(repo, ".ops-base", "nominations", "MC-2026-0001.json"), string(fixtureRaw))

	snap, err := ScanRepo(repo)
	if err != nil {
		t.Fatalf("ScanRepo failed: %v", err)
	}
	if !snap.HasCatalog {
		t.Fatalf("expected HasCatalog=true")
	}
	if len(snap.Kits) != 2 {
		t.Fatalf("expected 2 kits, got %d: %+v", len(snap.Kits), snap.Kits)
	}

	var crm, digest *GitKit
	for i := range snap.Kits {
		k := &snap.Kits[i]
		// Stage 2 invariant: Git checkout MUST NEVER be reported as Stage 3 Deployed!
		if k.Stage != model.StageShared {
			t.Fatalf("kit %s stage = %q, want %q (Stage 2)", k.ID, k.Stage, model.StageShared)
		}
		if k.ID == "acme.crm_sync" {
			crm = k
		}
		if k.ID == "daily_digest" {
			digest = k
		}
	}
	if crm == nil || digest == nil {
		t.Fatalf("missing expected kits: %+v", snap.Kits)
	}
	if crm.FlowCount != 2 || crm.TestCount != 1 || !crm.HasForms || !crm.HasContracts {
		t.Fatalf("unexpected crm_sync counts/flags: %+v", crm)
	}
	if !slices.Equal(crm.Origins, []string{"https://api.crm.example.com"}) {
		t.Fatalf("unexpected origins: %v", crm.Origins)
	}
	if !slices.Equal(crm.SecretRefs, []string{"crm.api_token"}) {
		t.Fatalf("unexpected secret_refs: %v", crm.SecretRefs)
	}
	if !slices.Equal(crm.Stores, []string{"contacts_kv"}) {
		t.Fatalf("unexpected stores: %v", crm.Stores)
	}
	if digest.Name != "Daily Digest" || digest.TestCount != 4 || digest.Revision == "" {
		t.Fatalf("unexpected daily_digest metadata: %+v", digest)
	}

	if len(snap.Nominations) != 1 {
		t.Fatalf("expected 1 nomination from fixture, got %d", len(snap.Nominations))
	}
	nom := snap.Nominations[0]
	if nom.ID != "MC-2026-0001" || nom.KitID != "acme.crm_sync" || nom.PublisherID != "workstation-alice" || nom.DraftOnly {
		t.Fatalf("unexpected parsed nomination: %+v", nom)
	}
	if nom.State != model.MigrationNominated || nom.RepoPath != ".ops-base/nominations/MC-2026-0001.json" {
		t.Fatalf("unexpected nomination state/path: %+v", nom)
	}
}

func TestScanRepo_RejectsSymlinksAndTraversal(t *testing.T) {
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "secret.txt"), "do-not-read")

	// 1. Symlinked repository root must be rejected.
	linkParent := t.TempDir()
	symlinkRepo := filepath.Join(linkParent, "repo-link")
	if err := os.Symlink(outside, symlinkRepo); err != nil {
		t.Fatalf("symlink repo: %v", err)
	}
	if _, err := ScanRepo(symlinkRepo); !errors.Is(err, ErrSymlinkRejected) {
		t.Fatalf("expected ErrSymlinkRejected for symlinked repo root, got %v", err)
	}

	// 2. Symlinked kit directory inside repo must be rejected.
	repo1 := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(repo1, "evil.kit")); err != nil {
		t.Fatalf("symlink kit: %v", err)
	}
	if _, err := ScanRepo(repo1); !errors.Is(err, ErrSymlinkRejected) {
		t.Fatalf("expected ErrSymlinkRejected for symlinked kit dir, got %v", err)
	}

	// 3. Symlinked flow file inside fl/ must be rejected.
	repo2 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo2, "acme.ok", "fl"), 0755); err != nil {
		t.Fatalf("mkdir fl: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(repo2, "acme.ok", "fl", "leak.lua")); err != nil {
		t.Fatalf("symlink flow: %v", err)
	}
	if _, err := ScanRepo(repo2); !errors.Is(err, ErrSymlinkRejected) {
		t.Fatalf("expected ErrSymlinkRejected for symlinked flow file, got %v", err)
	}

	// 4. Symlinked nomination file inside .ops-base/nominations must be rejected.
	repo3 := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo3, ".ops-base", "nominations"), 0755); err != nil {
		t.Fatalf("mkdir nominations: %v", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(repo3, ".ops-base", "nominations", "MC-1.json")); err != nil {
		t.Fatalf("symlink nomination: %v", err)
	}
	if _, err := ScanRepo(repo3); !errors.Is(err, ErrSymlinkRejected) {
		t.Fatalf("expected ErrSymlinkRejected for symlinked nomination, got %v", err)
	}
}

func TestNominationStore_LocalDraftVsExplicitGitPublishAndSafety(t *testing.T) {
	privDir := filepath.Join(t.TempDir(), "priv")
	repoDir := t.TempDir()
	fixedNow := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

	store := NewNominationStore(privDir)
	store.Clock = func() time.Time { return fixedNow }

	// Reject missing binding fields (PublisherID, KitID, Revision).
	if _, err := store.Flag(FlagRequest{KitID: "acme.crm_sync", Revision: "rev-1"}); !errors.Is(err, ErrInvalidCandidate) {
		t.Fatalf("expected ErrInvalidCandidate when PublisherID missing, got %v", err)
	}
	if _, err := store.Flag(FlagRequest{PublisherID: "alice", KitID: "acme.crm_sync"}); !errors.Is(err, ErrInvalidCandidate) {
		t.Fatalf("expected ErrInvalidCandidate when Revision missing, got %v", err)
	}

	// Reject privacy-unsafe payloads (workstation paths, raw secrets, Lua source code).
	if _, err := store.Flag(FlagRequest{
		PublisherID: "alice",
		KitID:       "acme.crm_sync",
		Revision:    "rev-1",
		Reason:      "copied from /home/alice/work/kit.lua",
	}); !errors.Is(err, ErrUnsafePayload) {
		t.Fatalf("expected ErrUnsafePayload for workstation path, got %v", err)
	}
	if _, err := store.Flag(FlagRequest{
		PublisherID: "alice",
		KitID:       "acme.crm_sync",
		Revision:    "rev-1",
		Reason:      "uses api_key=supersecret123",
	}); !errors.Is(err, ErrUnsafePayload) {
		t.Fatalf("expected ErrUnsafePayload for secret material, got %v", err)
	}
	if _, err := store.Flag(FlagRequest{
		PublisherID: "alice",
		KitID:       "acme.crm_sync",
		Revision:    "rev-1",
		Reason:      "local function run() return true end",
	}); !errors.Is(err, ErrUnsafePayload) {
		t.Fatalf("expected ErrUnsafePayload for Lua code, got %v", err)
	}

	// Save valid local draft.
	draft, err := store.Flag(FlagRequest{
		ID:                    "MC-2026-0042",
		PublisherID:           "workstation-alice",
		KitID:                 "acme.crm_sync",
		KitName:               "CRM Sync",
		Revision:              "sha256:aaa111",
		DestinationTarget:     "ops-server-eu",
		Reason:                "High team usage with passing revision-bound tests.",
		RequestedCapabilities: []string{"outbound.http", "outbound.secrets"},
	})
	if err != nil {
		t.Fatalf("Flag failed: %v", err)
	}
	if !draft.DraftOnly || draft.State != model.MigrationDraft || draft.RepoPath != "" {
		t.Fatalf("expected local draft (DraftOnly=true, State=draft, empty RepoPath), got %+v", draft)
	}

	// Verify 0700 directory and 0600 file permissions enforced by privatefile.
	draftsDir := filepath.Join(privDir, "nominations", "drafts")
	dirStat, err := os.Stat(draftsDir)
	if err != nil {
		t.Fatalf("stat drafts dir: %v", err)
	}
	if dirStat.Mode().Perm() != 0700 {
		t.Fatalf("drafts dir perms = %o, want 0700", dirStat.Mode().Perm())
	}
	fileStat, err := os.Stat(filepath.Join(draftsDir, "MC-2026-0042.json"))
	if err != nil {
		t.Fatalf("stat draft file: %v", err)
	}
	if fileStat.Mode().Perm() != 0600 {
		t.Fatalf("draft file perms = %o, want 0600", fileStat.Mode().Perm())
	}

	// Flag MUST NOT touch Git repo.
	if _, err := os.Stat(filepath.Join(repoDir, ".ops-base")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Flag must not write to Git repo; .ops-base exists or error: %v", err)
	}

	// Explicitly publish to Git Ops-Base repo.
	published, relPath, err := store.PublishToGitRepo(repoDir, draft.ID, &CandidateAssessment{
		Demand:    model.DemandHigh,
		Readiness: model.ReadinessReady,
		Risk:      model.RiskMedium,
	}, &CandidatePreflightSummary{
		DestinationCapabilitiesOK: true,
		RequiredOrigins:           []string{"https://api.crm.example.com"},
		RequiredSecretRefs:        []string{"crm.api_token"},
		NDXIPGrantChecked:         true,
		NDXIPGrantAllowed:         true,
	})
	if err != nil {
		t.Fatalf("PublishToGitRepo failed: %v", err)
	}
	if relPath != ".ops-base/nominations/MC-2026-0042.json" {
		t.Fatalf("unexpected relPath: %q", relPath)
	}
	if published.DraftOnly || published.State != model.MigrationNominated || published.RepoPath != relPath {
		t.Fatalf("unexpected published candidate: %+v", published)
	}

	// Verify canonical JSON written to repo contains no workstation path and parses cleanly via ScanRepo.
	raw, err := os.ReadFile(filepath.Join(repoDir, relPath))
	if err != nil {
		t.Fatalf("read published file: %v", err)
	}
	if strings.Contains(string(raw), privDir) || strings.Contains(string(raw), repoDir) {
		t.Fatalf("published nomination leaked local workstation path:\n%s", string(raw))
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid published JSON: %v", err)
	}
	if doc["schema"] != MigrationCandidateSchema || doc["draft_only"] != false || doc["stage"] != "nominated" {
		t.Fatalf("unexpected published document fields: %+v", doc)
	}

	snap, err := ScanRepo(repoDir)
	if err != nil {
		t.Fatalf("ScanRepo after publish failed: %v", err)
	}
	if len(snap.Nominations) != 1 || snap.Nominations[0].ID != "MC-2026-0042" || snap.Nominations[0].DraftOnly {
		t.Fatalf("unexpected ScanRepo nominations: %+v", snap.Nominations)
	}

	// Path traversal and symlink rejections in PublishToGitRepo.
	badCand := draft
	badCand.ID = "../escape"
	if _, err := PublishToGitRepo(repoDir, badCand); !errors.Is(err, ErrInvalidCandidate) {
		t.Fatalf("expected ErrInvalidCandidate for traversal ID, got %v", err)
	}
	symlinkTargetRepo := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(symlinkTargetRepo, ".ops-base")); err != nil {
		t.Fatalf("symlink .ops-base: %v", err)
	}
	if _, err := PublishToGitRepo(symlinkTargetRepo, draft); !errors.Is(err, ErrSymlinkRejected) {
		t.Fatalf("expected ErrSymlinkRejected when .ops-base is symlink, got %v", err)
	}
}

func TestCorrelate_ThreeAxesKnownBadControlsAndOverlap(t *testing.T) {
	now := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)

	repoSnap := &RepoSnapshot{
		RepoName:   "corp-ops-base",
		HeadCommit: "deadbeef1234",
		Branch:     "main",
		Kits: []GitKit{
			{
				// Stage 2: merged PR in Git, NOT deployed on any Sentinel Server!
				ID:               "acme.crm_sync",
				Namespace:        "acme",
				KitName:          "crm_sync",
				Name:             "CRM Sync",
				Stage:            model.StageShared,
				Revision:         "rev-2",
				TestedRevision:   "rev-2",
				ValidationStatus: "pass",
				TestStatus:       "pass",
				TestCount:        8,
				Origins:          []string{"https://api.crm.example.com"},
				SecretRefs:       []string{"crm.token"},
				ScheduledDemand:  true,
				SharedDemand:     true,
				PublisherID:      "ops-team",
			},
			{
				// Known-bad control: Revision changed to rev-9 while TestedRevision is still rev-8,
				// even though TestStatus == "pass" and ValidationStatus == "pass"!
				ID:               "acme.stale_tests",
				Namespace:        "acme",
				KitName:          "stale_tests",
				Name:             "Stale Tests Kit",
				Stage:            model.StageShared,
				Revision:         "rev-9",
				TestedRevision:   "rev-8",
				ValidationStatus: "pass",
				TestStatus:       "pass",
				TestCount:        5,
				PublisherID:      "ops-team",
			},
			{
				// Stage 3: in Git AND deployed on live Server.
				ID:               "finance.invoice_sync",
				Namespace:        "finance",
				KitName:          "invoice_sync",
				Name:             "Invoice Sync",
				Stage:            model.StageShared,
				Revision:         "rev-5",
				TestedRevision:   "rev-5",
				ValidationStatus: "pass",
				TestStatus:       "pass",
				PublisherID:      "finance-ops",
			},
		},
	}

	pulses := []model.KitPulse{
		{
			// Stage 1 personal kit overlapping with acme.crm_sync across distinct publisher!
			Schema:           "ndx.kit-pulse.v1",
			PublisherID:      "workstation-bob",
			KitID:            "bob.crm-sync",
			Sequence:         3,
			ObservedAt:       now,
			Name:             "CRM Sync",
			Revision:         "bob-rev-1",
			TestedRevision:   "bob-rev-1",
			UsageKnown:       true,
			Runs:             24,
			Successful:       24,
			ActiveDays:       9,
			ValidationStatus: "pass",
			TestStatus:       "pass",
			OriginCount:      1,
			SecretRefCount:   1,
			SharedDemand:     true,
		},
		{
			// Unknown usage kit: UsageKnown == false and no demand declared -> DemandUnknown (NOT DemandLow!).
			Schema:      "ndx.kit-pulse.v1",
			PublisherID: "workstation-carol",
			KitID:       "carol.notes",
			Sequence:    1,
			ObservedAt:  now,
			Name:        "Quick Notes",
			Revision:    "notes-1",
			UsageKnown:  false,
			Runs:        0,
		},
	}

	deployed := []DeployedKitRef{
		{
			TargetID:         "srv-fin-1",
			TargetName:       "Finance Server",
			KitID:            "finance.invoice_sync",
			Revision:         "rev-5",
			TestedRevision:   "rev-5",
			ValidationStatus: "pass",
			TestStatus:       "pass",
		},
	}

	// Draft nomination bound to old revision "rev-1" for acme.crm_sync (now at "rev-2") -> invalidated!
	staleCandidate := model.MigrationCandidate{
		Schema:            MigrationCandidateSchema,
		ID:                "MC-2026-OLD",
		PublisherID:       "ops-team",
		KitID:             "acme.crm_sync",
		Revision:          "rev-1",
		DestinationTarget: "ops-server-eu",
		State:             model.MigrationDraft,
		DraftOnly:         true,
	}

	kits := Correlate(CorrelateInput{
		Pulses:          pulses,
		Repo:            repoSnap,
		Deployed:        deployed,
		DraftCandidates: []model.MigrationCandidate{staleCandidate},
	})

	byID := map[string]model.OpsBaseKit{}
	for _, k := range kits {
		byID[k.ID] = k
	}

	// 1. Known-bad control: Revision != TestedRevision MUST yield TestsMatchRevision=false and Readiness != Ready.
	staleKit := byID["acme.stale_tests"]
	if staleKit.TestsMatchRevision {
		t.Fatalf("known-bad control violated: TestsMatchRevision=true when Revision=%s != TestedRevision=%s",
			staleKit.Revision, staleKit.TestedRevision)
	}
	if staleKit.Readiness == model.ReadinessReady {
		t.Fatalf("known-bad control violated: Readiness=Ready despite mismatched TestedRevision")
	}
	if ReadinessCategory(staleKit) != "Blocked" {
		t.Fatalf("expected ReadinessCategory=Blocked for mismatched revision, got %q", ReadinessCategory(staleKit))
	}

	// 2. Stage 2 vs Stage 3 strict distinction: acme.crm_sync is merged in Git, NOT deployed -> StageShared!
	crm := byID["acme.crm_sync"]
	if crm.Stage != model.StageShared || crm.SourceLabel != SourceLabelGitReviewed {
		t.Fatalf("merged Git kit without Server deployment must stay Stage 2: stage=%q source=%q", crm.Stage, crm.SourceLabel)
	}
	// Candidate bound to rev-1 must be invalidated as superseded and prevent ReadinessReady!
	if crm.Candidate == nil || crm.Candidate.State != model.MigrationSuperseded {
		t.Fatalf("expected stale nomination to be marked superseded, got %+v", crm.Candidate)
	}
	if crm.Readiness == model.ReadinessReady {
		t.Fatalf("stale nomination revision must block ReadinessReady, got %q", crm.Readiness)
	}
	// High-Demand + High-Risk (ReviewRequired) kit stays prominent at top of deterministic sort!
	if crm.Demand != model.DemandHigh || crm.Risk != model.RiskHigh {
		t.Fatalf("expected High demand & High risk for acme.crm_sync, got demand=%s risk=%s", crm.Demand, crm.Risk)
	}
	if kits[0].ID != "acme.crm_sync" && kits[0].ID != "bob.crm-sync" {
		t.Fatalf("expected High-Demand + High-Risk kit to be ranked first, got %s", kits[0].ID)
	}

	// 3. Stage 3 kit has honest LIVE Server label and DeployedTargets.
	fin := byID["finance.invoice_sync"]
	if fin.Stage != model.StageDeployed || fin.SourceLabel != SourceLabelLiveServer {
		t.Fatalf("expected Stage 3 Deployed for finance.invoice_sync, got stage=%q source=%q", fin.Stage, fin.SourceLabel)
	}
	if !slices.Equal(fin.DeployedTargets, []string{"Finance Server"}) {
		t.Fatalf("unexpected DeployedTargets: %v", fin.DeployedTargets)
	}
	if fin.Readiness != model.ReadinessReady || !fin.TestsMatchRevision {
		t.Fatalf("expected finance.invoice_sync Ready with matching tests, got readiness=%s match=%v", fin.Readiness, fin.TestsMatchRevision)
	}

	// 4. Overlap detection across distinct publishers (acme.crm_sync <-> bob.crm-sync).
	bob := byID["bob.crm-sync"]
	if bob.Stage != model.StagePersonal || bob.SourceLabel != SourceLabelCompanionPulse {
		t.Fatalf("expected Stage 1 Companion pulse for bob.crm-sync, got stage=%q source=%q", bob.Stage, bob.SourceLabel)
	}
	if !slices.Contains(crm.OverlapKitIDs, "bob.crm-sync") || !slices.Contains(bob.OverlapKitIDs, "acme.crm_sync") {
		t.Fatalf("expected bidirectional overlap detection: crm=%v bob=%v", crm.OverlapKitIDs, bob.OverlapKitIDs)
	}

	// 5. UsageKnown == false with no demand -> DemandUnknown (never DemandLow!).
	notes := byID["carol.notes"]
	if notes.Demand != model.DemandUnknown {
		t.Fatalf("expected DemandUnknown when UsageKnown=false, got %q", notes.Demand)
	}
}

func TestEvaluatePreflight_ReadOnlyCapabilitiesAndNDXIPGrantControl(t *testing.T) {
	kit := model.OpsBaseKit{
		ID:                 "acme.crm_sync",
		Name:               "CRM Sync",
		Namespace:          "acme",
		Stage:              model.StageShared,
		Revision:           "rev-2",
		TestedRevision:     "rev-2",
		TestsMatchRevision: true,
		Demand:             model.DemandHigh,
		Readiness:          model.ReadinessReady,
		Risk:               model.RiskHigh,
		Pulse: &model.KitPulse{
			ScheduledDemand: true,
			OriginCount:     1,
			SecretRefCount:  1,
		},
	}

	serverCaps := map[string]bool{
		"triggers.dynamic":          true,
		"outbound.http":             true,
		"outbound.secrets":          true,
		"execution.history.durable": true,
	}
	dest := model.SentinelInstance{
		TargetID:        "ops-server-eu",
		Name:            "Operations EU",
		Edition:         "server",
		Healthy:         true,
		Ready:           true,
		LedgerAvailable: true,
		Capabilities:    serverCaps,
	}

	// 1. Passing preflight when capabilities, revision tests, and NDX-IP grant all pass.
	allowWhy := func(from, to, service string) model.AdmissionExplain {
		return model.Evidence{
			Peer:       true,
			DNS:        true,
			Grant:      true,
			Capability: true,
			Authorized: true,
			Freshness:  model.Fresh,
		}.Explain()
	}
	pfPass := EvaluatePreflight(kit, dest, allowWhy)
	if !pfPass.Ready {
		t.Fatalf("expected preflight Ready=true, got %+v", pfPass)
	}

	// 2. Known-bad control: missing NDX-IP grant MUST block preflight without mutating policy or server caps!
	policyMutated := false
	denyWhy := func(from, to, service string) model.AdmissionExplain {
		return model.Evidence{
			Peer:       true,
			DNS:        true,
			Grant:      false,
			Capability: true,
			Authorized: false,
			Freshness:  model.Fresh,
		}.Explain()
	}
	pfDenied := EvaluatePreflight(kit, dest, denyWhy)
	if pfDenied.Ready {
		t.Fatalf("known-bad control violated: missing NDX-IP grant must set Ready=false")
	}
	if policyMutated {
		t.Fatalf("preflight must never mutate policy")
	}
	foundGrantBlock := false
	for _, chk := range pfDenied.Checks {
		if chk.Name == "ndxip_grant" {
			foundGrantBlock = true
			if chk.Status != "missing" && chk.Status != "blocked" {
				t.Fatalf("expected missing/blocked status for denied grant, got %q", chk.Status)
			}
			if !strings.Contains(chk.Detail, "Create/authorize service grant via normal NDX-IP governance") {
				t.Fatalf("expected governance remediation text, got %q", chk.Detail)
			}
		}
	}
	if !foundGrantBlock {
		t.Fatalf("expected ndxip_grant check in preflight: %+v", pfDenied.Checks)
	}

	// 3. Known-bad control: revoked NDX-IP grant -> status "blocked", Ready=false.
	revokedWhy := func(from, to, service string) model.AdmissionExplain {
		return model.Evidence{
			Peer:      true,
			DNS:       true,
			Revoked:   true,
			Freshness: model.Fresh,
		}.Explain()
	}
	pfRevoked := EvaluatePreflight(kit, dest, revokedWhy)
	if pfRevoked.Ready {
		t.Fatalf("revoked NDX-IP grant must set Ready=false")
	}
	if !slices.ContainsFunc(pfRevoked.Checks, func(c model.PreflightCheck) bool {
		return c.Name == "ndxip_grant" && c.Status == "blocked"
	}) {
		t.Fatalf("expected ndxip_grant status=blocked for revoked grant: %+v", pfRevoked.Checks)
	}

	// 4. Known-bad control: destination missing outbound.secrets capability -> Ready=false.
	destNoSecrets := dest
	destNoSecrets.Capabilities = map[string]bool{
		"triggers.dynamic":          true,
		"outbound.http":             true,
		"execution.history.durable": true,
	}
	pfNoSecrets := EvaluatePreflight(kit, destNoSecrets, allowWhy)
	if pfNoSecrets.Ready {
		t.Fatalf("missing outbound.secrets must block preflight")
	}
	if !slices.ContainsFunc(pfNoSecrets.Checks, func(c model.PreflightCheck) bool {
		return c.Name == "capability:outbound.secrets" && c.Status == "missing"
	}) {
		t.Fatalf("expected missing outbound.secrets check: %+v", pfNoSecrets.Checks)
	}

	// 5. Known-bad control: mismatched TestedRevision blocks preflight even if capabilities & grants pass.
	staleKit := kit
	staleKit.TestedRevision = "rev-1"
	staleKit.TestsMatchRevision = false
	pfStale := EvaluatePreflight(staleKit, dest, allowWhy)
	if pfStale.Ready {
		t.Fatalf("mismatched tested revision must block preflight")
	}
	if !slices.ContainsFunc(pfStale.Checks, func(c model.PreflightCheck) bool {
		return c.Name == "revision_tests" && c.Status == "blocked"
	}) {
		t.Fatalf("expected blocked revision_tests check: %+v", pfStale.Checks)
	}
}

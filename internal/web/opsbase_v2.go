package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/opsbase"
)

// OpsBaseService is an alias for OpsBaseBackend for coordinator wiring convenience.
type OpsBaseService = OpsBaseBackend

// OpsBaseBackend provides the P12 Ops-Base HTTP API handlers without coupling
// directly to internal/pulse or mutating Sentinel Servers or NDX-IP policy.
type OpsBaseBackend struct {
	Store       *opsbase.NominationStore
	RepoDir     string
	Demo        bool
	GetPulses   func(ctx context.Context) ([]m.KitPulse, error)
	GetDeployed func(ctx context.Context) ([]opsbase.DeployedKitRef, error)
	GetFleet    func(ctx context.Context) ([]m.SentinelInstance, error)
	WhyEval     func(from, to, service string) m.AdmissionExplain
}

// OpsBaseProvenance documents the honest source labels for each observed stage and nomination store.
type OpsBaseProvenance struct {
	Stage1         string `json:"stage1"`
	Stage2         string `json:"stage2"`
	Stage3         string `json:"stage3"`
	Drafts         string `json:"drafts"`
	GitNominations string `json:"git_nominations"`
}

// OpsBaseV2Response wraps GET /api/opsbase with correlated Stage 1/2/3 kits,
// nominations, and explicit source provenance labels.
type OpsBaseV2Response struct {
	Configured     bool                   `json:"configured"`
	Demo           bool                   `json:"demo"`
	RepoConfigured bool                   `json:"repo_configured"`
	RepoName       string                 `json:"repo_name,omitempty"`
	RepoHead       string                 `json:"repo_head,omitempty"`
	RepoBranch     string                 `json:"repo_branch,omitempty"`
	Provenance     OpsBaseProvenance      `json:"provenance"`
	Kits           []m.OpsBaseKit         `json:"kits"`
	Nominations    []m.MigrationCandidate `json:"nominations"`
}

// OpsBasePreflightRequest is the JSON payload for POST /api/opsbase/preflight.
type OpsBasePreflightRequest struct {
	KitID               string `json:"kit_id"`
	DestinationTargetID string `json:"destination_target_id"`
	From                string `json:"from,omitempty"`
	To                  string `json:"to,omitempty"`
	Service             string `json:"service,omitempty"`
}

// OpsBasePreflightResponse wraps POST /api/opsbase/preflight.
type OpsBasePreflightResponse struct {
	ReadOnly    bool                  `json:"read_only"`
	SourceLabel string                `json:"source_label,omitempty"`
	Preflight   m.GraduationPreflight `json:"preflight"`
}

// OpsBaseFlagRequest is the JSON payload for POST /api/opsbase/flag.
type OpsBaseFlagRequest struct {
	ID                    string   `json:"id,omitempty"`
	KitID                 string   `json:"kit_id"`
	KitName               string   `json:"kit_name,omitempty"`
	PublisherID           string   `json:"publisher_id,omitempty"`
	Revision              string   `json:"revision,omitempty"`
	DestinationTarget     string   `json:"destination_target,omitempty"`
	Reason                string   `json:"reason,omitempty"`
	RequestedCapabilities []string `json:"requested_capabilities,omitempty"`
}

// OpsBaseFlagResponse wraps POST /api/opsbase/flag (always DraftOnly: true).
type OpsBaseFlagResponse struct {
	Message   string               `json:"message"`
	DraftOnly bool                 `json:"draft_only"`
	Candidate m.MigrationCandidate `json:"candidate"`
	Kits      []m.OpsBaseKit       `json:"kits"`
}

// OpsBasePublishRequest is the JSON payload for POST /api/opsbase/publish.
type OpsBasePublishRequest struct {
	CandidateID string `json:"candidate_id"`
}

// OpsBasePublishResponse wraps POST /api/opsbase/publish (explicit Git write).
type OpsBasePublishResponse struct {
	Message   string               `json:"message"`
	DraftOnly bool                 `json:"draft_only"`
	RepoPath  string               `json:"repo_path"`
	Candidate m.MigrationCandidate `json:"candidate"`
	Kits      []m.OpsBaseKit       `json:"kits"`
}

// ServeHTTP implements http.Handler by delegating to HandleOpsBaseAPI.
func (b *OpsBaseBackend) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b.HandleOpsBaseAPI(w, r)
}

// HandleOpsBaseAPI routes GET /api/opsbase and POST /api/opsbase/{preflight,flag,publish}.
func (b *OpsBaseBackend) HandleOpsBaseAPI(w http.ResponseWriter, r *http.Request) {
	if b == nil {
		http.Error(w, "Ops-Base backend not configured", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json")

	switch r.URL.Path {
	case "/api/opsbase":
		if r.Method != http.MethodGet {
			http.Error(w, "GET required", http.StatusMethodNotAllowed)
			return
		}
		b.handleList(w, r)
	case "/api/opsbase/preflight":
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		b.handlePreflight(w, r)
	case "/api/opsbase/flag":
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		b.handleFlag(w, r)
	case "/api/opsbase/publish":
		if r.Method != http.MethodPost {
			http.Error(w, "POST required", http.StatusMethodNotAllowed)
			return
		}
		b.handlePublish(w, r)
	default:
		http.NotFound(w, r)
	}
}

type opsBaseSnapshot struct {
	repo        *opsbase.RepoSnapshot
	kits        []m.OpsBaseKit
	nominations []m.MigrationCandidate
}

func (b *OpsBaseBackend) loadSnapshot(ctx context.Context) (opsBaseSnapshot, error) {
	var in opsbase.CorrelateInput
	var snap opsBaseSnapshot

	if b.GetPulses != nil {
		pulses, err := b.GetPulses(ctx)
		if err != nil {
			return snap, fmt.Errorf("load companion pulses: %w", err)
		}
		in.Pulses = pulses
	}
	if strings.TrimSpace(b.RepoDir) != "" {
		repoSnap, err := opsbase.ScanRepo(b.RepoDir)
		if err != nil {
			return snap, fmt.Errorf("scan ops-base git repository: %w", err)
		}
		snap.repo = &repoSnap
		in.Repo = &repoSnap
	}
	if b.GetDeployed != nil {
		dep, err := b.GetDeployed(ctx)
		if err != nil {
			return snap, fmt.Errorf("load deployed sentinel kits: %w", err)
		}
		in.Deployed = dep
	}
	if b.Store != nil {
		drafts, err := b.Store.ListDrafts()
		if err != nil {
			return snap, fmt.Errorf("load local nomination drafts: %w", err)
		}
		in.DraftCandidates = drafts
	}

	snap.kits = opsbase.Correlate(in)

	// Combine local drafts + Git-published nominations without overwriting local-vs-published provenance.
	seen := map[string]bool{}
	if snap.repo != nil {
		for _, c := range snap.repo.Nominations {
			snap.nominations = append(snap.nominations, c)
			seen[c.ID] = true
		}
	}
	for _, c := range in.DraftCandidates {
		if !seen[c.ID] {
			snap.nominations = append(snap.nominations, c)
		}
	}
	if snap.nominations == nil {
		snap.nominations = []m.MigrationCandidate{}
	}
	slices.SortFunc(snap.nominations, func(a, c m.MigrationCandidate) int {
		return strings.Compare(a.ID, c.ID)
	})
	return snap, nil
}

func (b *OpsBaseBackend) handleList(w http.ResponseWriter, r *http.Request) {
	snap, err := b.loadSnapshot(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	repoConfigured := strings.TrimSpace(b.RepoDir) != ""
	configured := repoConfigured || b.GetPulses != nil || b.GetDeployed != nil || b.Store != nil
	resp := OpsBaseV2Response{
		Configured:     configured,
		Demo:           b.Demo,
		RepoConfigured: repoConfigured,
		Provenance: OpsBaseProvenance{
			Stage1:         opsbase.SourceLabelCompanionPulse,
			Stage2:         opsbase.SourceLabelGitReviewed,
			Stage3:         opsbase.SourceLabelLiveServer,
			Drafts:         "LOCAL DRAFT · Private workstation store",
			GitNominations: "GIT · .ops-base/nominations",
		},
		Kits:        snap.kits,
		Nominations: snap.nominations,
	}
	if snap.repo != nil {
		resp.RepoName = snap.repo.RepoName
		resp.RepoHead = snap.repo.HeadCommit
		resp.RepoBranch = snap.repo.Branch
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func (b *OpsBaseBackend) handlePreflight(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req OpsBasePreflightRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Expected JSON body", http.StatusBadRequest)
		return
	}
	req.KitID = strings.TrimSpace(req.KitID)
	req.DestinationTargetID = strings.TrimSpace(req.DestinationTargetID)
	if req.KitID == "" || req.DestinationTargetID == "" {
		http.Error(w, "kit_id and destination_target_id are required", http.StatusBadRequest)
		return
	}
	if b.GetFleet == nil {
		http.Error(w, "Sentinel fleet inventory not configured", http.StatusConflict)
		return
	}
	snap, err := b.loadSnapshot(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	kitIdx := slices.IndexFunc(snap.kits, func(k m.OpsBaseKit) bool { return k.ID == req.KitID })
	if kitIdx < 0 {
		http.Error(w, "Kit not found", http.StatusNotFound)
		return
	}
	fleet, err := b.GetFleet(r.Context())
	if err != nil {
		http.Error(w, fmt.Sprintf("load fleet targets: %v", err), http.StatusBadGateway)
		return
	}
	destIdx := slices.IndexFunc(fleet, func(inst m.SentinelInstance) bool {
		return inst.TargetID == req.DestinationTargetID || inst.Name == req.DestinationTargetID
	})
	if destIdx < 0 {
		http.Error(w, "Destination Sentinel target not found", http.StatusNotFound)
		return
	}

	kit := snap.kits[kitIdx]
	dest := fleet[destIdx]
	pf := opsbase.EvaluatePreflightWithOptions(kit, dest, opsbase.PreflightOptions{
		From:    req.From,
		To:      req.To,
		Service: req.Service,
		WhyEval: b.WhyEval,
	})
	_ = json.NewEncoder(w).Encode(OpsBasePreflightResponse{
		ReadOnly:    true,
		SourceLabel: kit.SourceLabel,
		Preflight:   pf,
	})
}

func (b *OpsBaseBackend) handleFlag(w http.ResponseWriter, r *http.Request) {
	if b.Store == nil {
		http.Error(w, "Ops-Base nomination store not configured", http.StatusConflict)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req OpsBaseFlagRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Expected JSON body", http.StatusBadRequest)
		return
	}
	req.KitID = strings.TrimSpace(req.KitID)
	if req.KitID == "" {
		http.Error(w, "kit_id is required", http.StatusBadRequest)
		return
	}

	// Enrich publisher/revision/name from current correlated snapshot if available.
	if snap, err := b.loadSnapshot(r.Context()); err == nil {
		if idx := slices.IndexFunc(snap.kits, func(k m.OpsBaseKit) bool { return k.ID == req.KitID }); idx >= 0 {
			kit := snap.kits[idx]
			if strings.TrimSpace(req.PublisherID) == "" {
				req.PublisherID = kit.PublisherID
			}
			if strings.TrimSpace(req.Revision) == "" {
				req.Revision = kit.Revision
			}
			if strings.TrimSpace(req.KitName) == "" {
				req.KitName = kit.Name
			}
		}
	}

	cand, err := b.Store.Flag(opsbase.FlagRequest{
		ID:                    req.ID,
		PublisherID:           req.PublisherID,
		KitID:                 req.KitID,
		KitName:               req.KitName,
		Revision:              req.Revision,
		DestinationTarget:     req.DestinationTarget,
		Reason:                req.Reason,
		RequestedCapabilities: req.RequestedCapabilities,
	})
	if err != nil {
		switch {
		case errors.Is(err, opsbase.ErrInvalidCandidate), errors.Is(err, opsbase.ErrUnsafePayload):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	snap, err := b.loadSnapshot(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	_ = json.NewEncoder(w).Encode(OpsBaseFlagResponse{
		Message:   fmt.Sprintf("Saved local migration draft %s for %s (draft_only=true; not published to Git or mutated on any server).", cand.ID, cand.KitID),
		DraftOnly: true,
		Candidate: cand,
		Kits:      snap.kits,
	})
}

func (b *OpsBaseBackend) handlePublish(w http.ResponseWriter, r *http.Request) {
	if b.Demo {
		http.Error(w, "Publishing nominations to Git Ops-Base is forbidden in Demo Mode", http.StatusForbidden)
		return
	}
	if strings.TrimSpace(b.RepoDir) == "" {
		http.Error(w, "Git Ops-Base repository is not configured", http.StatusConflict)
		return
	}
	if b.Store == nil {
		http.Error(w, "Ops-Base nomination store is not configured", http.StatusConflict)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var req OpsBasePublishRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Expected JSON body", http.StatusBadRequest)
		return
	}
	req.CandidateID = strings.TrimSpace(req.CandidateID)
	if req.CandidateID == "" {
		http.Error(w, "candidate_id is required", http.StatusBadRequest)
		return
	}

	draft, err := b.Store.GetDraft(req.CandidateID)
	if err != nil {
		switch {
		case errors.Is(err, opsbase.ErrCandidateNotFound):
			http.Error(w, "Local nomination draft not found", http.StatusNotFound)
		case errors.Is(err, opsbase.ErrInvalidCandidate):
			http.Error(w, err.Error(), http.StatusBadRequest)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	snap, err := b.loadSnapshot(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}

	var assessment *opsbase.CandidateAssessment
	if idx := slices.IndexFunc(snap.kits, func(k m.OpsBaseKit) bool { return k.ID == draft.KitID }); idx >= 0 {
		kit := snap.kits[idx]
		if stale, reason := opsbase.ReconcileCandidateRevision(&draft, kit.Revision); stale {
			http.Error(w, reason, http.StatusConflict)
			return
		}
		assessment = &opsbase.CandidateAssessment{
			Demand:    kit.Demand,
			Readiness: kit.Readiness,
			Risk:      kit.Risk,
		}
	}

	published, relPath, err := b.Store.PublishToGitRepo(b.RepoDir, draft.ID, assessment, nil)
	if err != nil {
		switch {
		case errors.Is(err, opsbase.ErrInvalidCandidate), errors.Is(err, opsbase.ErrUnsafePayload):
			http.Error(w, err.Error(), http.StatusBadRequest)
		case errors.Is(err, opsbase.ErrPathEscape), errors.Is(err, opsbase.ErrSymlinkRejected):
			http.Error(w, err.Error(), http.StatusForbidden)
		default:
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
		return
	}

	afterSnap, err := b.loadSnapshot(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	_ = json.NewEncoder(w).Encode(OpsBasePublishResponse{
		Message:   fmt.Sprintf("Published migration candidate %s to %s (draft_only=false; Git review required before Server deployment).", published.ID, relPath),
		DraftOnly: false,
		RepoPath:  relPath,
		Candidate: published,
		Kits:      afterSnap.kits,
	})
}

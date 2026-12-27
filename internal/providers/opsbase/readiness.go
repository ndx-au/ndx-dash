package opsbase

import (
	"slices"
	"strings"
	"unicode"

	"github.com/ndx-au/ndx-dash/internal/model"
)

// DeployedKitRef represents Stage-3 live deployment evidence observed directly on a Sentinel Server.
type DeployedKitRef struct {
	TargetID         string
	TargetName       string
	KitID            string
	Namespace        string
	KitName          string
	DisplayName      string
	Revision         string
	TestedRevision   string
	ValidationStatus string
	TestStatus       string
	TestCount        int
	LoadError        string
	Origins          []string
	SecretRefs       []string
	Stores           []string
	Triggers         []string
}

// CorrelateInput collects observations across all three Yin-Yang lifecycle stages
// plus local draft and Git-published nominations.
type CorrelateInput struct {
	Pulses          []model.KitPulse
	Repo            *RepoSnapshot
	Deployed        []DeployedKitRef
	DraftCandidates []model.MigrationCandidate
	GitCandidates   []model.MigrationCandidate
}

type kitAccumulator struct {
	kit               model.OpsBaseKit
	originCount       int
	secretRefCount    int
	storeCount        int
	scheduledDemand   bool
	sharedDemand      bool
	usageKnown        bool
	runs              int
	successful        int
	activeDays        int
	validationStatus  string
	testStatus        string
	testCount         int
	publicationState  string
	loadError         string
	hasMetadata       bool
	hasGit            bool
	hasDeployed       bool
	candidateStale    bool
	overlapNormalized string
}

// Correlate merges Stage-1 Companion pulses, Stage-2 Git Ops-Base kits, Stage-3
// live Sentinel Server deployments, and local draft / Git nominations into a
// deterministically sorted slice of model.OpsBaseKit.
//
// Demand, Readiness, and Risk are always evaluated independently and never
// collapsed into a single opaque numeric score.
func Correlate(input CorrelateInput) []model.OpsBaseKit {
	byKey := map[string]*kitAccumulator{}
	// Index canonical kit ID -> keys for merging Stage 2 / Stage 3 / nominations.
	idToKeys := map[string][]string{}

	addKey := func(key, kitID string) *kitAccumulator {
		if acc, ok := byKey[key]; ok {
			return acc
		}
		ns, kn := splitKitID(kitID)
		acc := &kitAccumulator{
			kit: model.OpsBaseKit{
				ID:        kitID,
				Namespace: ns,
				Name:      kn,
				Stage:     model.StagePersonal,
			},
		}
		byKey[key] = acc
		idToKeys[kitID] = appendUnique(idToKeys[kitID], key)
		return acc
	}

	// 1. Stage-2 Git Ops-Base kits (always StageShared unless later matched by Stage-3 Deployed).
	if input.Repo != nil {
		for _, gk := range input.Repo.Kits {
			id := strings.TrimSpace(gk.ID)
			if id == "" {
				continue
			}
			acc := addKey(id, id)
			acc.hasGit = true
			acc.hasMetadata = true
			acc.kit.Stage = model.StageShared
			acc.kit.SourceLabel = SourceLabelGitReviewed
			if gk.Namespace != "" {
				acc.kit.Namespace = gk.Namespace
			}
			if gk.Name != "" {
				acc.kit.Name = gk.Name
			}
			if gk.PublisherID != "" {
				acc.kit.PublisherID = gk.PublisherID
			}
			if gk.Revision != "" {
				acc.kit.Revision = gk.Revision
			}
			if gk.TestedRevision != "" {
				acc.kit.TestedRevision = gk.TestedRevision
			}
			if gk.ValidationStatus != "" {
				acc.validationStatus = gk.ValidationStatus
			}
			if gk.TestStatus != "" {
				acc.testStatus = gk.TestStatus
			}
			if gk.TestCount > acc.testCount {
				acc.testCount = gk.TestCount
			}
			acc.originCount = max(acc.originCount, len(gk.Origins))
			acc.secretRefCount = max(acc.secretRefCount, len(gk.SecretRefs))
			acc.storeCount = max(acc.storeCount, len(gk.Stores))
			acc.scheduledDemand = acc.scheduledDemand || gk.ScheduledDemand
			acc.sharedDemand = acc.sharedDemand || gk.SharedDemand
			acc.kit.GitRepo = firstNonEmpty(gk.GitRepo, input.Repo.RepoName)
			acc.kit.GitBranch = firstNonEmpty(gk.GitBranch, input.Repo.Branch)
			if gk.LoadError != "" {
				acc.loadError = gk.LoadError
			}
		}
	}

	// 2. Stage-3 live Sentinel Server deployments (the ONLY evidence that promotes Stage to StageDeployed).
	for _, dep := range input.Deployed {
		id := strings.TrimSpace(dep.KitID)
		if id == "" && dep.Namespace != "" && dep.KitName != "" {
			id = dep.Namespace + "." + dep.KitName
		}
		if id == "" {
			id = strings.TrimSpace(dep.KitName)
		}
		if id == "" {
			continue
		}
		acc := addKey(id, id)
		acc.hasDeployed = true
		acc.hasMetadata = true
		acc.kit.Stage = model.StageDeployed
		acc.kit.SourceLabel = SourceLabelLiveServer
		if dep.Namespace != "" {
			acc.kit.Namespace = dep.Namespace
		}
		if dep.DisplayName != "" {
			acc.kit.Name = dep.DisplayName
		} else if acc.kit.Name == "" && dep.KitName != "" {
			acc.kit.Name = dep.KitName
		}
		if dep.Revision != "" {
			acc.kit.Revision = dep.Revision
		}
		if dep.TestedRevision != "" {
			acc.kit.TestedRevision = dep.TestedRevision
		}
		if dep.ValidationStatus != "" {
			acc.validationStatus = dep.ValidationStatus
		}
		if dep.TestStatus != "" {
			acc.testStatus = dep.TestStatus
		}
		if dep.TestCount > acc.testCount {
			acc.testCount = dep.TestCount
		}
		if dep.LoadError != "" {
			acc.loadError = dep.LoadError
		}
		acc.originCount = max(acc.originCount, len(dep.Origins))
		acc.secretRefCount = max(acc.secretRefCount, len(dep.SecretRefs))
		acc.storeCount = max(acc.storeCount, len(dep.Stores))
		if len(dep.Triggers) > 0 {
			acc.scheduledDemand = true
		}
		targetLabel := firstNonEmpty(dep.TargetName, dep.TargetID)
		if targetLabel != "" {
			acc.kit.DeployedTargets = appendUnique(acc.kit.DeployedTargets, targetLabel)
		}
	}

	// 3. Stage-1 opted-in Companion pulses.
	// Deduplicate by (PublisherID, KitID) taking the highest Sequence / latest ObservedAt.
	type pulseKey struct{ pub, kit string }
	latestPulses := map[pulseKey]model.KitPulse{}
	publishersByKitID := map[string][]string{}
	for _, p := range input.Pulses {
		kitID := strings.TrimSpace(p.KitID)
		if kitID == "" {
			continue
		}
		pub := strings.TrimSpace(p.PublisherID)
		pk := pulseKey{pub: pub, kit: kitID}
		if prev, ok := latestPulses[pk]; ok {
			if p.Sequence < prev.Sequence || (p.Sequence == prev.Sequence && p.ObservedAt.Before(prev.ObservedAt)) {
				continue
			}
		}
		latestPulses[pk] = p
		publishersByKitID[kitID] = appendUnique(publishersByKitID[kitID], pub)
	}

	// Sort pulse keys deterministically before merging.
	pkeys := make([]pulseKey, 0, len(latestPulses))
	for pk := range latestPulses {
		pkeys = append(pkeys, pk)
	}
	slices.SortFunc(pkeys, func(a, b pulseKey) int {
		if c := strings.Compare(a.kit, b.kit); c != 0 {
			return c
		}
		return strings.Compare(a.pub, b.pub)
	})

	for _, pk := range pkeys {
		p := latestPulses[pk]
		kitID := strings.TrimSpace(p.KitID)
		var acc *kitAccumulator
		if existing, hasCanonical := byKey[kitID]; hasCanonical {
			// Merge into Stage 2 / Stage 3 entry when kit ID matches.
			acc = existing
		} else {
			key := kitID
			if len(publishersByKitID[kitID]) > 1 && pk.pub != "" {
				// Distinct publishers sharing an un-namespaced kit ID stay distinct so overlap is visible.
				key = pk.pub + ":" + kitID
			}
			acc = addKey(key, kitID)
			if key != kitID {
				acc.kit.ID = key
			}
			acc.kit.Stage = model.StagePersonal
			acc.kit.SourceLabel = SourceLabelCompanionPulse
		}

		pCopy := p
		acc.kit.Pulse = &pCopy
		acc.hasMetadata = true
		if acc.kit.Namespace == "" && p.Namespace != "" {
			acc.kit.Namespace = p.Namespace
		}
		if (acc.kit.Name == "" || acc.kit.Name == acc.kit.ID) && p.Name != "" {
			acc.kit.Name = p.Name
		}
		if acc.kit.PublisherID == "" && p.PublisherID != "" {
			acc.kit.PublisherID = p.PublisherID
		}
		// Only overwrite revision/test metadata from pulse when Stage 1 (or when Stage 2/3 lacked it).
		if !acc.hasGit && !acc.hasDeployed {
			if p.Revision != "" {
				acc.kit.Revision = p.Revision
			}
			if p.TestedRevision != "" {
				acc.kit.TestedRevision = p.TestedRevision
			}
			if p.ValidationStatus != "" {
				acc.validationStatus = p.ValidationStatus
			}
			if p.TestStatus != "" {
				acc.testStatus = p.TestStatus
			}
			if p.TestCount > acc.testCount {
				acc.testCount = p.TestCount
			}
		} else {
			if acc.kit.Revision == "" && p.Revision != "" {
				acc.kit.Revision = p.Revision
			}
			if acc.kit.TestedRevision == "" && p.TestedRevision != "" {
				acc.kit.TestedRevision = p.TestedRevision
			}
			if acc.validationStatus == "" && p.ValidationStatus != "" {
				acc.validationStatus = p.ValidationStatus
			}
			if acc.testStatus == "" && p.TestStatus != "" {
				acc.testStatus = p.TestStatus
			}
		}
		if p.UsageKnown {
			acc.usageKnown = true
			acc.runs += p.Runs
			acc.successful += p.Successful
			acc.activeDays = max(acc.activeDays, p.ActiveDays)
		}
		acc.originCount = max(acc.originCount, p.OriginCount)
		acc.secretRefCount = max(acc.secretRefCount, p.SecretRefCount)
		acc.storeCount = max(acc.storeCount, p.StoreCount)
		acc.scheduledDemand = acc.scheduledDemand || p.ScheduledDemand
		acc.sharedDemand = acc.sharedDemand || p.SharedDemand
		if p.PublicationState != "" {
			acc.publicationState = p.PublicationState
		}
	}

	// 4. Attach local draft and Git-published nominations.
	var allCandidates []model.MigrationCandidate
	allCandidates = append(allCandidates, input.DraftCandidates...)
	if input.Repo != nil {
		allCandidates = append(allCandidates, input.Repo.Nominations...)
	}
	allCandidates = append(allCandidates, input.GitCandidates...)

	for _, cand := range allCandidates {
		target := matchCandidateAccumulator(byKey, idToKeys, cand)
		if target == nil {
			continue
		}
		cCopy := cand
		// Prefer published Git nominations over local drafts if both exist for the same kit,
		// unless the newer draft targets the current revision while the older published one is stale.
		if target.kit.Candidate != nil {
			existing := target.kit.Candidate
			existingStale := IsCandidateStale(existing, target.kit.Revision)
			incomingStale := IsCandidateStale(&cCopy, target.kit.Revision)
			if !existing.DraftOnly && cCopy.DraftOnly && !existingStale {
				continue
			}
			if existing.DraftOnly == cCopy.DraftOnly && !existingStale && incomingStale {
				continue
			}
			if existing.DraftOnly == cCopy.DraftOnly && existingStale == incomingStale && existing.UpdatedAt.After(cCopy.UpdatedAt) {
				continue
			}
		}
		target.kit.Candidate = &cCopy
	}

	// 5. Overlap detection across distinct kit IDs / publishers / repos sharing normalized names.
	normGroups := map[string][]string{}
	for key, acc := range byKey {
		norm := normalizeOverlapName(acc.kit.ID, acc.kit.Name)
		acc.overlapNormalized = norm
		if norm != "" {
			normGroups[norm] = append(normGroups[norm], key)
		}
	}
	for _, keys := range normGroups {
		if len(keys) < 2 {
			continue
		}
		slices.Sort(keys)
		for _, k := range keys {
			acc := byKey[k]
			for _, otherKey := range keys {
				if otherKey == k {
					continue
				}
				other := byKey[otherKey]
				acc.kit.OverlapKitIDs = appendUnique(acc.kit.OverlapKitIDs, other.kit.ID)
			}
			slices.Sort(acc.kit.OverlapKitIDs)
		}
	}

	// 6. Compute three independent assessments (Demand, Readiness, Risk) + revision invalidation.
	out := make([]model.OpsBaseKit, 0, len(byKey))
	for _, acc := range byKey {
		// Enforce honest stage & source label.
		switch {
		case acc.hasDeployed:
			acc.kit.Stage = model.StageDeployed
			acc.kit.SourceLabel = SourceLabelLiveServer
			slices.Sort(acc.kit.DeployedTargets)
		case acc.hasGit:
			acc.kit.Stage = model.StageShared
			acc.kit.SourceLabel = SourceLabelGitReviewed
		default:
			acc.kit.Stage = model.StagePersonal
			acc.kit.SourceLabel = SourceLabelCompanionPulse
		}

		// Revision invalidation on attached nomination.
		if acc.kit.Candidate != nil && IsCandidateStale(acc.kit.Candidate, acc.kit.Revision) {
			acc.candidateStale = true
			c := *acc.kit.Candidate
			c.State = model.MigrationSuperseded
			acc.kit.Candidate = &c
		}

		acc.kit.Demand = assessDemand(acc)
		readiness, testsMatch := assessReadiness(acc)
		acc.kit.TestsMatchRevision = testsMatch
		acc.kit.Readiness = readiness
		acc.kit.Risk = assessRisk(acc)

		out = append(out, acc.kit)
	}

	// 7. Deterministic sort keeping High-Demand + ReviewRequired/Elevated kits prominent.
	slices.SortFunc(out, func(a, b model.OpsBaseKit) int {
		if c := demandRank(b.Demand) - demandRank(a.Demand); c != 0 {
			return c
		}
		if c := riskRank(b.Risk) - riskRank(a.Risk); c != 0 {
			return c
		}
		if c := strings.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return strings.Compare(a.PublisherID, b.PublisherID)
	})
	return out
}

func matchCandidateAccumulator(byKey map[string]*kitAccumulator, idToKeys map[string][]string, cand model.MigrationCandidate) *kitAccumulator {
	// Exact composite key first (publisher:kit).
	if cand.PublisherID != "" {
		if acc, ok := byKey[cand.PublisherID+":"+cand.KitID]; ok {
			return acc
		}
	}
	if acc, ok := byKey[cand.KitID]; ok {
		return acc
	}
	if keys := idToKeys[cand.KitID]; len(keys) > 0 {
		for _, k := range keys {
			if acc := byKey[k]; acc != nil && (cand.PublisherID == "" || acc.kit.PublisherID == cand.PublisherID) {
				return acc
			}
		}
		return byKey[keys[0]]
	}
	return nil
}

func assessDemand(acc *kitAccumulator) model.DemandLevel {
	overlaps := len(acc.kit.OverlapKitIDs)
	if !acc.usageKnown && !acc.scheduledDemand && !acc.sharedDemand && overlaps == 0 {
		return model.DemandUnknown
	}
	if (acc.usageKnown && (acc.runs >= 20 || acc.activeDays >= 7)) ||
		(acc.scheduledDemand && acc.sharedDemand) ||
		(acc.usageKnown && acc.runs >= 10 && (acc.scheduledDemand || acc.sharedDemand || overlaps > 0)) {
		return model.DemandHigh
	}
	if (acc.usageKnown && (acc.runs >= 5 || acc.activeDays >= 3)) ||
		acc.scheduledDemand || acc.sharedDemand || overlaps > 0 {
		return model.DemandMedium
	}
	return model.DemandLow
}

func assessReadiness(acc *kitAccumulator) (model.ReadinessLevel, bool) {
	rev := strings.TrimSpace(acc.kit.Revision)
	testedRev := strings.TrimSpace(acc.kit.TestedRevision)
	testPass := isStatusPass(acc.testStatus)
	valPass := isStatusPass(acc.validationStatus)
	testFail := isStatusFail(acc.testStatus)
	valFail := isStatusFail(acc.validationStatus)

	// Revision-bound qualification: TestsMatchRevision MUST be false whenever
	// Revision != TestedRevision, even if TestStatus == "pass".
	testsMatch := rev != "" && testedRev != "" && rev == testedRev && testPass

	if acc.loadError != "" || testFail || valFail || acc.candidateStale {
		return model.ReadinessNeedsWork, testsMatch
	}
	if !testsMatch {
		if testedRev != "" && rev != "" && testedRev != rev {
			return model.ReadinessNeedsWork, false
		}
		if acc.kit.Stage == model.StagePersonal && acc.testStatus == "" && acc.validationStatus == "" {
			return model.ReadinessDraft, false
		}
		if rev == "" && acc.testStatus == "" && acc.validationStatus == "" {
			return model.ReadinessUnknown, false
		}
		return model.ReadinessNeedsWork, false
	}
	if !valPass {
		return model.ReadinessNeedsWork, testsMatch
	}

	// Stage >= Shared (or published) required for full ReadinessReady.
	published := acc.kit.Stage == model.StageShared ||
		acc.kit.Stage == model.StageDeployed ||
		strings.EqualFold(acc.publicationState, "published") ||
		strings.EqualFold(acc.publicationState, "shared") ||
		(acc.kit.Candidate != nil && !acc.kit.Candidate.DraftOnly && !acc.candidateStale)

	if !published {
		return model.ReadinessDraft, testsMatch
	}
	return model.ReadinessReady, testsMatch
}

func assessRisk(acc *kitAccumulator) model.RiskLevel {
	unresolvedFailures := acc.usageKnown && acc.runs > 0 && acc.successful < acc.runs && (acc.runs-acc.successful)*4 >= acc.runs
	if !acc.hasMetadata && acc.originCount == 0 && acc.secretRefCount == 0 && acc.storeCount == 0 && acc.loadError == "" {
		return model.RiskUnknown
	}
	if acc.loadError != "" || unresolvedFailures ||
		(acc.originCount > 0 && acc.secretRefCount > 0) ||
		acc.secretRefCount >= 2 || acc.originCount >= 3 {
		return model.RiskHigh
	}
	if acc.originCount > 0 || acc.secretRefCount > 0 || acc.storeCount > 0 {
		return model.RiskMedium
	}
	return model.RiskLow
}

// ReadinessCategory returns a plain-English category (Ready, Incomplete, Blocked, Unknown)
// for UI/TUI presentation alongside model.ReadinessLevel.
func ReadinessCategory(kit model.OpsBaseKit) string {
	switch kit.Readiness {
	case model.ReadinessReady:
		return "Ready"
	case model.ReadinessNeedsWork:
		if !kit.TestsMatchRevision && kit.TestedRevision != "" && kit.Revision != "" && kit.TestedRevision != kit.Revision {
			return "Blocked"
		}
		if kit.Candidate != nil && kit.Candidate.State == model.MigrationSuperseded {
			return "Blocked"
		}
		if kit.Pulse != nil && (isStatusFail(kit.Pulse.TestStatus) || isStatusFail(kit.Pulse.ValidationStatus)) {
			return "Blocked"
		}
		return "Incomplete"
	case model.ReadinessDraft:
		return "Incomplete"
	default:
		return "Unknown"
	}
}

// RiskCategory returns a plain-English risk label (ReviewRequired, Elevated, Standard, Unknown)
// alongside model.RiskLevel.
func RiskCategory(level model.RiskLevel) string {
	switch level {
	case model.RiskHigh:
		return "ReviewRequired"
	case model.RiskMedium:
		return "Elevated"
	case model.RiskLow:
		return "Standard"
	default:
		return "Unknown"
	}
}

func isStatusPass(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "pass", "passed", "ok", "valid":
		return true
	default:
		return false
	}
}

func isStatusFail(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fail", "failed", "error", "blocked", "stale":
		return true
	default:
		return false
	}
}

func normalizeOverlapName(id, displayName string) string {
	base := strings.TrimSpace(id)
	if idx := strings.LastIndex(base, ":"); idx >= 0 {
		base = base[idx+1:]
	}
	if _, after, ok := strings.Cut(base, "."); ok && after != "" {
		base = after
	}
	if base == "" {
		base = displayName
	}
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func demandRank(d model.DemandLevel) int {
	switch d {
	case model.DemandHigh:
		return 3
	case model.DemandMedium:
		return 2
	case model.DemandLow:
		return 1
	default:
		return 0
	}
}

func riskRank(r model.RiskLevel) int {
	switch r {
	case model.RiskHigh:
		return 3
	case model.RiskMedium:
		return 2
	case model.RiskLow:
		return 1
	default:
		return 0
	}
}

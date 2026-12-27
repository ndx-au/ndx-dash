package opsbase

import (
	"fmt"
	"slices"
	"strings"

	"github.com/ndx-au/ndx-dash/internal/model"
)

// PreflightOptions supplies optional explicit mesh direction parameters for read-only
// NDX-IP :why evaluation alongside capability checks.
type PreflightOptions struct {
	From    string
	To      string
	Service string
	WhyEval func(from, to, service string) model.AdmissionExplain
}

// EvaluatePreflight performs a strictly read-only graduation preflight comparing
// kit requirements against destination Sentinel Server capabilities, revision-bound
// test qualification, and optional read-only NDX-IP :why grant evaluation.
// It never mutates Sentinel Server configuration or NDX-IP network policy.
func EvaluatePreflight(
	kit model.OpsBaseKit,
	dest model.SentinelInstance,
	whyEval func(from, to, service string) model.AdmissionExplain,
) model.GraduationPreflight {
	return EvaluatePreflightWithOptions(kit, dest, PreflightOptions{WhyEval: whyEval})
}

// EvaluatePreflightWithOptions evaluates read-only server graduation preflight with
// optional explicit NDX-IP :why direction parameters.
func EvaluatePreflightWithOptions(
	kit model.OpsBaseKit,
	dest model.SentinelInstance,
	opts PreflightOptions,
) model.GraduationPreflight {
	pf := model.GraduationPreflight{
		KitID:               kit.ID,
		DestinationTargetID: dest.TargetID,
		Checks:              []model.PreflightCheck{},
		Ready:               true,
	}

	addCheck := func(name, status, detail string) {
		pf.Checks = append(pf.Checks, model.PreflightCheck{
			Name:   name,
			Status: status,
			Detail: detail,
		})
		switch status {
		case "blocked", "missing", "fail":
			pf.Ready = false
		}
	}

	// 1. Destination target must be a healthy, ready Sentinel Server (not Companion).
	switch {
	case strings.EqualFold(dest.Edition, "companion"):
		addCheck("destination_server", "blocked",
			"Destination target is a Sentinel Companion; graduation requires a Sentinel Server.")
	case !dest.Healthy || !dest.Ready:
		detail := "Destination Sentinel Server is not healthy/ready."
		if dest.Error != "" {
			detail += " (" + dest.Error + ")"
		}
		addCheck("destination_server", "blocked", detail)
	default:
		addCheck("destination_server", "pass",
			fmt.Sprintf("Destination Sentinel Server %s is healthy and ready.", firstNonEmpty(dest.Name, dest.TargetID)))
	}

	// 2. Revision-bound test qualification.
	switch {
	case strings.TrimSpace(kit.Revision) == "":
		addCheck("revision_tests", "missing",
			"Kit revision is unknown; pin an immutable revision and run revision-bound tests before graduation.")
	case !kit.TestsMatchRevision || kit.TestedRevision != kit.Revision:
		addCheck("revision_tests", "blocked",
			fmt.Sprintf("Tested revision (%s) does not match current revision (%s); re-run validation and tests for %s.",
				firstNonEmpty(kit.TestedRevision, "none"), kit.Revision, kit.Revision))
	case kit.Candidate != nil && IsCandidateStale(kit.Candidate, kit.Revision):
		addCheck("revision_tests", "blocked",
			fmt.Sprintf("Migration nomination is bound to %s, but observed kit revision is %s; reassess nomination.",
				kit.Candidate.Revision, kit.Revision))
	case kit.Readiness == model.ReadinessNeedsWork:
		addCheck("revision_tests", "blocked",
			"Kit has unresolved validation, test, or load errors on the current revision.")
	default:
		addCheck("revision_tests", "pass",
			fmt.Sprintf("Passing tests are bound to revision %s.", kit.Revision))
	}

	// 3. Destination Sentinel Server capabilities (read-only inspection).
	caps := dest.Capabilities
	needsScheduled := (kit.Pulse != nil && kit.Pulse.ScheduledDemand) ||
		candidateRequestsCap(kit.Candidate, "triggers.dynamic", "scheduled_triggers")
	needsHTTP := (kit.Pulse != nil && kit.Pulse.OriginCount > 0) ||
		candidateRequestsCap(kit.Candidate, "outbound.http")
	needsSecrets := (kit.Pulse != nil && kit.Pulse.SecretRefCount > 0) ||
		candidateRequestsCap(kit.Candidate, "outbound.secrets")

	if needsScheduled {
		if caps["triggers.dynamic"] {
			addCheck("capability:triggers.dynamic", "pass",
				"Destination server supports dynamic/scheduled triggers (triggers.dynamic).")
		} else {
			addCheck("capability:triggers.dynamic", "missing",
				"Kit requires scheduled triggers, but destination server does not advertise triggers.dynamic.")
		}
	}
	if needsHTTP {
		if caps["outbound.http"] {
			addCheck("capability:outbound.http", "pass",
				"Destination server supports outbound HTTP (outbound.http).")
		} else {
			addCheck("capability:outbound.http", "missing",
				"Kit declares outbound origins, but destination server does not advertise outbound.http.")
		}
	}
	if needsSecrets {
		if caps["outbound.secrets"] {
			addCheck("capability:outbound.secrets", "pass",
				"Destination server supports secret references (outbound.secrets).")
		} else {
			addCheck("capability:outbound.secrets", "missing",
				"Kit declares secret references, but destination server does not advertise outbound.secrets.")
		}
	}

	if caps["execution.history.durable"] || dest.LedgerAvailable {
		addCheck("capability:execution.history.durable", "pass",
			"Destination server provides durable execution history.")
	} else {
		addCheck("capability:execution.history.durable", "missing",
			"Destination server does not advertise execution.history.durable or an available ledger.")
	}

	// Check any additional explicitly requested capabilities on the candidate.
	if kit.Candidate != nil {
		checked := map[string]bool{
			"triggers.dynamic":          true,
			"scheduled_triggers":        true,
			"outbound.http":             true,
			"outbound.secrets":          true,
			"execution.history.durable": true,
			"durable_ledger":            true,
		}
		for _, reqCap := range kit.Candidate.RequestedCapabilities {
			reqCap = strings.TrimSpace(reqCap)
			if reqCap == "" || checked[reqCap] || strings.HasPrefix(reqCap, "mesh:") || strings.HasPrefix(reqCap, "service:") {
				continue
			}
			checked[reqCap] = true
			if caps[reqCap] {
				addCheck("capability:"+reqCap, "pass",
					fmt.Sprintf("Destination server advertises required capability %s.", reqCap))
			} else {
				addCheck("capability:"+reqCap, "missing",
					fmt.Sprintf("Destination server does not advertise required capability %s.", reqCap))
			}
		}
	}

	// 4. Read-only NDX-IP :why grant check (never mutates NDX-IP policy!).
	if opts.WhyEval != nil {
		from, to, service := resolveWhyTarget(kit, dest, opts)
		explain := opts.WhyEval(from, to, service)
		if explain.Allowed {
			addCheck("ndxip_grant", "pass",
				fmt.Sprintf("NDX-IP :why confirms active grant for %s -> %s / %s (%s).", from, to, service, explain.Verdict))
		} else {
			status := "missing"
			if explain.Verdict == "Revoked" || explain.Verdict == "Stale" {
				status = "blocked"
			}
			reason := strings.TrimSpace(explain.Reason)
			if reason == "" {
				reason = "No active admission grant."
			}
			addCheck("ndxip_grant", status,
				fmt.Sprintf("NDX-IP :why returned %s for %s -> %s / %s (%s). Create/authorize service grant via normal NDX-IP governance.",
					firstNonEmpty(explain.Verdict, "Denied"), from, to, service, reason))
		}
	}

	return pf
}

func candidateRequestsCap(c *model.MigrationCandidate, names ...string) bool {
	if c == nil {
		return false
	}
	for _, want := range names {
		if slices.Contains(c.RequestedCapabilities, want) {
			return true
		}
	}
	return false
}

func resolveWhyTarget(kit model.OpsBaseKit, dest model.SentinelInstance, opts PreflightOptions) (from, to, service string) {
	from = strings.TrimSpace(opts.From)
	to = strings.TrimSpace(opts.To)
	service = strings.TrimSpace(opts.Service)

	if from == "" {
		from = firstNonEmpty(dest.TargetID, dest.Name, "destination-server")
	}
	if kit.Candidate != nil && (to == "" || service == "") {
		for _, capName := range kit.Candidate.RequestedCapabilities {
			if rest, ok := strings.CutPrefix(capName, "mesh:"); ok {
				if t, s, hasSlash := strings.Cut(rest, "/"); hasSlash {
					if to == "" {
						to = strings.TrimSpace(t)
					}
					if service == "" {
						service = strings.TrimSpace(s)
					}
				}
			} else if rest, ok := strings.CutPrefix(capName, "service:"); ok {
				if t, s, hasSlash := strings.Cut(rest, "/"); hasSlash {
					if to == "" {
						to = strings.TrimSpace(t)
					}
					if service == "" {
						service = strings.TrimSpace(s)
					}
				}
			}
		}
	}
	if to == "" {
		to = firstNonEmpty(kit.Namespace, kit.ID, "target-service")
	}
	if service == "" {
		service = firstNonEmpty(kit.ID, kit.Name, "https")
	}
	return from, to, service
}

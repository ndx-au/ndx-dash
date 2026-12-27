// Package console shares source selection and presentation between CLI and TUI.
package console

import (
	"fmt"
	"strings"
	"time"

	"github.com/ndx-au/ndx-dash/internal/capabilities"
	"github.com/ndx-au/ndx-dash/internal/hints"
	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
	"github.com/ndx-au/ndx-dash/internal/providers/ndxip"
)

type Source struct {
	Demo        *demo.Provider
	Live        *ndxip.Collector
	Reviewer    capabilities.ApprovalReviewer
	Bundle, Pin string
}

func Practice() Source {
	d := demo.New(1, nil)
	return Source{Demo: d, Reviewer: d.Registry().ApprovalReviewer}
}

func (s Source) Read(q *m.Query) (ndxip.Observation, error) {
	if s.Demo != nil {
		if q != nil {
			return s.Demo.Explain(*q), nil
		}
		return s.Demo.Topology(), nil
	}
	if s.Live != nil {
		if q != nil {
			return s.Live.Explain(*q, time.Now()), nil
		}
		return s.Live.Topology(), nil
	}
	if q != nil {
		return ndxip.InspectQuery(s.Bundle, s.Pin, time.Now(), *q)
	}
	return ndxip.InspectBundle(s.Bundle, s.Pin, time.Now())
}

type Report struct {
	Provenance                                              m.Provenance
	Source, Banner, Freshness, Verification, VerifiedQuorum string
	Authority, Viewer                                       string
	DirectoryEndpoints                                      []string
	Generation                                              uint64
	SnapshotAge                                             time.Duration
	DirectoryReachable                                      bool
	PeerCount, ServiceCount, EdgeCount                      int
	Expiry                                                  []m.ExpiryItem
	Warnings                                                []string
}

func Status(o ndxip.Observation) Report {
	v := o.Value
	verify := [...]string{m.Unverified: "Unverified", m.Verified: "Verified", m.Failed: "Failed", m.NotApplicable: "N/A"}
	return Report{
		Provenance: o.Provenance, Source: []string{"Unknown", "DEMO", "OFFLINE", "LIVE"}[o.Provenance.SourceKind], Banner: o.Banner,
		Freshness:    []string{"Unknown", "Fresh", "Stale"}[o.Freshness],
		Verification: verify[o.Verification], VerifiedQuorum: verify[v.Quorum.Verification],
		Authority: v.Authority, Viewer: v.Viewer, DirectoryEndpoints: v.DirectoryEndpoints,
		Generation:         v.Generation,
		SnapshotAge:        o.SnapshotAge,
		DirectoryReachable: v.Quorum.Reachable,
		PeerCount:          len(v.Peers), ServiceCount: len(v.Services), EdgeCount: len(v.Edges),
		Expiry: v.Expiry, Warnings: v.Warnings,
	}
}

func Overview(o ndxip.Observation) string {
	r := Status(o)
	reach := fmt.Sprint(r.DirectoryReachable)
	if r.Source == "OFFLINE" {
		reach = "not probed (offline file)"
	}
	dir := "local file"
	if len(r.DirectoryEndpoints) > 0 {
		dir = strings.Join(r.DirectoryEndpoints, ", ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Mesh Snapshot · Generation %d   Age %s   %s\n", r.Generation, r.SnapshotAge.Round(time.Second), r.Freshness)
	fmt.Fprintf(&b, "Signature Verification  %s\n", r.Verification)
	fmt.Fprintf(&b, "Directory Reachable     %s (%s)\n", reach, dir)
	fmt.Fprintf(&b, "Verified Quorum         %s\n", r.VerifiedQuorum)
	fmt.Fprintf(&b, "Data Source             %s · %s / %s\n", r.Source, r.Provenance.ProfileID, r.Provenance.InstanceID)
	if r.Viewer != "" {
		fmt.Fprintf(&b, "Scope / Viewer          %s\n", r.Viewer)
	}
	if r.Authority != "" {
		fmt.Fprintf(&b, "Authority               %s\n", r.Authority)
	}
	fmt.Fprintf(&b, "\nInventory: %d peers   %d services   %d grants", r.PeerCount, r.ServiceCount, r.EdgeCount)
	return b.String()
}

func DNS(v m.Topology) string {
	var b strings.Builder
	b.WriteString("Mesh DNS discovery (finding a peer does NOT grant service access)\n")
	if v.Viewer != "" {
		fmt.Fprintf(&b, "Scope: %s", v.Viewer)
		if v.Authority != "" {
			fmt.Fprintf(&b, " · %s", v.Authority)
		}
		b.WriteByte('\n')
	}
	for _, d := range v.DNS {
		target := d.TargetDisplay()
		if d.TargetName != "" && d.Target != "" && d.TargetName != d.Target {
			target = fmt.Sprintf("%s (%s)", d.TargetName, m.ShortDeviceID(d.Target))
		}
		fmt.Fprintf(&b, "  %s -> %s\n", d.Name, target)
	}
	return b.String()
}

func Peers(v m.Topology) string {
	var b strings.Builder
	for _, p := range v.Peers {
		label := p.DisplayName()
		if p.Name != "" && p.Name != p.ID {
			label = fmt.Sprintf("%s (%s)", p.Name, p.ShortID())
		}
		fmt.Fprintf(&b, "Site %-10s %s\n", p.SiteID, label)
	}
	b.WriteString(DNS(v))
	for _, s := range v.Services {
		provider := s.Provider
		for _, p := range v.Peers {
			if p.ID == s.Provider {
				provider = p.DisplayName()
				break
			}
		}
		fmt.Fprintf(&b, "Service %s:%d on %s\n", s.Name, s.Port, provider)
	}
	b.WriteString("Directional grants (use :why for current authorization)\n")
	for _, g := range v.Edges {
		state := "recorded"
		if g.Revoked {
			state = "Revoked"
		}
		fmt.Fprintf(&b, "  %s -> %s  %s [%s]\n", g.FromDisplay(), g.ToDisplay(), g.Service, state)
	}
	return b.String()
}

func Radar(o ndxip.Observation) string {
	var b strings.Builder
	b.WriteString("Trust, certificate, grant, and relay expiries\n")
	if o.Value.Authority != "" {
		fmt.Fprintf(&b, "Authority: %s\n", o.Value.Authority)
	}
	for _, e := range o.Value.Expiry {
		left := e.Remaining(o.ObservedAt).Round(time.Second)
		label := left.String()
		if left <= 0 {
			label = "EXPIRED"
		}
		if e.Subject != "" {
			fmt.Fprintf(&b, "  %-18s %-32s %s\n", e.Name, e.Subject, label)
		} else {
			fmt.Fprintf(&b, "  %-22s %s\n", e.Name, label)
		}
	}
	return b.String()
}

func Why(a m.AdmissionExplain) string {
	return WhyFor("", "", "", a)
}

func WhyFor(from, to, service string, a m.AdmissionExplain) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", a.Verdict, a.PlainEnglish(from, to, service))
	for _, c := range a.Checks {
		mark := "FAIL"
		if c.Passed {
			mark = "PASS"
		}
		fmt.Fprintf(&b, "  %s  %-18s %s\n", mark, c.Name, m.CheckSummary(c.Name, c.Passed))
	}
	return b.String()
}

func Hint(id string, a m.AdmissionExplain) hints.Hint {
	switch a.Verdict {
	case "Stale":
		id = "mesh.stale"
	case "Revoked":
		id = "mesh.revoked"
	}
	for _, h := range hints.Catalog() {
		if h.ID == id {
			return h
		}
	}
	return hints.Hint{}
}

func Learn(h hints.Hint) string {
	return "What is this?\n" + h.What + "\n\nWhy does it matter?\n" + h.Why + "\n\nWhat can I do?\n" + h.Action
}

// FormatEdition normalizes a Sentinel product or edition identifier for display.
func FormatEdition(edition string) string {
	switch strings.ToLower(strings.TrimSpace(edition)) {
	case "server", "sentinel server", "sentinel server edition":
		return m.EditionLabel("server")
	case "companion", "snlite", "sentinel companion", "sentinel companion edition":
		return m.EditionLabel("companion")
	case "":
		return m.EditionLabel("")
	default:
		if strings.HasPrefix(edition, "Sentinel ") || strings.HasPrefix(edition, "NDX Sentinel") {
			return edition
		}
		return m.EditionLabel(edition)
	}
}

// DirectoryContactAuth returns an explicit contact-vs-authorization summary
// for a directory observation so HTTP 403 contact is never confused with quorum.
func DirectoryContactAuth(d m.DirectoryObservation) string {
	if !d.Reachable {
		return "unreachable"
	}
	if !d.Authorized {
		if d.StatusCode > 0 {
			return fmt.Sprintf("contacted (HTTP %d) · unauthorized", d.StatusCode)
		}
		return "contacted · unauthorized"
	}
	if d.StatusCode > 0 {
		return fmt.Sprintf("reachable · authorized (HTTP %d)", d.StatusCode)
	}
	return "reachable · authorized"
}

// Directories formats per-directory Raft diagnostics with contact/auth distinction.
func Directories(dirs []m.DirectoryObservation, now time.Time) string {
	var b strings.Builder
	b.WriteString("Directory Raft Diagnostics (contact != authorization; HTTP 403 proves no quorum)\n")
	if len(dirs) == 0 {
		b.WriteString("  No directory diagnostics observed.\n")
		return b.String()
	}
	for _, d := range dirs {
		ep := d.Endpoint
		if ep == "" {
			ep = d.TargetID
		}
		status := DirectoryContactAuth(d)
		if !d.Authorized {
			fmt.Fprintf(&b, "  %-28s %s  latency %s\n", ep, status, d.Latency.Round(time.Millisecond))
			continue
		}
		cert := "n/a"
		if exp := d.CertExpires(); !exp.IsZero() {
			rem := exp.Sub(now).Round(time.Second)
			if rem <= 0 {
				cert = "EXPIRED"
			} else {
				cert = rem.String()
			}
		}
		fmt.Fprintf(&b, "  %-24s %s  mode=%d gen=%d raft=%d leader=%d admins=%d viewers=%d cert=%s\n",
			ep, status, d.Mode, d.Generation, d.RaftID, d.RaftLeader, d.AdminCount, d.ViewerCount, cert)
	}
	return b.String()
}

// Relays formats relay diagnostics including draining, trust revision, and reload errors.
func Relays(relays []m.RelayObservation, now time.Time) string {
	var b strings.Builder
	b.WriteString("Relay Diagnostics (draining, trust revision, reload health)\n")
	if len(relays) == 0 {
		b.WriteString("  No relay diagnostics observed.\n")
		return b.String()
	}
	for _, r := range relays {
		ep := r.Endpoint
		if ep == "" {
			ep = r.TargetID
		}
		state := "ACTIVE"
		if !r.Reachable {
			state = "UNREACHABLE"
		} else if !r.Authorized {
			state = "UNAUTHORIZED"
		} else if r.Draining {
			state = "DRAINING"
		}
		cert := "n/a"
		if !r.CertExpires.IsZero() {
			rem := r.CertExpires.Sub(now).Round(time.Second)
			if rem <= 0 {
				cert = "EXPIRED"
			} else {
				cert = rem.String()
			}
		}
		reload := "ok"
		if r.LastReloadError != "" {
			reload = "err: " + r.LastReloadError
		}
		fmt.Fprintf(&b, "  %-22s %-12s sess=%d conn=%d trust=%d cert=%s reload=%s\n",
			ep, state, r.ActiveSessions, r.ActiveConnections, r.TrustRevision, cert, reload)
	}
	return b.String()
}

// TrustPosture formats authority checkpoint continuity and PQ security profile state.
func TrustPosture(tc *m.TrustContinuity) string {
	var b strings.Builder
	b.WriteString("Trust Continuity & Security Policy\n")
	if tc == nil {
		b.WriteString("  Security Policy: unknown · Peer PQ Readiness: unknown (not observed)\n")
		return b.String()
	}
	profile := tc.SecurityProfile
	if profile == "" {
		profile = "unknown"
	}
	readiness := tc.PeerPQReadiness
	if readiness == "" {
		readiness = "unknown"
	}
	fmt.Fprintf(&b, "  Security Policy: %s · Peer PQ Readiness: %s\n", profile, readiness)
	fmt.Fprintf(&b, "  Generation: %d · View Sequence: %d", tc.Generation, tc.ViewSequence)
	if tc.CheckpointID != "" {
		fmt.Fprintf(&b, " · Checkpoint: %s", m.ShortDeviceID(tc.CheckpointID))
	}
	b.WriteByte('\n')
	if tc.LastError != "" {
		fmt.Fprintf(&b, "  Last Error: %s\n", tc.LastError)
	}
	return b.String()
}

// LicenseSummary formats an optional Sentinel license status without blocking rendering.
func LicenseSummary(l *m.LicenseStatus) string {
	if l == nil || l.Status == "" {
		return "Unavailable (optional)"
	}
	out := fmt.Sprintf("%s / %s · %s", l.Tier, l.Edition, l.Status)
	if !l.Expires.IsZero() {
		out += " · expires " + l.Expires.Format(time.DateOnly)
	}
	if !l.Grace.IsZero() {
		out += " · grace " + l.Grace.Format(time.DateOnly)
	}
	return out
}

// FleetInstances formats a multi-instance Sentinel Server & Companion summary table.
func FleetInstances(instances []m.SentinelInstance) string {
	var b strings.Builder
	b.WriteString("NDX Sentinel Fleet\n")
	if len(instances) == 0 {
		b.WriteString("  No Sentinel instances configured.\n")
		return b.String()
	}
	for _, inst := range instances {
		name := inst.Name
		if name == "" {
			name = inst.TargetID
		}
		health := "degraded"
		if inst.Healthy && inst.Ready {
			health = "ready"
		} else if inst.Healthy {
			health = "healthy"
		} else if inst.Error != "" {
			health = "error"
		}
		transport := inst.Transport
		if transport == "" {
			transport = "unspecified"
		}
		fmt.Fprintf(&b, "  %-18s %-26s via=%-8s cov=%-13s kits=%d flows=%d state=%s lic=%s\n",
			name, FormatEdition(inst.Edition), transport, inst.Coverage.Label(), inst.KitCount, inst.FlowCount, health, LicenseSummary(inst.License))
	}
	return b.String()
}

// OpsBase formats Yin-Yang Ops-Base kit lifecycle and migration candidates.
func OpsBase(kits []m.OpsBaseKit) string {
	var b strings.Builder
	b.WriteString("Ops-Base · Yin-Yang Kit Lifecycle & Migration Candidates\n")
	if len(kits) == 0 {
		b.WriteString("  No Ops-Base kits or migration candidates observed.\n")
		return b.String()
	}
	for _, k := range kits {
		cand := "-"
		if k.Candidate != nil {
			cand = string(k.Candidate.State)
			if k.Candidate.DestinationTarget != "" {
				cand += " -> " + k.Candidate.DestinationTarget
			}
			if k.Candidate.DraftOnly {
				cand += " (draft)"
			}
		}
		fmt.Fprintf(&b, "  %-18s stage=%-8s demand=%-6s ready=%-10s risk=%-6s rev=%-12s cand=%s\n",
			k.Name, k.Stage, k.Demand, k.Readiness, k.Risk, k.Revision, cand)
	}
	return b.String()
}

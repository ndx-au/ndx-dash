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

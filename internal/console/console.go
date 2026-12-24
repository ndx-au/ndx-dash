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
	Generation                                              uint64
	SnapshotAge                                             time.Duration
	DirectoryReachable                                      bool
	PeerCount, ServiceCount                                 int
	Expiry                                                  []m.ExpiryItem
	Warnings                                                []string
}

func Status(o ndxip.Observation) Report {
	v := o.Value
	verify := [...]string{m.Unverified: "Unverified", m.Verified: "Verified", m.Failed: "Failed", m.NotApplicable: "N/A"}
	return Report{
		Provenance: o.Provenance, Source: []string{"Unknown", "DEMO", "OFFLINE", "LIVE"}[o.Provenance.SourceKind], Banner: o.Banner,
		Freshness:    []string{"Unknown", "Fresh", "Stale"}[o.Freshness],
		Verification: verify[o.Verification], VerifiedQuorum: verify[v.Quorum.Verification], Generation: v.Generation,
		SnapshotAge:        o.SnapshotAge,
		DirectoryReachable: v.Quorum.Reachable,
		PeerCount:          len(v.Peers), ServiceCount: len(v.Services),
		Expiry: v.Expiry, Warnings: v.Warnings,
	}
}

func Overview(o ndxip.Observation) string {
	r := Status(o)
	reach := fmt.Sprint(r.DirectoryReachable)
	if r.Source == "OFFLINE" {
		reach = "not probed"
	}
	return fmt.Sprintf("Generation %d   Snapshot age %s   %s\nVerification  %s\nDirectory Reachable  %s\nVerified Quorum      %s\n\n%d peers   %d services", r.Generation, r.SnapshotAge.Round(time.Second), r.Freshness, r.Verification, reach, r.VerifiedQuorum, r.PeerCount, r.ServiceCount)
}

func DNS(v m.Topology) string {
	var b strings.Builder
	b.WriteString("DNS discovery only\n")
	for _, d := range v.DNS {
		fmt.Fprintf(&b, "  %s -> %s\n", d.Name, d.Target)
	}
	return b.String()
}

func Peers(v m.Topology) string {
	var b strings.Builder
	for _, p := range v.Peers {
		fmt.Fprintf(&b, "Site %-10s %s\n", p.SiteID, p.ID)
	}
	b.WriteString(DNS(v))
	for _, s := range v.Services {
		fmt.Fprintf(&b, "Service %s:%d on %s\n", s.Name, s.Port, s.Provider)
	}
	b.WriteString("Directional grants (use :why for current authorization)\n")
	for _, g := range v.Edges {
		state := "recorded"
		if g.Revoked {
			state = "Revoked"
		}
		fmt.Fprintf(&b, "  %s -> %s  %s [%s]\n", g.From, g.To, g.Service, state)
	}
	return b.String()
}

func Radar(o ndxip.Observation) string {
	var b strings.Builder
	b.WriteString("Trust / certificate / grant / relay expiries\n")
	for _, e := range o.Value.Expiry {
		left := e.Remaining(o.ObservedAt).Round(time.Second)
		label := left.String()
		if left <= 0 {
			label = "EXPIRED"
		}
		fmt.Fprintf(&b, "  %-22s %s\n", e.Name, label)
	}
	return b.String()
}

func Why(a m.AdmissionExplain) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n%s\n", a.Verdict, a.Reason)
	for _, c := range a.Checks {
		mark := "FAIL"
		if c.Passed {
			mark = "PASS"
		}
		fmt.Fprintf(&b, "  %s  %s\n", mark, c.Name)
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

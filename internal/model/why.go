package model

import "time"

type TopologySnapshot = Topology
type Service struct {
	Provider, Name string
	Port           uint16
}
type AdmissionCheck struct {
	Name   string
	Passed bool
	HintID string
}
type Evidence struct {
	Peer, DNS, Grant, Capability, Revoked, Authorized bool
	Freshness                                         Freshness
}

func (e Evidence) Explain() AdmissionExplain {
	a := AdmissionExplain{Checks: []AdmissionCheck{
		{"PeerPresence", e.Peer, "mesh.why"}, {"DNSDiscovery", e.DNS, "mesh.why"},
		{"ServiceGrant", e.Grant, "mesh.why"}, {"IPCapability", e.Capability, "mesh.why"},
		{"Revocation", !e.Revoked, "mesh.revoked"}, {"SnapshotFreshness", e.Freshness == Fresh, "mesh.stale"},
	}}
	switch {
	case e.Freshness == Stale:
		a.Verdict = "Stale"
		a.Reason = "Snapshot expired or disconnected."
	case e.Revoked:
		a.Verdict = "Revoked"
		a.Reason = "Permission withdrawn."
		if e.DNS {
			a.Reason = "You can still find this device. Its permission to use the service has been withdrawn."
		}
	case !e.Peer || e.Freshness != Fresh:
		a.Verdict = "Unknown / Out of Scope"
		a.Reason = "Insufficient current evidence."
	case !e.Grant || !e.Capability || !e.Authorized:
		a.Verdict = "Denied"
		a.Reason = "No active authorization for this request."
	default:
		a.Verdict = "Allowed"
		a.Allowed = true
		a.Reason = "Active service grant and IP capability."
	}
	return a
}

func (e ExpiryItem) Remaining(now time.Time) time.Duration { return e.Expires.Sub(now) }

// Query identifies one direction of service access. Zero class selects the service default.
type Query struct {
	From, To, Service, Action string
	Class                     int
}

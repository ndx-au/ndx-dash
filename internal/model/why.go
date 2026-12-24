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

// PlainEnglish explains one directional verdict in human terms, naming source, target, service, and deciding rule.
func (a AdmissionExplain) PlainEnglish(from, to, service string) string {
	if from == "" {
		from = "The source peer"
	}
	if to == "" {
		to = "the target peer"
	}
	if service == "" {
		service = "this service"
	}
	switch a.Verdict {
	case "Allowed":
		return from + " is allowed to reach " + service + " on " + to + ". Both peers are present in a fresh verified snapshot, an active ServiceGrant and IP capability exist, and neither peer is revoked."
	case "Revoked":
		return from + " is blocked from reaching " + service + " on " + to + " because access was revoked. " + a.Reason
	case "Stale":
		return "Access from " + from + " to " + service + " on " + to + " cannot be confirmed because the mesh snapshot is stale or disconnected. Dash fails closed until fresh signed data arrives."
	case "Denied":
		return from + " is denied access to " + service + " on " + to + ". " + a.Reason
	default:
		return "Access from " + from + " to " + service + " on " + to + " is unknown or out of scope for this viewer (" + a.Reason + ")."
	}
}

// CheckSummary turns a structured admission check into a short plain-English explanation.
func CheckSummary(name string, passed bool) string {
	switch name {
	case "PeerPresence":
		if passed {
			return "Both source and target peers exist in the verified view."
		}
		return "One or both peers are missing from this viewer's verified scope."
	case "DNSDiscovery":
		if passed {
			return "Target has a mesh DNS record (discovery only; does not grant access)."
		}
		return "Target has no mesh DNS discovery record."
	case "ServiceGrant":
		if passed {
			return "An active signed ServiceGrant permits this direction and service."
		}
		return "No active ServiceGrant permits this direction and service."
	case "IPCapability":
		if passed {
			return "Valid network IP capability exists for this path."
		}
		return "No valid IP capability covers this path."
	case "Revocation":
		if passed {
			return "Neither peer is on the revocation list."
		}
		return "A peer on this path has been revoked."
	case "SnapshotFreshness":
		if passed {
			return "Mesh snapshot is current and within its validity window."
		}
		return "Mesh snapshot is expired, disconnected, or lacks verified quorum."
	default:
		return name
	}
}

// Query identifies one direction of service access. Zero class selects the service default.
type Query struct {
	From, To, Service, Action string
	Class                     int
}

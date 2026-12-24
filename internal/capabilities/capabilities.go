package capabilities

import (
	"context"
	m "github.com/ndx-au/ndx-dash/internal/model"
)

type Capability string

const (
	Topology   Capability = "topology"
	Executions Capability = "executions"
	Logs       Capability = "logs"
	Approvals  Capability = "approvals"
	License    Capability = "license"
)

type CapabilitySet map[Capability]bool

func (s CapabilitySet) Negotiate(requested ...Capability) CapabilitySet {
	out := CapabilitySet{}
	for _, c := range requested {
		if s[c] {
			out[c] = true
		}
	}
	return out
}

type TopologyReader interface {
	Topology() m.Observation[m.Topology]
}
type ExecutionReader interface {
	Capabilities() m.Observation[m.SentinelCapabilities]
	Kit() m.Observation[m.KitSummary]
	Flow() m.Observation[m.FlowSummary]
	Execution() m.Observation[m.ExecutionSummary]
}
type LogStreamer interface {
	Logs(context.Context) <-chan m.Observation[m.LogEntry]
}
type ApprovalReviewer interface {
	Request() m.Observation[m.ApprovalRequest]
	Decide(m.ApprovalDecision) (m.Observation[m.ApprovalDecision], error)
}
type LicenseStatusReader interface {
	License() m.Observation[m.LicenseStatus]
}
type Registry struct {
	TopologyReader
	ExecutionReader
	LogStreamer
	ApprovalReviewer
	LicenseStatusReader
}

func (r Registry) Available() CapabilitySet {
	return CapabilitySet{Topology: r.TopologyReader != nil, Executions: r.ExecutionReader != nil, Logs: r.LogStreamer != nil, Approvals: r.ApprovalReviewer != nil, License: r.LicenseStatusReader != nil}
}

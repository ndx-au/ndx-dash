package model

import "time"

type SourceKind uint8

const (
	SourceDemo SourceKind = iota + 1
	SourceOffline
	SourceLive
)

type Provenance struct {
	SourceKind            SourceKind
	ProfileID, InstanceID string
	Generation            uint64
}

func (p Provenance) Valid() bool {
	return p.SourceKind >= SourceDemo && p.SourceKind <= SourceLive && p.ProfileID != "" && p.InstanceID != "" && p.Generation > 0
}

const DemoBanner = "DEMO · Synthetic data · No real actions"

func (p Provenance) Banner() string {
	if p.SourceKind == SourceDemo {
		return DemoBanner
	}
	return ""
}

type Freshness uint8

const (
	Unknown Freshness = iota
	Fresh
	Stale
)

type VerificationState uint8

const (
	Unverified VerificationState = iota
	Verified
	Failed
	NotApplicable
)

type Observation[T any] struct {
	CompatMode     bool
	Value          T
	Provenance     Provenance
	Freshness      Freshness
	Verification   VerificationState
	ObservedAt     time.Time
	SnapshotAge    time.Duration
	Banner, Detail string
}

func Observe[T any](p Provenance, now time.Time, v T) Observation[T] {
	return Observation[T]{Value: v, Provenance: p, ObservedAt: now, Banner: p.Banner()}
}

type Site struct{ ID, Name string }
type Peer struct {
	ID     string
	Name   string `json:",omitempty"`
	SiteID string
}

func ShortDeviceID(id string) string {
	if len(id) <= 18 {
		return id
	}
	return id[:12] + "…" + id[len(id)-4:]
}

func (p Peer) DisplayName() string {
	if p.Name != "" {
		return p.Name
	}
	return ShortDeviceID(p.ID)
}

func (p Peer) ShortID() string { return ShortDeviceID(p.ID) }

type GrantEdge struct {
	From     string
	FromName string `json:",omitempty"`
	To       string
	ToName   string `json:",omitempty"`
	Service  string
	Revoked  bool
}

func (g GrantEdge) FromDisplay() string {
	if g.FromName != "" {
		return g.FromName
	}
	return ShortDeviceID(g.From)
}

func (g GrantEdge) ToDisplay() string {
	if g.ToName != "" {
		return g.ToName
	}
	return ShortDeviceID(g.To)
}

type QuorumStatus struct {
	Reachable    bool
	Verification VerificationState
}
type DNSRecord struct {
	Name       string
	Target     string
	TargetName string `json:",omitempty"`
}

func (d DNSRecord) TargetDisplay() string {
	if d.TargetName != "" {
		return d.TargetName
	}
	return ShortDeviceID(d.Target)
}

type ExpiryItem struct {
	Name      string
	Subject   string `json:",omitempty"`
	Authority string `json:",omitempty"`
	Expires   time.Time
}
type AdmissionExplain struct {
	Verdict string
	Checks  []AdmissionCheck
	Allowed bool
	Reason  string
}
type Topology struct {
	Generation         uint64
	Authority          string   `json:",omitempty"`
	Viewer             string   `json:",omitempty"`
	DirectoryEndpoints []string `json:",omitempty"`
	Services           []Service
	Warnings           []string
	Sites              []Site
	Peers              []Peer
	Edges              []GrantEdge
	Quorum             QuorumStatus
	DNS                []DNSRecord
	Expiry             []ExpiryItem
	Admission          AdmissionExplain
}

func EditionLabel(product string) string {
	switch product {
	case "server":
		return "Sentinel Server Edition"
	case "companion":
		return "Sentinel Companion Edition"
	case "":
		return "NDX Sentinel"
	default:
		return "NDX Sentinel (" + product + ")"
	}
}

type SentinelIdentity struct{ ID, Product string }
type SentinelCapabilities struct {
	DurableLedger   bool `json:"durable_ledger"`
	DynamicTriggers bool `json:"dynamic_triggers"`
	Operations      []string
	Identity        SentinelIdentity
	Features        []string
}
type KitSummary struct {
	Triggers, Stores []string
	Revision         string
	Name             string
	Origins          []string
	SecretRef        string `json:"secret_ref"`
}
type FlowSummary struct{ Kit, Name string }
type ExecutionSummary struct {
	ID, Flow, Status string
	Durable          bool
}
type LogEntry struct {
	ExecutionID, Message string
	Time                 time.Time
}
type LicenseStatus struct {
	Product, Edition, Tier string
	Grace                  time.Time
	Status                 string
	Expires                time.Time
}
type ConsequenceClass string

const (
	C1 ConsequenceClass = "C1"
	C2 ConsequenceClass = "C2"
	C3 ConsequenceClass = "C3"
)

type ApprovalRequest struct {
	ID, Intent, Issuer                                                  string
	Requester, Target, Operation, KitRevision, AllowedOrigin, SecretRef string
	ProfileID, IntentDigest, Nonce                                      string
	Provenance                                                          Provenance
	Expires                                                             time.Time
	Class                                                               ConsequenceClass
	Pending                                                             bool
}
type ApprovalDecision struct {
	ID, Intent                               string
	ProfileID, IntentDigest, Decision, Nonce string
	Dispatched                               bool
	Approve                                  bool
	Provenance                               Provenance
	Banner                                   string
}

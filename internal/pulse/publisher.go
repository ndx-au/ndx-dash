package pulse

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/ndx-au/ndx-dash/internal/privatefile"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/catalog"
	"github.com/ndx-au/ndx-dash/internal/providers/sentinel/control"
)

const sequencesFileName = "sequences.json"

// UsageOverride supplies an explicitly authorized usage aggregate.
// When nil, usage is omitted from the published observation (UsageKnown = false).
type UsageOverride struct {
	Runs       int `json:"runs"`
	Successful int `json:"successful"`
	ActiveDays int `json:"active_days"`
}

// KitOptIn configures per-kit opt-in consent and optional non-sensitive metadata
// for a local Companion kit.
type KitOptIn struct {
	KitID              string         `json:"kit_id"`
	DevelopmentState   string         `json:"development_state,omitempty"`
	PublicationState   string         `json:"publication_state,omitempty"`
	ScheduledExecution bool           `json:"scheduled_execution,omitempty"`
	SharedExecution    bool           `json:"shared_execution,omitempty"`
	ValidationStatus   string         `json:"validation_status,omitempty"`
	TestStatus         string         `json:"test_status,omitempty"`
	TestCount          int            `json:"test_count,omitempty"`
	TestedRevision     string         `json:"tested_revision,omitempty"`
	OriginCount        int            `json:"origin_count,omitempty"`
	SecretRefCount     int            `json:"secret_ref_count,omitempty"`
	StoreCount         int            `json:"store_count,omitempty"`
	Usage              *UsageOverride `json:"usage,omitempty"`
}

// PublisherProfile configures the headless outbound Companion pulse publisher.
// It connects to Companion strictly over a local Unix socket or loopback HTTP
// endpoint via providers/sentinel/catalog (never reading control.db directly
// and never opening an inbound port on Companion).
type PublisherProfile struct {
	PublisherID     string     `json:"publisher_id"`
	ReceiverURL     string     `json:"receiver_url"`
	ReceiverToken   string     `json:"receiver_token"`
	CompanionSocket string     `json:"companion_socket,omitempty"`
	CompanionURL    string     `json:"companion_url,omitempty"`
	CompanionBearer string     `json:"companion_bearer,omitempty"`
	WindowDays      int        `json:"window_days,omitempty"`
	StateDir        string     `json:"state_dir,omitempty"`
	AllowedKits     []string   `json:"allowed_kits,omitempty"`
	KitMetadata     []KitOptIn `json:"kit_metadata,omitempty"`
}

// CatalogReader reads kits and flows from local Sentinel Companion over an
// authenticated local Unix/loopback control socket.
type CatalogReader interface {
	ListKits(ctx context.Context) ([]catalog.KitDoc, error)
	ListFlows(ctx context.Context) ([]catalog.FlowDoc, error)
}

var _ CatalogReader = (*catalog.Client)(nil)

// PublishResult summarizes one outbound observation delivery attempt.
type PublishResult struct {
	PublisherID string `json:"publisher_id"`
	KitID       string `json:"kit_id"`
	Revision    string `json:"revision"`
	Sequence    uint64 `json:"sequence"`
	StatusCode  int    `json:"status_code"`
}

// PublisherOption customizes Publisher construction for testing or custom TLS roots.
type PublisherOption func(*publisherOptions)

type publisherOptions struct {
	catalog CatalogReader
	rootCAs *x509.CertPool
	now     func() time.Time
	timeout time.Duration
}

// WithCatalogReader injects a CatalogReader (for unit testing without sockets).
func WithCatalogReader(r CatalogReader) PublisherOption {
	return func(o *publisherOptions) { o.catalog = r }
}

// WithRootCAs configures custom TLS roots for outbound HTTPS requests to the Pulse Receiver.
func WithRootCAs(pool *x509.CertPool) PublisherOption {
	return func(o *publisherOptions) { o.rootCAs = pool }
}

// WithNow overrides the publisher's clock.
func WithNow(fn func() time.Time) PublisherOption {
	return func(o *publisherOptions) { o.now = fn }
}

// Publisher reads consented local Companion kits and pushes privacy-minimized
// ndx.kit-pulse.v1 snapshots outbound to the Pulse Receiver.
type Publisher struct {
	mu          sync.Mutex
	profile     PublisherProfile
	receiverURL string
	catalog     CatalogReader
	http        *http.Client
	now         func() time.Time
	memSeq      map[string]uint64
}

type sequenceStateFile struct {
	Sequences map[string]uint64 `json:"sequences"`
}

// LoadPublisherProfile loads a private 0700/0600 JSON publisher profile.
func LoadPublisherProfile(path string) (PublisherProfile, error) {
	if strings.TrimSpace(path) == "" {
		return PublisherProfile{}, errors.New("pulse publisher: profile path is required")
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return PublisherProfile{}, err
	}
	absPath = filepath.Clean(absPath)
	dir, err := privatefile.Open(filepath.Dir(absPath))
	if err != nil {
		return PublisherProfile{}, fmt.Errorf("pulse publisher: open private profile dir: %w", err)
	}
	defer dir.Close()
	raw, err := dir.Read(filepath.Base(absPath))
	if err != nil {
		return PublisherProfile{}, fmt.Errorf("pulse publisher: read private profile: %w", err)
	}
	var prof PublisherProfile
	if err := decodeClosedJSON(raw, 1<<20, &prof); err != nil {
		return PublisherProfile{}, fmt.Errorf("pulse publisher: decode profile: %w", err)
	}
	return prof, nil
}

// NewPublisher validates a PublisherProfile and constructs an outbound Publisher.
func NewPublisher(profile PublisherProfile, opts ...PublisherOption) (*Publisher, error) {
	var o publisherOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	if err := validateSafeID("publisher_id", profile.PublisherID); err != nil {
		return nil, err
	}
	receiverURL, err := validateReceiverURL(profile.ReceiverURL)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(profile.ReceiverToken) == "" {
		return nil, errors.New("pulse publisher: receiver_token is required")
	}
	if profile.WindowDays <= 0 {
		profile.WindowDays = 7
	}
	if profile.WindowDays > 366 {
		return nil, fmt.Errorf("%w: window_days must be <= 366", ErrInvalidSchema)
	}
	if profile.StateDir != "" {
		absState, err := filepath.Abs(profile.StateDir)
		if err != nil {
			return nil, err
		}
		profile.StateDir = filepath.Clean(absState)
	}

	catReader := o.catalog
	if catReader == nil {
		ctrl, err := control.New(control.Config{
			Transport: control.TransportCompanionLocal,
			Socket:    profile.CompanionSocket,
			URL:       profile.CompanionURL,
			Bearer:    profile.CompanionBearer,
			RootCAs:   o.rootCAs,
		})
		if err != nil {
			return nil, fmt.Errorf("pulse publisher: companion client: %w", err)
		}
		catClient, err := catalog.New(ctrl)
		if err != nil {
			return nil, fmt.Errorf("pulse publisher: companion catalog: %w", err)
		}
		catReader = catClient
	}

	timeout := o.timeout
	if timeout <= 0 {
		timeout = 12 * time.Second
	}
	nowFn := o.now
	if nowFn == nil {
		nowFn = time.Now
	}

	tr := &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig: &tls.Config{
			RootCAs:    o.rootCAs,
			MinVersion: tls.VersionTLS12,
		},
	}

	return &Publisher{
		profile:     profile,
		receiverURL: receiverURL,
		catalog:     catReader,
		http: &http.Client{
			Transport: tr,
			Timeout:   timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		now:    nowFn,
		memSeq: make(map[string]uint64),
	}, nil
}

func validateReceiverURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return "", errors.New("pulse publisher: invalid receiver_url")
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !isLoopbackHost(u.Hostname()) {
			return "", fmt.Errorf("%w: receiver_url must use https for non-loopback host %q", ErrTLSRequired, u.Hostname())
		}
	default:
		return "", errors.New("pulse publisher: receiver_url must use https (or loopback http)")
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	switch cleanPath {
	case "":
		u.Path = KitObservationsRoute
	case KitObservationsRoute:
		u.Path = KitObservationsRoute
	default:
		return "", fmt.Errorf("pulse publisher: unexpected receiver_url path %q", u.Path)
	}
	return u.String(), nil
}

// ComputeKitRevision produces a deterministic sha256 revision digest from
// catalog kit and flow metadata without reading Companion source files or SQLite.
func ComputeKitRevision(kit catalog.KitDoc, flows []catalog.FlowDoc) string {
	type flowHashRow struct {
		ID       string   `json:"id"`
		Name     string   `json:"name"`
		Ver      string   `json:"ver,omitempty"`
		Triggers []string `json:"triggers,omitempty"`
	}
	type kitHashInput struct {
		Namespace string        `json:"namespace"`
		KitName   string        `json:"kit_name"`
		Version   string        `json:"version,omitempty"`
		Public    bool          `json:"public"`
		Protected bool          `json:"protected"`
		HasUI     bool          `json:"has_ui"`
		PageCount int           `json:"page_count"`
		FormCount int           `json:"form_count"`
		Flows     []flowHashRow `json:"flows"`
	}

	flowRows := make([]flowHashRow, 0, len(flows))
	for _, f := range flows {
		triggers := slices.Clone(f.Triggers)
		slices.Sort(triggers)
		flowRows = append(flowRows, flowHashRow{
			ID:       f.ID,
			Name:     f.Name,
			Ver:      f.Ver,
			Triggers: triggers,
		})
	}
	slices.SortFunc(flowRows, func(a, b flowHashRow) int {
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})

	canonical, _ := json.Marshal(kitHashInput{
		Namespace: kit.Namespace,
		KitName:   kit.KitName,
		Version:   kit.Version,
		Public:    kit.Public,
		Protected: kit.Protected,
		HasUI:     kit.HasUI,
		PageCount: kit.PageCount,
		FormCount: kit.FormCount,
		Flows:     flowRows,
	})
	sum := sha256.Sum256(canonical)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// BuildObservations inspects the local Companion catalog, filters strictly to
// consented kits, computes deterministic revision hashes, and returns validated
// ObservationDoc previews without mutating persisted sequence numbers or sending
// network traffic (used by --dry-run and Publish).
func (p *Publisher) BuildObservations(ctx context.Context) ([]ObservationDoc, error) {
	allowed, metaByKit := p.buildOptInMaps()
	if len(allowed) == 0 {
		return []ObservationDoc{}, nil
	}

	kits, err := p.catalog.ListKits(ctx)
	if err != nil {
		return nil, fmt.Errorf("pulse publisher: list companion kits: %w", err)
	}
	flows, err := p.catalog.ListFlows(ctx)
	if err != nil {
		return nil, fmt.Errorf("pulse publisher: list companion flows: %w", err)
	}

	flowsByKit := make(map[string][]catalog.FlowDoc)
	for _, f := range flows {
		flowsByKit[f.Kit] = append(flowsByKit[f.Kit], f)
	}

	p.mu.Lock()
	seqs, err := p.loadSequencesLocked()
	p.mu.Unlock()
	if err != nil {
		return nil, err
	}

	observedAt := p.now().UTC().Format(time.RFC3339)
	docs := make([]ObservationDoc, 0)
	for _, kit := range kits {
		if !kit.IsEnabled() {
			continue
		}
		fullName := kit.FullName()
		if _, ok := allowed[fullName]; !ok {
			continue
		}
		meta := metaByKit[fullName]
		kitFlows := flowsByKit[fullName]
		rev := ComputeKitRevision(kit, kitFlows)

		devState := meta.DevelopmentState
		if devState == "" {
			devState = "active"
		}
		pubState := meta.PublicationState
		if pubState == "" {
			pubState = "unpublished"
		}
		valStatus := meta.ValidationStatus
		if valStatus == "" {
			valStatus = "unknown"
		}
		testStatus := meta.TestStatus
		if testStatus == "" {
			testStatus = "unknown"
		}
		scheduled := meta.ScheduledExecution
		if !scheduled {
			for _, f := range kitFlows {
				for _, trig := range f.Triggers {
					if strings.EqualFold(trig, "cron") || strings.EqualFold(trig, "schedule") || strings.EqualFold(trig, "timer") {
						scheduled = true
						break
					}
				}
			}
		}

		var usage *UsageDoc
		if meta.Usage != nil {
			usage = &UsageDoc{
				Runs:       meta.Usage.Runs,
				Successful: meta.Usage.Successful,
				ActiveDays: meta.Usage.ActiveDays,
			}
		}

		doc := ObservationDoc{
			Schema:      SchemaKitPulseV1,
			PublisherID: p.profile.PublisherID,
			KitID:       fullName,
			Sequence:    seqs[fullName] + 1,
			ObservedAt:  observedAt,
			WindowDays:  p.profile.WindowDays,
			Kit: KitMetaDoc{
				Name:             kit.KitName,
				Namespace:        kit.Namespace,
				Revision:         rev,
				DevelopmentState: devState,
			},
			Usage: usage,
			Quality: QualityDoc{
				Validation:     valStatus,
				Tests:          testStatus,
				TestCount:      meta.TestCount,
				TestedRevision: meta.TestedRevision,
			},
			Dependencies: DependenciesDoc{
				OriginCount:    meta.OriginCount,
				SecretRefCount: meta.SecretRefCount,
				StoreCount:     meta.StoreCount,
			},
			Demand: DemandDoc{
				ScheduledExecution: scheduled,
				SharedExecution:    meta.SharedExecution,
			},
			Publication: PublicationDoc{
				State: pubState,
			},
		}
		if err := doc.Validate(); err != nil {
			return nil, fmt.Errorf("pulse publisher: kit %s invalid observation: %w", fullName, err)
		}
		docs = append(docs, doc)
	}

	slices.SortFunc(docs, func(a, b ObservationDoc) int {
		return cmp.Compare(a.KitID, b.KitID)
	})
	return docs, nil
}

// Publish builds observations for all consented local Companion kits and pushes
// each snapshot outbound to the configured Pulse Receiver.
func (p *Publisher) Publish(ctx context.Context) ([]PublishResult, error) {
	docs, err := p.BuildObservations(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]PublishResult, 0, len(docs))
	for _, doc := range docs {
		status, err := p.pushObservation(ctx, doc)
		if err != nil {
			return results, err
		}
		p.mu.Lock()
		seqs, loadErr := p.loadSequencesLocked()
		if loadErr != nil {
			p.mu.Unlock()
			return results, loadErr
		}
		if doc.Sequence > seqs[doc.KitID] {
			seqs[doc.KitID] = doc.Sequence
		}
		saveErr := p.saveSequencesLocked(seqs)
		p.mu.Unlock()
		if saveErr != nil {
			return results, saveErr
		}
		results = append(results, PublishResult{
			PublisherID: doc.PublisherID,
			KitID:       doc.KitID,
			Revision:    doc.Kit.Revision,
			Sequence:    doc.Sequence,
			StatusCode:  status,
		})
	}
	return results, nil
}

func (p *Publisher) pushObservation(ctx context.Context, doc ObservationDoc) (int, error) {
	body, err := json.Marshal(doc)
	if err != nil {
		return 0, err
	}
	if len(body) > MaxObservationBytes {
		return 0, ErrPayloadTooLarge
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.receiverURL, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.profile.ReceiverToken)

	resp, err := p.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("pulse publisher: post observation %s: %w", doc.KitID, err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		return resp.StatusCode, fmt.Errorf("pulse publisher: receiver rejected %s with status %d: %s",
			doc.KitID, resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return resp.StatusCode, nil
}

func (p *Publisher) buildOptInMaps() (map[string]struct{}, map[string]KitOptIn) {
	allowed := make(map[string]struct{}, len(p.profile.AllowedKits)+len(p.profile.KitMetadata))
	metaByKit := make(map[string]KitOptIn, len(p.profile.KitMetadata))
	for _, id := range p.profile.AllowedKits {
		if id != "" {
			allowed[id] = struct{}{}
		}
	}
	for _, m := range p.profile.KitMetadata {
		if m.KitID != "" {
			allowed[m.KitID] = struct{}{}
			metaByKit[m.KitID] = m
		}
	}
	return allowed, metaByKit
}

func (p *Publisher) loadSequencesLocked() (map[string]uint64, error) {
	if p.profile.StateDir == "" {
		out := make(map[string]uint64, len(p.memSeq))
		for k, v := range p.memSeq {
			out[k] = v
		}
		return out, nil
	}
	dir, err := privatefile.Open(p.profile.StateDir)
	if err != nil {
		return nil, fmt.Errorf("pulse publisher: open state dir: %w", err)
	}
	defer dir.Close()
	raw, err := dir.Read(sequencesFileName)
	if errors.Is(err, os.ErrNotExist) {
		return make(map[string]uint64), nil
	}
	if err != nil {
		return nil, err
	}
	var st sequenceStateFile
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("pulse publisher: decode sequence state: %w", err)
	}
	if st.Sequences == nil {
		st.Sequences = make(map[string]uint64)
	}
	return st.Sequences, nil
}

func (p *Publisher) saveSequencesLocked(seqs map[string]uint64) error {
	if p.profile.StateDir == "" {
		p.memSeq = make(map[string]uint64, len(seqs))
		for k, v := range seqs {
			p.memSeq[k] = v
		}
		return nil
	}
	dir, err := privatefile.Open(p.profile.StateDir)
	if err != nil {
		return fmt.Errorf("pulse publisher: open state dir: %w", err)
	}
	defer dir.Close()
	raw, err := json.MarshalIndent(sequenceStateFile{Sequences: seqs}, "", "  ")
	if err != nil {
		return err
	}
	return dir.Write(sequencesFileName, append(raw, '\n'))
}

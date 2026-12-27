package ndxip

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
	"github.com/ndx-au/ndx-ip/core/identity"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/enrollment"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/service"
	"golang.org/x/sys/unix"
)

type Observation = m.Observation[m.TopologySnapshot]

var privateState = errors.New("private state.json or key material rejected")

func publicFile(path string) ([]byte, error) {
	if strings.EqualFold(filepath.Base(path), "state.json") {
		return nil, privateState
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, os.ErrInvalid
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	fd, err := unix.Open(filepath.Join(parent, filepath.Base(path)), unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > enrollment.MaxBundle {
		return nil, os.ErrInvalid
	}
	b, err := io.ReadAll(io.LimitReader(f, enrollment.MaxBundle+1))
	if err != nil || len(b) > enrollment.MaxBundle {
		return nil, os.ErrInvalid
	}
	if v := bytes.TrimSpace(b); len(v) > 0 && (v[0] == '{' || v[0] == '[') {
		d := json.NewDecoder(bytes.NewReader(v))
		for {
			tok, err := d.Token()
			if err != nil {
				break
			}
			if k, ok := tok.(string); ok {
				switch strings.ToLower(strings.ReplaceAll(k, "_", "")) {
				case "wgkey", "tlskey", "wgprivatekey", "tlsprivatekey", "signingkey", "privatekeys", "wg", "tls", "relayseed", "privatekey", "rootkey", "seed", "offline", "secret", "key", "private":
					return nil, privateState
				}
			}
		}
	}
	return b, nil
}

// For expired archives verify the full evidence at the last instant of
// common validity. Never use that historical instant for current admission.
func archiveTime(b []byte, now uint64) (uint64, error) {
	at := now
	for count := 0; len(b) > 0; count++ {
		if len(b) < 4 || count >= 4096 {
			return 0, os.ErrInvalid
		}
		n := int(binary.BigEndian.Uint32(b))
		b = b[4:]
		if n <= 0 || n > len(b) {
			return 0, os.ErrInvalid
		}
		r, err := w.Parse(b[:n])
		if err != nil || r.Body.End == 0 {
			return 0, os.ErrInvalid
		}
		at = min(at, r.Body.End-1)
		b = b[n:]
	}
	return at, nil
}

func InspectBundle(bundlePath, pinPath string, now time.Time) (Observation, error) {
	o, _, err := inspectWithStatus(bundlePath, pinPath, now, nil)
	return o, err
}

// InspectBundleStatus verifies an offline public bundle and returns both the
// normalized observation and post-P13 manifest/checkpoint metadata.
func InspectBundleStatus(bundlePath, pinPath string, now time.Time) (Observation, CollectorStatus, error) {
	return inspectWithStatus(bundlePath, pinPath, now, nil)
}

// WhyBundle verifies the archive and evaluates the specified client view.
// A missing viewer stays out of scope even if the device has a DNS label.
func WhyBundle(bundlePath, pinPath string, src w.ID, ref service.ServiceRef, now time.Time) (m.AdmissionExplain, error) {
	o, _, err := inspectWithStatus(bundlePath, pinPath, now, &request{src: src, ref: ref})
	if err != nil {
		return m.Evidence{}.Explain(), err
	}
	return o.Value.Admission, nil
}

// InspectQuery resolves identifiers and evaluates against a single verified archive.
func InspectQuery(bundle, pin string, now time.Time, query m.Query) (Observation, error) {
	o, _, err := inspectWithStatus(bundle, pin, now, &request{named: &query})
	return o, err
}

type request struct {
	named *m.Query
	src   w.ID
	ref   service.ServiceRef
}

func inspectWithStatus(bundlePath, pinPath string, now time.Time, q *request) (Observation, CollectorStatus, error) {
	failed := Observation{Verification: m.Failed, Provenance: m.Provenance{SourceKind: m.SourceOffline}}
	emptyStatus := CollectorStatus{SecurityProfile: SecurityProfileUnknown, PeerRuntimeReadiness: PeerReadinessUnknown}
	if strings.EqualFold(filepath.Base(pinPath), "state.json") {
		return failed, emptyStatus, privateState
	}
	b, err := publicFile(bundlePath)
	if err != nil {
		return failed, emptyStatus, err
	}
	p, err := publicFile(pinPath)
	if err != nil {
		return failed, emptyStatus, err
	}
	name := filepath.Base(bundlePath)
	if !strings.HasPrefix(name, "bundle-") || !strings.HasSuffix(name, ".ndx") || len(name) <= len("bundle-.ndx") || filepath.Base(pinPath) != "pin.json" {
		return failed, emptyStatus, errors.New("expected bundle-*.ndx and independent pin.json")
	}
	var pin enrollment.Pin
	d := json.NewDecoder(bytes.NewReader(p))
	d.DisallowUnknownFields()
	if d.Decode(&pin) != nil || d.Decode(new(any)) != io.EOF || pin.OnlineMode != 0 {
		return failed, emptyStatus, errors.New("invalid Mode 0 pin")
	}
	at, err := archiveTime(b, uint64(now.Unix()))
	if err != nil {
		return failed, emptyStatus, err
	}
	next := pin
	records, err := enrollment.VerifyRecords(&next, b, at)
	if err != nil {
		return failed, emptyStatus, err
	}
	source := m.Provenance{SourceKind: m.SourceOffline, ProfileID: fmt.Sprintf("%x", pin.Network), InstanceID: name, Generation: next.Generation}
	o := normalize(records, next, source, now)
	meta := extractMetadata(records, next)
	if at < uint64(now.Unix()) {
		o.Freshness = m.Stale
		meta.Stale = true
		o.Value.Admission = m.Evidence{Freshness: m.Stale}.Explain()
		o.Value.Warnings = []string{"Expired archive. Historical signatures only."}
	}
	if q != nil {
		if q.named != nil {
			var ok bool
			q.src, q.ref, ok = resolve(records, *q.named)
			if !ok {
				o.Value.Admission = m.Evidence{Freshness: o.Freshness}.Explain()
				return o, meta, nil
			}
		}
		dns := slices.ContainsFunc(o.Value.DNS, func(r m.DNSRecord) bool { return r.Target == device(q.ref.Provider) })
		evidence := m.Evidence{DNS: dns, Freshness: o.Freshness, Revoked: slices.Contains(next.Denied, q.src) || slices.Contains(next.Denied, q.ref.Provider)}
		o.Value.Admission = evidence.Explain()
		for _, r := range records {
			if view, ok := r.Body.Fields.(w.PeerView); ok && view.Viewer == q.src {
				t, err := admission.Compile(&pin, b, q.src, at)
				if err != nil {
					return failed, emptyStatus, err
				}
				o.Value.Admission = Why(t, q.src, q.ref, dns, o.Freshness, now)
				break
			}
		}
		return o, meta, nil
	}
	// Include a sample explanation for the first grant, evaluated as its client.
	if len(o.Value.Edges) > 0 {
		for _, r := range ordered(records) {
			if g, ok := r.Body.Fields.(w.ServiceGrant); ok {
				t, err := admission.Compile(&pin, b, g.Client, at)
				if err != nil {
					return failed, emptyStatus, err
				}
				o.Value.Admission = explainGrant(t, g, records, o.Freshness, now)
				break
			}
		}
	}
	return o, meta, nil
}

func extractMetadata(rs records, pin enrollment.Pin) CollectorStatus {
	var manifest w.NetworkManifest
	if rec, ok := rs[pin.ManifestID]; ok {
		manifest, _ = rec.Body.Fields.(w.NetworkManifest)
	}
	profile := manifest.Profile
	if profile == 0 {
		profile = pin.Profile
	}
	floor := uint64(manifest.Minimum)
	if floor == 0 {
		floor = 1
	}
	return CollectorStatus{
		Generation:           pin.Generation,
		ViewSequence:         pin.ViewSequence,
		CheckpointID:         formatIDHex(pin.Checkpoint),
		CheckpointFloor:      floor,
		SecurityProfile:      FormatSecurityProfile(profile),
		ProfileCode:          profile,
		PeerRuntimeReadiness: PeerReadinessUnknown,
	}
}

type records = map[w.ID]w.Record

func ordered(rs records) []w.Record {
	ids := make([]w.ID, 0, len(rs))
	for id := range rs {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b w.ID) int { return bytes.Compare(a[:], b[:]) })
	out := make([]w.Record, 0, len(ids))
	for _, id := range ids {
		out = append(out, rs[id])
	}
	return out
}
func explainGrant(t *admission.Table, g w.ServiceGrant, rs records, f m.Freshness, now time.Time) m.AdmissionExplain {
	s, ok := rs[g.Service].Body.Fields.(w.ServiceRecord)
	if !ok || len(s.Actions) == 0 {
		return m.Evidence{}.Explain()
	}
	return Why(t, g.Client, service.ServiceRef{Provider: g.Limits.Audience, Name: s.Name, Action: s.Actions[0], Port: s.Port, Class: s.Class, Protocol: s.Protocol}, true, f, now)
}
func device(id w.ID) string { return identity.DeviceID(id).String() }
func normalize(rs records, pin enrollment.Pin, source m.Provenance, now time.Time) Observation {
	manifest := rs[pin.ManifestID].Body.Fields.(w.NetworkManifest)
	profile := manifest.Profile
	if profile == 0 {
		profile = pin.Profile
	}
	o := m.Observe(source, now, m.Topology{
		Generation: pin.Generation,
		Authority:  fmt.Sprintf("Network %x · Root %x · Mode %d · %s", pin.Network[:4], pin.Authority.Root[:4], pin.OnlineMode, FormatSecurityProfile(profile)),
	})
	if pin.OnlineMode == 0 {
		o.Value.Viewer = "Offline bundle archive (all recorded peers)"
	}
	o.Verification = m.Verified
	o.Freshness = m.Fresh
	v := &o.Value
	v.Admission = m.Evidence{Freshness: m.Fresh}.Explain()
	sites := map[uint16]string{}
	for _, s := range manifest.Sites {
		sites[s.Subnet] = string(s.Label)
		v.Sites = append(v.Sites, m.Site{ID: string(s.Label), Name: string(s.Label)})
	}
	orderedRecords := ordered(rs)
	labels := map[w.ID]string{}
	nodeSite := map[w.ID]string{}
	for _, r := range orderedRecords {
		if x, ok := r.Body.Fields.(w.IPNodeRecord); ok {
			labels[x.Device] = string(x.Label)
			nodeSite[x.Device] = sites[x.Subnet]
		}
	}
	labelFor := func(id w.ID) string {
		if l := labels[id]; l != "" {
			return l
		}
		return m.ShortDeviceID(device(id))
	}
	for _, r := range orderedRecords {
		name, subject, authority := "", "", "Network authority"
		switch x := r.Body.Fields.(type) {
		case w.IPNodeRecord:
			id := device(x.Device)
			site := sites[x.Subnet]
			label := string(x.Label)
			v.Peers = append(v.Peers, m.Peer{ID: id, Name: label, SiteID: site})
			v.DNS = append(v.DNS, m.DNSRecord{Name: label + "." + site, Target: id, TargetName: label})
		case w.ServiceRecord:
			v.Services = append(v.Services, m.Service{Provider: device(rs[x.Node].Body.Fields.(w.IPNodeRecord).Device), Name: string(x.Name), Port: uint16(x.Port)})
		case w.ServiceGrant:
			name = "ServiceGrant"
			authority = "Network authority"
			if s, ok := rs[x.Service].Body.Fields.(w.ServiceRecord); ok {
				fromLabel, toLabel := labelFor(x.Client), labelFor(x.Limits.Audience)
				subject = fromLabel + " → " + toLabel + " · " + string(s.Name)
				v.Edges = append(v.Edges, m.GrantEdge{
					From:     device(x.Client),
					FromName: fromLabel,
					To:       device(x.Limits.Audience),
					ToName:   toLabel,
					Service:  string(s.Name),
					Revoked:  slices.Contains(pin.Denied, x.Client) || slices.Contains(pin.Denied, x.Limits.Audience),
				})
			} else {
				subject = labelFor(x.Client) + " → " + labelFor(x.Limits.Audience)
			}
		case w.IPCapability:
			name = "IPCapability"
			authority = "Site authority"
			if g, ok := rs[x.Grant].Body.Fields.(w.ServiceGrant); ok {
				subject = labelFor(g.Client) + " → " + labelFor(g.Limits.Audience)
				if s, ok := rs[x.Service].Body.Fields.(w.ServiceRecord); ok {
					subject += " · " + string(s.Name)
				}
			} else if s, ok := rs[x.Service].Body.Fields.(w.ServiceRecord); ok {
				subject = "Service " + string(s.Name)
			} else {
				subject = "IP capability"
			}
		case w.RelayGrant:
			name = "RelayGrant"
			authority = "Network authority"
			subject = labelFor(x.Device) + " via " + labelFor(x.Server)
		case w.SiteAuthorityCert:
			name = "SiteAuthorityCert"
			authority = "Network root authority"
			if st := sites[x.Subnet]; st != "" {
				subject = "Site " + st + " authority"
			} else {
				subject = "Site authority certificate"
			}
		case w.StaticBundle, w.PeerView:
			if r.Body.Kind == w.KindStaticBundle || pin.OnlineMode != 0 {
				name = "Snapshot"
				authority = "Directory authority"
				subject = fmt.Sprintf("Mesh snapshot · Generation %d", pin.Generation)
				o.SnapshotAge = now.Sub(time.Unix(int64(r.Body.Start), 0))
			}
		}
		if name != "" {
			v.Expiry = append(v.Expiry, m.ExpiryItem{Name: name, Subject: subject, Authority: authority, Expires: time.Unix(int64(r.Body.End), 0)})
		}
	}
	return o
}

// Accept displayed IDs and unambiguous node labels. Never substitute a
// different signed service when the requested action or class is absent.
func resolve(rs records, q m.Query) (w.ID, service.ServiceRef, bool) {
	lookup := func(name string) w.ID {
		var id w.ID
		for _, r := range rs {
			n, ok := r.Body.Fields.(w.IPNodeRecord)
			if ok && (device(n.Device) == name || string(n.Label) == name) {
				if id != (w.ID{}) && id != n.Device {
					return w.ID{}
				}
				id = n.Device
			}
		}
		return id
	}
	src, dst := lookup(q.From), lookup(q.To)
	ref := service.ServiceRef{Provider: dst, Name: w.Token(q.Service), Action: w.Token(q.Action), Class: w.Class(q.Class)}
	if src == (w.ID{}) || dst == (w.ID{}) {
		return src, ref, false
	}
	for _, r := range rs {
		s, ok := r.Body.Fields.(w.ServiceRecord)
		if !ok || s.Name != ref.Name {
			continue
		}
		n, ok := rs[s.Node].Body.Fields.(w.IPNodeRecord)
		if !ok || n.Device != dst {
			continue
		}
		if ref.Port != 0 {
			return src, ref, false
		}
		ref.Port, ref.Protocol = s.Port, s.Protocol
		if ref.Action == "" && len(s.Actions) > 0 {
			ref.Action = s.Actions[0]
		}
		if ref.Class == 0 {
			ref.Class = s.Class
		}
	}
	return src, ref, true
}

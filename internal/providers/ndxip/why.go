package ndxip

import (
	"errors"
	"time"

	m "github.com/ndx-au/ndx-dash/internal/model"
	w "github.com/ndx-au/ndx-ip/core/wire"
	"github.com/ndx-au/ndx-ip/overlay/admission"
	"github.com/ndx-au/ndx-ip/overlay/service"
)

// Why evaluates a directional request in the supplied viewer's scope.
// Discovery is independent of the admission table and cannot confer access.
func Why(t *admission.Table, src w.ID, ref service.ServiceRef, dns bool, freshness m.Freshness, now time.Time) m.AdmissionExplain {
	e := m.Evidence{Freshness: freshness, DNS: dns}
	if t == nil {
		return e.Explain()
	}
	var source, target bool
	for _, p := range append(t.Peers(), t.Local()) {
		source = source || p.Device == src
		target = target || p.Device == ref.Provider
	}
	e.Peer = source && target
	v, err := t.Authorize(src, ref, uint64(now.Unix()))
	var issue *w.Error
	if errors.As(err, &issue) {
		e.Revoked = issue.Code == w.REVOKED
		if issue.Code == w.STALE {
			e.Freshness = m.Stale
		}
	}
	e.Grant = v.Grant != (w.ID{})
	e.Capability = v.Capability != (w.ID{})
	e.Authorized = err == nil
	return e.Explain()
}

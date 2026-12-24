package demo_test

import (
	"testing"
	"time"

	"github.com/ndx-au/ndx-dash/internal/hints"
	"github.com/ndx-au/ndx-dash/internal/providers/demo"
)

func TestMeshVerdicts(t *testing.T) {
	p := demo.New(1, nil)
	check := func(want string) {
		t.Helper()
		o := p.Topology()
		a := o.Value.Admission
		if a.Verdict != want || a.Allowed != (want == "Allowed") || len(a.Checks) != 6 {
			t.Fatal(a)
		}
		for _, c := range a.Checks {
			found := false
			for _, h := range hints.Catalog() {
				found = found || h.ID == c.HintID
			}
			if !found {
				t.Fatal(c)
			}
		}
	}
	check("Allowed")
	p.SetQuorum(false)
	check("Unknown / Out of Scope")
	p.SetQuorum(true)
	p.Advance(time.Minute)
	check("Denied")
	p.Renew()
	check("Allowed")
	p.SetStale(true)
	check("Stale")
	p.SetStale(false)
	p.Revoke()
	check("Revoked")
	o := p.Topology()
	if o.Value.Admission.Reason != "You can still find this device. Its permission to use the service has been withdrawn." || o.Value.Expiry[0].Remaining(o.ObservedAt) != time.Minute {
		t.Fatal(o)
	}
}

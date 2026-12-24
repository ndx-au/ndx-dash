package model

import (
	"encoding/json"
	"testing"
	"time"
)

func TestObservationRoundTrip(t *testing.T) {
	for _, source := range []SourceKind{SourceDemo, SourceOffline, SourceLive} {
		p := Provenance{source, "a", "one", 4}
		o := Observe(p, time.Unix(1, 0).UTC(), "snapshot")
		o.Verification = Verified
		o.Freshness = Stale
		o.SnapshotAge = time.Hour
		data, e := json.Marshal(o)
		if e != nil {
			t.Fatal(e)
		}
		var got Observation[string]
		if e = json.Unmarshal(data, &got); e != nil || got != o || (got.Banner == DemoBanner) != (source == SourceDemo) {
			t.Fatal(got, e)
		}
	}
}

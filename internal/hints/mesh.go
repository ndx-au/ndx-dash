package hints

var mesh = []Hint{
	{"mesh.mode0", "Mode 0", "Inspect a public bundle offline.", "A snapshot paired with an independent pin.", "Offline records may have expired.", "Check the pin and snapshot age.", "trust", "mesh", "source"},
	{"mesh.mode1", "Mode 1", "Inspect the online directory.", "An online source of signed peer views.", "Connectivity alone cannot establish trust.", "Check the latest verified view.", "trust", "mesh", "source"},
	{"mesh.mode2", "Mode 2", "Inspect the replicated directory.", "A mesh backed by directory consensus.", "An isolated member can answer requests.", "Check quorum evidence before relying on a view.", "trust", "mesh", "source"},
	{"mesh.quorum", "Verified quorum", "Reachable does not mean verified.", "Reachability records a response. Quorum requires verified agreement.", "A single response may be stale.", "Compare reachability with quorum status.", "trust", "mesh", "source"},
	{"mesh.relay", "RelayGrant", "Relay access expires within 60 seconds.", "A short-lived relay authorization.", "Expired grants stop forwarding.", "Inspect renewal and expiry times.", "access", "mesh", "grant"},
	{"mesh.why", ":why", "Explain one direction of access.", "An admission verdict for a specific request.", "The reverse direction can have a different result.", "Select a grant and run :why.", "access", "mesh", "why"},
	{"mesh.revoked", "Revoked", "DNS visibility can outlast access.", "A withdrawn permission.", "A name can resolve after access ends.", "Inspect the affected direction and verdict.", "access", "mesh", "expiry"},
	{"mesh.stale", "Stale", "This snapshot is old.", "Fresh data has stopped arriving.", "Earlier verification cannot establish current access.", "Refresh the source and check its age.", "trust", "mesh", "expiry"},
}

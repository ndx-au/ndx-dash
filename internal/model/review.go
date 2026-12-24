package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"time"
)

// Digest binds the ordered review fields. Pending status and local view generation
// are not part of the remote intent. The only argument is an opaque reference.
func (r ApprovalRequest) Digest() string {
	b, _ := json.Marshal([]string{r.ID, r.Issuer, r.ProfileID, r.Provenance.InstanceID, r.Requester, r.Target, r.Operation, string(r.Class), r.KitRevision, r.AllowedOrigin, r.SecretRef, r.Expires.UTC().Format(time.RFC3339Nano), r.Nonce})
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("NDX-SENTINEL-CONTROL-V2\x00"), b...)))
}
func (r ApprovalRequest) Vote(yes bool) ApprovalDecision {
	choice := "denied"
	if yes {
		choice = "approved"
	}
	return ApprovalDecision{ID: r.ID, Intent: r.IntentDigest, IntentDigest: r.IntentDigest, ProfileID: r.ProfileID, Provenance: r.Provenance, Nonce: r.Nonce, Approve: yes, Decision: choice}
}
func (d ApprovalDecision) Receipt() string {
	if d.Approve {
		return "Approval recorded\nExecution has not started\nYou authorized this specific request. Hermes must separately initiate the operation."
	}
	return "Denial recorded\nExecution has not started"
}

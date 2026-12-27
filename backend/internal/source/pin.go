package source

import "octobucket/backend/internal/rpc"

// Pin is the value of a pin field: an identity a connection trusts (a host
// key, later a certificate) and its fingerprint, which is what users
// compare. The kind computes Fingerprint from Value in Normalize and never
// takes one a client sent.
type Pin struct {
	Value       string `json:"value"`
	Fingerprint string `json:"fingerprint"`
}

// Problems of trust on first use: a server identity the connection has no
// pin for (params.pin: the Pin to trust), one other than the pinned
// (params.pinned and params.presented: the fingerprints; nothing to trust),
// and a pin value the kind cannot read (a field error).
const (
	ProblemIdentityUnknown = "identityUnknown"
	ProblemIdentityChanged = "identityChanged"
	ProblemPinInvalid      = "pinInvalid"
)

// CheckPin compares the identity a server presented with the pin of the
// field: nil when it is the pinned one, an untrusted error otherwise. Both
// fingerprints are the kind's own. Every method that reaches the server
// checks it before it sends a secret there: a connection test, the data
// methods and the remotes of jobs.
func CheckPin(field string, pinned *Pin, presented Pin) error {
	switch {
	case pinned == nil || pinned.Fingerprint == "":
		return rpc.Untrustedf(field, ProblemIdentityUnknown, map[string]any{"pin": presented},
			"the server presented %s, which this connection does not trust yet", presented.Fingerprint)
	case pinned.Fingerprint != presented.Fingerprint:
		return rpc.Untrustedf(field, ProblemIdentityChanged,
			map[string]any{"pinned": pinned.Fingerprint, "presented": presented.Fingerprint},
			"the server presented %s, but this connection trusts %s", presented.Fingerprint,
			pinned.Fingerprint)
	}
	return nil
}

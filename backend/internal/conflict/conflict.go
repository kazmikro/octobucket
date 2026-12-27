// Package conflict names what an operation that writes objects does with
// destination keys that already exist.
package conflict

import "octobucket/backend/internal/rpc"

type Policy string

// Policies (the onConflict parameter).
const (
	// Ask starts nothing when a key exists and reports the existing keys.
	Ask     Policy = "ask"
	Skip    Policy = "skip"
	Replace Policy = "replace"
)

// MaxReported caps the existing keys a result lists.
const MaxReported = 100

// ParsePolicy checks an onConflict parameter; "" means Ask.
func ParsePolicy(s string) (Policy, error) {
	switch p := Policy(s); p {
	case "":
		return Ask, nil
	case Ask, Skip, Replace:
		return p, nil
	}
	return "", rpc.InvalidParamsf("onConflict must be ask, skip or replace")
}

// Report caps a sorted list of existing keys for a result; truncated tells
// that there were more. It never returns nil.
func Report(existing []string) (keys []string, truncated bool) {
	if len(existing) > MaxReported {
		return existing[:MaxReported], true
	}
	if existing == nil {
		return []string{}, false
	}
	return existing, false
}

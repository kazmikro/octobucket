package s3x

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"

	"octobucket/backend/internal/rpc"
)

// A client saves lifecycle rules or a policy based on what it loaded: the
// save replaces all of it, so the backend refuses one based on another state
// (not loaded, or changed elsewhere since) with these codes.
const (
	LifecycleChanged = "lifecycleChanged"
	PolicyChanged    = "policyChanged"
)

func RevisionProblems() []string { return []string{LifecycleChanged, PolicyChanged} }

func revisionOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:16])
}

// lifecycleRevision is the revision of rules as the client sees them; no
// configuration is the revision of no rules.
func lifecycleRevision(rules []LifecycleRule) string {
	if rules == nil {
		rules = []LifecycleRule{}
	}
	data, err := json.Marshal(rules)
	if err != nil {
		return ""
	}
	return revisionOf(data)
}

// policyRevision does not depend on the layout of the JSON nor on the order
// of lists: every list of a policy is a set, and servers (MinIO) answer the
// same stored policy with its lists in another order each time. No policy
// ("") has a revision of its own.
func policyRevision(policy string) string {
	var doc any
	dec := json.NewDecoder(strings.NewReader(policy))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return revisionOf([]byte(policy))
	}
	data, err := canonicalJSON(doc)
	if err != nil {
		return revisionOf([]byte(policy))
	}
	return revisionOf(data)
}

// canonicalJSON encodes v with object keys and list items sorted; a list of
// one item is that item (servers write "Action": "s3:GetObject" for a list).
func canonicalJSON(v any) ([]byte, error) {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]json.RawMessage, len(t))
		for k, item := range t {
			data, err := canonicalJSON(item)
			if err != nil {
				return nil, err
			}
			out[k] = data
		}
		return marshalPlain(out)
	case []any:
		if len(t) == 1 {
			return canonicalJSON(t[0])
		}
		items := make([]json.RawMessage, 0, len(t))
		for _, item := range t {
			data, err := canonicalJSON(item)
			if err != nil {
				return nil, err
			}
			items = append(items, data)
		}
		slices.SortFunc(items, func(a, b json.RawMessage) int { return bytes.Compare(a, b) })
		return marshalPlain(items)
	}
	return marshalPlain(v)
}

func marshalPlain(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

// checkRevision refuses a save whose base is not the stored revision.
func checkRevision(base, stored, code, what string) error {
	if base == "" {
		return rpc.Errorf(rpc.KindConflict, "%s: nothing was loaded to save over; load first", what).
			WithDetail(code)
	}
	if base != stored {
		return rpc.Errorf(rpc.KindConflict, "%s: changed on the server since loaded; load again", what).
			WithDetail(code)
	}
	return nil
}

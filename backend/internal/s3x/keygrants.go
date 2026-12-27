package s3x

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strconv"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

// KeyGrant is a statement of a bucket policy that gives one access key of the
// provider access to the whole bucket at one of the levels
// (s3kind.KeyGrantLevels).
type KeyGrant struct {
	Principal string            `json:"principal"`
	Values    map[string]string `json:"values"`
	Level     string            `json:"level"`
}

const (
	// KeyGrantLevelUnknown: the level is none of s3kind.KeyGrantLevels.
	KeyGrantLevelUnknown = "keyGrantLevelUnknown"
	keyGrantLevelField   = "level"
)

func KeyGrantProblems() []string {
	return append(s3kind.KeyGrantProblems(), KeyGrantLevelUnknown)
}

var (
	keyGrantRead = []string{"s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation"}
	// Uploads in parts need the multipart actions; a write without delete
	// would leave a key unable to replace what it wrote with a versioned
	// overwrite or clean up after a failed upload.
	keyGrantReadWrite = append(slices.Clone(keyGrantRead),
		"s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload",
		"s3:ListBucketMultipartUploads", "s3:ListMultipartUploadParts")
)

func keyGrantActions(level string) []string {
	switch level {
	case s3kind.KeyGrantRead:
		return keyGrantRead
	case s3kind.KeyGrantReadWrite:
		return keyGrantReadWrite
	}
	return nil
}

// CheckKeyGrant is the check of the values of a key and the level of a grant:
// the principal they make, or the problem with them.
func CheckKeyGrant(kp s3kind.KeyPrincipals, values map[string]string, level string) (string, error) {
	principal, problem := kp.Principal(values)
	if problem.Code != "" {
		return "", rpc.Problemf(problem.Field, problem.Code, "the %s of the key is not valid", problem.Field)
	}
	if keyGrantActions(level) == nil {
		return "", rpc.Problemf(keyGrantLevelField, KeyGrantLevelUnknown, "unknown access level %q", level)
	}
	return principal, nil
}

// policyText is a policy document with its statements as they are, so that
// changing one statement leaves the text of the others alone.
type policyText struct {
	fields     map[string]json.RawMessage
	statements []json.RawMessage
}

// parsePolicyText reads a policy CheckPolicy accepts; "" is a policy with no
// statements.
func parsePolicyText(policy string) (policyText, error) {
	if strings.TrimSpace(policy) == "" {
		return policyText{fields: map[string]json.RawMessage{}}, nil
	}
	if err := CheckPolicy(policy); err != nil {
		return policyText{}, err
	}
	var p policyText
	if err := json.Unmarshal([]byte(policy), &p.fields); err != nil {
		return policyText{}, err
	}
	st := p.fields["Statement"]
	if json.Unmarshal(st, &p.statements) != nil {
		p.statements = []json.RawMessage{st}
	}
	return p, nil
}

// text is the policy indented as the editor shows it: Version first, then
// the other fields in name order, Statement last; "" when no statement is
// left.
func (p policyText) text() (string, error) {
	if len(p.statements) == 0 {
		return "", nil
	}
	statements, err := json.Marshal(p.statements)
	if err != nil {
		return "", err
	}
	version, ok := p.fields["Version"]
	if !ok {
		version, _ = json.Marshal(policyVersion)
	}
	keys := slices.Sorted(maps.Keys(p.fields))
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == "Version" || k == "Statement" })
	var compact bytes.Buffer
	compact.WriteString(`{"Version":`)
	compact.Write(version)
	for _, k := range keys {
		name, _ := json.Marshal(k)
		compact.WriteString(",")
		compact.Write(name)
		compact.WriteString(":")
		compact.Write(p.fields[k])
	}
	compact.WriteString(`,"Statement":`)
	compact.Write(statements)
	compact.WriteString("}")
	var out bytes.Buffer
	if err := json.Indent(&out, compact.Bytes(), "", "  "); err != nil {
		return "", err
	}
	return out.String(), nil
}

// KeyGrants lists the grants of a policy of the bucket of ARN arn: Allow
// statements without conditions for one key kp parses, with exactly the
// actions of a level, on exactly the bucket and all its objects. A policy
// that does not parse has none (the editor shows its problem).
func KeyGrants(policy, arn string, kp s3kind.KeyPrincipals) []KeyGrant {
	p, err := parsePolicyText(policy)
	if err != nil {
		return nil
	}
	var out []KeyGrant
	for _, raw := range p.statements {
		if g, ok := keyGrantOf(raw, arn, kp); ok {
			out = append(out, g)
		}
	}
	return out
}

// AddKeyGrant gives the key of principal access at level: its grants are
// replaced by one at the place of the first, or one is added at the end.
func AddKeyGrant(policy, arn string, kp s3kind.KeyPrincipals, principal, level string) (string, error) {
	p, err := parsePolicyText(policy)
	if err != nil {
		return "", err
	}
	others := slices.DeleteFunc(slices.Clone(p.statements), func(raw json.RawMessage) bool {
		g, ok := keyGrantOf(raw, arn, kp)
		return ok && g.Principal == principal
	})
	grant, err := json.Marshal(policyStatement{
		Sid:       keyGrantSid(others, kp, principal, level),
		Effect:    "Allow",
		Principal: map[string]any{"AWS": []string{principal}},
		Action:    keyGrantActions(level),
		Resource:  []string{arn, arn + "/*"},
	})
	if err != nil {
		return "", err
	}
	out := make([]json.RawMessage, 0, len(p.statements)+1)
	added := false
	for _, raw := range p.statements {
		if g, ok := keyGrantOf(raw, arn, kp); ok && g.Principal == principal {
			if !added {
				out = append(out, grant)
				added = true
			}
			continue
		}
		out = append(out, raw)
	}
	if !added {
		out = append(out, grant)
	}
	p.statements = out
	return p.text()
}

// RemoveKeyGrant takes the grants of the key of principal out of the policy;
// "" when no statement is left.
func RemoveKeyGrant(policy, arn string, kp s3kind.KeyPrincipals, principal string) (string, error) {
	p, err := parsePolicyText(policy)
	if err != nil {
		return "", err
	}
	p.statements = slices.DeleteFunc(p.statements, func(raw json.RawMessage) bool {
		g, ok := keyGrantOf(raw, arn, kp)
		return ok && g.Principal == principal
	})
	return p.text()
}

func keyGrantOf(raw json.RawMessage, arn string, kp s3kind.KeyPrincipals) (KeyGrant, bool) {
	var st map[string]any
	if json.Unmarshal(raw, &st) != nil || st["Effect"] != "Allow" {
		return KeyGrant{}, false
	}
	for _, k := range []string{"Condition", "NotPrincipal", "NotAction", "NotResource"} {
		if _, ok := st[k]; ok {
			return KeyGrant{}, false
		}
	}
	principals, ok := st["Principal"].(map[string]any)
	if !ok || len(principals) != 1 {
		return KeyGrant{}, false
	}
	named := stringList(principals["AWS"])
	if len(named) != 1 {
		return KeyGrant{}, false
	}
	values, ok := kp.Parse(named[0])
	if !ok {
		return KeyGrant{}, false
	}
	if !sameSet(stringList(st["Resource"]), []string{arn, arn + "/*"}, false) {
		return KeyGrant{}, false
	}
	actions := stringList(st["Action"])
	for _, level := range s3kind.KeyGrantLevels() {
		if sameSet(actions, keyGrantActions(level), true) {
			return KeyGrant{Principal: named[0], Values: values, Level: level}, true
		}
	}
	return KeyGrant{}, false
}

func sameSet(got, want []string, fold bool) bool {
	norm := func(s []string) []string {
		out := slices.Clone(s)
		if fold {
			for i := range out {
				out[i] = strings.ToLower(out[i])
			}
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return len(got) > 0 && slices.Equal(norm(got), norm(want))
}

// keyGrantSid names a grant by its level and the values of its key (letters
// and digits only, as AWS takes in a Sid), with a number where one of
// statements has the name.
func keyGrantSid(statements []json.RawMessage, kp s3kind.KeyPrincipals, principal, level string) string {
	var b strings.Builder
	b.WriteString("KeyGrant")
	b.WriteString(strings.ToUpper(level[:1]) + level[1:])
	values, _ := kp.Parse(principal)
	for _, f := range kp.Fields() {
		for _, r := range values[f.ID] {
			if r < 128 && (r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
				b.WriteRune(r)
			}
		}
	}
	base := b.String()
	taken := make(map[string]bool, len(statements))
	for _, raw := range statements {
		var st struct {
			Sid string `json:"Sid"`
		}
		if json.Unmarshal(raw, &st) == nil {
			taken[st.Sid] = true
		}
	}
	sid := base
	for i := 2; taken[sid]; i++ {
		sid = base + strconv.Itoa(i)
	}
	return sid
}

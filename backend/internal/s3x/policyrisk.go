package s3x

import (
	"encoding/json"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"octobucket/backend/internal/rpc"
)

// Risks of a bucket policy that saving it needs confirmed (PolicyRisks). A
// "may" code is the same as its plain one for a statement with a
// Condition: whether it applies depends on the request.
const (
	// PolicyLockout: a Deny for everyone (or for named principals, who may be
	// the connection's own) covers changing or removing the policy itself;
	// on AWS only the account's root user can remove such a policy.
	PolicyLockout    = "policyLockout"
	PolicyMayLockout = "policyMayLockout"
	// PolicyDeniesEveryone: a Deny for everyone covers reading, listing or
	// writing objects, but not the policy.
	PolicyDeniesEveryone   = "policyDeniesEveryone"
	PolicyMayDenyEveryone  = "policyMayDenyEveryone"
	PolicyPublic           = "policyPublic"
	PolicyMayBePublic      = "policyMayBePublic"
	PolicyRisksUnconfirmed = "policyRisksUnconfirmed"
)

func PolicyRiskCodes() []string {
	return []string{
		PolicyLockout, PolicyMayLockout, PolicyDeniesEveryone, PolicyMayDenyEveryone, PolicyPublic,
		PolicyMayBePublic, PolicyRisksUnconfirmed,
	}
}

// Who a statement applies to (PolicyRisk.Principal).
const (
	principalEveryone       = "everyone"
	principalEveryoneExcept = "everyoneExcept"
	principalNamed          = "named"
)

// PolicyRisk is one risk of one statement.
type PolicyRisk struct {
	Code string `json:"code"`
	// Statement is the statement's Sid, or "#<n>" (from 1) without one.
	Statement string `json:"statement"`
	Principal string `json:"principal"`
	// Actions are the actions of riskActions the statement covers, or for
	// public access of none of them, its own Action list.
	Actions []string `json:"actions"`
	// Resources are the statement's own Resource (or NotResource, prefixed
	// with "not ") entries; empty when it has neither.
	Resources []string `json:"resources,omitempty"`
}

// PolicyRiskCheck is what saving a policy needs confirmed: Confirmation
// goes into bucket.putPolicy as confirmRisks; ConfirmByName asks the client
// to have the bucket name typed (a lockout).
type PolicyRiskCheck struct {
	Risks         []PolicyRisk `json:"risks,omitempty"`
	Confirmation  string       `json:"confirmation,omitempty"`
	ConfirmByName bool         `json:"confirmByName,omitempty"`
}

// Actions a risk is judged by: managing the policy (on the bucket) and the
// data (listing on the bucket, the rest on objects).
var (
	policyActions = []string{"s3:PutBucketPolicy", "s3:DeleteBucketPolicy"}
	bucketActions = []string{"s3:ListBucket"}
	objectActions = []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject"}
)

var s3ARN = regexp.MustCompile(`^arn:[^:]*:s3:::(.*)$`)

// objectProbe stands for any object key: a pattern matches it only with a
// "*" where the key begins (no pattern has a NUL).
const objectProbe = "\x00"

// PolicyRisks finds what a policy of the bucket does that saving it needs
// confirmed. It reads the statements' structure and does not evaluate IAM:
// - everyone is Principal "*" or a principal map with a "*" value (AWS: "*");
// NotPrincipal is everyone but those named;
// - actions are matched as IAM globs, case-insensitive; NotAction covers
// every action it does not match; no Action and no NotAction covers all;
// - resources are matched as globs against the bucket's ARN of any
// partition and against any of its objects; NotResource covers what it does
// not match; no Resource and no NotResource, or one not an S3 ARN, covers
// all;
// - a statement with a Condition gets the "may" code.
// A policy that does not parse has no risks: CheckPolicy refuses it.
func PolicyRisks(policy, bucket string) PolicyRiskCheck {
	var doc struct {
		Statement json.RawMessage `json:"Statement"`
	}
	if json.Unmarshal([]byte(policy), &doc) != nil {
		return PolicyRiskCheck{}
	}
	var list []map[string]any
	if json.Unmarshal(doc.Statement, &list) != nil {
		var one map[string]any
		if json.Unmarshal(doc.Statement, &one) != nil {
			return PolicyRiskCheck{}
		}
		list = []map[string]any{one}
	}
	var out PolicyRiskCheck
	for i, st := range list {
		r, ok := statementRisk(st, i, bucket)
		if !ok {
			continue
		}
		out.Risks = append(out.Risks, r)
		if r.Code == PolicyLockout || r.Code == PolicyMayLockout {
			out.ConfirmByName = true
		}
	}
	if len(out.Risks) > 0 {
		out.Confirmation = revisionOf([]byte("policy risks\x00" + bucket + "\x00" + policyRevision(policy)))
	}
	return out
}

// CheckPolicyRisks refuses a policy with risks unless confirm is the
// confirmation PolicyRisks gave for this policy of this bucket.
func CheckPolicyRisks(policy, bucket, confirm string) error {
	rc := PolicyRisks(policy, bucket)
	if len(rc.Risks) == 0 || confirm == rc.Confirmation {
		return nil
	}
	return rpc.Problemf(policyField, PolicyRisksUnconfirmed,
		"the policy has risks that were not confirmed for this text").
		WithParams(map[string]any{"risks": rc.Risks})
}

func statementRisk(st map[string]any, i int, bucket string) (PolicyRisk, bool) {
	r := PolicyRisk{Statement: "#" + strconv.Itoa(i+1)}
	if sid, ok := st["Sid"].(string); ok && sid != "" {
		r.Statement = sid
	}
	effect, _ := st["Effect"].(string)
	_, conditional := st["Condition"]
	switch {
	case st["NotPrincipal"] != nil:
		r.Principal = principalEveryoneExcept
	case st["Principal"] == nil || isEveryone(st["Principal"]):
		r.Principal = principalEveryone
	default:
		r.Principal = principalNamed
	}
	r.Resources = statementResources(st)

	onBucket := coversResource(st, bucket)
	onObjects := coversResource(st, bucket+"/"+objectProbe) || coversSomeObject(st, bucket)
	var covered []string
	add := func(onIt bool, actions []string) bool {
		var found bool
		for _, a := range actions {
			if onIt && coversAction(st, a) {
				covered = append(covered, a)
				found = true
			}
		}
		return found
	}
	policy := add(onBucket, policyActions)
	data := add(onBucket, bucketActions)
	data = add(onObjects, objectActions) || data
	r.Actions = covered

	switch {
	case strings.EqualFold(effect, "Deny") && policy:
		r.Code = pick(conditional, PolicyMayLockout, PolicyLockout)
	case strings.EqualFold(effect, "Deny") && data && r.Principal != principalNamed:
		r.Code = pick(conditional, PolicyMayDenyEveryone, PolicyDeniesEveryone)
	case strings.EqualFold(effect, "Allow") && r.Principal != principalNamed:
		r.Code = pick(conditional, PolicyMayBePublic, PolicyPublic)
		if len(r.Actions) == 0 {
			r.Actions = ownActions(st)
		}
	default:
		return PolicyRisk{}, false
	}
	return r, true
}

func pick(conditional bool, may, does string) string {
	if conditional {
		return may
	}
	return does
}

// isEveryone: "*", or a principal map with "*" among the values of a key.
func isEveryone(p any) bool {
	switch v := p.(type) {
	case string:
		return v == "*"
	case map[string]any:
		for _, inner := range v {
			if slices.Contains(stringList(inner), "*") {
				return true
			}
		}
	}
	return false
}

// strings_ reads a policy element that is a string or a list of them.
func stringList(v any) []string {
	switch t := v.(type) {
	case string:
		return []string{t}
	case []any:
		out := make([]string, 0, len(t))
		for _, e := range t {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func coversAction(st map[string]any, action string) bool {
	if v, ok := st["Action"]; ok {
		return anyGlob(stringList(v), action, true)
	}
	if v, ok := st["NotAction"]; ok {
		return !anyGlob(stringList(v), action, true)
	}
	return true
}

func ownActions(st map[string]any) []string {
	if v, ok := st["Action"]; ok {
		return stringList(v)
	}
	var out []string
	for _, a := range stringList(st["NotAction"]) {
		out = append(out, "not "+a)
	}
	return out
}

func statementResources(st map[string]any) []string {
	if v, ok := st["Resource"]; ok {
		return stringList(v)
	}
	var out []string
	for _, r := range stringList(st["NotResource"]) {
		out = append(out, "not "+r)
	}
	return out
}

// coversResource: the statement's resources match the bucket path (bucket
// or bucket/key) of an S3 ARN.
func coversResource(st map[string]any, path string) bool {
	if v, ok := st["Resource"]; ok {
		return anyResource(stringList(v), path, false)
	}
	if v, ok := st["NotResource"]; ok {
		return !anyResource(stringList(v), path, false)
	}
	return true
}

// coversSomeObject: a Resource matches some object of the bucket (a
// pattern such as bucket/public/*).
func coversSomeObject(st map[string]any, bucket string) bool {
	v, ok := st["Resource"]
	if !ok {
		return false
	}
	return anyResource(stringList(v), bucket+"/", true)
}

func anyResource(patterns []string, path string, prefix bool) bool {
	for _, p := range patterns {
		if p == "*" {
			return true
		}
		m := s3ARN.FindStringSubmatch(p)
		if m == nil {
			// Not an S3 ARN of a bucket: unsure, so it counts.
			return true
		}
		if globMatch(m[1], path, prefix, false) {
			return true
		}
	}
	return false
}

func anyGlob(patterns []string, s string, fold bool) bool {
	for _, p := range patterns {
		if globMatch(p, s, false, fold) {
			return true
		}
	}
	return false
}

// globMatch matches s against an IAM pattern ("*" any run, "?" one
// character). With prefix, it reports whether some string beginning with s
// matches. objectProbe in s is matched only by "*".
func globMatch(p, s string, prefix, fold bool) bool {
	if fold {
		p, s = strings.ToLower(p), strings.ToLower(s)
	}
	return glob(p, s, prefix)
}

func glob(p, s string, prefix bool) bool {
	for len(p) > 0 {
		if prefix && len(s) == 0 {
			return true
		}
		switch {
		case p[0] == '*':
			for k := 0; k <= len(s); k++ {
				if glob(p[1:], s[k:], prefix) {
					return true
				}
			}
			return false
		case len(s) > 0 && s[0] == objectProbe[0]:
			return false
		case len(s) > 0 && (p[0] == '?' || p[0] == s[0]):
			p, s = p[1:], s[1:]
		default:
			return false
		}
	}
	return len(s) == 0
}

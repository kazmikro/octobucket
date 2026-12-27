package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"unicode/utf16"
)

const (
	featureKeyGrants = "keyGrants"
	featurePolicies  = "policies"

	unsupported = "unsupported"
)

type grantInput struct {
	bucketRef

	Values map[string]string `json:"values" jsonschema:"what names the access key, by field id: see grantFields of list_bucket_access"`
	Level  string            `json:"level" jsonschema:"access level, e.g. read or readWrite: see grantLevels of list_bucket_access"`
}

type revokeInput struct {
	bucketRef

	Principal string `json:"principal" jsonschema:"principal of the grant, from list_bucket_access"`
}

type policyInput struct {
	bucketRef

	Policy string `json:"policy" jsonschema:"the whole new policy as JSON text; empty removes the policy"`
}

func accessTools() []tool {
	return []tool{
		{
			name: "list_bucket_access", title: "Show who has access",
			about: "Shows which access keys a bucket's policy gives access to, what else the policy risks, and how " +
				"grant_bucket_access names a key on this provider. The owner's own keys are not listed.",
			effect: reads, asks: neverAsks,
			methods: []string{"connection.profile", "bucket.getPolicy", "bucket.keyGrants", "bucket.checkPolicy"},
			add:     run(listAccess),
		},
		{
			name: "get_bucket_policy", title: "Show bucket policy",
			about:  "Returns the policy of a bucket as JSON text, empty when it has none.",
			effect: reads, asks: neverAsks, methods: []string{"bucket.getPolicy"},
			add: run(func(ctx context.Context, c *call, in bucketRef) (any, error) {
				p, err := c.policy(ctx, in)
				return params{"policy": p.Policy}, err
			}),
		},
		{
			name: "grant_bucket_access", title: "Give a key access to a bucket",
			about: "Gives an existing access key (of another user or project) access to a bucket through its policy, " +
				"or changes its level. Works where the keyGrants feature is available; elsewhere use set_bucket_policy. " +
				"Cannot create users or keys. Asks the user first.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "connection.profile", "bucket.getPolicy", "bucket.addKeyGrant",
				"bucket.checkPolicy", "bucket.putPolicy", "bucket.keyGrants"},
			add: run(grantAccess),
		},
		{
			name: "revoke_bucket_access", title: "Take a key's access away",
			about: "Removes the access grant_bucket_access gave to a key. Asks the user first. " +
				"The provider may take some seconds to apply it.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "bucket.getPolicy", "bucket.keyGrants", "bucket.removeKeyGrant",
				"bucket.checkPolicy", "bucket.putPolicy", "bucket.deletePolicy"},
			add: run(revokeAccess),
		},
		{
			name: "set_bucket_policy", title: "Replace bucket policy",
			about: "Replaces the whole policy of a bucket: read it with get_bucket_policy and keep the statements " +
				"that should stay. Asks the user first, showing the difference and the risks.",
			effect: writes, asks: alwaysAsks,
			methods: []string{"connection.list", "bucket.getPolicy", "bucket.checkPolicy", "bucket.putPolicy",
				"bucket.deletePolicy"},
			add: run(setPolicy),
		},
	}
}

type storedPolicy struct {
	Policy   string `json:"policy"`
	Revision string `json:"revision"`
}

func (c *call) policy(ctx context.Context, r bucketRef) (storedPolicy, error) {
	var p storedPolicy
	err := c.rpc(ctx, "bucket.getPolicy", r.params(), &p)
	return p, err
}

type keyGrant struct {
	Principal string            `json:"principal"`
	Values    map[string]string `json:"values"`
	Level     string            `json:"level"`
}

func (c *call) grants(ctx context.Context, r bucketRef, policy string) ([]keyGrant, error) {
	var list struct {
		Items []keyGrant `json:"items"`
	}
	err := c.rpc(ctx, "bucket.keyGrants", with(r.params(), params{"policy": policy}), &list)
	return nonNil(list.Items), err
}

type policyRisk struct {
	Code      string   `json:"code"`
	Statement string   `json:"statement"`
	Principal string   `json:"principal"`
	Actions   []string `json:"actions"`
	Resources []string `json:"resources,omitempty"`
}

type policyCheck struct {
	Reason        string         `json:"reason"`
	Params        map[string]any `json:"params"`
	Risks         []policyRisk   `json:"risks"`
	Confirmation  string         `json:"confirmation"`
	ConfirmByName bool           `json:"confirmByName"`
}

func (c *call) checkPolicy(ctx context.Context, r bucketRef, policy string) (policyCheck, error) {
	var check policyCheck
	err := c.rpc(ctx, "bucket.checkPolicy", with(r.params(), params{"policy": policy}), &check)
	if err == nil && check.Reason != "" {
		err = fmt.Errorf("the policy is not valid: %s %v", check.Reason, check.Params)
	}
	return check, err
}

// feature is one of the profile; a kind that does not know it lacks it.
func (p profile) feature(id string) feature {
	for _, f := range p.Features {
		if f.ID == id {
			return f
		}
	}
	return feature{ID: id, Status: unsupported}
}

func listAccess(ctx context.Context, c *call, in bucketRef) (any, error) {
	p, err := c.profile(ctx, in.ConnID, in.Bucket)
	if err != nil {
		return nil, err
	}
	if f := p.feature(featurePolicies); f.Status == unsupported {
		return params{"policiesUnavailable": params{
			"reason": f.Reason, "hint": "this provider manages access in its own console, not in the bucket",
		}}, nil
	}
	stored, err := c.policy(ctx, in)
	if err != nil {
		return nil, err
	}
	out := params{"hasPolicy": stored.Policy != ""}
	if stored.Policy != "" {
		check, err := c.checkPolicy(ctx, in, stored.Policy)
		if err != nil {
			return nil, err
		}
		out["risks"] = nonNil(check.Risks)
	}
	f := p.feature(featureKeyGrants)
	if f.Status == unsupported {
		out["grantsUnavailable"] = params{"reason": f.Reason, "hint": "read the policy with get_bucket_policy"}
		return out, nil
	}
	grants, err := c.grants(ctx, in, stored.Policy)
	if err != nil {
		return nil, err
	}
	out["grants"], out["grantFields"], out["grantLevels"] = grants, f.Params["fields"], f.Params["levels"]
	return out, nil
}

func grantAccess(ctx context.Context, c *call, in grantInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	p, err := c.profile(ctx, in.ConnID, in.Bucket)
	if err != nil {
		return nil, err
	}
	f := p.feature(featureKeyGrants)
	if f.Status == unsupported {
		return nil, fmt.Errorf("this provider cannot give one access key access to a bucket (%s). "+
			"Where get_capabilities lists policies as available, set_bucket_policy can name other principals", f.Reason)
	}
	stored, err := c.policy(ctx, in.bucketRef)
	if err != nil {
		return nil, err
	}
	var edited struct {
		Policy string `json:"policy"`
	}
	if err := c.rpc(ctx, "bucket.addKeyGrant", with(in.params(), params{
		"policy": stored.Policy, "values": in.Values, "level": in.Level,
	}), &edited); err != nil {
		return nil, err
	}
	var key []string
	for _, k := range slices.Sorted(maps.Keys(in.Values)) {
		key = append(key, ascii(k)+" "+quoted(in.Values[k]))
	}
	changed, err := c.savePolicy(ctx, in.bucketRef, question{
		title: fmt.Sprintf("Give %s access to %s?", quoted(in.Level), in.name(conn)),
		who:   "To the key: " + strings.Join(key, ", "),
		conn:  conn,
	}, stored, edited.Policy)
	if err != nil {
		return nil, err
	}
	return c.accessAfter(ctx, in.bucketRef, changed)
}

func revokeAccess(ctx context.Context, c *call, in revokeInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	stored, err := c.policy(ctx, in.bucketRef)
	if err != nil {
		return nil, err
	}
	grants, err := c.grants(ctx, in.bucketRef, stored.Policy)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(grants, func(g keyGrant) bool { return g.Principal == in.Principal }) {
		return nil, errors.New("the bucket has no grant for this principal: see list_bucket_access")
	}
	var edited struct {
		Policy string `json:"policy"`
	}
	if err := c.rpc(ctx, "bucket.removeKeyGrant", with(in.params(), params{
		"policy": stored.Policy, "principal": in.Principal,
	}), &edited); err != nil {
		return nil, err
	}
	changed, err := c.savePolicy(ctx, in.bucketRef, question{
		title: fmt.Sprintf("Take access to %s away?", in.name(conn)),
		who:   "From: " + quoted(in.Principal),
		conn:  conn,
	}, stored, edited.Policy)
	if err != nil {
		return nil, err
	}
	return c.accessAfter(ctx, in.bucketRef, changed)
}

func setPolicy(ctx context.Context, c *call, in policyInput) (any, error) {
	conn, err := c.connName(ctx, in.ConnID)
	if err != nil {
		return nil, err
	}
	stored, err := c.policy(ctx, in.bucketRef)
	if err != nil {
		return nil, err
	}
	q := question{title: "Change the policy of " + in.name(conn) + "?", conn: conn}
	if strings.TrimSpace(in.Policy) == "" {
		in.Policy = ""
		q.title = "Remove the policy of " + in.name(conn) + "?"
	}
	changed, err := c.savePolicy(ctx, in.bucketRef, q, stored, in.Policy)
	return params{"changed": changed}, err
}

// accessAfter reads the grants back: a provider may apply a policy with a
// delay, or not as it was sent.
func (c *call) accessAfter(ctx context.Context, r bucketRef, changed bool) (any, error) {
	out := params{"changed": changed}
	after, err := c.policy(ctx, r)
	if err == nil {
		out["grants"], err = c.grants(ctx, r, after.Policy)
	}
	if err != nil {
		// Saved all the same: not an error of the change.
		delete(out, "grants")
		out["readBackError"] = describe(err).Error()
	}
	return out, nil
}

// savePolicy asks q, to which it adds the difference of the policies and the
// risks of the new one ("" removes it), then stores it over the revision
// read. false: there was nothing to change.
func (c *call) savePolicy(
	ctx context.Context, r bucketRef, q question, stored storedPolicy, policy string,
) (changed bool, err error) {
	before, err := policyParts(stored.Policy)
	if err != nil {
		return false, fmt.Errorf("read the stored policy: %w", err)
	}
	after, err := policyParts(policy)
	if err != nil {
		return false, fmt.Errorf("read the new policy: %w", err)
	}
	diff, err := compare(before, after)
	if err != nil {
		return false, err
	}
	if diff.none() {
		return false, nil
	}
	if q.details, err = diff.details(); err != nil {
		return false, err
	}
	q.state = stored.Revision
	if policy == "" {
		if err := c.confirm(q); err != nil {
			return false, err
		}
		err := c.rpc(ctx, "bucket.deletePolicy", with(r.params(), params{"revision": stored.Revision}), nil)
		return err == nil, err
	}
	// What is stored is what was shown: of a key given twice, readers may
	// take either value.
	if policy, err = normalized(policy); err != nil {
		return false, err
	}
	check, err := c.checkPolicy(ctx, r, policy)
	if err != nil {
		return false, err
	}
	var risks []string
	for _, risk := range check.Risks {
		text := riskText(risk.Code)
		if !slices.Contains(q.warnings, text) {
			q.warnings = append(q.warnings, text)
		}
		risks = append(risks, fmt.Sprintf("In statement %s: %s (%s)",
			quoted(risk.Statement), text, ascii(strings.Join(risk.Actions, ", "))))
	}
	q.details = append(risks, q.details...)
	if check.ConfirmByName {
		q.typed = r.Bucket
	}
	q.state += "\n" + check.Confirmation
	if err := c.confirm(q); err != nil {
		return false, err
	}
	p := params{"policy": policy, "revision": stored.Revision}
	if check.Confirmation != "" {
		p["confirmRisks"] = check.Confirmation
	}
	err = c.rpc(ctx, "bucket.putPolicy", with(r.params(), p), nil)
	return err == nil, err
}

func riskText(code string) string {
	switch code {
	case "policyLockout":
		return "may lock you out of the bucket's policy"
	case "policyMayLockout":
		return "may lock you out of the bucket's policy (conditional)"
	case "policyDeniesEveryone":
		return "denies everyone access to data"
	case "policyMayDenyEveryone":
		return "denies everyone access to data (conditional)"
	case "policyPublic":
		return "open to everyone on the internet"
	case "policyMayBePublic":
		return "open to everyone on the internet (conditional)"
	}
	return quoted(code)
}

// policyParts are the statements of a policy and, as one more part, what is
// around them.
func policyParts(policy string) ([]json.RawMessage, error) {
	if policy == "" {
		return nil, nil
	}
	v, err := decodeJSON([]byte(policy))
	if err != nil {
		return nil, err
	}
	doc, ok := v.(map[string]any)
	if !ok {
		return nil, errors.New("a policy is a JSON object")
	}
	statements, ok := doc["Statement"].([]any)
	if !ok {
		statements = []any{doc["Statement"]}
	}
	rest := maps.Clone(doc)
	delete(rest, "Statement")
	var parts []json.RawMessage
	for _, part := range append(statements, rest) {
		b, err := json.Marshal(part)
		if err != nil {
			return nil, fmt.Errorf("encode JSON: %w", err)
		}
		parts = append(parts, b)
	}
	return parts, nil
}

func normalized(text string) (string, error) {
	v, err := decodeJSON([]byte(text))
	if err != nil {
		return "", err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode JSON: %w", err)
	}
	return string(b), nil
}

func decodeJSON(b []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("not valid JSON: text after the value")
	}
	return v, nil
}

func ascii(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= ' ' && r <= '~' {
			b.WriteRune(r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			fmt.Fprintf(&b, `\u%04x`, u)
		}
	}
	return b.String()
}

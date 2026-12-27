//go:build integration

package itest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func anonGet(t *testing.T, e Env, bucket, key string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(Ctx(t), http.MethodGet, e.Endpoint+"/"+bucket+"/"+key, nil)
	if err != nil {
		t.Fatalf("NewRequest(GET %s/%s): %v", bucket, key, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("anonymous GET %s/%s: %v", bucket, key, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func TestPolicy_PublicReadAndInvalidJSON(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	v.put(t, "public/x.txt", "pub")
	v.put(t, "private/x.txt", "priv")
	var got struct {
		Policy string `json:"policy"`
	}
	if err := v.call(t, "bucket.getPolicy", nil, &got); err != nil {
		t.Fatalf("bucket.getPolicy: %v", err)
	}
	if got.Policy != "" {
		t.Fatalf("bucket.getPolicy() = %q, want no policy", got.Policy)
	}
	if code := anonGet(t, v.e, v.bucket, "public/x.txt"); code != http.StatusForbidden {
		t.Fatalf("anonymous GET public/x.txt before bucket.putPolicy = %d, want %d",
			code, http.StatusForbidden)
	}
	policy := `{
  "Version": "2012-10-17",
  "Statement": [{
    "Effect": "Allow",
    "Principal": {"AWS": ["*"]},
    "Action": ["s3:GetObject"],
    "Resource": ["arn:aws:s3:::` + v.bucket + `/public/*"]
  }]
}`
	// Public access needs a confirmation of this very text, and the
	// backend enforces it: a raw put without one changes nothing.
	expectDetail(t, "bucket.putPolicy(unconfirmed)",
		v.call(t, "bucket.putPolicy", map[string]any{"policy": policy, "revision": v.revision(t, "bucket.getPolicy")}, nil),
		rpc.KindValidation, "policyRisksUnconfirmed")
	if code := anonGet(t, v.e, v.bucket, "public/x.txt"); code != http.StatusForbidden {
		t.Fatalf("anonymous GET public/x.txt after an unconfirmed bucket.putPolicy = %d, want %d",
			code, http.StatusForbidden)
	}
	if err := v.call(t, "bucket.putPolicy", map[string]any{"policy": policy, "revision": v.revision(t, "bucket.getPolicy"),
		"confirmRisks": v.policyConfirmation(t, policy)}, nil); err != nil {
		t.Fatalf("bucket.putPolicy: %v", err)
	}
	if code := anonGet(t, v.e, v.bucket, "public/x.txt"); code != http.StatusOK {
		t.Errorf("anonymous GET public/x.txt = %d, want %d", code, http.StatusOK)
	}
	if code := anonGet(t, v.e, v.bucket, "private/x.txt"); code != http.StatusForbidden {
		t.Errorf("anonymous GET private/x.txt = %d, want %d", code, http.StatusForbidden)
	}
	if err := v.call(t, "bucket.getPolicy", nil, &got); err != nil {
		t.Fatalf("bucket.getPolicy: %v", err)
	}
	if !strings.Contains(got.Policy, "public/*") {
		t.Errorf("bucket.getPolicy() = %q, want the stored policy with public/*", got.Policy)
	}
	expectDetail(t, "bucket.deletePolicy(not loaded)", v.call(t, "bucket.deletePolicy", nil, nil),
		rpc.KindConflict, "policyChanged")
	expectDetail(t, "bucket.putPolicy(not loaded)",
		v.call(t, "bucket.putPolicy", map[string]any{"policy": policy,
			"confirmRisks": v.policyConfirmation(t, policy)}, nil),
		rpc.KindConflict, "policyChanged")
	// What the provider makes of policies is in the profile, not here.
	var raw map[string]any
	if err := v.call(t, "bucket.getPolicy", nil, &raw); err != nil {
		t.Fatalf("bucket.getPolicy: %v", err)
	}
	if len(raw) != 2 || raw["revision"] == "" {
		t.Errorf("bucket.getPolicy() = %v, want only the policy and its revision", raw)
	}

	// Invalid JSON never reaches the server; the line is a param of the code.
	badJSON := `{
  "Statement": [
    {oops}
  ]
}`
	err := v.call(t, "bucket.putPolicy", map[string]any{"policy": badJSON, "revision": v.revision(t, "bucket.getPolicy")}, nil)
	expectDetail(t, "bucket.putPolicy(bad JSON)", err, rpc.KindValidation, "policyJsonSyntax")
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data.Field != "policy" || fmt.Sprint(re.Data.Params["line"]) != "3" {
		t.Errorf("bucket.putPolicy(bad JSON) = %v, want field policy and params.line 3", err)
	}
	expectDetail(t, "bucket.putPolicy(no statements)",
		v.call(t, "bucket.putPolicy", map[string]any{"policy": `{"Version":"2012-10-17"}`,
			"revision": v.revision(t, "bucket.getPolicy")}, nil),
		rpc.KindValidation, "policyNoStatement")
	// The server's rejection is a validation error of the policy field too,
	// not a generic failure.
	badEffect := `{"Version":"2012-10-17","Statement":[{"Effect":"Maybe","Principal":"*",` +
		`"Action":"s3:GetObject","Resource":"arn:aws:s3:::` + v.bucket + `/*"}]}`
	err = v.call(t, "bucket.putPolicy", map[string]any{"policy": badEffect, "revision": v.revision(t, "bucket.getPolicy")}, nil)
	expectDetail(t, "bucket.putPolicy(Effect Maybe)", err, rpc.KindValidation, "policyRejected")

	if err := v.call(t, "bucket.deletePolicy", map[string]any{"revision": v.revision(t, "bucket.getPolicy")}, nil); err != nil {
		t.Fatalf("bucket.deletePolicy: %v", err)
	}
	if code := anonGet(t, v.e, v.bucket, "public/x.txt"); code != http.StatusForbidden {
		t.Errorf("anonymous GET public/x.txt after bucket.deletePolicy = %d, want %d",
			code, http.StatusForbidden)
	}
	if err := v.call(t, "bucket.deletePolicy", map[string]any{"revision": v.revision(t, "bucket.getPolicy")}, nil); err != nil {
		t.Fatalf("second bucket.deletePolicy: %v", err)
	}
}

// The check of the editor and saving apply the same rules.
func TestPolicy_Check(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	tests := []struct {
		name string
		give string
		want problem
	}{
		{"empty statement list", `{"Statement":[]}`, problem{Field: "policy", Reason: "policyStatementEmpty"}},
		{"no statement", `{"Version":"2012-10-17"}`, problem{Field: "policy", Reason: "policyNoStatement"}},
		{"valid", `{"Statement":{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"*"}}`, problem{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var got problem
			if err := v.call(t, "bucket.checkPolicy", map[string]any{"policy": tt.give}, &got); err != nil {
				t.Fatalf("bucket.checkPolicy(%s): %v", tt.give, err)
			}
			if got != tt.want {
				t.Errorf("bucket.checkPolicy(%s) = %+v, want %+v", tt.give, got, tt.want)
			}
			if tt.want.Reason == "" {
				return
			}
			err := v.call(t, "bucket.putPolicy", map[string]any{"policy": tt.give, "revision": v.revision(t, "bucket.getPolicy")}, nil)
			expectDetail(t, "bucket.putPolicy("+tt.give+")", err, rpc.KindValidation, tt.want.Reason)
		})
	}
}

// bucket.checkPolicy names the risks of a policy by statement, and asks for
// the bucket name to be typed for a lockout; the confirmation is of the
// text checked.
func TestPolicy_Risks(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	lockout := `{"Version":"2012-10-17","Statement":[{"Sid":"NoOne","Effect":"Deny","Principal":"*",` +
		`"Action":"s3:*","Resource":["arn:aws:s3:::` + v.bucket + `","arn:aws:s3:::` + v.bucket + `/*"]}]}`
	var got struct {
		Reason string `json:"reason"`
		Risks  []struct {
			Code      string   `json:"code"`
			Statement string   `json:"statement"`
			Principal string   `json:"principal"`
			Actions   []string `json:"actions"`
		} `json:"risks"`
		Confirmation  string `json:"confirmation"`
		ConfirmByName bool   `json:"confirmByName"`
	}
	if err := v.call(t, "bucket.checkPolicy", map[string]any{"policy": lockout}, &got); err != nil {
		t.Fatalf("bucket.checkPolicy: %v", err)
	}
	if got.Reason != "" || len(got.Risks) != 1 || got.Risks[0].Code != "policyLockout" ||
		got.Risks[0].Statement != "NoOne" || got.Risks[0].Principal != "everyone" ||
		!got.ConfirmByName || got.Confirmation == "" {
		t.Fatalf("bucket.checkPolicy(lockout) = %+v, want policyLockout of NoOne, by name", got)
	}
	other := strings.Replace(lockout, `"s3:*"`, `"s3:Put*"`, 1)
	expectDetail(t, "bucket.putPolicy(confirmation of another text)",
		v.call(t, "bucket.putPolicy", map[string]any{"policy": other, "revision": v.revision(t, "bucket.getPolicy"),
			"confirmRisks": got.Confirmation}, nil),
		rpc.KindValidation, "policyRisksUnconfirmed")
	var none struct {
		Policy string `json:"policy"`
	}
	if err := v.call(t, "bucket.getPolicy", nil, &none); err != nil || none.Policy != "" {
		t.Errorf("bucket.getPolicy() = %q, %v; want no policy after refused saves", none.Policy, err)
	}
}

// The templates carry the bucket's ARN, pass the check and are accepted by
// the stand; RustFS evaluates the SSE-C condition, so that one is offered too.
func TestPolicy_Templates(t *testing.T) {
	v := newFixture(t, BucketOptions{})
	var got struct {
		Items []struct {
			ID     string `json:"id"`
			Policy string `json:"policy"`
		} `json:"items"`
	}
	if err := v.call(t, "bucket.policyTemplates", nil, &got); err != nil {
		t.Fatalf("bucket.policyTemplates: %v", err)
	}
	var ids []string
	for _, tpl := range got.Items {
		ids = append(ids, tpl.ID)
	}
	if diff := cmp.Diff([]string{"publicRead", "denyHttp", "requireSseC"}, ids); diff != "" {
		t.Fatalf("bucket.policyTemplates() ids mismatch (-want +got):\n%s", diff)
	}
	for _, tpl := range got.Items {
		var doc map[string]any
		if err := json.Unmarshal([]byte(tpl.Policy), &doc); err != nil {
			t.Errorf("template %s does not parse: %v", tpl.ID, err)
		}
		if !strings.Contains(tpl.Policy, "arn:aws:s3:::"+v.bucket) {
			t.Errorf("template %s = %s, want the bucket's ARN", tpl.ID, tpl.Policy)
		}
		var p problem
		if err := v.call(t, "bucket.checkPolicy", map[string]any{"policy": tpl.Policy}, &p); err != nil {
			t.Fatalf("bucket.checkPolicy(%s): %v", tpl.ID, err)
		}
		if p != (problem{}) {
			t.Errorf("bucket.checkPolicy(%s) = %+v, want no problem", tpl.ID, p)
		}
		if err := v.call(t, "bucket.putPolicy", map[string]any{"policy": tpl.Policy, "revision": v.revision(t, "bucket.getPolicy"),
			"confirmRisks": v.policyConfirmation(t, tpl.Policy)}, nil); err != nil {
			t.Errorf("bucket.putPolicy(%s): %v", tpl.ID, err)
		}
	}
	if err := v.call(t, "bucket.deletePolicy", map[string]any{"revision": v.revision(t, "bucket.getPolicy")}, nil); err != nil {
		t.Fatalf("bucket.deletePolicy: %v", err)
	}
}

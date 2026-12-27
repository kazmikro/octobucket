package s3x

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// testPrincipals names a key "key:<id>".
type testPrincipals struct{}

func (testPrincipals) Fields() []source.Field {
	return []source.Field{{ID: "id", Type: source.FieldText, Required: true}}
}

func (testPrincipals) Principal(values map[string]string) (string, s3kind.KeyGrantProblem) {
	if values["id"] == "" {
		return "", s3kind.KeyGrantProblem{Field: "id", Code: s3kind.KeyGrantFieldRequired}
	}
	return "key:" + values["id"], s3kind.KeyGrantProblem{}
}

func (testPrincipals) Parse(principal string) (map[string]string, bool) {
	id, ok := strings.CutPrefix(principal, "key:")
	return map[string]string{"id": id}, ok && id != ""
}

const grantARN = "arn:aws:s3:::b"

func statementsOf(t *testing.T, policy string) []map[string]any {
	t.Helper()
	var doc struct {
		Version   string           `json:"Version"`
		Statement []map[string]any `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(policy), &doc); err != nil {
		t.Fatalf("json.Unmarshal(%q): %v", policy, err)
	}
	if doc.Version != policyVersion {
		t.Errorf("Version = %q, want %q", doc.Version, policyVersion)
	}
	return doc.Statement
}

func TestAddKeyGrantToNoPolicy(t *testing.T) {
	got, err := AddKeyGrant("", grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if err != nil {
		t.Fatalf("AddKeyGrant: %v", err)
	}
	want := []map[string]any{{
		"Sid":       "KeyGrantReadA1",
		"Effect":    "Allow",
		"Principal": map[string]any{"AWS": []any{"key:A1"}},
		"Action":    []any{"s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation"},
		"Resource":  []any{grantARN, grantARN + "/*"},
	}}
	if diff := cmp.Diff(want, statementsOf(t, got)); diff != "" {
		t.Errorf("statements mismatch (-want +got):\n%s", diff)
	}
	grants := KeyGrants(got, grantARN, testPrincipals{})
	wantGrants := []KeyGrant{{Principal: "key:A1", Values: map[string]string{"id": "A1"}, Level: "read"}}
	if diff := cmp.Diff(wantGrants, grants); diff != "" {
		t.Errorf("KeyGrants mismatch (-want +got):\n%s", diff)
	}
}

func TestAddKeyGrantKeepsOtherStatements(t *testing.T) {
	const policy = `{"Id":"mine","Version":"2008-10-17","Statement":{"Sid":"KeyGrantReadA1",` +
		`"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::b/*"],` +
		`"Condition":{"Bool":{"aws:SecureTransport":"false"}}}}`
	got, err := AddKeyGrant(policy, grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if err != nil {
		t.Fatalf("AddKeyGrant: %v", err)
	}
	var doc struct {
		ID        string           `json:"Id"`
		Version   string           `json:"Version"`
		Statement []map[string]any `json:"Statement"`
	}
	if err := json.Unmarshal([]byte(got), &doc); err != nil {
		t.Fatalf("json.Unmarshal: %v", err)
	}
	if doc.ID != "mine" || doc.Version != "2008-10-17" || len(doc.Statement) != 2 {
		t.Fatalf("policy = %s, want Id, Version and the statement kept, the grant added", got)
	}
	if doc.Statement[0]["Effect"] != "Deny" {
		t.Errorf("first statement = %v, want the Deny kept first", doc.Statement[0])
	}
	if sid := doc.Statement[1]["Sid"]; sid != "KeyGrantReadA12" {
		t.Errorf("grant Sid = %v, want KeyGrantReadA12 (the name is taken)", sid)
	}
}

func TestAddKeyGrantReplacesTheKeysGrant(t *testing.T) {
	policy, err := AddKeyGrant("", grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if err == nil {
		policy, err = AddKeyGrant(policy, grantARN, testPrincipals{}, "key:B2", s3kind.KeyGrantRead)
	}
	if err == nil {
		policy, err = AddKeyGrant(policy, grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantReadWrite)
	}
	if err != nil {
		t.Fatalf("AddKeyGrant: %v", err)
	}
	want := []KeyGrant{
		{Principal: "key:A1", Values: map[string]string{"id": "A1"}, Level: "readWrite"},
		{Principal: "key:B2", Values: map[string]string{"id": "B2"}, Level: "read"},
	}
	if diff := cmp.Diff(want, KeyGrants(policy, grantARN, testPrincipals{})); diff != "" {
		t.Errorf("KeyGrants mismatch (-want +got):\n%s", diff)
	}
	if sid := statementsOf(t, policy)[0]["Sid"]; sid != "KeyGrantReadWriteA1" {
		t.Errorf("Sid = %v, want KeyGrantReadWriteA1", sid)
	}
}

func TestRemoveKeyGrant(t *testing.T) {
	policy, err := AddKeyGrant(`{"Statement":[{"Effect":"Allow","Principal":"*",`+
		`"Action":"s3:GetObject","Resource":"arn:aws:s3:::b/public/*"}]}`,
		grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if err != nil {
		t.Fatalf("AddKeyGrant: %v", err)
	}
	got, err := RemoveKeyGrant(policy, grantARN, testPrincipals{}, "key:A1")
	if err != nil {
		t.Fatalf("RemoveKeyGrant: %v", err)
	}
	if st := statementsOf(t, got); len(st) != 1 || st[0]["Principal"] != "*" {
		t.Errorf("RemoveKeyGrant() = %s, want the public statement only", got)
	}
	got, err = RemoveKeyGrant(got, grantARN, testPrincipals{}, "key:A1")
	if err != nil || len(statementsOf(t, got)) != 1 {
		t.Errorf("RemoveKeyGrant() of a key without grants = %s, %v; want the policy as it was", got, err)
	}

	only, err := AddKeyGrant("", grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if err == nil {
		only, err = RemoveKeyGrant(only, grantARN, testPrincipals{}, "key:A1")
	}
	if err != nil || only != "" {
		t.Errorf("RemoveKeyGrant() of the last statement = %q, %v; want \"\"", only, err)
	}
}

func TestKeyGrantsSkipsOtherStatements(t *testing.T) {
	grant := func(change func(map[string]any)) string {
		st := map[string]any{
			"Effect":    "Allow",
			"Principal": map[string]any{"AWS": "key:A1"},
			"Action":    []any{"S3:GETOBJECT", "s3:ListBucket", "s3:GetBucketLocation"},
			"Resource":  []any{grantARN + "/*", grantARN},
		}
		change(st)
		b, err := json.Marshal(map[string]any{"Statement": []any{st}})
		if err != nil {
			t.Fatalf("json.Marshal: %v", err)
		}
		return string(b)
	}
	tests := []struct {
		name   string
		give   func(map[string]any)
		wantOK bool
	}{
		{"grant in another order and case", func(map[string]any) {}, true},
		{"deny", func(st map[string]any) { st["Effect"] = "Deny" }, false},
		{"condition", func(st map[string]any) {
			st["Condition"] = map[string]any{"IpAddress": map[string]any{"aws:SourceIp": "10.0.0.0/8"}}
		}, false},
		{"two keys", func(st map[string]any) {
			st["Principal"] = map[string]any{"AWS": []any{"key:A1", "key:B2"}}
		}, false},
		{"everyone", func(st map[string]any) { st["Principal"] = "*" }, false},
		{"not a key", func(st map[string]any) {
			st["Principal"] = map[string]any{"AWS": "arn:aws:iam::1:root"}
		}, false},
		{"part of the bucket", func(st map[string]any) {
			st["Resource"] = []any{grantARN, grantARN + "/public/*"}
		}, false},
		{"more actions", func(st map[string]any) {
			st["Action"] = []any{"s3:GetObject", "s3:ListBucket", "s3:GetBucketLocation", "s3:PutBucketPolicy"}
		}, false},
		{"not action", func(st map[string]any) { st["NotAction"] = "s3:DeleteObject" }, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := KeyGrants(grant(tt.give), grantARN, testPrincipals{})
			if (len(got) == 1) != tt.wantOK {
				t.Errorf("KeyGrants() = %v, want a grant: %v", got, tt.wantOK)
			}
		})
	}
	if got := KeyGrants(`{"Statement": [`, grantARN, testPrincipals{}); got != nil {
		t.Errorf("KeyGrants() of a broken policy = %v, want none", got)
	}
}

func TestKeyGrantOfBrokenPolicy(t *testing.T) {
	_, err := AddKeyGrant(`{"Statement": [oops]}`, grantARN, testPrincipals{}, "key:A1", s3kind.KeyGrantRead)
	if got := kindDetail(err); got != "validation:policy:policyJsonSyntax" {
		t.Errorf("AddKeyGrant() of a broken policy = %q, want the policy's problem", got)
	}
	_, err = RemoveKeyGrant(`{"Version":"2012-10-17"}`, grantARN, testPrincipals{}, "key:A1")
	if got := kindDetail(err); got != "validation:policy:policyNoStatement" {
		t.Errorf("RemoveKeyGrant() of a policy without statements = %q, want the policy's problem", got)
	}
}

func TestCheckKeyGrant(t *testing.T) {
	tests := []struct {
		name          string
		giveValues    map[string]string
		giveLevel     string
		wantPrincipal string
		wantProblem   string
	}{
		{"read", map[string]string{"id": "A1"}, "read", "key:A1", ""},
		{"read and write", map[string]string{"id": "A1"}, "readWrite", "key:A1", ""},
		{"no key", nil, "read", "", "validation:id:keyGrantFieldRequired"},
		{"unknown level", map[string]string{"id": "A1"}, "admin", "", "validation:level:keyGrantLevelUnknown"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := CheckKeyGrant(testPrincipals{}, tt.giveValues, tt.giveLevel)
			if got != tt.wantPrincipal || kindDetail(err) != tt.wantProblem {
				t.Errorf("CheckKeyGrant() = %q, %q; want %q, %q",
					got, kindDetail(err), tt.wantPrincipal, tt.wantProblem)
			}
		})
	}
}

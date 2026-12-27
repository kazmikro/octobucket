package s3x

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestPolicyRisks(t *testing.T) {
	const b = "photos"
	tests := []struct {
		name      string
		give      string
		wantCodes []string
		wantName  bool
	}{
		{"deny everyone everything",
			`{"Statement":{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::photos"}}`,
			[]string{PolicyLockout}, true},
		{"deny everyone everything, AWS principal list",
			`{"Statement":[{"Effect":"Deny","Principal":{"AWS":["arn:aws:iam::1:root","*"]},"Action":["*"],"Resource":["*"]}]}`,
			[]string{PolicyLockout}, true},
		{"deny with a condition may lock out",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::photos","arn:aws:s3:::photos/*"],
			  "Condition":{"Bool":{"aws:SecureTransport":"false"}}}]}`,
			[]string{PolicyMayLockout}, true},
		{"deny policy actions in another case",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"S3:putbucketpolicy","Resource":"arn:aws:s3:::photos"}]}`,
			[]string{PolicyLockout}, true},
		{"deny named principals the policy",
			`{"Statement":[{"Effect":"Deny","Principal":{"AWS":"arn:aws:iam::1:user/a"},"Action":"s3:DeleteBucketPolicy","Resource":"arn:aws:s3:::photos"}]}`,
			[]string{PolicyLockout}, true},
		{"deny named principals objects is theirs to know",
			`{"Statement":[{"Effect":"Deny","Principal":{"AWS":"arn:aws:iam::1:user/a"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::photos/*"}]}`,
			nil, false},
		{"NotPrincipal deny is everyone but those",
			`{"Statement":[{"Effect":"Deny","NotPrincipal":{"AWS":"arn:aws:iam::1:root"},"Action":"s3:*","Resource":"*"}]}`,
			[]string{PolicyLockout}, true},
		{"NotAction deny covers the rest",
			`{"Statement":[{"Effect":"Deny","Principal":"*","NotAction":"s3:GetObject","Resource":"*"}]}`,
			[]string{PolicyLockout}, true},
		{"NotAction that spares the policy",
			`{"Statement":[{"Effect":"Deny","Principal":"*","NotAction":["s3:*BucketPolicy"],"Resource":"*"}]}`,
			[]string{PolicyDeniesEveryone}, false},
		{"deny on objects only spares the policy",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::photos/*"}]}`,
			[]string{PolicyDeniesEveryone}, false},
		{"deny uploads without a key",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:PutObject","Resource":"arn:aws:s3:::photos/*",
			  "Condition":{"Null":{"s3:x-amz-server-side-encryption-customer-algorithm":"true"}}}]}`,
			[]string{PolicyMayDenyEveryone}, false},
		{"deny on another bucket",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":["arn:aws:s3:::other","arn:aws:s3:::other/*"]}]}`,
			nil, false},
		{"NotResource deny covers this bucket",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","NotResource":"arn:aws:s3:::other/*"}]}`,
			[]string{PolicyLockout}, true},
		{"deny on a non-S3 resource counts",
			`{"Statement":[{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"photos"}]}`,
			[]string{PolicyLockout}, true},
		{"public read of a prefix",
			`{"Statement":[{"Sid":"PublicRead","Effect":"Allow","Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::photos/public/*"]}]}`,
			[]string{PolicyPublic}, false},
		{"public with a condition",
			`{"Statement":{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::photos/*",
			  "Condition":{"IpAddress":{"aws:SourceIp":"10.0.0.0/8"}}}}`,
			[]string{PolicyMayBePublic}, false},
		{"public of other actions",
			`{"Statement":{"Effect":"Allow","Principal":"*","Action":"s3:GetObjectTagging","Resource":"arn:aws:s3:::photos/*"}}`,
			[]string{PolicyPublic}, false},
		{"allow named principals",
			`{"Statement":{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:user/a"},"Action":"s3:*","Resource":"*"}}`,
			nil, false},
		{"two statements",
			`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::photos/*"},
			  {"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::photos"}]}`,
			[]string{PolicyPublic, PolicyLockout}, true},
		{"not JSON", `{"Statement":`, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := PolicyRisks(tt.give, b)
			var codes []string
			for _, r := range got.Risks {
				codes = append(codes, r.Code)
			}
			if diff := cmp.Diff(tt.wantCodes, codes); diff != "" {
				t.Errorf("PolicyRisks() codes mismatch (-want +got):\n%s", diff)
			}
			if got.ConfirmByName != tt.wantName {
				t.Errorf("PolicyRisks() confirmByName = %v, want %v", got.ConfirmByName, tt.wantName)
			}
			if (got.Confirmation != "") != (len(tt.wantCodes) > 0) {
				t.Errorf("PolicyRisks() confirmation = %q, want one only with risks", got.Confirmation)
			}
		})
	}
}

func TestPolicyRiskNamesTheStatement(t *testing.T) {
	got := PolicyRisks(`{"Statement":[{"Effect":"Allow","Principal":"*","Action":"s3:GetObject","Resource":"arn:aws:s3:::b/x/*"},
		{"Sid":"Lock","Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"arn:aws:s3:::b"}]}`, "b")
	want := []PolicyRisk{
		{Code: PolicyPublic, Statement: "#1", Principal: principalEveryone,
			Actions: []string{"s3:GetObject"}, Resources: []string{"arn:aws:s3:::b/x/*"}},
		{Code: PolicyLockout, Statement: "Lock", Principal: principalEveryone,
			Actions:   []string{"s3:PutBucketPolicy", "s3:DeleteBucketPolicy", "s3:ListBucket"},
			Resources: []string{"arn:aws:s3:::b"}},
	}
	if diff := cmp.Diff(want, got.Risks); diff != "" {
		t.Errorf("PolicyRisks() mismatch (-want +got):\n%s", diff)
	}
}

// The confirmation is of this policy of this bucket: another text, or the
// same text for another bucket, needs its own.
func TestCheckPolicyRisks(t *testing.T) {
	const deny = `{"Statement":{"Effect":"Deny","Principal":"*","Action":"s3:*","Resource":"*"}}`
	conf := PolicyRisks(deny, "a").Confirmation
	tests := []struct {
		name        string
		givePolicy  string
		giveBucket  string
		giveConfirm string
		wantErr     bool
	}{
		{"confirmed", deny, "a", conf, false},
		{"same policy laid out otherwise",
			"{\n  \"Statement\": {\"Resource\":\"*\",\"Action\":\"s3:*\",\"Principal\":\"*\",\"Effect\":\"Deny\"}\n}", "a", conf, false},
		{"not confirmed", deny, "a", "", true},
		{"another bucket", deny, "b", conf, true},
		{"another policy", `{"Statement":{"Effect":"Deny","Principal":"*","Action":"s3:Put*","Resource":"*"}}`, "a", conf, true},
		{"no risks", `{"Statement":{"Effect":"Allow","Principal":{"AWS":"arn:aws:iam::1:root"},"Action":"s3:*","Resource":"*"}}`, "a", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPolicyRisks(tt.givePolicy, tt.giveBucket, tt.giveConfirm)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CheckPolicyRisks() = %v, want error %v", err, tt.wantErr)
			}
			if err != nil {
				if re := rpc.AsError(err); re.Data.Detail != PolicyRisksUnconfirmed || re.Data.Params["risks"] == nil {
					t.Errorf("CheckPolicyRisks() = %v, want %s with the risks", err, PolicyRisksUnconfirmed)
				}
			}
		})
	}
}

// The ready templates are flagged as what they are.
func TestPolicyTemplatesRisks(t *testing.T) {
	list, err := PolicyTemplates(s3kind.Default{}, "arn:aws:s3:::b")
	if err != nil {
		t.Fatalf("PolicyTemplates(): %v", err)
	}
	want := map[string]string{
		PolicyTemplatePublicRead:  PolicyPublic,
		PolicyTemplateDenyHTTP:    PolicyMayLockout,
		PolicyTemplateRequireSSEC: PolicyMayDenyEveryone,
	}
	for _, tpl := range list {
		rc := PolicyRisks(tpl.Policy, "b")
		if len(rc.Risks) != 1 || rc.Risks[0].Code != want[tpl.ID] {
			t.Errorf("PolicyRisks(%s) = %+v, want one %s", tpl.ID, rc.Risks, want[tpl.ID])
		}
	}
}

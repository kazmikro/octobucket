package s3x

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestCheckPolicy(t *testing.T) {
	tests := []struct {
		name       string
		give       string
		want       string
		wantParams map[string]any
	}{
		{"object statement", `{"Statement":{"Effect":"Allow"}}`, "", nil},
		{"list statement", `{"Statement":[{"Effect":"Allow"}]}`, "", nil},
		{"empty", "  \n", "validation:policy:policyEmpty", nil},
		{"syntax", "{\n  \"Statement\": [\n    {oops}\n  ]\n}", "validation:policy:policyJsonSyntax",
			map[string]any{"line": 3}},
		{"not an object", `[]`, "validation:policy:policyNotObject", nil},
		{"trailing", `{"Statement":{}} {}`, "validation:policy:policyTrailingData", nil},
		{"no statement", `{"Version":"2012-10-17"}`, "validation:policy:policyNoStatement", nil},
		{"empty statement list", `{"Statement":[]}`, "validation:policy:policyStatementEmpty", nil},
		{"statement of a string", `{"Statement":"x"}`, "validation:policy:policyStatementType", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckPolicy(tt.give)
			if got := kindDetail(err); got != tt.want {
				t.Errorf("CheckPolicy(%q) = %q, want %q", tt.give, got, tt.want)
			}
			var params map[string]any
			var re *rpc.Error
			if errors.As(err, &re) {
				params = re.Data.Params
			}
			if diff := cmp.Diff(tt.wantParams, params); diff != "" {
				t.Errorf("CheckPolicy(%q) params mismatch (-want +got):\n%s", tt.give, diff)
			}
		})
	}
}

type customerKeyQuirks struct{ s3kind.Default }

func (customerKeyQuirks) CustomerKeyPolicy() bool { return true }

func TestPolicyTemplates(t *testing.T) {
	const arn = "arn:aws:s3:::b"
	tests := []struct {
		name    string
		give    s3kind.Quirks
		wantIDs []string
	}{
		{"plain S3", s3kind.Default{}, []string{PolicyTemplatePublicRead, PolicyTemplateDenyHTTP}},
		{"customer key policy", customerKeyQuirks{},
			[]string{PolicyTemplatePublicRead, PolicyTemplateDenyHTTP, PolicyTemplateRequireSSEC}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := PolicyTemplates(tt.give, arn)
			if err != nil {
				t.Fatalf("PolicyTemplates() error = %v", err)
			}
			var ids []string
			for _, tpl := range got {
				ids = append(ids, tpl.ID)
				if err := CheckPolicy(tpl.Policy); err != nil {
					t.Errorf("CheckPolicy(template %s) = %v, want nil", tpl.ID, err)
				}
				if !strings.Contains(tpl.Policy, `"`+arn+`/*"`) && !strings.Contains(tpl.Policy, arn+"/public/*") {
					t.Errorf("template %s = %s, want a resource of %s", tpl.ID, tpl.Policy, arn)
				}
			}
			if diff := cmp.Diff(tt.wantIDs, ids); diff != "" {
				t.Errorf("PolicyTemplates() ids mismatch (-want +got):\n%s", diff)
			}
			for _, id := range ids {
				if !slices.Contains(PolicyTemplateIDs(), id) {
					t.Errorf("template %s is not in PolicyTemplateIDs()", id)
				}
			}
		})
	}
}

func TestPolicyTemplateDenyHTTP(t *testing.T) {
	got, err := PolicyTemplates(s3kind.Default{}, "arn:aws-eusc:s3:::b")
	if err != nil {
		t.Fatalf("PolicyTemplates() error = %v", err)
	}
	i := slices.IndexFunc(got, func(p PolicyTemplate) bool { return p.ID == PolicyTemplateDenyHTTP })
	if i < 0 {
		t.Fatalf("PolicyTemplates() = %+v, want %s", got, PolicyTemplateDenyHTTP)
	}
	for _, want := range []string{`"aws:SecureTransport": "false"`, `"arn:aws-eusc:s3:::b"`,
		`"arn:aws-eusc:s3:::b/*"`, `"Version": "2012-10-17"`} {
		if !strings.Contains(got[i].Policy, want) {
			t.Errorf("deny HTTP template = %s, want it to contain %s", got[i].Policy, want)
		}
	}
}

package s3x

import (
	"encoding/json"

	"octobucket/backend/internal/s3kind"
)

// Ids of the policy templates, translated by the client.
const (
	PolicyTemplatePublicRead  = "publicRead"
	PolicyTemplateDenyHTTP    = "denyHttp"
	PolicyTemplateRequireSSEC = "requireSseC"
)

func PolicyTemplateIDs() []string {
	return []string{PolicyTemplatePublicRead, PolicyTemplateDenyHTTP, PolicyTemplateRequireSSEC}
}

type PolicyTemplate struct {
	ID     string `json:"id"`
	Policy string `json:"policy"`
}

type policyDocument struct {
	Version   string            `json:"Version"`
	Statement []policyStatement `json:"Statement"`
}

type policyStatement struct {
	Sid       string         `json:"Sid"`
	Effect    string         `json:"Effect"`
	Principal any            `json:"Principal"`
	Action    any            `json:"Action"`
	Resource  []string       `json:"Resource"`
	Condition map[string]any `json:"Condition,omitempty"`
}

type templateStatement struct {
	id        string
	statement policyStatement
}

const policyVersion = "2012-10-17"

// PolicyTemplates are the ready policies offered for a bucket, in display
// order; arn is the bucket's ARN (BucketARN).
func PolicyTemplates(q s3kind.Quirks, arn string) ([]PolicyTemplate, error) {
	docs := []templateStatement{
		{PolicyTemplatePublicRead, policyStatement{
			Sid: "PublicRead", Effect: "Allow", Principal: map[string]any{"AWS": []string{"*"}},
			Action: []string{"s3:GetObject"}, Resource: []string{arn + "/public/*"},
		}},
		{PolicyTemplateDenyHTTP, policyStatement{
			Sid: "DenyInsecureTransport", Effect: "Deny", Principal: "*", Action: "s3:*",
			Resource:  []string{arn, arn + "/*"},
			Condition: map[string]any{"Bool": map[string]string{"aws:SecureTransport": "false"}},
		}},
	}
	// The condition is not evaluated by every provider: where it is not
	// confirmed the template would refuse every upload or none.
	if q.CustomerKeyPolicy() {
		docs = append(docs, templateStatement{PolicyTemplateRequireSSEC, policyStatement{
			Sid: "RequireCustomerKey", Effect: "Deny", Principal: "*", Action: "s3:PutObject",
			Resource: []string{arn + "/*"},
			Condition: map[string]any{"Null": map[string]string{
				"s3:x-amz-server-side-encryption-customer-algorithm": "true",
			}},
		}})
	}
	out := make([]PolicyTemplate, 0, len(docs))
	for _, d := range docs {
		b, err := json.MarshalIndent(policyDocument{
			Version: policyVersion, Statement: []policyStatement{d.statement},
		}, "", "  ")
		if err != nil {
			return nil, err
		}
		out = append(out, PolicyTemplate{ID: d.id, Policy: string(b)})
	}
	return out, nil
}

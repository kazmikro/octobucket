package aws

import (
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
)

func TestClassifyError(t *testing.T) {
	blocked := "User: arn:aws-eusc:iam::1:user/u is not authorized to perform: s3:PutObject on " +
		`resource: "arn:aws-eusc:s3:::b/k" because this bucket has blocked upload requests that ` +
		"specify Server Side Encryption with Customer provided keys (SSE-C). Please specify a " +
		"different server-side encryption type."
	tests := []struct {
		name       string
		give       error
		wantKind   string
		wantDetail string
	}{
		{
			name:       "SSE-C blocked",
			give:       &smithy.GenericAPIError{Code: "AccessDenied", Message: blocked},
			wantKind:   rpc.KindAccessDenied,
			wantDetail: DetailSSECBlocked,
		},
		{
			name: "plain access denied",
			give: &smithy.GenericAPIError{Code: "AccessDenied", Message: "Access Denied"},
		},
		{
			name:       "namespace header missing",
			give:       &smithy.GenericAPIError{Code: "MissingNamespaceHeader"},
			wantKind:   rpc.KindValidation,
			wantDetail: "MissingNamespaceHeader",
		},
		{
			name: "other code",
			give: &smithy.GenericAPIError{Code: "NoSuchKey"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotKind, gotDetail string
			if e := (quirks{}).ClassifyError(tt.give); e != nil {
				gotKind, gotDetail = e.Kind(), e.Data.Detail
			}
			if gotKind != tt.wantKind {
				t.Errorf("ClassifyError(%v) kind = %q, want %q", tt.give, gotKind, tt.wantKind)
			}
			if gotDetail != tt.wantDetail {
				t.Errorf("ClassifyError(%v) detail = %q, want %q", tt.give, gotDetail, tt.wantDetail)
			}
		})
	}
}

func TestARNPartition(t *testing.T) {
	tests := []struct{ giveRegion, want string }{
		{"eu-central-1", "aws"},
		{"us-east-1", "aws"},
		{"eusc-de-east-1", "aws-eusc"},
		{"cn-north-1", "aws-cn"},
		{"us-gov-west-1", "aws-us-gov"},
	}
	for _, tt := range tests {
		if got := (quirks{}).ARNPartition(tt.giveRegion); got != tt.want {
			t.Errorf("ARNPartition(%s) = %s, want %s", tt.giveRegion, got, tt.want)
		}
	}
}

func TestPrepareCreateBucket(t *testing.T) {
	tests := []struct {
		giveName string
		want     types.BucketNamespace
	}{
		{"s3-demo-bucket-123456789012-eusc-de-east-1-an", types.BucketNamespaceAccountRegional},
		{"logs-111122223333-us-west-2-an", types.BucketNamespaceAccountRegional},
		{"plain-bucket", ""},
		{"ends-in-an", ""},
		{"logs-12345-us-west-2-an", ""}, // not a 12-digit account id
	}
	for _, tt := range tests {
		in := &s3.CreateBucketInput{Bucket: sdkaws.String(tt.giveName)}
		quirks{}.PrepareCreateBucket(in, unconstrainedRegion)
		if in.BucketNamespace != tt.want {
			t.Errorf("PrepareCreateBucket(%s) BucketNamespace = %q, want %q",
				tt.giveName, in.BucketNamespace, tt.want)
		}
	}
}

func TestPrepareCreateBucketNamesTheRegion(t *testing.T) {
	tests := []struct{ giveRegion, want string }{
		{"eu-central-1", "eu-central-1"},
		{"us-east-1", ""},
		{"", ""},
	}
	for _, tt := range tests {
		in := &s3.CreateBucketInput{Bucket: sdkaws.String("b")}
		quirks{}.PrepareCreateBucket(in, tt.giveRegion)
		var got string
		if in.CreateBucketConfiguration != nil {
			got = string(in.CreateBucketConfiguration.LocationConstraint)
		}
		if got != tt.want {
			t.Errorf("PrepareCreateBucket(region %q) LocationConstraint = %q, want %q",
				tt.giveRegion, got, tt.want)
		}
	}
}

func TestValidateBucketName(t *testing.T) {
	tests := []struct {
		giveName string
		want     string
	}{
		{giveName: "my-bucket"},
		{giveName: "s3-demo-bucket-123456789012-eusc-de-east-1-an"},
		{giveName: "xn--abc", want: s3kind.BucketNameReserved},
		{giveName: "sthree-x", want: s3kind.BucketNameReserved},
		{giveName: "amzn-s3-demo-x", want: s3kind.BucketNameReserved},
		{giveName: "abc-s3alias", want: s3kind.BucketNameReserved},
		{giveName: "abc--ol-s3", want: s3kind.BucketNameReserved},
		{giveName: "abc.mrap", want: s3kind.BucketNameReserved},
		{giveName: "abc--x-s3", want: s3kind.BucketNameReserved},
		{giveName: "abc--table-s3", want: s3kind.BucketNameReserved},
		// the generic rules come first
		{giveName: "Xn--abc", want: s3kind.BucketNameChars},
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			if got := (quirks{}).ValidateBucketName(tt.giveName).Code; got != tt.want {
				t.Errorf("ValidateBucketName(%q) = %q, want %q", tt.giveName, got, tt.want)
			}
		})
	}
}

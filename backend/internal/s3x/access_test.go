package s3x

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

func TestNewCustomerKeyTakes256Bits(t *testing.T) {
	tests := []struct {
		name     string
		giveSize int
		wantErr  bool
	}{
		{name: "256 bits", giveSize: 32},
		{name: "128 bits", giveSize: 16, wantErr: true},
		{name: "one byte too long", giveSize: 33, wantErr: true},
		{name: "empty", giveSize: 0, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewCustomerKey(make([]byte, tt.giveSize))
			if (err != nil) != tt.wantErr {
				t.Errorf("NewCustomerKey(%d bytes) = %v, want error %v", tt.giveSize, err, tt.wantErr)
			}
		})
	}
}

func TestCustomerKeyHeaders(t *testing.T) {
	k, err := NewCustomerKey(bytes.Repeat([]byte{1}, CustomerKeySize))
	if err != nil {
		t.Fatalf("NewCustomerKey(): %v", err)
	}
	var in s3.GetObjectInput
	Access{Key: &k}.ApplyGet(&in)
	// Reference values: `openssl base64` / `openssl md5 -binary | base64`
	// of 32 bytes 0x01.
	const (
		wantKey = "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE="
		wantMD5 = "4Funlf7OsLF0HL+vKU+fkg=="
	)
	if got := aws.ToString(in.SSECustomerAlgorithm); got != "AES256" {
		t.Errorf("ApplyGet() SSECustomerAlgorithm = %q, want %q", got, "AES256")
	}
	if got := aws.ToString(in.SSECustomerKey); got != wantKey {
		t.Errorf("ApplyGet() SSECustomerKey = %q, want %q", got, wantKey)
	}
	if got := aws.ToString(in.SSECustomerKeyMD5); got != wantMD5 {
		t.Errorf("ApplyGet() SSECustomerKeyMD5 = %q, want %q", got, wantMD5)
	}

	var plain s3.GetObjectInput
	Access{}.ApplyGet(&plain)
	if plain.SSECustomerAlgorithm != nil || plain.SSECustomerKey != nil {
		t.Errorf("Access{}.ApplyGet() set SSE-C headers %q, %q; want none",
			aws.ToString(plain.SSECustomerAlgorithm), aws.ToString(plain.SSECustomerKey))
	}

	printed := fmt.Sprintf("%v %+v %#v %s", k, Access{Key: &k}, k, &k)
	if strings.Contains(printed, "1 1 1") || strings.Contains(printed, wantKey) {
		t.Errorf("fmt.Sprintf(key) = %s, leaks the key", printed)
	}
}

func TestEncryptionOf(t *testing.T) {
	tests := []struct {
		name string
		give s3.HeadObjectOutput
		want Encryption
	}{
		{
			name: "customer key",
			give: s3.HeadObjectOutput{SSECustomerAlgorithm: aws.String("AES256")},
			want: Encryption{Mode: EncryptionCustomerKey},
		},
		{
			name: "provider key",
			give: s3.HeadObjectOutput{ServerSideEncryption: types.ServerSideEncryptionAes256},
			want: Encryption{Mode: EncryptionS3},
		},
		{
			name: "KMS key",
			give: s3.HeadObjectOutput{
				ServerSideEncryption: types.ServerSideEncryptionAwsKms,
				SSEKMSKeyId:          aws.String("arn:aws:kms:eu-central-1:1:key/k"),
			},
			want: Encryption{Mode: EncryptionKMS, KMSKeyID: "arn:aws:kms:eu-central-1:1:key/k"},
		},
		{
			name: "nothing reported",
			want: Encryption{Mode: EncryptionNotDetected},
		},
		{
			name: "a scheme of a newer API",
			give: s3.HeadObjectOutput{ServerSideEncryption: "aws:future"},
			want: Encryption{Mode: EncryptionUnknown},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := encryptionOf(&tt.give); got != tt.want {
				t.Errorf("encryptionOf(%+v) = %+v, want %+v", tt.give, got, tt.want)
			}
		})
	}
}

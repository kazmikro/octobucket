package source

import (
	"encoding/base64"
	"fmt"
	"log/slog"

	"octobucket/backend/internal/creds"
)

// CustomerKeySize is the length of a customer key in bytes (AES-256).
const CustomerKeySize = 32

// CustomerKey is a key the client keeps for the encryption of objects on the
// server (S3: SSE-C). The server keeps no copy: an object written with a key
// can only be read with the same key.
type CustomerKey struct {
	raw [CustomerKeySize]byte
}

var _ slog.LogValuer = CustomerKey{}

func NewCustomerKey(raw []byte) (CustomerKey, error) {
	if len(raw) != CustomerKeySize {
		return CustomerKey{}, fmt.Errorf("an SSE-C key must be %d bytes, got %d",
			CustomerKeySize, len(raw))
	}
	var k CustomerKey
	copy(k.raw[:], raw)
	return k, nil
}

// Bytes is a copy of the key for the kind that sends it.
func (k CustomerKey) Bytes() []byte { return k.raw[:] }

func (CustomerKey) String() string { return "REDACTED" }

// Base64 is the key as rclone's sse_customer_key_base64 takes it.
func (k CustomerKey) Base64() creds.Secret {
	return creds.NewSecret(base64.StdEncoding.EncodeToString(k.raw[:]))
}

func (CustomerKey) GoString() string { return "REDACTED" }

func (CustomerKey) LogValue() slog.Value { return slog.StringValue("REDACTED") }

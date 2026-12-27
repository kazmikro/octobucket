package s3x

import (
	"encoding/json"
	"testing"

	"octobucket/backend/internal/rpc"
)

// Every method checks its params before the core looks at the connection:
// a mistake in them is answered before a connection of another kind is
// refused, as when the handlers were the core's own.
func TestMethodsValidateFirst(t *testing.T) {
	ms := NewRuntime(nil).Methods()
	if len(ms) == 0 {
		t.Fatal("Methods() = none, want the methods of S3")
	}
	for _, m := range ms {
		if m.Validate == nil || m.Handler == nil {
			t.Errorf("method %s: Validate or Handler missing", m.Name)
			continue
		}
		err := m.Validate(json.RawMessage(`{"connectionId":"c"}`))
		if rpc.AsError(err).Kind() != rpc.KindInvalidParams {
			t.Errorf("method %s: Validate(without a bucket) = %v, want invalidParams", m.Name, err)
		}
	}
}

func TestRefuseIsKindNotS3(t *testing.T) {
	e := rpc.AsError(NewRuntime(nil).Refuse("dir"))
	if e.Data.Detail != DetailKindNotS3 || e.Message != KindNotS3Error("dir").Message {
		t.Errorf("Refuse(dir) = %v (detail %q), want the kindNotS3 error", e, e.Data.Detail)
	}
}

func TestPutPolicyChecksThePolicyFirst(t *testing.T) {
	for _, m := range NewRuntime(nil).Methods() {
		if m.Name != MethodPutPolicy {
			continue
		}
		err := m.Validate(json.RawMessage(`{"connectionId":"c","bucket":"b","policy":"{"}`))
		if e := rpc.AsError(err); e.Kind() != rpc.KindValidation || e.Data.Detail != "policyNotObject" {
			t.Errorf("Validate(malformed policy) = %v, want the policyNotObject problem", err)
		}
		return
	}
	t.Fatalf("no method %s", MethodPutPolicy)
}

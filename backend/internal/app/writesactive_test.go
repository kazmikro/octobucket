package app

import (
	"encoding/json"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type fakeWriters map[string]bucketWrites

func (f fakeWriters) writingInto(connID, bucket string) bucketWrites {
	return f[connID+"/"+bucket]
}

func (fakeWriters) forgetBucketProfile(string, string) {}

func (fakeWriters) deleting() func() { return func() {} }

// forgetting records the profiles the core forgets.
type forgetting struct {
	fakeWriters

	forgot []string
}

func (f *forgetting) forgetBucketProfile(connID, bucket string) {
	f.forgot = append(f.forgot, connID+"/"+bucket)
}

// A method that changes the profile of its bucket has the cached profile
// forgotten once it succeeded; a failed call and other methods keep it.
func TestKindMethodForgetsTheProfileItChanges(t *testing.T) {
	reg, saved := methodsRegistry(t, []string{"own.version"}, nil)
	own, _ := reg.Runtime("own")
	rt, _ := own.(source.MethodsRuntime)
	changing := rt.Methods()[0]
	changing.ChangesProfile = true
	var hooks forgetting
	call := func(m source.Method, params string) {
		t.Helper()
		_, _ = kindMethod("own", rt, m, reg, saved, &hooks)(t.Context(), json.RawMessage(params))
	}
	call(changing, `{"connectionId":"o","bucket":"b"}`)
	call(changing, `{"connectionId":"o","bucket":"c","bad":1}`)
	call(rt.Methods()[0], `{"connectionId":"o","bucket":"d"}`)
	if want := []string{"o/b"}; !cmp.Equal(hooks.forgot, want) {
		t.Errorf("forgotten profiles = %v, want %v", hooks.forgot, want)
	}
}

// A method that blocks writes is refused while the application writes into
// its bucket, with what is writing; other buckets and other methods are not.
func TestKindMethodWaitsForWritesIntoItsBucket(t *testing.T) {
	reg, saved := methodsRegistry(t, []string{"own.empty"}, nil)
	own, _ := reg.Runtime("own")
	rt, _ := own.(source.MethodsRuntime)
	blocking := rt.Methods()[0]
	blocking.BlocksWrites = true
	w := fakeWriters{"o/busy": {uploads: 2, copies: 1, jobs: []string{"nightly"}}}
	tests := []struct {
		name       string
		giveMethod source.Method
		giveParams string
		wantDetail string
		wantParams map[string]any
	}{
		{"into a bucket being written", blocking, `{"connectionId":"o","bucket":"busy"}`,
			source.DetailWritesActive,
			map[string]any{"uploads": 2, "copies": 1, "jobs": []string{"nightly"}}},
		{"into a quiet bucket", blocking, `{"connectionId":"o","bucket":"quiet"}`, "", nil},
		{"a method that does not block writes", rt.Methods()[0],
			`{"connectionId":"o","bucket":"busy"}`, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := kindMethod("own", rt, tt.giveMethod, reg, saved, w)
			_, err := h(t.Context(), json.RawMessage(tt.giveParams))
			var detail string
			var params map[string]any
			if err != nil {
				e := rpc.AsError(err)
				detail, params = e.Data.Detail, e.Data.Params
			}
			if detail != tt.wantDetail || !cmp.Equal(params, tt.wantParams) {
				t.Errorf("handler(%s) = %v (params %v), want detail %q, params %v",
					tt.giveParams, err, params, tt.wantDetail, tt.wantParams)
			}
		})
	}
}

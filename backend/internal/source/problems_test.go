package source

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

type problemKind struct{ fakeKind }

func (problemKind) Problems() []string { return []string{"kindCode"} }

type problemProvider struct{ fake }

func (problemProvider) Problems() []string { return []string{"providerCode"} }

type problemRuntime struct{ fakeRuntime }

func (problemRuntime) Problems() []string { return []string{"runtimeCode"} }

// The registry collects the codes of its kinds (once each, however many
// providers they have), providers and runtimes after the shared ones.
func TestRegistryProblems(t *testing.T) {
	reg, err := NewRegistry([]Kind{problemKind{fakeKind{id: kindFake}}},
		problemProvider{fake{id: "a", kind: kindFake}}, fake{id: "b", kind: kindFake})
	if err != nil {
		t.Fatal(err)
	}
	want := append(Problems(), "kindCode", "providerCode")
	if diff := cmp.Diff(want, reg.Problems()); diff != "" {
		t.Errorf("Problems() before a runtime mismatch (-want +got):\n%s", diff)
	}
	if err := reg.SetRuntime(kindFake, problemRuntime{}); err != nil {
		t.Fatal(err)
	}
	if diff := cmp.Diff(append(want, "runtimeCode"), reg.Problems()); diff != "" {
		t.Errorf("Problems() with a runtime mismatch (-want +got):\n%s", diff)
	}
}

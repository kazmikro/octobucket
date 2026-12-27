package source

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"
)

type fakeKind struct{ id KindID }

func (k fakeKind) ID() KindID                                 { return k.id }
func (fakeKind) SecretNames() []string                        { return []string{"token"} }
func (fakeKind) Summary(Provider, json.RawMessage) string     { return "" }
func (fakeKind) StorageKey(Provider, json.RawMessage) string  { return "" }
func (fakeKind) StorageRoot(Provider, json.RawMessage) string { return "" }
func (fakeKind) NormalizePrefix(p string) (string, error)     { return p, nil }

func (fakeKind) Describe(p Provider) Form {
	return Form{
		Fields: []Field{{ID: "root", Type: FieldPath, Section: "s",
			Label: Text{Key: "field.root", Text: "Root of " + p.ID()}}},
		Sections: []Section{{ID: "s", Title: Text{Key: "section.s", Text: "S"}}},
	}
}

func (fakeKind) Normalize(Provider, *Draft, SecretMode) error { return nil }

const kindFake KindID = "fake"

var fakeKinds = []Kind{fakeKind{id: kindFake}}

type fakeRuntime struct{}

func (fakeRuntime) Test(context.Context, Target) (TestResult, error) { return TestResult{}, nil }

func (fakeRuntime) Remote(context.Context, Target, Location) (Remote, error) {
	return Remote{}, nil
}

type fake struct {
	id     string
	kind   KindID
	matrix []Feature
}

func (f fake) ID() string   { return f.id }
func (f fake) Kind() KindID { return f.kind }

func (f fake) Info() Info {
	return Info{Name: Text{Key: "provider." + f.id + ".name", Text: f.id}, Badge: "F"}
}

func (f fake) Matrix() []Feature {
	if f.matrix != nil {
		return f.matrix
	}
	return unknownMatrix()
}

func unknownMatrix() []Feature {
	var m []Feature
	for _, id := range Features() {
		m = append(m, Feature{ID: id, Status: StatusUnknown})
	}
	return m
}

// withEntry is the unknown matrix with f in place of its entry.
func withEntry(f Feature) []Feature {
	m := unknownMatrix()
	m[slices.IndexFunc(m, func(e Feature) bool { return e.ID == f.ID })] = f
	return m
}

func TestNewRegistry(t *testing.T) {
	tests := []struct {
		name    string
		give    []Provider
		wantErr bool
	}{
		{"valid", []Provider{fake{id: "a", kind: kindFake}, fake{id: "b", kind: kindFake}}, false},
		{"empty", nil, false},
		{"duplicate id", []Provider{fake{id: "a", kind: kindFake}, fake{id: "a", kind: kindFake}}, true},
		{"unknown kind", []Provider{fake{id: "a", kind: "ftp"}}, true},
		{"no id", []Provider{fake{kind: kindFake}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewRegistry(fakeKinds, tt.give...)
			if (err != nil) != tt.wantErr {
				t.Errorf("NewRegistry(%v) = %v, want error %v", tt.give, err, tt.wantErr)
			}
		})
	}
}

func TestNewRegistryChecksTheMatrix(t *testing.T) {
	tests := []struct {
		name    string
		give    []Feature
		wantErr bool
	}{
		{"complete", unknownMatrix(), false},
		{"partial with reason", withEntry(Feature{ID: FeatureLifecycle, Status: StatusPartial,
			Reason: ReasonLifecycleRuleSubset}), false},
		{"feature missing: it does not apply", unknownMatrix()[1:], false},
		{"empty: nothing applies", []Feature{}, false},
		{"feature twice", append(unknownMatrix(), Feature{ID: FeatureSync, Status: StatusUnknown}), true},
		{"unknown feature", append(unknownMatrix(), Feature{ID: "teleport", Status: StatusUnknown}), true},
		{"no status", withEntry(Feature{ID: FeatureSync}), true},
		{"disabled is a bucket's state", withEntry(Feature{ID: FeatureSSEC, Status: StatusDisabled,
			Reason: ReasonSSECBlockedByBucket}), true},
		{"partial without reason", withEntry(Feature{ID: FeatureLifecycle, Status: StatusPartial}), true},
		{"unknown reason", withEntry(Feature{ID: FeatureSync, Status: StatusUnsupported,
			Reason: "because"}), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := NewRegistry(fakeKinds, fake{id: "a", kind: kindFake, matrix: tt.give})
			if (err != nil) != tt.wantErr {
				t.Errorf("NewRegistry(matrix %s) = %v, want error %v", tt.name, err, tt.wantErr)
			}
		})
	}
}

func TestRegistryKeepsOrderAndFindsByID(t *testing.T) {
	r, err := NewRegistry(fakeKinds, fake{id: "b", kind: kindFake}, fake{id: "a", kind: kindFake})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	ps := r.Providers()
	if len(ps) != 2 || ps[0].ID() != "b" || ps[1].ID() != "a" {
		t.Fatalf("Providers() = %v, want b, a", ps)
	}
	ps[0] = fake{id: "x", kind: kindFake}
	if got := r.Providers()[0].ID(); got != "b" {
		t.Errorf("Providers()[0] = %s after a caller changed its copy, want b", got)
	}
	if p, ok := r.Provider("a"); !ok || p.ID() != "a" {
		t.Errorf("Provider(a) = %v, %v; want a, true", p, ok)
	}
	if _, ok := r.Provider("x"); ok {
		t.Error("Provider(x) found, want not found")
	}
}

// A feature the matrix leaves out does not apply to the kind: a kind lists
// only the features that concern it.
func TestRegistryMatrixDefaultsToNotApplicable(t *testing.T) {
	r, err := NewRegistry(fakeKinds, fake{id: "a", kind: kindFake,
		matrix: []Feature{{ID: FeatureSync, Status: StatusSupported}}})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	got, _ := r.Matrix("a")
	var want []Feature
	for _, id := range Features() {
		f := Feature{ID: id, Status: StatusUnsupported, Reason: ReasonNotApplicable, Source: OriginMatrix}
		if id == FeatureSync {
			f = Feature{ID: id, Status: StatusSupported, Source: OriginMatrix}
		}
		want = append(want, f)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Matrix(a) mismatch (-want +got):\n%s", diff)
	}
}

func TestRegistryMatrix(t *testing.T) {
	m := unknownMatrix()
	slices.Reverse(m)
	m[0].Params = map[string]any{ParamClasses: []string{"STANDARD"}}
	r, err := NewRegistry(fakeKinds, fake{id: "a", kind: kindFake, matrix: m})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	got, ok := r.Matrix("a")
	if !ok {
		t.Fatal("Matrix(a) not found")
	}
	var ids []FeatureID
	for _, f := range got {
		ids = append(ids, f.ID)
		if f.Source != OriginMatrix {
			t.Errorf("Matrix(a) %s source = %q, want %q", f.ID, f.Source, OriginMatrix)
		}
	}
	if diff := cmp.Diff(Features(), ids); diff != "" {
		t.Fatalf("Matrix(a) order mismatch (-want +got):\n%s", diff)
	}
	got[len(got)-1].Params[ParamClasses] = nil
	if again, _ := r.Matrix("a"); again[len(again)-1].Params[ParamClasses] == nil {
		t.Error("Matrix(a) params changed after a caller changed its copy, want the original")
	}
	if _, ok := r.Matrix("x"); ok {
		t.Error("Matrix(x) found, want not found")
	}
}

func feature(fs []Feature, id FeatureID) Feature {
	for _, f := range fs {
		if f.ID == id {
			return f
		}
	}
	return Feature{}
}

func TestMerge(t *testing.T) {
	matrix := []Feature{
		{ID: FeatureVersioning, Status: StatusUnsupported, Source: OriginMatrix},
		{ID: FeatureLifecycle, Status: StatusPartial, Reason: ReasonLifecycleNoAbortIncomplete,
			Source: OriginMatrix, Params: map[string]any{ParamAbortIncomplete: false}},
		{ID: FeaturePolicies, Status: StatusSupported, Source: OriginMatrix},
		{ID: FeatureObjectLock, Status: StatusUnknown, Source: OriginMatrix},
		{ID: FeatureSSEC, Status: StatusPartial, Reason: ReasonSSECBlockedByDefault,
			Source: OriginMatrix},
		{ID: FeatureStorageClasses, Status: StatusPartial, Reason: ReasonStorageClassesSubset,
			Source: OriginMatrix, Params: map[string]any{ParamClasses: []string{"STANDARD"}}},
	}
	probed := []Feature{
		{ID: FeatureVersioning, Status: StatusSupported, Source: OriginProbe},
		{ID: FeatureLifecycle, Status: StatusSupported, Source: OriginProbe},
		{ID: FeatureObjectLock, Status: StatusSupported, Source: OriginProbe},
		{ID: FeatureSSEC, Status: StatusDisabled, Reason: ReasonSSECBlockedByBucket,
			Source: OriginProbe},
		{ID: FeatureStorageClasses, Status: StatusUnsupported, Reason: ReasonProbeNotImplemented,
			Source: OriginProbe},
		{ID: FeatureSync, Status: StatusSupported, Source: OriginProbe}, // not in the matrix
	}
	got := Merge(matrix, probed)
	tests := []struct {
		giveID     FeatureID
		wantStatus Status
		wantReason Reason
		wantSource Origin
		wantParams bool
	}{
		{
			giveID:     FeatureVersioning,
			wantStatus: StatusUnsupported,
			wantSource: OriginMatrix,
		},
		{
			giveID:     FeatureLifecycle,
			wantStatus: StatusPartial,
			wantReason: ReasonLifecycleNoAbortIncomplete,
			wantSource: OriginProbe,
			wantParams: true,
		},
		{
			giveID:     FeaturePolicies,
			wantStatus: StatusSupported,
			wantSource: OriginMatrix,
		},
		{
			giveID:     FeatureObjectLock,
			wantStatus: StatusSupported,
			wantSource: OriginProbe,
		},
		{
			giveID:     FeatureSSEC,
			wantStatus: StatusDisabled,
			wantReason: ReasonSSECBlockedByBucket,
			wantSource: OriginProbe,
		},
		{
			giveID:     FeatureStorageClasses,
			wantStatus: StatusUnsupported,
			wantReason: ReasonProbeNotImplemented,
			wantSource: OriginProbe,
		},
	}
	for _, tt := range tests {
		f := feature(got, tt.giveID)
		if f.Status != tt.wantStatus || f.Reason != tt.wantReason || f.Source != tt.wantSource ||
			(f.Params != nil) != tt.wantParams {
			t.Errorf("Merge() %s = %+v, want status %s, reason %q, source %s, params %v",
				tt.giveID, f, tt.wantStatus, tt.wantReason, tt.wantSource, tt.wantParams)
		}
	}
	if len(got) != len(matrix) {
		t.Errorf("Merge() = %v, want %d features: no more than the matrix", got, len(matrix))
	}
	if matrix[0].Status != StatusUnsupported || matrix[5].Params == nil {
		t.Errorf("Merge() changed the matrix to %+v, want it unchanged", matrix)
	}
}

func TestReasonsAreUnique(t *testing.T) {
	seen := make(map[Reason]bool)
	for _, r := range Reasons() {
		if r == "" || seen[r] {
			t.Errorf("Reasons() has %q empty or twice, want each non-empty reason once", r)
		}
		seen[r] = true
	}
}

func TestNewRegistryRefusesDuplicateKinds(t *testing.T) {
	if _, err := NewRegistry([]Kind{fakeKind{id: "x"}, fakeKind{id: "x"}}); err == nil {
		t.Error("NewRegistry(kind x twice) = nil error, want an error")
	}
}

func TestDescriptor(t *testing.T) {
	r, err := NewRegistry(fakeKinds, fake{id: "a", kind: kindFake})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	d, ok := r.Descriptor("a")
	if !ok {
		t.Fatal("Descriptor(a) not found")
	}
	if d.ID != "a" || d.Kind != kindFake || d.Name.Key != "provider.a.name" || d.Badge != "F" {
		t.Errorf("Descriptor(a) = %+v, want id a, kind %s, name key provider.a.name, badge F",
			d, kindFake)
	}
	if len(d.Form) != 1 || d.Form[0].Label.Text != "Root of a" || len(d.Sections) != 1 {
		t.Errorf("Descriptor(a) form = %+v, sections %+v, want the kind's field of a and its section",
			d.Form, d.Sections)
	}
	if got := d.Texts(); len(got) != 4 || got[2].Key != "field.root" || got[3].Key != "section.s" {
		t.Errorf("Descriptor(a).Texts() = %+v, want 4: name, hint, field.root, section.s", got)
	}
	if _, ok := r.Descriptor("b"); ok {
		t.Error("Descriptor(b) found, want not found")
	}
	if got := r.Descriptors(); len(got) != 1 {
		t.Errorf("Descriptors() = %+v, want 1", got)
	}
}

func TestRuntimes(t *testing.T) {
	r, err := NewRegistry(fakeKinds)
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	if _, ok := r.Runtime(kindFake); ok {
		t.Fatal("Runtime(fake) found before SetRuntime, want not found")
	}
	if err := r.SetRuntime("ftp", fakeRuntime{}); err == nil {
		t.Error("SetRuntime(ftp) = nil error, want an error: unknown kind")
	}
	if err := r.SetRuntime(kindFake, fakeRuntime{}); err != nil {
		t.Fatalf("SetRuntime(fake): %v", err)
	}
	if _, ok := r.Runtime(kindFake); !ok {
		t.Error("Runtime(fake) not found after SetRuntime")
	}
}

func TestRuntimesInTheOrderOfTheKinds(t *testing.T) {
	r, err := NewRegistry([]Kind{fakeKind{id: "b"}, fakeKind{id: "a"}, fakeKind{id: "c"}})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	for _, k := range []KindID{"c", "b"} {
		if err := r.SetRuntime(k, fakeRuntime{}); err != nil {
			t.Fatalf("SetRuntime(%s): %v", k, err)
		}
	}
	var got []KindID
	for _, kr := range r.Runtimes() {
		got = append(got, kr.Kind)
	}
	if want := []KindID{"b", "c"}; !slices.Equal(got, want) {
		t.Errorf("Runtimes() kinds = %v, want %v", got, want)
	}
}

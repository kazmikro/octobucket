package s3kind

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

func TestDefaultBucketNamespace(t *testing.T) {
	tests := []struct{ giveA, giveB string }{
		{"http://127.0.0.1:19000", "HTTP://127.0.0.1:19000/"},
		{"https://s3.example.com", "https://s3.example.com:443"},
		{"http://s3.example.com", "http://s3.example.com:80"},
	}
	for _, tt := range tests {
		if a, b := (Default{}).BucketNamespace(tt.giveA), (Default{}).BucketNamespace(tt.giveB); a != b {
			t.Errorf("BucketNamespace(%q) = %q, BucketNamespace(%q) = %q; want the same",
				tt.giveA, a, tt.giveB, b)
		}
	}
	if a, b := (Default{}).BucketNamespace("http://h:1"), (Default{}).BucketNamespace("http://h:2"); a == b {
		t.Errorf("BucketNamespace() = %q for ports 1 and 2, want different namespaces", a)
	}
}

func TestPresetEndpointFor(t *testing.T) {
	p := Preset{
		EndpointTemplate: "https://{accountId}{zone}.{region}.example.com",
		Params: []Param{
			{ID: "accountId", Required: true},
			{ID: "zone", Choices: []ParamChoice{{ID: "default"}, {ID: "eu", Value: ".eu"}}},
		},
	}
	tests := []struct {
		name       string
		giveRegion string
		giveParams map[string]string
		want       string
	}{
		{"default choice", "r", map[string]string{"accountId": "acc"}, "https://acc.r.example.com"},
		{"named default", "r", map[string]string{"accountId": "acc", "zone": "default"},
			"https://acc.r.example.com"},
		{"choice", "r", map[string]string{"accountId": "acc", "zone": "eu"},
			"https://acc.eu.r.example.com"},
		{"no account", "r", nil, ""},
		{"unknown choice", "r", map[string]string{"accountId": "acc", "zone": "mars"}, ""},
		{"no region", "", map[string]string{"accountId": "acc"}, ""},
	}
	for _, tt := range tests {
		if got := p.EndpointFor(tt.giveRegion, tt.giveParams); got != tt.want {
			t.Errorf("%s: EndpointFor(%q, %v) = %q, want %q",
				tt.name, tt.giveRegion, tt.giveParams, got, tt.want)
		}
	}
	if got := (Preset{}).EndpointFor("r", nil); got != "" {
		t.Errorf("Preset{}.EndpointFor(r) = %q, want none: no template", got)
	}
}

// A preset whose pattern lets a hostile value through still makes no
// endpoint of another shape than its template's: the result is checked too.
func TestPresetEndpointForKeepsTheTemplateShape(t *testing.T) {
	loose := regexp.MustCompile(`.*`)
	p := Preset{
		EndpointTemplate: "https://{accountId}{zone}.{region}.example.com",
		RegionPattern:    loose,
		Params: []Param{
			{ID: "accountId", Required: true, Pattern: loose},
			{ID: "zone", Choices: []ParamChoice{{ID: "default"}, {ID: "eu", Value: ".eu"}}},
		},
	}
	tests := []struct{ giveRegion, giveAccount string }{
		{"r", "evil.example/"},
		{"r", "x@evil.example"},
		{"r", "a.b"},
		{"r", "a:1"},
		{"r", "a b"},
		{"r", "a?b"},
		{"r", "a#b"},
		{"evil.example/", "acc"},
		{"R", "acc"},
	}
	for _, tt := range tests {
		params := map[string]string{"accountId": tt.giveAccount}
		if got := p.EndpointFor(tt.giveRegion, params); got != "" {
			t.Errorf("EndpointFor(%q, %v) = %q, want none", tt.giveRegion, params, got)
		}
	}
	secret := "s"
	d := source.Draft{Settings: json.RawMessage(`{"accessKeyId":"AK","region":"r","params":{"accountId":"a.b"}}`),
		Secrets: map[string]*string{SecretAccessKey: &secret}}
	err := Kind{}.Normalize(presetProvider{p}, &d, source.SecretRequired)
	if re := rpc.AsError(err); re == nil || re.Data == nil || re.Data.Detail != ProblemEndpointNotDerived {
		t.Errorf("Normalize(accountId a.b) = %v, want %s", err, ProblemEndpointNotDerived)
	}
}

type presetProvider struct{ p Preset }

func (presetProvider) ID() string               { return "preset" }
func (presetProvider) Kind() source.KindID      { return KindID }
func (presetProvider) Info() source.Info        { return source.Info{} }
func (presetProvider) Matrix() []source.Feature { return nil }
func (presetProvider) Quirks() Quirks           { return Default{} }
func (pp presetProvider) Preset() Preset        { return pp.p }

func TestServerErrorKind(t *testing.T) {
	if k, ok := ServerErrorKind("XMinioInvalidObjectName"); !ok || k != rpc.KindValidation {
		t.Errorf("ServerErrorKind(XMinioInvalidObjectName) = %q, %v; want %q, true",
			k, ok, rpc.KindValidation)
	}
	if _, ok := ServerErrorKind("NoSuchKey"); ok {
		t.Error("ServerErrorKind(NoSuchKey) found, want not found: a code of S3 itself")
	}
}

type other struct{}

func (other) ID() string          { return "x" }
func (other) Kind() source.KindID { return KindID }
func (other) Info() source.Info   { return source.Info{} }

func (other) Matrix() []source.Feature {
	var m []source.Feature
	for _, id := range source.Features() {
		m = append(m, source.Feature{ID: id, Status: source.StatusUnknown})
	}
	return m
}

func TestQuirksOfFallsBackToDefault(t *testing.T) {
	reg, err := source.NewRegistry([]source.Kind{Kind{}}, other{})
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	if _, ok := Lookup(reg, "x"); ok {
		t.Error("Lookup(x) found a provider without a preset, want not found")
	}
	q := QuirksOf(reg, "missing")
	if _, ok := q.(Default); !ok {
		t.Errorf("QuirksOf(missing) = %T, want Default", q)
	}
}

func TestDefaultValidateBucketName(t *testing.T) {
	tests := []struct {
		giveName string
		want     string
	}{
		{giveName: "abc"},
		{giveName: "my-bucket"},
		{giveName: "my.bucket.1"},
		{giveName: "0-9"},
		// AWS reserves these; other providers take them.
		{giveName: "xn--abc"},
		{giveName: "abc-s3alias"},
		{giveName: "ab", want: BucketNameLength},
		{giveName: strings.Repeat("a", 64), want: BucketNameLength},
		{giveName: "Abc", want: BucketNameChars},
		{giveName: "my_bucket", want: BucketNameChars},
		{giveName: "-abc", want: BucketNameChars},
		{giveName: "abc-", want: BucketNameChars},
		{giveName: "a..b", want: BucketNameAdjacent},
		{giveName: "a.-b", want: BucketNameAdjacent},
		{giveName: "192.168.1.1", want: BucketNameIP},
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			if got := (Default{}).ValidateBucketName(tt.giveName).Code; got != tt.want {
				t.Errorf("ValidateBucketName(%q) = %q, want %q", tt.giveName, got, tt.want)
			}
		})
	}
}

// The bounds of the length travel with its code: a client puts them into
// its text instead of knowing them.
func TestBucketNameLengthHasItsBounds(t *testing.T) {
	got := (Default{}).ValidateBucketName("ab")
	want := BucketNameProblem{Code: BucketNameLength, Params: map[string]any{"min": 3, "max": 63}}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("ValidateBucketName(ab) mismatch (-want +got):\n%s", diff)
	}
	if got := (Default{}).ValidateBucketName("abc"); got.Code != "" || got.Params != nil {
		t.Errorf("ValidateBucketName(abc) = %+v, want no problem", got)
	}
}

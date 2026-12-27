package testdir

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

func registry(t *testing.T) *source.Registry {
	t.Helper()
	reg, err := source.NewRegistry([]source.Kind{Kind{}}, New())
	if err != nil {
		t.Fatalf("NewRegistry(): %v", err)
	}
	return reg
}

func detail(err error) string {
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data == nil {
		return ""
	}
	return re.Data.Detail
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		name       string
		give       string
		wantRoot   string
		wantDetail string
	}{
		{
			name:     "absolute",
			give:     `{"root":" /tmp/a/../b/ "}`,
			wantRoot: "/tmp/b",
		},
		{
			name:       "missing",
			give:       `{}`,
			wantDetail: ProblemRootRequired,
		},
		{
			name:       "null",
			give:       `null`,
			wantDetail: ProblemRootRequired,
		},
		{
			name:       "relative",
			give:       `{"root":"data"}`,
			wantRoot:   "data",
			wantDetail: ProblemRootNotAbsolute,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := source.Draft{Provider: ID, Settings: json.RawMessage(tt.give)}
			err := Kind{}.Normalize(New(), &d, source.SecretRequired)
			if got := detail(err); got != tt.wantDetail {
				t.Errorf("Normalize(%s) detail = %q (%v), want %q", tt.give, got, err, tt.wantDetail)
			}
			var s Settings
			if err := json.Unmarshal(d.Settings, &s); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", d.Settings, err)
			}
			if s.Root != tt.wantRoot {
				t.Errorf("Normalize(%s) root = %q, want %q", tt.give, s.Root, tt.wantRoot)
			}
		})
	}
	d := source.Draft{Settings: json.RawMessage(`{"root":"/a","endpoint":"x"}`)}
	var re *rpc.Error
	if err := (Kind{}).Normalize(New(), &d, source.SecretRequired); !errors.As(err, &re) ||
		re.Data.Kind != rpc.KindInvalidParams {
		t.Errorf("Normalize(%s) = %v, want kind %s", d.Settings, err, rpc.KindInvalidParams)
	}
}

func TestSummaryAndStorageKey(t *testing.T) {
	raw := json.RawMessage(`{"root":"/srv/data"}`)
	if got := (Kind{}).Summary(New(), raw); got != "/srv/data" {
		t.Errorf("Summary(%s) = %q, want %q", raw, got, "/srv/data")
	}
	if got := (Kind{}).StorageKey(New(), raw); got != "testdir:" {
		t.Errorf("StorageKey(%s) = %q, want %q", raw, got, "testdir:")
	}
	if got := (Kind{}).StorageRoot(New(), raw); got != "srv/data" {
		t.Errorf("StorageRoot(%s) = %q, want %q", raw, got, "srv/data")
	}
}

func TestRoots(t *testing.T) {
	sourcetest.RunRoots(t, Kind{}, New(), func(root string) source.Draft {
		raw, _ := json.Marshal(Settings{Root: root})
		return source.Draft{Settings: raw}
	})
}

func TestNormalizePrefix(t *testing.T) {
	if got, err := (Kind{}).NormalizePrefix("/a//b/"); err != nil || got != "a/b" {
		t.Errorf("NormalizePrefix(/a//b/) = %q, %v, want a/b", got, err)
	}
	if got, err := (Kind{}).NormalizePrefix(`a\b/`); err != nil || got != `a\b` {
		t.Errorf(`NormalizePrefix(a\b/) = %q, %v, want a\b`, got, err)
	}
	if got := (Kind{}).TypedPrefix(`a\b`); got != "a/b" {
		t.Errorf(`TypedPrefix(a\b) = %q, want a/b`, got)
	}
	if _, err := (Kind{}).NormalizePrefix("../x"); !errors.Is(err, source.ErrPathOutside) {
		t.Errorf("NormalizePrefix(../x) = %v, want %v", err, source.ErrPathOutside)
	}
}

func target(root string) source.Target {
	raw, _ := json.Marshal(Settings{Root: root})
	return source.Target{Provider: New(), Settings: raw}
}

func TestRuntimeTest(t *testing.T) {
	reg := registry(t)
	rt := NewRuntime(reg)
	dir := t.TempDir()
	res, err := rt.Test(t.Context(), target(dir))
	if err != nil {
		t.Fatalf("Test(dir): %v", err)
	}
	if res.BucketCount != nil {
		t.Errorf("Test(dir).BucketCount = %d, want nil", *res.BucketCount)
	}
	if len(res.Features) != len(source.Features()) {
		t.Errorf("len(Test(dir).Features) = %d, want %d", len(res.Features), len(source.Features()))
	}

	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("os.WriteFile(): %v", err)
	}
	if _, err := rt.Test(t.Context(), target(file)); detail(err) != source.ProblemRootNotDir {
		t.Errorf("Test(file) = %v, want detail %s", err, source.ProblemRootNotDir)
	}
	if _, err := rt.Test(t.Context(), target(filepath.Join(dir, "none"))); detail(err) != source.ProblemRootNotFound {
		t.Errorf("Test(missing folder) = %v, want detail %s", err, source.ProblemRootNotFound)
	}
}

func TestRuntimeRemote(t *testing.T) {
	rt := NewRuntime(registry(t))
	r, err := rt.Remote(t.Context(), target("/srv/data"), source.Location{Prefix: "a/b/"})
	if err != nil {
		t.Fatalf("Remote(): %v", err)
	}
	if diff := cmp.Diff(map[string]string{"TYPE": "local"}, r.Config); diff != "" {
		t.Errorf("Remote().Config mismatch (-want +got):\n%s", diff)
	}
	if r.Path != "/srv/data/a/b" {
		t.Errorf("Remote().Path = %q, want %q", r.Path, "/srv/data/a/b")
	}
	if _, err := rt.Remote(t.Context(), target("/srv/data"), source.Location{Prefix: "../x"}); err == nil {
		t.Error("Remote(prefix ../x) = nil error, want an error: the path is outside the folder")
	}
}

// Nothing of S3 applies, and nothing else is offered yet.
func TestMatrix(t *testing.T) {
	m, ok := registry(t).Matrix(ID)
	if !ok {
		t.Fatalf("Matrix(%s) not found", ID)
	}
	for _, f := range m {
		want := source.ReasonNotApplicable
		switch f.ID {
		case source.FeatureBuckets, source.FeatureBrowse, source.FeatureTransfers,
			source.FeatureSync:
			want = source.ReasonNotInThisVersion
		}
		if f.Status != source.StatusUnsupported || f.Reason != want {
			t.Errorf("Matrix(%s) %s = %s/%s, want %s/%s",
				ID, f.ID, f.Status, f.Reason, source.StatusUnsupported, want)
		}
	}
}

// testdir offers nothing to browse; testpaths is addressed by paths, as FTP
// is.
func TestAddressingOfProviders(t *testing.T) {
	tests := []struct {
		give source.Provider
		want source.Addressing
	}{
		{New(), source.AddressingNone},
		{NewPaths(), source.AddressingPaths},
	}
	for _, tt := range tests {
		t.Run(tt.give.ID(), func(t *testing.T) {
			if got := source.AddressingOf(tt.give.Matrix(), Runtime{}); got != tt.want {
				t.Errorf("AddressingOf(%s) = %s, want %s", tt.give.ID(), got, tt.want)
			}
		})
	}
}

// testtrust keeps the value of its pin and computes the fingerprint itself;
// the other providers take no pin.
func TestNormalizePin(t *testing.T) {
	root := t.TempDir()
	value, err := presented(root)
	if err != nil {
		t.Fatal(err)
	}
	want, err := fingerprint(value)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name       string
		give       source.Provider
		givePin    *source.Pin
		wantPin    *source.Pin
		wantDetail string
		wantKind   string
	}{
		{name: "forged fingerprint", give: NewTrust(),
			givePin: &source.Pin{Value: " " + value + "\n", Fingerprint: "SHA256:forged"},
			wantPin: &source.Pin{Value: value, Fingerprint: want}},
		{name: "empty value is no pin", give: NewTrust(), givePin: &source.Pin{Fingerprint: want}},
		{name: "unreadable", give: NewTrust(), givePin: &source.Pin{Value: "ssh-rsa AAAA"},
			wantPin: &source.Pin{Value: "ssh-rsa AAAA"}, wantDetail: source.ProblemPinInvalid},
		{name: "testpaths has none", give: NewPaths(), givePin: &source.Pin{Value: value},
			wantKind: rpc.KindInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			raw, _ := json.Marshal(Settings{Root: root, HostKey: tt.givePin})
			d := source.Draft{Settings: raw}
			err := Kind{}.Normalize(tt.give, &d, source.SecretRequired)
			if tt.wantKind != "" {
				if got := rpc.AsError(err).Kind(); got != tt.wantKind {
					t.Fatalf("Normalize() = %v, want kind %s", err, tt.wantKind)
				}
				return
			}
			if got := detail(err); got != tt.wantDetail {
				t.Fatalf("Normalize() = %v, want detail %q", err, tt.wantDetail)
			}
			s, err := decode(d.Settings)
			if err != nil {
				t.Fatal(err)
			}
			if diff := cmp.Diff(tt.wantPin, s.HostKey); diff != "" {
				t.Errorf("Normalize() hostKey mismatch (-want +got):\n%s", diff)
			}
		})
	}
}

// A throttled call waits what it is asked to, reported, and then works.
func TestThrottleAsksToWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rt := NewRuntime(registry(t), WithThrottle(2))
		raw, err := json.Marshal(Settings{Root: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		f, err := rt.Files(t.Context(), source.Target{Provider: NewPaths(), Settings: raw})
		if err != nil {
			t.Fatalf("Files: %v", err)
		}
		var reported []time.Time
		ctx := source.WithWaitReporter(t.Context(), func(until time.Time) { reported = append(reported, until) })
		start := time.Now()
		for range 2 {
			if _, err := f.List(ctx, ""); err != nil {
				t.Fatalf("List: %v", err)
			}
		}
		if took := time.Since(start); took != throttleWait {
			t.Errorf("two calls took %v, want the %v the second was asked to wait", took, throttleWait)
		}
		if len(reported) != 2 || !reported[0].Equal(start.Add(throttleWait)) || !reported[1].IsZero() {
			t.Errorf("reported %v, want the end of the wait, then the zero time", reported)
		}
	})
}

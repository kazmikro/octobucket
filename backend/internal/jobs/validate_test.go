package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

func TestValidateCodes(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	bucket := Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"}
	tests := []struct {
		name string
		give Input
		want string
	}{
		{"valid", Input{Name: "n", Mode: rclone.ModeSync, Source: local, Dest: bucket}, ""},
		{"no name", Input{Name: " ", Mode: rclone.ModeSync, Source: local, Dest: bucket},
			"name/" + ProblemNameRequired},
		{"mode", Input{Name: "n", Mode: "mirror", Source: local, Dest: bucket},
			"mode/" + ProblemMode},
		{"relative", Input{Name: "n", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointLocal, Path: "x"}, Dest: bucket},
			"source/" + ProblemNotAbsolute},
		{"no connection", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: Endpoint{Type: EndpointConnection, ConnID: "gone", Bucket: "bk"}},
			"dest/" + ProblemNoConnection},
		{"no bucket", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: Endpoint{Type: EndpointConnection, ConnID: a}}, "dest/" + ProblemNoBucket},
		{"type", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: Endpoint{Type: "ftp"}}, "dest/" + ProblemEndpointType},
		{"both local", Input{Name: "n", Mode: rclone.ModeCopy, Source: local,
			Dest: Endpoint{Type: EndpointLocal, Path: "/tmp/y"}}, "dest/" + ProblemBothLocal},
		{"same", Input{Name: "n", Mode: rclone.ModeCopy, Source: bucket, Dest: bucket},
			"dest/" + ProblemSame},
		{"overlap", Input{Name: "n", Mode: rclone.ModeCopy, Source: bucket,
			Dest: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk", Prefix: "x/"}},
			"dest/" + ProblemOverlap},
		{"transfers", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Options: rclone.Options{Transfers: 65}}, "transfers/" + ProblemTransfers},
		{"retries", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Options: rclone.Options{Transfers: 1, Retries: 11}}, "retries/" + ProblemRetries},
		{"bandwidth", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Options: rclone.Options{Transfers: 1, BwLimitMBps: -1}}, "bwLimitMBps/" + ProblemBandwidth},
		{"max delete", Input{Name: "n", Mode: rclone.ModeSync, Source: local, Dest: bucket,
			Options: rclone.Options{MaxDelete: -1}}, "maxDelete/" + ProblemMaxDelete},
		{"filters", Input{Name: "n", Mode: rclone.ModeSync, Source: local, Dest: bucket,
			Filters: rclone.Filters{
				Include: []string{" *.jpg ", ""}, Exclude: []string{"cache/**"},
				MinSizeBytes: 1, DeleteExcluded: true,
			}}, ""},
		{"filter pattern", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Filters: rclone.Filters{Exclude: []string{"[abc"}}},
			"filters.exclude/" + ProblemFilterPattern},
		{"filter folder", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Filters: rclone.Filters{Include: []string{"photos/"}}},
			"filters.include/" + ProblemFilterDir},
		{"filter size", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Filters: rclone.Filters{MinSizeBytes: 2, MaxSizeBytes: 1}},
			"filters.minSizeBytes/" + ProblemFilterSize},
		{"filter age", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Filters: rclone.Filters{MaxAgeSeconds: -1}},
			"filters.maxAgeSeconds/" + ProblemFilterAge},
		{"delete excluded", Input{Name: "n", Mode: rclone.ModeCopy, Source: local, Dest: bucket,
			Filters: rclone.Filters{DeleteExcluded: true}},
			"filters.deleteExcluded/" + ProblemDeleteExcluded},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := problem(validateNew(t.Context(), m, tt.give)); got != tt.want {
				t.Errorf("Validate() problem = %q, want %q", got, tt.want)
			}
		})
	}
	if got := m.List(); len(got) != 0 {
		t.Errorf("List() after Validate = %+v, want no jobs", got)
	}
}

// noSync is MinIO under another id, with a matrix that cannot sync.
type noSync struct{ s3kind.Provider }

func (noSync) ID() string { return "nosync" }

func (p noSync) Matrix() []source.Feature {
	m := p.Provider.Matrix()
	for i := range m {
		if m[i].ID == source.FeatureSync {
			m[i] = source.Feature{ID: source.FeatureSync, Status: source.StatusUnsupported}
		}
	}
	return m
}

func TestValidateRefusesProviderWithoutSync(t *testing.T) {
	providers, err := source.NewRegistry([]source.Kind{s3kind.Kind{}}, noSync{minio.New()})
	if err != nil {
		t.Fatalf("source.NewRegistry(): %v", err)
	}
	m, cm := newManagerWith(t, providers)
	c, err := cm.Create(t.Context(), conn.Input{
		Name: "n", Provider: "nosync",
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:19000","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: secret("s")},
	})
	if err != nil {
		t.Fatalf("conn.Manager.Create(): %v", err)
	}
	err = validateNew(t.Context(), m, Input{Name: "n", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointLocal, Path: "/tmp"},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: c.ID, Bucket: "bk"}})
	if got, want := problem(err), "dest/"+ProblemSyncUnsupported; got != want {
		t.Errorf("Validate() problem = %q, want %q", got, want)
	}
}

func TestOverlappingBucketSidesRejected(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	b := addConn(t, cm, "b", "http://127.0.0.1:19000/") // same server, other connection
	other := addConn(t, cm, "c", "http://127.0.0.1:19001")
	s3 := func(id, bucket, prefix string) Endpoint {
		return Endpoint{Type: EndpointConnection, ConnID: id, Bucket: bucket, Prefix: prefix}
	}
	tests := []struct {
		name       string
		giveSrc    Endpoint
		giveDst    Endpoint
		wantDetail string
	}{
		{
			name:       "child into parent",
			giveSrc:    s3(a, "bk", "a/b"),
			giveDst:    s3(a, "bk", "a"),
			wantDetail: "dest",
		},
		{
			name:       "parent into child",
			giveSrc:    s3(a, "bk", "a/"),
			giveDst:    s3(a, "bk", "a/b/"),
			wantDetail: "dest",
		},
		{
			name:       "whole bucket",
			giveSrc:    s3(a, "bk", ""),
			giveDst:    s3(a, "bk", "x/"),
			wantDetail: "dest",
		},
		{
			name:       "other connection, same server",
			giveSrc:    s3(a, "bk", "a/b/"),
			giveDst:    s3(b, "bk", "a/"),
			wantDetail: "dest",
		},
		{
			name:    "sibling prefixes",
			giveSrc: s3(a, "bk", "a/"),
			giveDst: s3(a, "bk", "ab/"),
		},
		{
			name:    "other bucket",
			giveSrc: s3(a, "bk", ""),
			giveDst: s3(a, "bk2", ""),
		},
		{
			name:    "other server",
			giveSrc: s3(a, "bk", ""),
			giveDst: s3(other, "bk", ""),
		},
		{
			name:    "local side",
			giveSrc: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			giveDst: s3(a, "bk", ""),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, mode := range []rclone.Mode{rclone.ModeSync, rclone.ModeCopy, rclone.ModeMove} {
				_, err := m.Create(t.Context(), Input{
					Name:   tt.name,
					Mode:   mode,
					Source: tt.giveSrc,
					Dest:   tt.giveDst,
				})
				if got := validationField(err); got != tt.wantDetail {
					t.Errorf("Create(mode %s) invalid field = %q, want %q", mode, got, tt.wantDetail)
				}
			}
		})
	}
}

// loginRuntime is a server whose users log into the folders of homes (as
// StorageRoot names them); down is the error of a server that cannot be
// reached.
type loginRuntime struct {
	homes map[string]string
	down  error
}

func (loginRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (r *loginRuntime) Remote(_ context.Context, _ source.Target, loc source.Location) (source.Remote, error) {
	if r.down != nil {
		return source.Remote{}, r.down
	}
	return source.Remote{Config: map[string]string{"TYPE": "fake"}, Path: loc.Prefix}, nil
}

func (r *loginRuntime) ResolveRoot(_ context.Context, t source.Target) (string, error) {
	if r.down != nil {
		return "", r.down
	}
	var s struct{ User, Root string }
	if err := json.Unmarshal(t.Settings, &s); err != nil {
		return "", err
	}
	if s.Root != "" {
		return strings.Trim(s.Root, "/"), nil
	}
	return r.homes[s.User], nil
}

// Sides of one server that start in login folders are saved without asking
// the server, and placed by the folders it resolves before a dry run.
func TestLoginFoldersComparedOnTheServer(t *testing.T) {
	for _, kind := range []struct {
		id       source.KindID
		provider string
		settings map[string]any
	}{
		{id: ftpkind.KindID, provider: "ftpserver", settings: map[string]any{"tls": "none"}},
		{id: sftpkind.KindID, provider: "sftpserver", settings: map[string]any{}},
	} {
		t.Run(string(kind.id), func(t *testing.T) {
			providers := builtin.Registry()
			// carol and dave are locked into folders of their own that the
			// server names "/" for both.
			rt := &loginRuntime{homes: map[string]string{
				"alice": "home/alice", "bob": "home/bob", "carol": "", "dave": "",
			}}
			if err := providers.SetRuntime(kind.id, rt); err != nil {
				t.Fatalf("SetRuntime(%s): %v", kind.id, err)
			}
			m, cm := newManagerWith(t, providers)
			var ran rclone.Spec
			m.findRunner = func(context.Context) (runner, error) {
				return planRunner{plan: rclone.Plan{Add: 1}, ran: &ran}, nil
			}
			add := func(user, root string) string {
				t.Helper()
				s := map[string]any{"host": "files.example", "user": user, "root": root}
				for k, v := range kind.settings {
					s[k] = v
				}
				raw, _ := json.Marshal(s)
				c, err := cm.Create(t.Context(), conn.Input{
					Name: user + root, Provider: kind.provider, Settings: raw,
					Secrets: map[string]*string{"password": secret("pw-" + user)},
				})
				if err != nil {
					t.Fatalf("conn.Manager.Create(%s %s): %v", user, root, err)
				}
				return c.ID
			}
			alice, alice2, bob := add("alice", ""), add("alice", ""), add("bob", "")
			archive := add("alice", "/home/alice/archive")
			bobInArchive := add("bob", "/home/alice/archive/x")
			sibling := add("alice", "/home/alice/a/bc")
			carol, dave := add("carol", ""), add("dave", "")
			ep := func(id, prefix string) Endpoint {
				return Endpoint{Type: EndpointConnection, ConnID: id, Prefix: prefix}
			}
			tests := []struct {
				name       string
				giveSrc    Endpoint
				giveDst    Endpoint
				wantCreate string
				wantDryRun string
			}{
				{name: "login folder into a folder in it", giveSrc: ep(alice, ""), giveDst: ep(archive, ""),
					wantDryRun: "dest/" + ProblemOverlap},
				{name: "folder in it into the login folder", giveSrc: ep(archive, ""), giveDst: ep(alice, "archive/old"),
					wantDryRun: "dest/" + ProblemOverlap},
				{name: "same folder", giveSrc: ep(alice, "archive"), giveDst: ep(archive, ""),
					wantDryRun: "dest/" + ProblemOverlap},
				{name: "another user in the folder", giveSrc: ep(bobInArchive, ""), giveDst: ep(alice, "archive"),
					wantDryRun: "dest/" + ProblemOverlap},
				{name: "login folders of two users", giveSrc: ep(alice, ""), giveDst: ep(bob, "")},
				{name: "sibling with a longer name", giveSrc: ep(alice, "a/b"), giveDst: ep(sibling, "")},
				{name: "two connections to one login folder", giveSrc: ep(alice, "a"), giveDst: ep(alice2, "a/b"),
					wantCreate: "dest/" + ProblemOverlap},
				{name: "two roots", giveSrc: ep(archive, ""), giveDst: ep(bobInArchive, ""),
					wantCreate: "dest/" + ProblemOverlap},
				// The price of comparing server paths: chroots that look alike.
				{name: "two chroots", giveSrc: ep(carol, ""), giveDst: ep(dave, "x"),
					wantDryRun: "dest/" + ProblemOverlap},
			}
			for _, tt := range tests {
				t.Run(tt.name, func(t *testing.T) {
					j, err := m.Create(t.Context(), Input{Name: tt.name, Mode: rclone.ModeSync, Source: tt.giveSrc, Dest: tt.giveDst})
					if got := problem(err); got != tt.wantCreate {
						t.Fatalf("Create() problem = %q, want %q", got, tt.wantCreate)
					}
					if err != nil {
						return
					}
					_, err = m.DryRun(t.Context(), j.ID)
					if got := problem(err); got != tt.wantDryRun {
						t.Errorf("DryRun() problem = %q, want %q", got, tt.wantDryRun)
					}
				})
			}

			t.Run("server down", func(t *testing.T) {
				rt.down = rpc.Errorf(rpc.KindNetwork, "connection refused")
				defer func() { rt.down = nil }()
				j, err := m.Create(t.Context(), Input{Name: "down", Mode: rclone.ModeSync, Source: ep(alice, ""), Dest: ep(bob, "")})
				if err != nil {
					t.Fatalf("Create() = %v, want the job saved without the server", err)
				}
				if _, err := m.DryRun(t.Context(), j.ID); rpc.AsError(err).Kind() != rpc.KindNetwork {
					t.Errorf("DryRun() = %v, want the network error", err)
				}
				if got, _ := m.Get(j.ID); got.Plan != nil {
					t.Errorf("plan after a refused dry run = %+v, want none", got.Plan)
				}
			})
		})
	}
}

// Setting only the delete threshold still gets the default transfer options.
func TestValidateKeepsMaxDeleteWithDefaults(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	in := Input{Name: "n", Mode: rclone.ModeSync,
		Source:  Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:    Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"},
		Options: rclone.Options{MaxDelete: 7}}
	j, err := m.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	want := defaultOptions()
	want.MaxDelete = 7
	if diff := cmp.Diff(want, j.Options); diff != "" {
		t.Errorf("Create().Options mismatch (-want +got):\n%s", diff)
	}
}

// An S3 prefix is literal: validation keeps it byte for byte and refuses
// what rclone would address differently instead of changing it.
func TestValidateKeepsS3PrefixAsIs(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	local := Endpoint{Type: EndpointLocal, Path: t.TempDir()}
	tests := []struct {
		name        string
		givePrefix  string
		wantPrefix  string
		wantProblem string
	}{
		{name: "backslash", givePrefix: `reports\2026/`, wantPrefix: `reports\2026/`},
		{name: "folder without slash", givePrefix: "reports", wantPrefix: "reports/"},
		{name: "spaces and dots in names", givePrefix: " a. /b.c", wantPrefix: " a. /b.c/"},
		{name: "whole bucket", givePrefix: "", wantPrefix: ""},
		{name: "leading slash", givePrefix: "/reports/",
			wantProblem: "dest/" + ProblemPrefixUnsupported},
		{name: "empty element", givePrefix: "a//b/", wantProblem: "dest/" + ProblemPrefixUnsupported},
		{name: "dot element", givePrefix: "a/./b/", wantProblem: "dest/" + ProblemPrefixUnsupported},
		{name: "dot-dot element", givePrefix: "a/../b/",
			wantProblem: "dest/" + ProblemPrefixUnsupported},
		{name: "control character", givePrefix: "a\tb/",
			wantProblem: "dest/" + ProblemPrefixUnsupported},
		{name: "rclone quote", givePrefix: "a‛b/", wantProblem: "dest/" + ProblemPrefixUnsupported},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j, err := m.Create(t.Context(), Input{Name: "n", Mode: rclone.ModeSync, Source: local,
				Dest: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk",
					Prefix: tt.givePrefix}})
			if got := problem(err); got != tt.wantProblem {
				t.Fatalf("Create() = %q, want %q", got, tt.wantProblem)
			}
			if err == nil && j.Dest.Prefix != tt.wantPrefix {
				t.Errorf("Dest.Prefix = %q, want %q", j.Dest.Prefix, tt.wantPrefix)
			}
		})
	}
}

// A local side is checked on disk: the source must be a folder; the
// destination may not exist yet, but no file may stand in its way.
func TestValidateLocalSides(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	bucket := Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"}
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("os.WriteFile(): %v", err)
	}
	local := func(path string) Endpoint { return Endpoint{Type: EndpointLocal, Path: path} }
	tests := []struct {
		name     string
		giveSrc  Endpoint
		giveDest Endpoint
		want     string
	}{
		{"source folder", local(dir), bucket, ""},
		{"source missing", local(filepath.Join(dir, "gone")), bucket,
			"source/" + ProblemSourceNotFound},
		{"source is a file", local(file), bucket, "source/" + ProblemNotDirectory},
		{"destination folder", bucket, local(dir), ""},
		{"destination not there yet", bucket, local(filepath.Join(dir, "new", "deeper")), ""},
		{"destination is a file", bucket, local(file), "dest/" + ProblemNotDirectory},
		{"destination under a file", bucket, local(filepath.Join(file, "sub")),
			"dest/" + ProblemNotDirectory},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			in := Input{Name: "n", Mode: rclone.ModeCopy, Source: tt.giveSrc, Dest: tt.giveDest}
			if got := problem(validateNew(t.Context(), m, in)); got != tt.want {
				t.Errorf("Validate() problem = %q, want %q", got, tt.want)
			}
		})
	}
}

// A local path is taken as picked: a trailing space is part of the name,
// so "A " must not turn into the neighbouring folder "A".
func TestValidateKeepsLocalPathAsIs(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	bucket := Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"}
	dir := t.TempDir()
	spaced := filepath.Join(dir, "A ")
	for _, p := range []string{filepath.Join(dir, "A"), spaced} {
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatalf("os.Mkdir(): %v", err)
		}
	}
	tests := []struct {
		name        string
		givePath    string
		wantPath    string
		wantProblem string
	}{
		{name: "trailing space", givePath: spaced, wantPath: spaced},
		{name: "only spaces", givePath: "   ", wantProblem: "source/" + ProblemNotAbsolute},
		{name: "empty", givePath: "", wantProblem: "source/" + ProblemNotAbsolute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			j, err := m.Create(t.Context(), Input{Name: "n", Mode: rclone.ModeCopy,
				Source: Endpoint{Type: EndpointLocal, Path: tt.givePath}, Dest: bucket})
			if got := problem(err); got != tt.wantProblem {
				t.Fatalf("Create() = %q, want %q", got, tt.wantProblem)
			}
			if err == nil && j.Source.Path != tt.wantPath {
				t.Errorf("Source.Path = %q, want %q", j.Source.Path, tt.wantPath)
			}
		})
	}
}

// job.defaults and validation share the limits: the ends are accepted, one
// past them is refused with the limit in the params.
func TestValidateOptionLimits(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	d := DefaultsOf()
	base := Input{
		Name: "n", Mode: d.Mode, Options: d.Options,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"},
	}
	if err := validateNew(t.Context(), m, base); err != nil {
		t.Fatalf("Validate(defaults) = %v, want nil", err)
	}
	tests := []struct {
		field string
		code  string
		limit Limit
		set   func(o *rclone.Options, v int)
	}{
		{"transfers", ProblemTransfers, d.Limits.Transfers, func(o *rclone.Options, v int) { o.Transfers = v }},
		{"retries", ProblemRetries, d.Limits.Retries, func(o *rclone.Options, v int) { o.Retries = v }},
		{"bwLimitMBps", ProblemBandwidth, d.Limits.BwLimitMBps,
			func(o *rclone.Options, v int) { o.BwLimitMBps = float64(v) }},
		{"maxDelete", ProblemMaxDelete, d.Limits.MaxDelete, func(o *rclone.Options, v int) { o.MaxDelete = v }},
	}
	for _, tt := range tests {
		t.Run(tt.field, func(t *testing.T) {
			for _, v := range []int{tt.limit.Min, tt.limit.Max} {
				in := base
				tt.set(&in.Options, v)
				if err := validateNew(t.Context(), m, in); err != nil {
					t.Errorf("Validate(%s %d) = %v, want nil", tt.field, v, err)
				}
			}
			// Not Min-1: zero transfers means the default.
			for _, v := range []int{-1, tt.limit.Max + 1} {
				in := base
				tt.set(&in.Options, v)
				err := validateNew(t.Context(), m, in)
				var re *rpc.Error
				if !errors.As(err, &re) || re.Data.Field != tt.field || re.Data.Detail != tt.code {
					t.Fatalf("Validate(%s %d) = %v, want %s/%s", tt.field, v, err, tt.field, tt.code)
				}
				want := map[string]any{"min": tt.limit.Min, "max": tt.limit.Max}
				if diff := cmp.Diff(want, re.Data.Params); diff != "" {
					t.Errorf("Validate(%s %d) params mismatch (-want +got):\n%s", tt.field, v, diff)
				}
			}
		})
	}
}

func TestFilterPatternHasItsStarLimit(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	in := Input{Name: "n", Mode: rclone.ModeCopy, Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:    Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk"},
		Filters: rclone.Filters{Include: []string{"a/***"}}}
	e := rpc.AsError(validateNew(t.Context(), m, in))
	if e.Data == nil || e.Data.Detail != ProblemFilterPattern || e.Data.Params["maxStars"] != rclone.MaxGlobStars {
		t.Errorf("Validate(a/***) = %v, want %s with maxStars %d", e, ProblemFilterPattern, rclone.MaxGlobStars)
	}
}

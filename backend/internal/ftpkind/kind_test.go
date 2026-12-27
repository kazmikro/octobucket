package ftpkind

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/source/sourcetest"
)

func normalize(t *testing.T, s map[string]any, secrets map[string]*string) (Settings, []string) {
	t.Helper()
	raw, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	d := source.Draft{Settings: raw, Secrets: secrets}
	err = Kind{}.Normalize(nil, &d, source.SecretRequired)
	var problems []string
	if err != nil {
		var errs []error
		if j, ok := err.(interface{ Unwrap() []error }); ok {
			errs = j.Unwrap()
		} else {
			errs = []error{err}
		}
		for _, e := range errs {
			var re *rpc.Error
			if !errors.As(e, &re) || re.Data == nil {
				t.Fatalf("Normalize() = %v, want coded field problems", err)
			}
			problems = append(problems, re.Data.Field+"/"+re.Data.Detail)
		}
	}
	got, err := DecodeSettings(d.Settings)
	if err != nil {
		t.Fatalf("DecodeSettings(normalized) = %v", err)
	}
	return got, problems
}

func TestNormalize(t *testing.T) {
	tests := []struct {
		name         string
		give         map[string]any
		want         Settings
		wantProblems []string
	}{
		{
			name: "defaults",
			give: map[string]any{"host": " ftp.example.com "},
			want: Settings{Host: "ftp.example.com", Port: 21, User: "anonymous", TLS: TLSExplicit},
		},
		{
			name: "implicit takes port 990",
			give: map[string]any{"host": "h", "tls": "implicit", "user": "u", "root": "data/x/"},
			want: Settings{Host: "h", Port: 990, User: "u", TLS: TLSImplicit, Root: "/data/x"},
		},
		{
			name: "plain drops TLS options",
			give: map[string]any{"host": "10.0.0.1", "port": 2121, "tls": "none",
				"insecureTls": true, "caCert": "x"},
			want: Settings{Host: "10.0.0.1", Port: 2121, User: "anonymous", TLS: TLSNone},
		},
		{
			name: "ipv6 in brackets",
			give: map[string]any{"host": "[::1]", "root": "/"},
			want: Settings{Host: "::1", Port: 21, User: "anonymous", TLS: TLSExplicit, Root: "/"},
		},
		{
			name:         "problems",
			give:         map[string]any{"host": "ftp://h/x", "port": 70000, "tls": "ssl", "caCert": "junk"},
			wantProblems: []string{"caCert/caCertInvalid", "host/hostInvalid", "port/portInvalid", "tls/tlsModeUnknown"},
		},
		{
			name:         "host required",
			give:         map[string]any{},
			wantProblems: []string{"host/hostRequired"},
		},
		{
			name:         "host with port",
			give:         map[string]any{"host": "h:21"},
			wantProblems: []string{"host/hostInvalid"},
		},
		{
			name: "a root spelled with dots and slashes",
			give: map[string]any{"host": "h", "user": "u", "root": `data\x//./y/`},
			want: Settings{Host: "h", Port: 21, User: "u", TLS: TLSExplicit, Root: "/data/x/y"},
		},
		{
			name:         "a root through a parent folder",
			give:         map[string]any{"host": "h", "root": "/data/other/../src/archive"},
			wantProblems: []string{"root/rootParentFolder"},
		},
		{
			name:         "a root above the top",
			give:         map[string]any{"host": "h", "root": `..\data`},
			wantProblems: []string{"root/rootParentFolder"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, problems := normalize(t, tt.give, nil)
			slices.Sort(problems)
			if !slices.Equal(problems, tt.wantProblems) {
				t.Errorf("problems = %q, want %q", problems, tt.wantProblems)
			}
			if tt.wantProblems == nil && got != tt.want {
				t.Errorf("settings = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNormalizeKeepsStoredPassword(t *testing.T) {
	empty := ""
	secrets := map[string]*string{SecretPassword: &empty}
	normalize(t, map[string]any{"host": "h"}, secrets)
	if _, ok := secrets[SecretPassword]; ok {
		t.Errorf("an empty password stays in the draft, want it dropped to keep the stored one")
	}
}

func TestNormalizeRejectsUnknownSettings(t *testing.T) {
	d := source.Draft{Settings: json.RawMessage(`{"host":"h","bucket":"x"}`)}
	err := Kind{}.Normalize(nil, &d, source.SecretRequired)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data == nil || re.Data.Kind != rpc.KindInvalidParams {
		t.Errorf("Normalize(unknown field) = %v, want invalidParams", err)
	}
}

func TestSummaryAndStorageKey(t *testing.T) {
	raw := json.RawMessage(`{"host":"FTP.Example.com","port":21,"user":"bob","tls":"explicit","root":"/pub"}`)
	if got, want := (Kind{}).Summary(nil, raw), "bob@FTP.Example.com:21/pub"; got != want {
		t.Errorf("Summary = %q, want %q", got, want)
	}
	other := json.RawMessage(`{"host":"ftp.example.com","port":21,"user":"alice","tls":"none","root":"/pub"}`)
	if a, b := (Kind{}).StorageKey(nil, raw), (Kind{}).StorageKey(nil, other); a != b {
		t.Errorf("StorageKey differs by user and encryption: %q, %q", a, b)
	}
}

// The root is where a connection is in the storage of the server, not part
// of the storage; the login folder, unknown here, is named by its user.
func TestStorageKeyAndRoot(t *testing.T) {
	settings := func(port int, user, root string) json.RawMessage {
		raw, _ := json.Marshal(Settings{Host: "ftp.example.com", Port: port, User: user,
			TLS: TLSExplicit, Root: root})
		return raw
	}
	tests := []struct {
		name      string
		give      json.RawMessage
		wantKey   string
		wantLogin string
		wantRoot  string
	}{
		{"nested root", settings(21, "bob", "/data/archive"), "ftp://ftp.example.com:21", "", "data/archive"},
		{"parent root", settings(21, "bob", "/data"), "ftp://ftp.example.com:21", "", "data"},
		{"server root", settings(21, "bob", "/"), "ftp://ftp.example.com:21", "", ""},
		{"other port", settings(2121, "bob", "/data"), "ftp://ftp.example.com:2121", "", "data"},
		{"login folder", settings(21, "bob", ""), "ftp://ftp.example.com:21", "~bob", ""},
		{"another user's login folder", settings(21, "alice", ""), "ftp://ftp.example.com:21", "~alice", ""},
		{"a root saved with a parent folder", settings(21, "bob", "/data/other/../src/archive"),
			"ftp://ftp.example.com:21", "", "data/src/archive"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := (Kind{}).StorageKey(nil, tt.give); got != tt.wantKey {
				t.Errorf("StorageKey(%s) = %q, want %q", tt.give, got, tt.wantKey)
			}
			if got := (Kind{}).LoginRoot(nil, tt.give); got != tt.wantLogin {
				t.Errorf("LoginRoot(%s) = %q, want %q", tt.give, got, tt.wantLogin)
			}
			if got := (Kind{}).StorageRoot(nil, tt.give); got != tt.wantRoot {
				t.Errorf("StorageRoot(%s) = %q, want %q", tt.give, got, tt.wantRoot)
			}
		})
	}
}

func TestRoots(t *testing.T) {
	sourcetest.RunRoots(t, Kind{}, nil, func(root string) source.Draft {
		raw, _ := json.Marshal(Settings{Host: "h", Port: 21, User: "u", TLS: TLSNone, Root: root})
		return source.Draft{Settings: raw}
	})
}

func TestNormalizePrefix(t *testing.T) {
	tests := []struct {
		give    string
		want    string
		wantErr error
	}{
		{give: "", want: ""},
		{give: "/a//b/./c/", want: "a/b/c"},
		{give: `a\b/`, want: `a\b`},
		{give: `a\..\b`, wantErr: source.ErrPathOutside},
		{give: "a/../../b", wantErr: source.ErrPathOutside},
	}
	for _, tt := range tests {
		got, err := (Kind{}).NormalizePrefix(tt.give)
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("NormalizePrefix(%q) = %q, %v, want %q, %v", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
	if got := (Kind{}).TypedPrefix(`a\b`); got != "a/b" {
		t.Errorf(`TypedPrefix(a\b) = %q, want a/b`, got)
	}
}

// The profile of an FTP server, as the registry gives it: the features it
// leaves out of its matrix do not apply.
func TestMatrix(t *testing.T) {
	reg, err := source.NewRegistry([]source.Kind{Kind{}}, NewServer("x", source.Info{}))
	if err != nil {
		t.Fatalf("NewRegistry(ftp server) = %v", err)
	}
	m, _ := reg.Matrix("x")
	status := make(map[source.FeatureID]source.Status, len(m))
	for _, f := range m {
		status[f.ID] = f.Status
	}
	for id, want := range map[source.FeatureID]source.Status{
		source.FeatureBrowse: source.StatusSupported, source.FeatureSync: source.StatusSupported,
		source.FeatureTransfers: source.StatusSupported, source.FeatureServerCopy: source.StatusPartial,
		source.FeatureBuckets: source.StatusUnsupported, source.FeatureSSEC: source.StatusUnsupported,
	} {
		if status[id] != want {
			t.Errorf("Matrix %s = %s, want %s", id, status[id], want)
		}
	}
}

// The bounds of a port travel with its problem: a client shows them from
// the params instead of knowing them.
func TestPortProblemHasItsBounds(t *testing.T) {
	raw, err := json.Marshal(map[string]any{"host": "h", "port": 70000})
	if err != nil {
		t.Fatal(err)
	}
	d := source.Draft{Settings: raw}
	var re *rpc.Error
	if err := (Kind{}).Normalize(nil, &d, source.SecretRequired); !errors.As(err, &re) {
		t.Fatalf("Normalize(port 70000) = %v, want portInvalid", err)
	}
	if re.Data.Detail != source.ProblemPortInvalid || re.Data.Params["min"] != 1 || re.Data.Params["max"] != 65535 {
		t.Errorf("Normalize(port 70000) = %+v, want portInvalid with min 1, max 65535", re.Data)
	}
}

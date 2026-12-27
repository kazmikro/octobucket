//go:build integration

package itest

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// The TestKinds_ tests use a connection of a kind other than S3 (testdir,
// offered with -debug-api only): it is created and tested through the kind,
// its profile says that nothing of S3 applies, and the methods it cannot
// serve refuse it with a code.

const testdirToken = "dir-token-0001"

// createTestdirConnection creates a testdir connection with root as its
// folder.
func createTestdirConnection(t *testing.T, b *Backend, root string) Connection {
	t.Helper()
	b.TrackSecret(testdirToken)
	draft := map[string]any{
		"name": "dir", "provider": "testdir",
		"settings": map[string]any{"root": root},
		"secrets":  map[string]any{"token": testdirToken},
	}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft, &c); err != nil {
		t.Fatalf("connection.create(testdir): %v", err)
	}
	return c
}

func TestKinds_ProviderListShowsTheForm(t *testing.T) {
	b := StartBackend(t)
	type field struct {
		ID     string `json:"id"`
		Type   string `json:"type"`
		Secret bool   `json:"secret"`
	}
	type descriptor struct {
		ID   string  `json:"id"`
		Kind string  `json:"kind"`
		Form []field `json:"form"`
	}
	var providers struct {
		Items []descriptor `json:"items"`
	}
	if err := b.Call(Ctx(t), "provider.list", nil, &providers); err != nil {
		t.Fatalf("provider.list: %v", err)
	}
	i := slices.IndexFunc(providers.Items, func(d descriptor) bool { return d.ID == "testdir" })
	if i < 0 {
		t.Fatalf("provider.list() = %+v, want testdir among them", providers.Items)
	}
	want := descriptor{
		ID: "testdir", Kind: "testdir",
		Form: []field{{"root", "path", false}, {"token", "password", true}},
	}
	if diff := cmp.Diff(want, providers.Items[i]); diff != "" {
		t.Errorf("provider.list() testdir mismatch (-want +got):\n%s", diff)
	}
}

func TestKinds_ConnectionLifecycle(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	draft := map[string]any{"name": "dir", "provider": "testdir",
		"settings": map[string]any{"root": "relative"}}
	expectDetail(t, "connection.create(relative root)", b.Call(Ctx(t), "connection.create", draft, nil),
		rpc.KindValidation, "rootNotAbsolute")

	c := createTestdirConnection(t, b, root)
	if c.Kind != "testdir" || c.Summary != root || !c.HasSecret("token") {
		t.Errorf("connection.create(testdir) = %+v, want kind testdir, summary %s and the token stored",
			c, root)
	}
	var stored map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &stored); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if stored[c.ID+"/token"] != testdirToken {
		t.Errorf("keyring = %v, want %s/token = %s", stored, c.ID, testdirToken)
	}

	var tested struct {
		BucketCount *int `json:"bucketCount"`
		Profile     struct {
			Kind string `json:"kind"`
		} `json:"profile"`
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, &tested); err != nil {
		t.Fatalf("connection.test(%s): %v", c.ID, err)
	}
	if tested.BucketCount != nil || tested.Profile.Kind != "testdir" {
		t.Errorf("connection.test(%s) = %+v, want no bucket count and profile kind testdir", c.ID, tested)
	}
	gone := map[string]any{"draft": map[string]any{"name": "x", "provider": "testdir",
		"settings": map[string]any{"root": root + "/none"}}}
	expectDetail(t, "connection.test(missing root)", b.Call(Ctx(t), "connection.test", gone, nil),
		rpc.KindNotFound, "rootNotFound")

	if err := b.Call(Ctx(t), "connection.delete", map[string]any{"id": c.ID}, nil); err != nil {
		t.Fatalf("connection.delete(%s): %v", c.ID, err)
	}
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if _, ok := dump[c.ID+"/token"]; ok {
		t.Errorf("keyring after connection.delete = %v, want no %s/token", dump, c.ID)
	}
}

func TestKinds_ProfileHasNoS3Features(t *testing.T) {
	b := StartBackend(t)
	c := createTestdirConnection(t, b, t.TempDir())
	var p struct {
		Kind     string `json:"kind"`
		Features []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Reason string `json:"reason"`
		} `json:"features"`
	}
	if err := b.Call(Ctx(t), "connection.profile", map[string]any{"connectionId": c.ID}, &p); err != nil {
		t.Fatalf("connection.profile(%s): %v", c.ID, err)
	}
	if p.Kind != "testdir" || len(p.Features) == 0 {
		t.Fatalf("connection.profile(%s) = %+v, want kind testdir with features", c.ID, p)
	}
	for _, f := range p.Features {
		if f.Status != "unsupported" || f.Reason == "" {
			t.Errorf("connection.profile(%s) feature = %+v, want unsupported with a reason", c.ID, f)
		}
	}
}

func TestKinds_S3MethodsRefused(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	c := createTestdirConnection(t, b, root)
	tests := []struct {
		method string
		params map[string]any
	}{
		{"bucket.list", map[string]any{"connectionId": c.ID}},
		{"bucket.create", map[string]any{"connectionId": c.ID, "name": "b"}},
		{"object.list", map[string]any{"connectionId": c.ID, "bucket": "b"}},
		{"connection.profile", map[string]any{"connectionId": c.ID, "bucket": "b"}},
	}
	for _, tt := range tests {
		t.Run(tt.method, func(t *testing.T) {
			err := b.Call(Ctx(t), tt.method, tt.params, nil)
			expectDetail(t, tt.method, err, rpc.KindNotImplemented, "featureUnsupported")
			expectFeature(t, tt.method, err, "buckets")
		})
	}

	var got problem
	err := b.Call(Ctx(t), "job.validate", map[string]any{
		"name": "x", "mode": "sync", "source": local(root), "dest": bucketEP(c.ID, "b", ""),
	}, &got)
	if err != nil {
		t.Fatalf("job.validate(sync to testdir): %v", err)
	}
	if got.Reason != "jobSyncUnsupported" {
		t.Errorf("job.validate(sync to testdir) reason = %q, want %q", got.Reason, "jobSyncUnsupported")
	}
}

// refusal is the answer of a method a connection of a kind cannot serve:
// an error (kind, detail and, where the kind alone says little, the
// message), or for a check its result.
type refusal struct {
	name        string
	method      string
	params      map[string]any
	wantKind    string
	wantDetail  string
	wantMessage string
	// wantFeature is params.feature of a featureUnsupported error.
	wantFeature string
	wantResult  string
}

func kindNotS3(name string) string {
	return fmt.Sprintf("connection %q is not to S3 storage: S3 methods do not apply", name)
}

func featureUnsupported(name, feature string) string {
	return fmt.Sprintf("connection %q does not support %s", name, feature)
}

// expectFeature checks params.feature of a featureUnsupported error.
func expectFeature(t *testing.T, call string, err error, want string) {
	t.Helper()
	var re *rpc.Error
	var got any
	if errors.As(err, &re) && re.Data != nil {
		got = re.Data.Params["feature"]
	}
	if got != want {
		t.Errorf("%s: params.feature %v, want %q (%v)", call, got, want, err)
	}
}

// s3OnlyRefusals are the methods of buckets and versions, which a
// connection without buckets lacks the feature of (featureUnsupported), and
// the administration methods of the S3 kind, which refuse a connection of
// another kind with kindNotS3: whatever its addressing, even where the
// method makes no request (checkName, checkLifecycleRule, checkPolicy,
// checkObjectLockDefault, policyTemplates).
func s3OnlyRefusals(conn, connName string) []refusal {
	b := func(extra map[string]any) map[string]any {
		p := map[string]any{"connectionId": conn, "bucket": "b"}
		maps.Copy(p, extra)
		return p
	}
	version := map[string]any{"key": "k", "versionId": "v"}
	rule := map[string]any{"id": "r", "enabled": true, "prefix": "", "expirationDays": 1}
	const (
		buckets    = "buckets"
		versioning = "versioning"
	)
	methods := []struct {
		method string
		params map[string]any
		// feature is the one the core finds missing; "" for a method of S3.
		feature string
	}{
		{"bucket.list", map[string]any{"connectionId": conn}, buckets},
		{"bucket.create", map[string]any{"connectionId": conn, "name": "b"}, buckets},
		{"bucket.delete", map[string]any{"connectionId": conn, "name": "b"}, buckets},
		{"bucket.info", b(nil), ""},
		{"bucket.setVersioning", b(map[string]any{"status": "Enabled"}), ""},
		{"bucket.checkName", map[string]any{"connectionId": conn, "name": "b"}, buckets},
		{"connection.profile", b(nil), buckets},
		{"object.listVersions", b(map[string]any{"prefix": ""}), versioning},
		{"object.listDeleted", b(map[string]any{"prefix": ""}), versioning},
		{"object.restore", b(map[string]any{"keys": []string{"k"}}), versioning},
		{"object.deleteVersion", b(version), versioning},
		{"object.promoteVersion", b(version), versioning},
		{"bucket.getLifecycle", b(nil), ""},
		{"bucket.putLifecycle", b(map[string]any{"rules": []any{rule}}), ""},
		{"bucket.deleteLifecycle", b(nil), ""},
		{"bucket.checkLifecycleRule", b(map[string]any{"rule": rule}), ""},
		{"bucket.scheduleEmpty", b(nil), ""},
		{"bucket.cancelEmpty", b(nil), ""},
		{"bucket.emptyState", b(nil), ""},
		{"bucket.getObjectLock", b(nil), ""},
		{"bucket.checkObjectLockDefault", b(map[string]any{"mode": "GOVERNANCE", "days": 1}), ""},
		{"bucket.setObjectLockDefault", b(map[string]any{"mode": "GOVERNANCE", "days": 1}), ""},
		{"object.getRetention", b(version), ""},
		{"object.checkRetention", b(map[string]any{"key": "k", "versionId": "v", "mode": "GOVERNANCE",
			"days": 1}), ""},
		{"object.putRetention", b(map[string]any{"key": "k", "versionId": "v", "mode": "GOVERNANCE",
			"retainUntil": "2030-01-01T00:00:00Z"}), ""},
		{"object.setLegalHold", b(map[string]any{"key": "k", "versionId": "v", "on": true}), ""},
		{"object.deleteVersionBypass", b(version), ""},
		{"bucket.getPolicy", b(nil), ""},
		{"bucket.putPolicy", b(map[string]any{"policy": validPolicy}), ""},
		{"bucket.deletePolicy", b(nil), ""},
		{"bucket.checkPolicy", b(map[string]any{"policy": validPolicy}), ""},
		{"bucket.policyTemplates", b(nil), ""},
		{"bucket.listUploads", b(nil), ""},
		{"bucket.planAbortUploads", b(map[string]any{"olderThanDays": 1}), ""},
		{"bucket.abortUploads", b(map[string]any{"olderThanDays": 1}), ""},
	}
	out := make([]refusal, 0, len(methods))
	for _, m := range methods {
		r := refusal{method: m.method, params: m.params,
			wantKind: rpc.KindNotImplemented, wantDetail: "kindNotS3", wantMessage: kindNotS3(connName)}
		if m.feature != "" {
			r.wantDetail, r.wantMessage = "featureUnsupported", featureUnsupported(connName, m.feature)
			r.wantFeature = m.feature
		}
		out = append(out, r)
	}
	return out
}

const validPolicy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":"*",` +
	`"Action":"s3:GetObject","Resource":"arn:aws:s3:::b/*"}]}`

func expectRefusals(t *testing.T, b *Backend, tests []refusal) {
	t.Helper()
	for _, tt := range tests {
		name := tt.name
		if name == "" {
			name = tt.method
		}
		t.Run(name, func(t *testing.T) {
			if tt.wantResult != "" {
				var got json.RawMessage
				if err := b.Call(Ctx(t), tt.method, tt.params, &got); err != nil {
					t.Fatalf("%s: %v", tt.method, err)
				}
				if string(got) != tt.wantResult {
					t.Errorf("%s = %s, want %s", tt.method, got, tt.wantResult)
				}
				return
			}
			err := b.Call(Ctx(t), tt.method, tt.params, nil)
			expectDetail(t, tt.method, err, tt.wantKind, tt.wantDetail)
			var re *rpc.Error
			if errors.As(err, &re) && tt.wantMessage != "" && re.Message != tt.wantMessage {
				t.Errorf("%s: message %q, want %q", tt.method, re.Message, tt.wantMessage)
			}
			if tt.wantFeature != "" {
				expectFeature(t, tt.method, err, tt.wantFeature)
			}
		})
	}
}

// browserRefusals are the browser, transfer and copy methods called the
// wrong way for a kind without buckets.
func browserRefusals(conn, folder string, withBucket refusal) []refusal {
	ref := func(extra map[string]any) map[string]any {
		p := map[string]any{"connectionId": conn, "bucket": "b"}
		maps.Copy(p, extra)
		return p
	}
	refused := func(method string, params map[string]any) refusal {
		r := withBucket
		r.method, r.params = method, params
		return r
	}
	return []refusal{
		refused("object.list", ref(map[string]any{"prefix": ""})),
		refused("object.head", ref(map[string]any{"key": "k"})),
		refused("object.count", ref(map[string]any{"prefix": ""})),
		refused("object.delete", ref(map[string]any{"keys": []string{"k"}})),
		refused("object.createFolder", ref(map[string]any{"prefix": "", "name": "n"})),
		{name: "transfer.upload with a key", method: "transfer.upload",
			params:   map[string]any{"connectionId": conn, "localPath": "/etc/hostname", "keyId": "k1"},
			wantKind: rpc.KindInvalidParams},
		{name: "transfer.download with a key", method: "transfer.download",
			params:   map[string]any{"connectionId": conn, "key": "k", "folder": folder, "keyId": "k1"},
			wantKind: rpc.KindInvalidParams},
	}
}

var copyRefusalParams = map[string]any{"prefix": "", "keys": []string{"k"}, "destBucket": "b",
	"destPrefix": "d/", "mode": "copy"}

// What the methods answer today for a testdir connection: its matrix offers
// nothing (addressing none), so the browser methods given a bucket find it
// without buckets.
func TestKinds_RefusalsOnTestdir(t *testing.T) {
	b := StartBackend(t)
	c := createTestdirConnection(t, b, t.TempDir())
	copyParams := map[string]any{"connectionId": c.ID, "bucket": "b"}
	maps.Copy(copyParams, copyRefusalParams)
	tests := s3OnlyRefusals(c.ID, c.Name)
	tests = append(tests, browserRefusals(c.ID, t.TempDir(), refusal{
		wantKind: rpc.KindNotImplemented, wantDetail: "featureUnsupported",
		wantMessage: featureUnsupported(c.Name, "buckets"), wantFeature: "buckets",
	})...)
	tests[len(tests)-2].wantMessage = "bucket is required"
	tests[len(tests)-1].wantMessage = "bucket is required"
	tests = append(tests,
		refusal{name: "object.list without a bucket", method: "object.list",
			params:   map[string]any{"connectionId": c.ID, "prefix": ""},
			wantKind: rpc.KindInvalidParams, wantMessage: "bucket is required"},
		refusal{method: "copy.check", params: copyParams,
			wantResult: `{"field":"connectionId","reason":"copyUnsupported"}`},
		refusal{method: "copy.start", params: copyParams,
			wantKind: rpc.KindValidation, wantDetail: "copyUnsupported"},
	)
	expectRefusals(t, b, tests)
}

// What the methods answer today for an FTP connection (addressing paths):
// the methods of buckets, versions and S3 refuse it as testdir, the browser
// refuses a bucket and transfers refuse a key.
func TestKinds_RefusalsOnFTP(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	expectPathRefusals(t, b, b.CreateFTPConnection(t, e, e.A, "none"))
}

// An SFTP connection is refused as an FTP one: what tells them apart is in
// the kind, not in the methods of the core.
func TestKinds_RefusalsOnSFTP(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	expectPathRefusals(t, b, b.CreateSFTPConnection(t, e, e.A))
}

// expectPathRefusals checks the refusals of a connection addressed by paths.
func expectPathRefusals(t *testing.T, b *Backend, c string) {
	t.Helper()
	var saved Connection
	if err := b.Call(Ctx(t), "connection.get", map[string]any{"id": c}, &saved); err != nil {
		t.Fatalf("connection.get(%s): %v", c, err)
	}
	copyParams := map[string]any{"connectionId": c, "bucket": "b"}
	maps.Copy(copyParams, copyRefusalParams)
	noBuckets := "the connection has no buckets"
	tests := s3OnlyRefusals(c, saved.Name)
	tests = append(tests, browserRefusals(c, t.TempDir(), refusal{
		wantKind: rpc.KindInvalidParams, wantMessage: noBuckets,
	})...)
	tests[len(tests)-2].wantMessage = "the connection has no encryption keys"
	tests[len(tests)-1].wantMessage = "the connection has no encryption keys"
	tests = append(tests,
		refusal{name: "bucket.putPolicy malformed", method: "bucket.putPolicy",
			params:   map[string]any{"connectionId": c, "bucket": "b", "policy": "{"},
			wantKind: rpc.KindValidation, wantDetail: "policyNotObject"},
		refusal{method: "copy.check", params: copyParams,
			wantKind: rpc.KindInvalidParams, wantMessage: noBuckets},
		refusal{method: "copy.start", params: copyParams,
			wantKind: rpc.KindInvalidParams, wantMessage: noBuckets},
	)
	expectRefusals(t, b, tests)
}

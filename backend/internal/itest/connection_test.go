//go:build integration

package itest

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"octobucket/backend/internal/rpc"
)

func TestConnection_SecretOnlyInKeyring(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", e.ConnInput("local", e.Root), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(b.ConfigDir, "connections.json"))
	if err != nil {
		t.Fatalf("ReadFile(connections.json): %v", err)
	}
	if strings.Contains(string(cfg), e.Root.Secret) {
		t.Error("connections.json contains the secret key, want it only in the keyring")
	}
	if !strings.Contains(string(cfg), e.Root.Key) {
		t.Error("connections.json has no access key id, want it there")
	}
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if dump[c.ID+"/secretAccessKey"] != e.Root.Secret {
		t.Errorf("keyring = %v, want %s/secretAccessKey = the secret key", dump, c.ID)
	}
	var raw json.RawMessage
	if err := b.Call(Ctx(t), "connection.get", map[string]string{"id": c.ID}, &raw); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	if bytes.Contains(raw, []byte(e.Root.Secret)) {
		t.Error("connection.get() returned the secret key")
	}
	var got Connection
	_ = json.Unmarshal(raw, &got)
	if !got.HasSecret("secretAccessKey") || len(got.SecretsMissing) != 0 || got.Name != "local" ||
		got.Kind != "s3" || got.Settings["pathStyle"] != true || got.Summary == "" {
		t.Errorf("connection.get() = %s, want s3 connection local with path style, "+
			"a summary and the secret key stored", raw)
	}
	var lst struct {
		Items         []Connection `json:"items"`
		LegacyIgnored bool         `json:"legacyIgnored"`
	}
	if err := b.Call(Ctx(t), "connection.list", nil, &lst); err != nil {
		t.Fatalf("connection.list: %v", err)
	}
	if len(lst.Items) != 1 || lst.LegacyIgnored {
		t.Errorf("connection.list() = %+v, want one connection and legacyIgnored false", lst)
	}
}

// Connections of version 1 are set aside, and the list says so until a
// connection is added.
func TestConnection_LegacyIgnored(t *testing.T) {
	e := LoadEnv(t)
	dir := t.TempDir()
	v1 := `{"version":1,"connections":[{"id":"old","name":"old","provider":"minio",` +
		`"endpoint":"http://127.0.0.1:1","region":"us-east-1","accessKeyId":"AK"}]}`
	if err := os.WriteFile(filepath.Join(dir, "connections.json"), []byte(v1), 0o600); err != nil {
		t.Fatalf("WriteFile(connections.json): %v", err)
	}
	b := StartBackendIn(t, dir)
	var lst struct {
		Items         []Connection `json:"items"`
		LegacyIgnored bool         `json:"legacyIgnored"`
	}
	if err := b.Call(Ctx(t), "connection.list", nil, &lst); err != nil {
		t.Fatalf("connection.list: %v", err)
	}
	if len(lst.Items) != 0 || !lst.LegacyIgnored {
		t.Fatalf("connection.list() = %+v, want no connections and legacyIgnored true", lst)
	}
	if _, err := os.Stat(filepath.Join(dir, "connections.v1.json")); err != nil {
		t.Fatalf("Stat(connections.v1.json): %v", err)
	}
	b.CreateConnection(t, e, e.Root)
	lst.LegacyIgnored = false
	if err := b.Call(Ctx(t), "connection.list", nil, &lst); err != nil {
		t.Fatalf("connection.list after connection.create: %v", err)
	}
	if lst.LegacyIgnored {
		t.Fatalf("connection.list() after connection.create = %+v, want legacyIgnored false", lst)
	}
}

func TestConnection_UpdateAndDeleteManageKeyring(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	id := b.CreateConnection(t, e, e.Users["readonly"])

	// switch the same connection to admin credentials: new secret replaces the old one
	in := e.ConnInput("renamed", e.Users["admin"])
	in["id"] = id
	var c Connection
	if err := b.Call(Ctx(t), "connection.update", in, &c); err != nil {
		t.Fatalf("connection.update: %v", err)
	}
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if dump[id+"/secretAccessKey"] != e.Users["admin"].Secret || c.Name != "renamed" {
		t.Fatalf("connection.update() = %+v, keyring %v, want name renamed and the admin secret key",
			c, dump)
	}
	// update without secret keeps it
	in = e.ConnInput("renamed2", e.Users["admin"])
	delete(in, "secrets")
	in["id"] = id
	if err := b.Call(Ctx(t), "connection.update", in, nil); err != nil {
		t.Fatalf("connection.update: %v", err)
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("connection.test after connection.update without secrets: %v", err)
	}
	if err := b.Call(Ctx(t), "connection.delete", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("connection.delete: %v", err)
	}
	dump = nil
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if len(dump) != 0 {
		t.Fatalf("keyring after connection.delete = %v, want empty", dump)
	}
	expectKind(t, "connection.get", b.Call(Ctx(t), "connection.get", map[string]string{"id": id}, nil), rpc.KindNotFound)
}

func TestConnection_Validation(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	in := e.ConnInput("x", e.Root)
	Settings(in)["endpoint"] = "not a url"
	err := b.Call(Ctx(t), "connection.create", in, nil)
	expectKind(t, "connection.create", err, rpc.KindValidation)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Data == nil || re.Data.Field != "endpoint" ||
		re.Data.Detail != "endpointNotHttp" {
		t.Fatalf("connection.create() = %v, want field endpoint and detail endpointNotHttp", err)
	}
	in = e.ConnInput("x", e.Root)
	in["bogus"] = 1
	expectKind(t, "connection.create", b.Call(Ctx(t), "connection.create", in, nil), rpc.KindInvalidParams)
	in = e.ConnInput("x", e.Root)
	Settings(in)["bogus"] = 1
	expectKind(t, "connection.create", b.Call(Ctx(t), "connection.create", in, nil), rpc.KindInvalidParams)
	in = e.ConnInput("x", e.Root)
	Secrets(in)["password"] = "x"
	expectKind(t, "connection.create", b.Call(Ctx(t), "connection.create", in, nil), rpc.KindInvalidParams)

	// provider.resolve: all problems at once, nothing saved.
	var res struct {
		Settings    map[string]any `json:"settings"`
		FieldErrors []struct {
			Field  string `json:"field"`
			Reason string `json:"reason"`
		} `json:"fieldErrors"`
	}
	draft := map[string]any{"provider": "minio", "settings": map[string]any{"endpoint": "ftp://x"}}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft}, &res); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if len(res.FieldErrors) != 4 || res.FieldErrors[1].Field != "endpoint" ||
		res.FieldErrors[1].Reason != "endpointNotHttp" || res.Settings["region"] != "us-east-1" {
		t.Fatalf("provider.resolve() = %+v, want 4 field errors, the second endpoint/endpointNotHttp, "+
			"and region us-east-1", res)
	}
}

func TestConnection_TestErrors(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	draft := func(u User, mutate func(map[string]any)) map[string]any {
		d := e.ConnInput("draft", u)
		if mutate != nil {
			mutate(d)
		}
		return map[string]any{"draft": d}
	}

	var ok testResult
	if err := b.Call(Ctx(t), "connection.test", draft(e.Root, nil), &ok); err != nil {
		t.Fatalf("connection.test: %v", err)
	}
	if ok.BucketCount < 3 {
		t.Fatalf("connection.test() = %+v, want at least the 3 seed buckets", ok)
	}
	// The test also returns the profile, checked against the first bucket.
	for _, id := range []string{"versioning", "objectLock"} {
		if f := ok.Profile.feature(id); f.Source != "probe" || f.Status != "supported" {
			t.Fatalf("connection.test() profile = %+v, want %s probed and supported", ok.Profile, id)
		}
	}

	wrongSecret := User{Key: e.Root.Key, Secret: "wrong-secret"}
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", draft(wrongSecret, nil), nil), rpc.KindAuth)
	unknownUser := User{Key: "nosuchuser", Secret: "whatever-secret"}
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", draft(unknownUser, nil), nil), rpc.KindAuth)
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", draft(e.Users["noaccess"], nil), nil), rpc.KindAccessDenied)

	start := time.Now()
	closedPort := draft(e.Root, func(d map[string]any) { Settings(d)["endpoint"] = "http://127.0.0.1:1" })
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", closedPort, nil), rpc.KindNetwork)
	if time.Since(start) > 5*time.Second {
		t.Errorf("connection.test(closed port) took %v, want under 5s (no long retries)",
			time.Since(start))
	}
	noHost := draft(e.Root, func(d map[string]any) {
		Settings(d)["endpoint"] = "http://no-such-host.invalid"
	})
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", noHost, nil), rpc.KindNetwork)

	id := b.CreateConnection(t, e, e.Root)
	if err := b.Call(Ctx(t), "connection.test", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("connection.test(%s): %v", id, err)
	}
	// edited draft of a saved connection reuses the stored secret
	d := e.ConnInput("edited", e.Root)
	delete(d, "secrets")
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": id, "draft": d}, nil); err != nil {
		t.Fatalf("connection.test(draft with the stored secret): %v", err)
	}
}

func TestConnection_TLS(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	ca := e.CAPEM(t)
	tlsDraft := func(extra map[string]any) map[string]any {
		d := e.ConnInput("tls", e.Root)
		Settings(d)["endpoint"] = e.TLSEndpoint
		for k, v := range extra {
			Settings(d)[k] = v
		}
		return map[string]any{"draft": d}
	}
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", tlsDraft(nil), nil), rpc.KindTLS)

	var r testResult
	if err := b.Call(Ctx(t), "connection.test", tlsDraft(map[string]any{"caCert": ca}), &r); err != nil {
		t.Fatalf("connection.test(with CA): %v", err)
	}
	if len(r.Warnings) != 0 {
		t.Errorf("connection.test(with CA) warnings = %v, want none", r.Warnings)
	}
	r = testResult{}
	if err := b.Call(Ctx(t), "connection.test", tlsDraft(map[string]any{"insecureTls": true}), &r); err != nil {
		t.Fatalf("connection.test(insecureTls): %v", err)
	}
	// The stand takes customer keys: they would go to the unverified server too.
	if want := []string{"insecureTls", "insecureTlsCustomerKeys"}; !slices.Equal(r.Warnings, want) {
		t.Errorf("connection.test(insecureTls) warnings = %v, want %v", r.Warnings, want)
	}
	// The stand over plain http on loopback: warned, saved without acknowledging.
	r = testResult{}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": e.ConnInput("plain", e.Root)}, &r); err != nil {
		t.Fatalf("connection.test(plain http): %v", err)
	}
	if !slices.Contains(r.Warnings, "plainHttp") {
		t.Errorf("connection.test(plain http) warnings = %v, want plainHttp", r.Warnings)
	}
	// HTTPS client against the plain HTTP port
	d := e.ConnInput("mismatch", e.Root)
	Settings(d)["endpoint"] = strings.Replace(e.Endpoint, "http://", "https://", 1)
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", map[string]any{"draft": d}, nil), rpc.KindTLS)
}

func TestConnection_SessionToken(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	admin := e.Users["admin"]
	stsClient := sts.New(sts.Options{
		Region:       e.Region,
		Credentials:  credentials.NewStaticCredentialsProvider(admin.Key, admin.Secret, ""),
		BaseEndpoint: aws.String(e.Endpoint),
	})
	out, err := stsClient.AssumeRole(Ctx(t), &sts.AssumeRoleInput{
		RoleArn:         aws.String("arn:aws:iam:::role/itest"),
		RoleSessionName: aws.String("itest"),
		DurationSeconds: aws.Int32(900),
	})
	if err != nil {
		t.Fatalf("AssumeRole: %v", err)
	}
	cr := out.Credentials
	b.TrackSecret(aws.ToString(cr.SecretAccessKey))
	b.TrackSecret(aws.ToString(cr.SessionToken))

	in := e.ConnInput("sts", User{
		Key:    aws.ToString(cr.AccessKeyId),
		Secret: aws.ToString(cr.SecretAccessKey),
	})
	Secrets(in)["sessionToken"] = aws.ToString(cr.SessionToken)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	if !c.HasSecret("sessionToken") {
		t.Fatalf("connection.create() = %+v, want sessionToken among secrets", c)
	}
	cfg, _ := os.ReadFile(filepath.Join(b.ConfigDir, "connections.json"))
	if strings.Contains(string(cfg), aws.ToString(cr.SessionToken)) {
		t.Fatal("connections.json contains the session token, want it only in the keyring")
	}
	var bl bucketList
	err = b.Call(Ctx(t), "bucket.list", map[string]string{"connectionId": c.ID}, &bl)
	if err != nil {
		t.Fatalf("bucket.list with a session token: %v", err)
	}
	if len(bl.Items) == 0 {
		t.Fatalf("bucket.list() with a session token = %v, want buckets", bl)
	}
	// Tampered token is rejected as an auth problem. (A naturally expired token
	// needs ≥15 min with an STS token; that case is covered by real-provider tests.)
	Secrets(in)["sessionToken"] = aws.ToString(cr.SessionToken) + "tampered"
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", map[string]any{"draft": in}, nil), rpc.KindAuth)
	// and without the token the temporary key is unknown
	delete(Secrets(in), "sessionToken")
	expectKind(t, "connection.test", b.Call(Ctx(t), "connection.test", map[string]any{"draft": in}, nil), rpc.KindAuth)
}

// A connection saved before providers declared their endpoint params (R2's
// account ID and jurisdiction next to the endpoint) loads, is upgraded and
// still connects, without the user doing anything.
func TestConnection_SavedInAnEarlierShapeConnects(t *testing.T) {
	e := LoadEnv(t)
	cfg := t.TempDir()
	keyring := "OCTOD_KEYRING=file:" + filepath.Join(cfg, "test-keyring.json")
	b := StartBackendIn(t, cfg, keyring)
	in := e.ConnInput("old r2", e.Root)
	in["provider"] = "r2"
	Settings(in)["params"] = map[string]any{"accountId": "0123456789abcdef0123456789abcdef"}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	b.Close()

	path := filepath.Join(cfg, "connections.json")
	old := fmt.Sprintf(`{"version":2,"connections":[{"id":%q,"name":"old r2","provider":"r2","kind":"s3",`+
		`"settings":{"endpoint":%q,"region":"auto","accessKeyId":%q,"accountId":"0123456789abcdef0123456789abcdef",`+
		`"jurisdiction":"eu","pathStyle":true},"secrets":["secretAccessKey"]}]}`,
		c.ID, e.Endpoint, e.Root.Key)
	writeFile(t, path, old)

	b2 := StartBackendIn(t, cfg, keyring)
	var got Connection
	if err := b2.Call(Ctx(t), "connection.get", map[string]string{"id": c.ID}, &got); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	params, _ := got.Settings["params"].(map[string]any)
	if got.Settings["endpoint"] != e.Endpoint || params["accountId"] != "0123456789abcdef0123456789abcdef" ||
		params["jurisdiction"] != "eu" || got.Settings["accountId"] != nil || got.Summary != c.Summary {
		t.Errorf("connection.get() = %+v, want the saved endpoint and summary, the params under params", got)
	}
	var res struct {
		BucketCount *int `json:"bucketCount"`
	}
	if err := b2.Call(Ctx(t), "connection.test", map[string]string{"id": c.ID}, &res); err != nil {
		t.Fatalf("connection.test(upgraded): %v", err)
	}
	if res.BucketCount == nil {
		t.Errorf("connection.test(upgraded) = %+v, want a bucket count", res)
	}
	saved, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	var file struct {
		Connections []struct {
			Settings map[string]any `json:"settings"`
		} `json:"connections"`
	}
	if err := json.Unmarshal(saved, &file); err != nil || len(file.Connections) != 1 ||
		file.Connections[0].Settings["params"] == nil || file.Connections[0].Settings["accountId"] != nil {
		t.Errorf("connections.json = %s, want it saved in the current shape", saved)
	}
}

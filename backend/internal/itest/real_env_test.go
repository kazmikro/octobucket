//go:build realprovider

package itest

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
)

// Real-provider smoke tests: a subset of Stages 1–3 against a real
// S3 service, driven only through octod's RPC with one set of credentials.
//
//	OCTO_REAL_PROVIDER   hetzner | aws | r2 | b2 | minio | custom
//	OCTO_REAL_ENDPOINT   optional for presets with a template
//	OCTO_REAL_REGION     e.g. fsn1, eu-central-1, auto
//	OCTO_REAL_ACCOUNT_ID Cloudflare R2 only
//	OCTO_REAL_JURISDICTION optional, Cloudflare R2: default | eu | fedramp
//	OCTO_REAL_KEY / OCTO_REAL_SECRET
//	OCTO_REAL_BUCKET     optional: an existing bucket to work in
//
// By default everything happens in an isolated bucket "octobucket-test-<random>"
// that is emptied (all versions) and deleted at the end. Hetzner answers
// requests to a bucket that is only minutes old inconsistently (missing
// objects, stale listings); OCTO_REAL_BUCKET avoids that: the tests then work
// under a prefix "octobucket-test-<random>/" whose versions are deleted at the
// end. They do not enable versioning on such a bucket (it cannot be turned
// off again) and set lifecycle rules or a policy only where it has none.
// Object Lock is never used: COMPLIANCE retention would leave undeletable data
// on a real account.

type realEnv struct {
	b      *Backend
	conn   string
	bucket string
	// prefix is where the keys of the tests go: "" in a bucket of their own,
	// "octobucket-test-<random>/" in OCTO_REAL_BUCKET.
	prefix string
	// caps, reasons and params are the bucket's profile, by feature id.
	caps    map[string]string
	reasons map[string]string
	params  map[string]map[string]any
}

// k is key under the prefix of the tests.
func (r realEnv) k(key string) string { return r.prefix + key }

func (r realEnv) shared() bool { return r.prefix != "" }

func setupReal(t *testing.T) realEnv {
	t.Helper()
	provider := os.Getenv("OCTO_REAL_PROVIDER")
	key, secret := os.Getenv("OCTO_REAL_KEY"), os.Getenv("OCTO_REAL_SECRET")
	if provider == "" || key == "" || secret == "" {
		t.Skip("OCTO_REAL_PROVIDER / OCTO_REAL_KEY / OCTO_REAL_SECRET not set")
	}
	// A small copy limit makes the copy tests use the multipart copy.
	b := StartBackend(t, "OCTOD_DEBUG_COPY_LIMIT=8388608")
	c := realConnection(t, b)
	name := "octobucket-test-" + hex.EncodeToString(randomBytes(5))
	bucket, prefix := os.Getenv("OCTO_REAL_BUCKET"), ""
	if bucket != "" {
		prefix = name + "/"
		t.Cleanup(func() { deletePrefix(t, bucket, prefix) })
	} else {
		bucket = name
		createRealBucket(t, b, c.ID, bucket)
	}
	var prof profile
	err := b.Call(Ctx(t), "connection.profile",
		map[string]any{"connectionId": c.ID, "bucket": bucket}, &prof)
	if err != nil {
		t.Fatalf("connection.profile(%s): %v", bucket, err)
	}
	caps := make(map[string]string, len(prof.Features))
	reasons := make(map[string]string, len(prof.Features))
	params := make(map[string]map[string]any, len(prof.Features))
	for _, f := range prof.Features {
		caps[f.ID], reasons[f.ID], params[f.ID] = f.Status, f.Reason, f.Params
	}
	t.Logf("provider %s, bucket %s, prefix %q, capabilities %v", provider, bucket, prefix, caps)
	return realEnv{
		b: b, conn: c.ID, bucket: bucket, prefix: prefix,
		caps: caps, reasons: reasons, params: params,
	}
}

func createRealBucket(t *testing.T, b *Backend, connID, bucket string) {
	t.Helper()
	if err := b.Call(Ctx(t), "bucket.create", map[string]any{"connectionId": connID, "name": bucket}, nil); err != nil {
		t.Fatalf("bucket.create(%s): %v", bucket, err)
	}
	// Hetzner answers NoSuchBucket for about a second after the bucket is
	// created (the request lands on a node that does not know it yet). The
	// tries are spaced wider than waitFor's: each one is a real request.
	for i := 0; ; i++ {
		err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": connID, "bucket": bucket}, nil)
		if err == nil {
			break
		}
		if errKind(err) != rpc.KindNotFound || i == 60 {
			t.Fatalf("object.list(%s) after bucket.create: %v", bucket, err)
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Cleanup(func() {
		del := map[string]any{"connectionId": connID, "name": bucket, "force": true}
		if err := b.Call(Ctx(t), "bucket.delete", del, nil); err != nil {
			t.Errorf("CLEANUP FAILED — delete bucket %s by hand: bucket.delete: %v", bucket, err)
		}
	})
}

// The environment of the tests names a provider by variables with the prefix
// realVars; a second provider (copies between connections) has peerVars.
const (
	realVars = "OCTO_REAL_"
	peerVars = "OCTO_PEER_"
)

func realQuirks() s3kind.Quirks { return realQuirksOf(realVars) }

func realQuirksOf(vars string) s3kind.Quirks {
	return s3kind.QuirksOf(builtin.DebugRegistry(), os.Getenv(vars+"PROVIDER"))
}

// deletePrefix deletes every version under prefix. It goes to S3 directly:
// over RPC each version would be a request of its own.
func deletePrefix(t *testing.T, bucket, prefix string) { deletePrefixOf(t, realVars, bucket, prefix) }

func deletePrefixOf(t *testing.T, vars, bucket, prefix string) {
	t.Helper()
	c, err := realS3ClientOf(vars)
	if err != nil {
		t.Errorf("CLEANUP FAILED — delete %s%s by hand: %v", bucket, prefix, err)
		return
	}
	ctx := Ctx(t)
	err = deleteVersions(ctx, c, bucket, prefix, func(ids []types.ObjectIdentifier) error {
		for len(ids) > 0 {
			n := min(len(ids), 100)
			// A failed chunk shows up again in the next listing.
			_, _ = c.DeleteObjects(ctx, &s3.DeleteObjectsInput{
				Bucket: aws.String(bucket),
				Delete: &types.Delete{Objects: ids[:n], Quiet: aws.Bool(true)},
			})
			ids = ids[n:]
		}
		return nil
	})
	if err != nil {
		t.Errorf("CLEANUP FAILED — delete %s%s by hand: %v", bucket, prefix, err)
	}
}

// realS3Client reaches the provider directly, as the backend's client of the
// connection would.
func realS3Client() (*s3.Client, error) { return realS3ClientOf(realVars) }

func realS3ClientOf(vars string) (*s3.Client, error) {
	settings := s3kind.Settings{
		Endpoint: os.Getenv(vars + "ENDPOINT"), Region: os.Getenv(vars + "REGION"),
		AccessKeyID: os.Getenv(vars + "KEY"), Params: realParamsOf(vars),
		PathStyle: os.Getenv(vars+"PATH_STYLE") != "false",
	}
	if settings.Endpoint == "" {
		if p, ok := s3kind.Lookup(builtin.DebugRegistry(), os.Getenv(vars+"PROVIDER")); ok {
			settings.Endpoint = p.Preset().EndpointFor(settings.Region, settings.Params)
		}
	}
	sec := s3kind.Secrets{SecretAccessKey: creds.NewSecret(os.Getenv(vars + "SECRET"))}
	return s3x.NewClient(realQuirksOf(vars), settings, sec, s3x.ClientOptions{})
}

// realParams are the values of the provider's params the environment sets,
// by the names of the variables (R2: OCTO_REAL_ACCOUNT_ID,
// OCTO_REAL_JURISDICTION); only those the provider declares.
func realParams() map[string]string { return realParamsOf(realVars) }

func realParamsOf(vars string) map[string]string {
	env := map[string]string{
		"accountId":    os.Getenv(vars + "ACCOUNT_ID"),
		"jurisdiction": os.Getenv(vars + "JURISDICTION"),
	}
	p, ok := s3kind.Lookup(builtin.DebugRegistry(), os.Getenv(vars+"PROVIDER"))
	if !ok {
		return nil
	}
	out := map[string]string{}
	for _, pa := range p.Preset().Params {
		if v := env[pa.ID]; v != "" {
			out[pa.ID] = v
		}
	}
	return out
}

// realDraft is a connection.create draft of the environment.
func realDraft(name, secret string) map[string]any { return realDraftOf(realVars, name, secret) }

func realDraftOf(vars, name, secret string) map[string]any {
	return map[string]any{
		"name": name, "provider": os.Getenv(vars + "PROVIDER"),
		"settings": map[string]any{
			"endpoint": os.Getenv(vars + "ENDPOINT"), "region": os.Getenv(vars + "REGION"),
			"accessKeyId": os.Getenv(vars + "KEY"), "params": realParamsOf(vars),
			"pathStyle": os.Getenv(vars+"PATH_STYLE") != "false",
		},
		"secrets": map[string]any{"secretAccessKey": secret},
	}
}

// realConnection creates the connection of the environment in b.
func realConnection(t *testing.T, b *Backend) Connection { return realConnectionOf(t, b, realVars) }

func realConnectionOf(t *testing.T, b *Backend, vars string) Connection {
	t.Helper()
	provider, secret := os.Getenv(vars+"PROVIDER"), os.Getenv(vars+"SECRET")
	b.TrackSecret(secret)
	in := realDraftOf(vars, "real-"+provider, secret)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create(%s): %v", in["name"], err)
	}
	return c
}

func (r realEnv) call(t *testing.T, method string, p map[string]any, out any) error {
	t.Helper()
	q := map[string]any{"connectionId": r.conn, "bucket": r.bucket}
	for k, v := range p {
		q[k] = v
	}
	return r.b.Call(Ctx(t), method, q, out)
}

// policyConfirmation is what bucket.checkPolicy asks bucket.putPolicy to
// carry for a policy with risks.
func (r realEnv) policyConfirmation(t *testing.T, policy string) string {
	t.Helper()
	var got struct {
		Confirmation string `json:"confirmation"`
	}
	if err := r.call(t, "bucket.checkPolicy", map[string]any{"policy": policy}, &got); err != nil {
		t.Fatalf("bucket.checkPolicy: %v", err)
	}
	return got.Confirmation
}

// revision is the name get (bucket.getLifecycle, bucket.getPolicy) gives the
// stored state: saves are refused without it.
func (r realEnv) revision(t *testing.T, get string) string {
	t.Helper()
	var got struct {
		Revision string `json:"revision"`
	}
	if err := r.call(t, get, nil, &got); err != nil {
		t.Fatalf("%s: %v", get, err)
	}
	return got.Revision
}

func (r realEnv) upload(t *testing.T, key, path string) Transfer {
	t.Helper()
	var res transferList
	p := uploadAs(t, key, path)
	p["onConflict"] = "replace"
	if err := r.call(t, "transfer.upload", p, &res); err != nil {
		t.Fatalf("transfer.upload(%s): %v", key, err)
	}
	return r.b.WaitTransfer(t, res.Items[0].ID, 10*time.Minute)
}

// uploadRandom uploads size random bytes to key and returns them.
func (r realEnv) uploadRandom(t *testing.T, key string, size int) []byte {
	t.Helper()
	data := randomBytes(size)
	src := filepath.Join(t.TempDir(), "src")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", src, err)
	}
	if tr := r.upload(t, key, src); tr.State != "done" {
		t.Fatalf("transfer.upload(%s) = %+v, %v, want state done", key, tr, tr.Error)
	}
	return data
}

// enableVersioning turns versioning on in a bucket of the tests' own; a
// shared bucket must have it already.
func (r realEnv) enableVersioning(t *testing.T) {
	t.Helper()
	if r.shared() {
		var info struct {
			Versioning string `json:"versioning"`
		}
		if err := r.call(t, "bucket.info", nil, &info); err != nil {
			t.Fatalf("bucket.info(%s): %v", r.bucket, err)
		}
		if info.Versioning != "Enabled" {
			t.Skipf("versioning is not enabled on %s", r.bucket)
		}
		return
	}
	if err := r.call(t, "bucket.setVersioning", map[string]any{"status": "Enabled"}, nil); err != nil {
		t.Fatalf("bucket.setVersioning(%s, Enabled): %v", r.bucket, err)
	}
}

func (r realEnv) downloadString(t *testing.T, key, keyID string) string {
	t.Helper()
	p := map[string]any{"key": key, "folder": t.TempDir()}
	if keyID != "" {
		p["keyId"] = keyID
	}
	var tr Transfer
	if err := r.call(t, "transfer.download", p, &tr); err != nil {
		t.Fatalf("transfer.download(%s): %v", key, err)
	}
	if tr = r.b.WaitTransfer(t, tr.ID, 10*time.Minute); tr.State != "done" {
		t.Fatalf("transfer.download(%s) = %+v, %v, want state done", key, tr, tr.Error)
	}
	data, err := os.ReadFile(tr.LocalPath)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", tr.LocalPath, err)
	}
	return string(data)
}

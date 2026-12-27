//go:build integration

package itest

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// fixture is a backend with a root connection to the stand and an isolated bucket.
type fixture struct {
	e      Env
	b      *Backend
	root   *s3.Client
	conn   string
	bucket string
}

type fixtureOption interface {
	apply(*fixtureOptions)
}

type fixtureOptions struct {
	backendEnv []string
	configDir  string
}

type backendEnvOption []string

func (o backendEnvOption) apply(opts *fixtureOptions) {
	opts.backendEnv = append(opts.backendEnv, o...)
}

// withBackendEnv adds "KEY=value" variables to the environment of the backend.
func withBackendEnv(kv ...string) fixtureOption { return backendEnvOption(kv) }

type configDirOption string

func (o configDirOption) apply(opts *fixtureOptions) { opts.configDir = string(o) }

// withConfigDir starts the backend on a given config dir instead of a
// temporary one, so that a test can restart it on the same state.
func withConfigDir(dir string) fixtureOption { return configDirOption(dir) }

func newFixture(t *testing.T, bucket BucketOptions, opts ...fixtureOption) fixture {
	t.Helper()
	var o fixtureOptions
	for _, opt := range opts {
		opt.apply(&o)
	}
	e := LoadEnv(t)
	if o.configDir == "" {
		o.configDir = t.TempDir()
	}
	b := StartBackendIn(t, o.configDir, o.backendEnv...)
	root := e.Client(e.Root)
	return fixture{
		e: e, b: b, root: root,
		conn: b.CreateConnection(t, e, e.Root), bucket: NewBucket(t, root, bucket),
	}
}

func (v fixture) put(t *testing.T, key, body string) string {
	t.Helper()
	out, err := v.root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(v.bucket), Key: aws.String(key), Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("PutObject(%s): %v", key, err)
	}
	nextMillisecond()
	return aws.ToString(out.VersionId)
}

func (v fixture) del(t *testing.T, key string) {
	t.Helper()
	_, err := v.root.DeleteObject(Ctx(t), &s3.DeleteObjectInput{Bucket: aws.String(v.bucket), Key: aws.String(key)})
	if err != nil {
		t.Fatalf("DeleteObject(%s): %v", key, err)
	}
	nextMillisecond()
}

// nextMillisecond keeps two changes of one key apart in time. S3 lists
// versions and delete markers separately, with millisecond timestamps as
// the only link between them: two changes in the same millisecond (a local
// test server is that fast) have no order anyone could recover.
func nextMillisecond() { time.Sleep(2 * time.Millisecond) }

func (v fixture) get(t *testing.T, key string) (string, error) {
	t.Helper()
	out, err := v.root.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(v.bucket), Key: aws.String(key)})
	if err != nil {
		return "", err
	}
	defer out.Body.Close()
	b, err := io.ReadAll(out.Body)
	return string(b), err
}

func (v fixture) mustGet(t *testing.T, key string) string {
	t.Helper()
	body, err := v.get(t, key)
	if err != nil {
		t.Fatalf("GetObject(%s): %v", key, err)
	}
	return body
}

func (v fixture) history(t *testing.T, key string) []version {
	t.Helper()
	var all []version
	token := ""
	for {
		var p versionPage
		params := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "key": key, "pageToken": token}
		if err := v.b.Call(Ctx(t), "object.listVersions", params, &p); err != nil {
			t.Fatalf("object.listVersions(%s): %v", key, err)
		}
		all = append(all, p.Versions...)
		if p.NextToken == "" {
			return all
		}
		token = p.NextToken
	}
}

func (v fixture) deletedAll(t *testing.T, prefix string, pageSize int) ([]deleted, int) {
	t.Helper()
	var all []deleted
	token, calls := "", 0
	for {
		var p deletedPage
		params := map[string]any{
			"connectionId": v.conn, "bucket": v.bucket,
			"prefix": prefix, "pageToken": token, "pageSize": pageSize,
		}
		if err := v.b.Call(Ctx(t), "object.listDeleted", params, &p); err != nil {
			t.Fatalf("object.listDeleted(%s): %v", prefix, err)
		}
		calls++
		all = append(all, p.Items...)
		if p.NextToken == "" {
			return all, calls
		}
		token = p.NextToken
	}
}

func (v fixture) restore(t *testing.T, keys ...string) restoreResult {
	t.Helper()
	var r restoreResult
	params := map[string]any{"connectionId": v.conn, "bucket": v.bucket, "keys": keys}
	if err := v.b.Call(Ctx(t), "object.restore", params, &r); err != nil {
		t.Fatalf("object.restore(%v): %v", keys, err)
	}
	return r
}

func (v fixture) info(t *testing.T) bucketInfo {
	t.Helper()
	var i bucketInfo
	params := map[string]any{"connectionId": v.conn, "bucket": v.bucket}
	if err := v.b.Call(Ctx(t), "bucket.info", params, &i); err != nil {
		t.Fatalf("bucket.info: %v", err)
	}
	return i
}

func (v fixture) call(t *testing.T, method string, extra map[string]any, out any) error {
	t.Helper()
	p := map[string]any{"connectionId": v.conn, "bucket": v.bucket}
	for k, val := range extra {
		p[k] = val
	}
	return v.b.Call(Ctx(t), method, p, out)
}

// revision is the name get (bucket.getLifecycle, bucket.getPolicy) gives the
// stored state: saves are refused without it.
func (v fixture) revision(t *testing.T, get string) string {
	t.Helper()
	var got struct {
		Revision string `json:"revision"`
	}
	if err := v.call(t, get, nil, &got); err != nil {
		t.Fatalf("%s: %v", get, err)
	}
	return got.Revision
}

// policyConfirmation is what bucket.checkPolicy asks bucket.putPolicy to
// carry for a policy with risks ("" for one without).
func (v fixture) policyConfirmation(t *testing.T, policy string) string {
	t.Helper()
	var got struct {
		Confirmation string `json:"confirmation"`
	}
	if err := v.call(t, "bucket.checkPolicy", map[string]any{"policy": policy}, &got); err != nil {
		t.Fatalf("bucket.checkPolicy: %v", err)
	}
	return got.Confirmation
}

func fileSHA(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", path, err)
	}
	return sha(b)
}

func randomFile(t *testing.T, dir, name string, size int) (string, []byte) {
	t.Helper()
	data := randomBytes(size)
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", p, err)
	}
	return p, data
}

func (b *Backend) list(t *testing.T, conn, bucket, prefix string) listPage {
	t.Helper()
	var p listPage
	params := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": prefix}
	if err := b.Call(Ctx(t), "object.list", params, &p); err != nil {
		t.Fatalf("object.list(%s/%s): %v", bucket, prefix, err)
	}
	return p
}

// upload runs transfer.upload for one file and waits for completion.
func (b *Backend) upload(t *testing.T, conn, bucket, key, path string) Transfer {
	t.Helper()
	var res transferList
	params := uploadAs(t, key, path)
	params["connectionId"], params["bucket"] = conn, bucket
	if err := b.Call(Ctx(t), "transfer.upload", params, &res); err != nil {
		t.Fatalf("transfer.upload(%s): %v", path, err)
	}
	if len(res.Items) != 1 {
		t.Fatalf("transfer.upload(%s) = %d transfers, want 1", path, len(res.Items))
	}
	return b.WaitTransfer(t, res.Items[0].ID, time.Minute)
}

// download runs transfer.download into path and waits for completion.
func (b *Backend) download(t *testing.T, conn, bucket, key, path string) Transfer {
	t.Helper()
	var tr Transfer
	params := map[string]any{"connectionId": conn, "bucket": bucket, "key": key}
	if err := b.Call(Ctx(t), "transfer.download", downloadInto(t, params), &tr); err != nil {
		t.Fatalf("transfer.download(%s): %v", key, err)
	}
	return movedTo(t, b.WaitTransfer(t, tr.ID, time.Minute), path)
}

func items(p plan, op string) []string {
	var out []string
	for _, it := range p.Items {
		if it.Op == op {
			out = append(out, it.Path)
		}
	}
	slices.Sort(out)
	return out
}

func listKeys(t *testing.T, c *s3.Client, bucket, prefix string) []string {
	t.Helper()
	var keys []string
	p := s3.NewListObjectsV2Paginator(c, &s3.ListObjectsV2Input{Bucket: aws.String(bucket), Prefix: aws.String(prefix)})
	for p.HasMorePages() {
		page, err := p.NextPage(Ctx(t))
		if err != nil {
			t.Fatalf("ListObjectsV2(%s/%s): %v", bucket, prefix, err)
		}
		for _, o := range page.Contents {
			keys = append(keys, strings.TrimPrefix(*o.Key, prefix))
		}
	}
	slices.Sort(keys)
	return keys
}

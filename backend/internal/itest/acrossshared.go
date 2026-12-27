//go:build integration || realprovider

package itest

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"octobucket/backend/internal/source"
)

func (b *Backend) startCopy(t *testing.T, params map[string]any, onConflict string) (copyStarted, error) {
	t.Helper()
	p := make(map[string]any, len(params)+1)
	for k, v := range params {
		p[k] = v
	}
	if onConflict != "" {
		p["onConflict"] = onConflict
	}
	var res copyStarted
	err := b.Call(Ctx(t), "copy.start", p, &res)
	return res, err
}

// copyDone starts a copy that must not stop at conflicts and waits for it.
func (b *Backend) copyDone(t *testing.T, params map[string]any, onConflict string) copyView {
	t.Helper()
	res, err := b.startCopy(t, params, onConflict)
	if err != nil {
		t.Fatalf("copy.start(onConflict %q): %v", onConflict, err)
	}
	if res.Copy == nil {
		t.Fatalf("copy.start(onConflict %q) = conflicts %q, want a started copy",
			onConflict, res.Conflicts)
	}
	return b.waitCopy(t, res.Copy.ID, 5*time.Minute)
}

// acrossStore reaches one side of a copy between connections directly (not
// through the backend) to set up and check it.
type acrossStore interface {
	put(t *testing.T, key string, body []byte)
	// get is the content of key, false where there is none.
	get(t *testing.T, key string) ([]byte, bool)
}

// acrossEnd is one side: a connection, its bucket ("" without buckets) and
// the folder the case works in ("" or ending in "/").
type acrossEnd struct {
	name   string
	conn   string
	bucket string
	root   string
	store  acrossStore
}

type s3Store struct {
	c      *s3.Client
	bucket string
}

func (s s3Store) put(t *testing.T, key string, body []byte) {
	t.Helper()
	_, err := s.c.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(s.bucket), Key: aws.String(key), Body: bytes.NewReader(body),
	})
	if err != nil {
		t.Fatalf("PutObject(%s/%s): %v", s.bucket, key, err)
	}
}

func (s s3Store) get(t *testing.T, key string) ([]byte, bool) {
	t.Helper()
	out, err := s.c.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(s.bucket), Key: aws.String(key)})
	var missing *types.NoSuchKey
	if errors.As(err, &missing) {
		return nil, false
	}
	if err != nil {
		t.Fatalf("GetObject(%s/%s): %v", s.bucket, key, err)
	}
	defer out.Body.Close()
	data, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatalf("read %s/%s: %v", s.bucket, key, err)
	}
	return data, true
}

type filesStore struct {
	f source.Files
}

func (s filesStore) put(t *testing.T, key string, body []byte) {
	t.Helper()
	ftpPut(t, s.f, key, string(body))
}

func (s filesStore) get(t *testing.T, key string) ([]byte, bool) {
	t.Helper()
	if _, err := s.f.Stat(Ctx(t), key); errors.Is(err, source.ErrNotFound) {
		return nil, false
	} else if err != nil {
		t.Fatalf("Stat(%s): %v", key, err)
	}
	return []byte(ftpGet(t, s.f, key)), true
}

// acrossOptions shape a case.
type acrossOptions struct {
	// big is the size of the large object: above the part size of S3
	// uploads, so an upload into a bucket goes in parts.
	big int
}

func (from acrossEnd) params(to acrossEnd, prefix string, keys, prefixes []string, destPrefix, mode string) map[string]any {
	return map[string]any{
		"connectionId": from.conn, "bucket": from.bucket, "prefix": prefix, "keys": keys,
		"prefixes": prefixes, "destConnectionId": to.conn, "destBucket": to.bucket,
		"destPrefix": destPrefix, "mode": mode,
	}
}

// replacesFiles tells whether the destination's provider writes over a
// file (its replaceFiles feature).
func (b *Backend) replacesFiles(t *testing.T, to acrossEnd) bool {
	t.Helper()
	var prof profile
	if err := b.Call(Ctx(t), "connection.profile", map[string]any{"connectionId": to.conn}, &prof); err != nil {
		t.Fatalf("connection.profile(%s): %v", to.name, err)
	}
	for _, f := range prof.Features {
		if f.ID == "replaceFiles" {
			return f.Status != "unsupported"
		}
	}
	return true
}

// testCopyAcross copies and moves from one connection into another and
// checks both sides directly: conflicts asked, skipped and replaced, a
// large object, folders, and a move that removes only what it copied. A
// destination that cannot write only where a key is absent (FTP, a provider
// without conditional writes) is asked for replacing and refuses "skip";
// one that does not write over a file (FTP) refuses the existing one.
func (b *Backend) testCopyAcross(t *testing.T, from, to acrossEnd, o acrossOptions) {
	t.Helper()
	big := randomBytes(o.big)
	src, dst := from.root+"src/", to.root+"dst/"
	from.store.put(t, src+"a.txt", []byte("alpha"))
	from.store.put(t, src+"sub/b.txt", []byte("beta"))
	from.store.put(t, src+"big.bin", big)
	from.store.put(t, src+"other.txt", []byte("not selected"))
	to.store.put(t, dst+"a.txt", []byte("old"))
	sel := from.params(to, src, []string{src + "a.txt", src + "big.bin"}, []string{src + "sub/"}, dst, "copy")

	var chk struct {
		Reason string `json:"reason"`
	}
	if err := b.Call(Ctx(t), "copy.check", sel, &chk); err != nil || chk.Reason != "" {
		t.Fatalf("copy.check(%s → %s) = %+v, %v; want no problem", from.name, to.name, chk, err)
	}
	res, err := b.startCopy(t, sel, "ask")
	if err != nil {
		t.Fatalf("copy.start(ask): %v", err)
	}
	if res.Copy != nil || len(res.Conflicts) != 1 || res.Conflicts[0] != dst+"a.txt" {
		t.Fatalf("copy.start(ask) = %+v; want no copy and the conflict %sa.txt", res, dst)
	}
	want := map[string][]byte{dst + "a.txt": []byte("old")}
	exclusive := !res.RequiresReplace
	if exclusive {
		start := time.Now()
		c := b.copyDone(t, sel, "skip")
		t.Logf("%s → %s (skip): %d objects, %d bytes in %v", from.name, to.name, c.Copied, c.Bytes, time.Since(start))
		if c.State != "done" || c.Copied != 2 || c.Skipped != 1 || c.Failed != 0 {
			t.Fatalf("copy.start(skip) = %+v, want big.bin and sub/b.txt copied, a.txt skipped", c)
		}
		want[dst+"big.bin"], want[dst+"sub/b.txt"] = big, []byte("beta")
		checkStore(t, to, want)
		if _, ok := to.store.get(t, dst+"other.txt"); ok {
			t.Errorf("%s: an unselected object was copied", to.name)
		}
	} else {
		t.Logf("%s → %s: the destination cannot write only where nothing is; replacing is asked", from.name, to.name)
		_, err := b.startCopy(t, sel, "skip")
		if err == nil {
			t.Errorf("copy.start(skip) into %s = nil error, want a refusal", to.name)
		}
	}

	start := time.Now()
	c := b.copyDone(t, sel, "replace")
	t.Logf("%s → %s (replace): %d objects, %d bytes in %v", from.name, to.name, c.Copied, c.Bytes, time.Since(start))
	want[dst+"big.bin"], want[dst+"sub/b.txt"] = big, []byte("beta")
	if b.replacesFiles(t, to) {
		if c.State != "done" || c.Copied != 3 || c.Failed != 0 {
			t.Fatalf("copy.start(replace) = %+v, want all 3 copied", c)
		}
		want[dst+"a.txt"] = []byte("alpha")
	} else if c.Copied != 2 || c.Failed != 1 || len(c.Errors) != 1 || c.Errors[0].Key != src+"a.txt" {
		t.Errorf("copy.start(replace) = %+v, want a.txt refused, the others copied", c)
	}
	checkStore(t, to, want)

	// The source is only read.
	checkStore(t, from, map[string][]byte{src + "a.txt": []byte("alpha"), src + "big.bin": big})

	b.testMoveAcross(t, from, to, exclusive)
}

func (b *Backend) testMoveAcross(t *testing.T, from, to acrossEnd, exclusive bool) {
	t.Helper()
	mv := from.root + "mv/"
	from.store.put(t, mv+"x.txt", []byte("x"))
	from.store.put(t, mv+"deep/y.txt", []byte("y"))
	sel := from.params(to, from.root, nil, []string{mv}, to.root+"moved/", "move")
	var chk struct {
		Reason string `json:"reason"`
	}
	if err := b.Call(Ctx(t), "copy.check", sel, &chk); err != nil {
		t.Fatalf("copy.check(move): %v", err)
	}
	if chk.Reason != "" {
		t.Logf("%s → %s: no move (%s)", from.name, to.name, chk.Reason)
		_, err := b.startCopy(t, sel, "")
		expectDetail(t, "copy.start(move)", err, "validation", chk.Reason)
		return
	}
	policy := ""
	if !exclusive {
		policy = "replace"
	}
	c := b.copyDone(t, sel, policy)
	if c.State != "done" || c.Copied != 2 || c.Deleted != 2 || c.Failed != 0 {
		t.Fatalf("copy.start(move %s → %s) = %+v, want both moved", from.name, to.name, c)
	}
	checkStore(t, to, map[string][]byte{to.root + "moved/mv/x.txt": []byte("x"), to.root + "moved/mv/deep/y.txt": []byte("y")})
	for _, k := range []string{mv + "x.txt", mv + "deep/y.txt"} {
		if _, ok := from.store.get(t, k); ok {
			t.Errorf("%s: the moved source %s stays", from.name, k)
		}
	}
	t.Logf("%s → %s: moved", from.name, to.name)
}

func checkStore(t *testing.T, e acrossEnd, want map[string][]byte) {
	t.Helper()
	for k, w := range want {
		got, ok := e.store.get(t, k)
		if !ok {
			t.Errorf("%s: %s is missing", e.name, k)
			continue
		}
		if !bytes.Equal(got, w) {
			t.Errorf("%s: %s = %d bytes (sha %s), want %d bytes (sha %s)", e.name, k, len(got), sha(got), len(w), sha(w))
		}
	}
}

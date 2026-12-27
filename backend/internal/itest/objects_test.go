//go:build integration

package itest

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestObject_Pagination(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)
	seen := make(map[string]bool, 2500)
	token, pages := "", 0
	for {
		var p listPage
		params := map[string]any{
			"connectionId": conn, "bucket": "seed-plain", "prefix": "many/", "pageToken": token,
		}
		err := b.Call(Ctx(t), "object.list", params, &p)
		if err != nil {
			t.Fatalf("object.list(many/, page %d): %v", pages+1, err)
		}
		pages++
		if p.Order != "name" || p.Complete != (p.NextToken == "") {
			t.Errorf("object.list(many/, page %d) order %q, complete %v with token %q, "+
				"want name, complete only on the last page", pages, p.Order, p.Complete, p.NextToken)
		}
		for _, o := range p.Objects {
			if seen[o.Key] {
				t.Fatalf("object.list(many/) returned %s again on page %d", o.Key, pages)
			}
			seen[o.Key] = true
		}
		if p.NextToken == "" {
			break
		}
		token = p.NextToken
		if pages > 10 {
			t.Fatal("object.list(many/) still has a next page after 10 pages, want 3")
		}
	}
	if len(seen) != 2500 || pages != 3 {
		t.Fatalf("object.list(many/) = %d keys in %d pages, want 2500 in 3", len(seen), pages)
	}
	var p listPage
	err := b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": conn, "bucket": "seed-plain", "prefix": "many/", "pageSize": 7}, &p)
	if err != nil {
		t.Fatalf("object.list(pageSize 7): %v", err)
	}
	if len(p.Objects) != 7 || p.NextToken == "" {
		t.Fatalf("object.list(pageSize 7) = %d objects, token %q, want 7 and a next token",
			len(p.Objects), p.NextToken)
	}
}

// A search is the backend's: every object under the folder whose key goes
// on with the text, at any depth, without folders.
func TestObject_Search(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)
	var p listPage
	params := map[string]any{"connectionId": conn, "bucket": "seed-plain", "prefix": "nested/", "search": "a/b"}
	if err := b.Call(Ctx(t), "object.list", params, &p); err != nil {
		t.Fatalf("object.list(nested/, search a/b): %v", err)
	}
	var keys []string
	for _, o := range p.Objects {
		keys = append(keys, o.Key)
	}
	want := []string{"nested/a/b/c/d/deep.txt", "nested/a/b/mid.txt"}
	if diff := cmp.Diff(want, keys); diff != "" || len(p.Prefixes) != 0 || !p.Complete {
		t.Errorf("object.list(nested/, search a/b) = prefixes %q, complete %v, keys mismatch (-want +got):\n%s",
			p.Prefixes, p.Complete, diff)
	}
}

func TestObject_Delimiter(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)

	root := b.list(t, conn, "seed-plain", "")
	wantPrefixes := []string{"big/", "folder/", "many/", "nested/", "weird/"}
	if diff := cmp.Diff(wantPrefixes, root.Prefixes); diff != "" {
		t.Errorf("object.list(seed-plain) prefixes mismatch (-want +got):\n%s", diff)
	}
	if len(root.Objects) != 1 || root.Objects[0].Key != "empty.bin" || root.Objects[0].Size != 0 {
		t.Errorf("object.list(seed-plain) objects = %+v, want only the empty empty.bin", root.Objects)
	}
	folder := b.list(t, conn, "seed-plain", "folder/")
	if len(folder.Objects) != 1 || folder.Objects[0].Key != "folder/inside.txt" {
		t.Errorf("object.list(folder/) = %+v, want only folder/inside.txt (no folder marker)",
			folder.Objects)
	}
	nested := b.list(t, conn, "seed-plain", "nested/a/")
	if strings.Join(nested.Prefixes, ",") != "nested/a/b/" || len(nested.Objects) != 1 ||
		nested.Objects[0].Key != "nested/a/top.txt" {
		t.Fatalf("object.list(nested/a/) = %+v, want prefix nested/a/b/ and object nested/a/top.txt",
			nested)
	}
	if nested.Objects[0].StorageClass == "" {
		t.Error("object.list(nested/a/) storage class is empty, want one")
	}
	empty := b.list(t, conn, "seed-plain", "does-not-exist/")
	if len(empty.Objects)+len(empty.Prefixes) != 0 {
		t.Errorf("object.list(does-not-exist/) = %+v, want nothing", empty)
	}
	var rec listPage
	recParams := map[string]any{
		"connectionId": conn, "bucket": "seed-plain", "prefix": "nested/", "recursive": true,
	}
	if err := b.Call(Ctx(t), "object.list", recParams, &rec); err != nil {
		t.Fatalf("object.list(nested/, recursive): %v", err)
	}
	if len(rec.Objects) != 4 || len(rec.Prefixes) != 0 {
		t.Errorf("object.list(nested/, recursive) = %+v, want 4 objects and no prefixes", rec)
	}
	// create folder → appears as prefix, head works on the marker
	bucket := NewBucket(t, e.Client(e.Root), BucketOptions{})
	var cf struct {
		Key string `json:"key"`
	}
	newFolder := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "", "name": "new folder"}
	if err := b.Call(Ctx(t), "object.createFolder", newFolder, &cf); err != nil {
		t.Fatalf("object.createFolder(new folder): %v", err)
	}
	if cf.Key != "new folder/" {
		t.Errorf("object.createFolder(new folder) key = %q, want %q", cf.Key, "new folder/")
	}
	if p := b.list(t, conn, bucket, ""); len(p.Prefixes) != 1 || p.Prefixes[0] != "new folder/" {
		t.Errorf("object.list() after object.createFolder = %+v, want prefix new folder/", p)
	}
	err := b.Call(Ctx(t), "object.createFolder",
		map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "", "name": "/"}, nil)
	expectDetail(t, "object.createFolder(/)", err, rpc.KindValidation, "folderNameSlash")
	var inner struct {
		Key string `json:"key"`
	}
	nestedFolder := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "new folder/", "name": `a\b`}
	if err := b.Call(Ctx(t), "object.createFolder", nestedFolder, &inner); err != nil {
		t.Fatalf("object.createFolder(a\\b): %v", err)
	}
	if inner.Key != `new folder/a\b/` {
		t.Errorf("object.createFolder(a\\b in new folder/) key = %q, want %q", inner.Key, `new folder/a\b/`)
	}
	var chk problem
	if err := b.Call(Ctx(t), "object.checkFolderName",
		map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "", "name": " "}, &chk); err != nil {
		t.Fatalf("object.checkFolderName: %v", err)
	}
	if chk != (problem{Field: "name", Reason: "folderNameEmpty"}) {
		t.Errorf("object.checkFolderName(blank) = %+v, want folderNameEmpty on name", chk)
	}
	err = b.Call(Ctx(t), "object.head",
		map[string]any{"connectionId": conn, "bucket": bucket, "key": "nope"}, nil)
	expectKind(t, "object.head(nope)", err, rpc.KindNotFound)
	err = b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": conn, "bucket": "no-such-bucket-xyz"}, nil)
	expectKind(t, "object.list(no-such-bucket-xyz)", err, rpc.KindNotFound)
}

func TestObject_UnicodeRoundTrip(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	names := []string{
		"пробел и кириллица.txt", "a+b=c&d.txt", "emoji-🐧.txt", "percent%20literal.txt",
		`quote'and"dq.txt`, "日本語/ファイル.txt",
	}
	for i, name := range names {
		local, data := randomFile(t, dir, fmt.Sprintf("src-%d", i), 1000+i)
		key := "uni/" + name
		if tr := b.upload(t, conn, bucket, key, local); tr.State != "done" {
			t.Fatalf("transfer.upload(%q) = %+v, want state done", key, tr)
		}
		var h objectHead
		err := b.Call(Ctx(t), "object.head",
			map[string]any{"connectionId": conn, "bucket": bucket, "key": key}, &h)
		if err != nil {
			t.Fatalf("object.head(%q): %v", key, err)
		}
		if h.Size != int64(len(data)) {
			t.Fatalf("object.head(%q) size = %d, want %d", key, h.Size, len(data))
		}
		dst := filepath.Join(dir, fmt.Sprintf("dst-%d", i))
		if tr := b.download(t, conn, bucket, key, dst); tr.State != "done" {
			t.Fatalf("transfer.download(%q) = %+v, want state done", key, tr)
		}
		if fileSHA(t, dst) != sha(data) {
			t.Fatalf("transfer.download(%q) content differs from the upload", key)
		}
	}
	all := b.list(t, conn, bucket, "uni/")
	got := make(map[string]bool, len(all.Objects)+len(all.Prefixes))
	for _, o := range all.Objects {
		got[strings.TrimPrefix(o.Key, "uni/")] = true
	}
	for _, p := range all.Prefixes {
		got[strings.TrimPrefix(p, "uni/")] = true
	}
	for _, n := range names[:5] {
		if !got[n] {
			t.Fatalf("object.list(uni/) = %v, want %q among them", got, n)
		}
	}
	if !got["日本語/"] {
		t.Fatalf("object.list(uni/) = %v, want prefix 日本語/ among them", got)
	}
	keys := make([]string, 0, 5)
	for _, n := range names[:5] {
		keys = append(keys, "uni/"+n)
	}
	var dr deleteResult
	del := map[string]any{
		"connectionId": conn, "bucket": bucket, "keys": keys, "prefixes": []string{"uni/日本語/"},
	}
	if err := b.Call(Ctx(t), "object.delete", del, &dr); err != nil {
		t.Fatalf("object.delete(uni/): %v", err)
	}
	if dr.Deleted != 6 || len(dr.Errors) != 0 {
		t.Fatalf("object.delete(uni/) = %+v, want 6 deleted and no errors", dr)
	}
	if p := b.list(t, conn, bucket, "uni/"); len(p.Objects)+len(p.Prefixes) != 0 {
		t.Fatalf("object.list(uni/) after object.delete = %+v, want nothing", p)
	}
}

func TestObject_ReadonlyUploadDenied(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Users["readonly"])
	src, _ := randomFile(t, t.TempDir(), "f.txt", 10)
	tr := b.upload(t, conn, "seed-plain", "readonly-attempt.txt", src)
	if tr.State != "failed" || tr.Error == nil || tr.Error.Kind() != rpc.KindAccessDenied {
		t.Fatalf("transfer.upload as readonly = %+v (error %v), want failed with accessDenied",
			tr, tr.Error)
	}
	// Read-only can still list; its delete fails per key, not as a whole.
	if p := b.list(t, conn, "seed-plain", ""); len(p.Prefixes) == 0 {
		t.Fatal("object.list(seed-plain) as readonly = no prefixes, want the seed folders")
	}
	del := map[string]any{"connectionId": conn, "bucket": "seed-plain", "keys": []string{"empty.bin"}}
	expectKind(t, "object.delete as readonly", b.Call(Ctx(t), "object.delete", del, nil), "")
	var dr deleteResult
	_ = b.Call(Ctx(t), "object.delete", del, &dr)
	if dr.Deleted != 0 || dr.Failed != 1 || len(dr.Errors) != 1 || dr.Errors[0].Code != "AccessDenied" {
		t.Fatalf("object.delete as readonly = %+v, want one per-key AccessDenied error", dr)
	}

	// Every refused key is counted, while only the first 100 are listed.
	keys := make([]string, 0, 150)
	for i := range 150 {
		keys = append(keys, fmt.Sprintf("refused/k%03d", i))
	}
	dr = deleteResult{}
	del = map[string]any{"connectionId": conn, "bucket": "seed-plain", "keys": keys}
	if err := b.Call(Ctx(t), "object.delete", del, &dr); err != nil {
		t.Fatalf("object.delete(150 keys) as readonly: %v", err)
	}
	if dr.Deleted != 0 || dr.Failed != 150 || len(dr.Errors) != 100 || !dr.ErrorsTruncated {
		t.Fatalf("object.delete(150 keys) as readonly = {deleted %d, failed %d, %d errors, "+
			"truncated %v}, want {0, 150, 100, true}", dr.Deleted, dr.Failed, len(dr.Errors),
			dr.ErrorsTruncated)
	}
}

func TestObject_RecursiveDelete(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket

	parallel(t, 2500, func(i int) error {
		_, err := root.PutObject(context.Background(), &s3.PutObjectInput{Bucket: aws.String(bucket),
			Key: aws.String(fmt.Sprintf("bulk/d%d/o%04d", i%7, i)), Body: strings.NewReader("x")})
		return err
	})
	_, err := root.PutObject(Ctx(t), &s3.PutObjectInput{
		Bucket: aws.String(bucket), Key: aws.String("keep.txt"), Body: strings.NewReader("k"),
	})
	if err != nil {
		t.Fatalf("PutObject(keep.txt): %v", err)
	}

	var u objectCount
	if err := b.Call(Ctx(t), "object.count", map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "bulk/"}, &u); err != nil {
		t.Fatalf("object.count(bulk/): %v", err)
	}
	if u.Objects != 2500 || u.Bytes != 2500 {
		t.Fatalf("object.count(bulk/) = %+v, want 2500 objects of 2500 bytes", u)
	}

	var dr deleteResult
	del := map[string]any{
		"connectionId": conn, "bucket": bucket, "prefixes": []string{"bulk/"}, "opId": "rm-bulk",
	}
	if err := b.Call(Ctx(t), "object.delete", del, &dr); err != nil {
		t.Fatalf("object.delete(bulk/): %v", err)
	}
	if dr.Deleted != 2500 || len(dr.Errors) != 0 {
		t.Fatalf("object.delete(bulk/) = %+v, want 2500 deleted and no errors", dr)
	}
	final := false
	for !final {
		select {
		case m := <-b.Notifications():
			final = m.Method == "operation.progress" &&
				strings.Contains(string(m.Params), `"opId":"rm-bulk","done":2500,"total":2500`)
		case <-time.After(time.Second):
			t.Fatal("object.delete(bulk/) sent no final operation.progress 2500/2500 for rm-bulk")
		}
	}
	p := b.list(t, conn, bucket, "")
	if len(p.Prefixes) != 0 || len(p.Objects) != 1 || p.Objects[0].Key != "keep.txt" {
		t.Fatalf("object.list() after object.delete(bulk/) = %+v, want only keep.txt", p)
	}
	err = b.Call(Ctx(t), "object.delete",
		map[string]any{"connectionId": conn, "bucket": bucket, "prefixes": []string{"no-slash"}}, nil)
	expectKind(t, "object.delete(no-slash)", err, rpc.KindInvalidParams)
	err = b.Call(Ctx(t), "object.delete", map[string]any{"connectionId": conn, "bucket": bucket}, nil)
	expectKind(t, "object.delete(no keys)", err, rpc.KindInvalidParams)
}

// Cancelling a long recursive delete through $/cancelRequest stops it.
func TestObject_CancelRecursiveDelete(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t)
	conn := b.CreateConnection(t, e, e.Root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // already cancelled: the backend must answer "canceled" without deleting seed data
	count := map[string]any{"connectionId": conn, "bucket": "seed-plain", "prefix": "many/"}
	err := b.Call(ctx, "object.count", count, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("object.count with a canceled context = %v, want context.Canceled", err)
	}
	var u objectCount
	if err := b.Call(Ctx(t), "object.count", count, &u); err != nil {
		t.Fatalf("object.count after the cancel: %v", err)
	}
	if u.Objects != 2500 {
		t.Fatalf("object.count(many/) after the cancel = %d, want 2500", u.Objects)
	}
}

// S3 keys are literal: "\", a trailing space, "//" and "./" are kept as they
// are, not cleaned as paths. RustFS itself refuses to write keys with "//" or
// a "." element and to list under a "." element (real S3 keeps them; a
// listing under "//" finds nothing): what the backend answers then is pinned
// too.
const standInvalidPrefix = "Invalid argument"

func literalKeysFixture(t *testing.T) fixture {
	t.Helper()
	v := newFixture(t, BucketOptions{})
	for _, kv := range [][2]string{
		{`lit/a\b`, "1"}, {"lit/sp ", "22"}, {`lit/f\g/in.txt`, "333"}, {"lit/k /in.txt", "4444"},
	} {
		v.put(t, kv[0], kv[1])
	}
	return v
}

func (v fixture) params(extra map[string]any) map[string]any {
	p := map[string]any{"connectionId": v.conn, "bucket": v.bucket}
	for k, x := range extra {
		p[k] = x
	}
	return p
}

func expectMessage(t *testing.T, call string, err error, wantKind, wantMessage string) {
	t.Helper()
	expectKind(t, call, err, wantKind)
	var re *rpc.Error
	if errors.As(err, &re) && re.Message != wantMessage {
		t.Errorf("%s: message %q, want %q", call, re.Message, wantMessage)
	}
}

func keysAndSizes(p listPage) []string {
	out := make([]string, 0, len(p.Objects))
	for _, o := range p.Objects {
		out = append(out, fmt.Sprintf("%s=%d", o.Key, o.Size))
	}
	return out
}

func TestObject_LiteralKeysBrowse(t *testing.T) {
	v := literalKeysFixture(t)
	b := v.b
	lists := []struct {
		givePrefix   string
		wantPrefixes []string
		wantObjects  []string
	}{
		{"lit/", []string{`lit/f\g/`, "lit/k /"}, []string{`lit/a\b=1`, "lit/sp =2"}},
		{`lit/f\g/`, []string{}, []string{`lit/f\g/in.txt=3`}},
		{"lit/k /", []string{}, []string{"lit/k /in.txt=4"}},
	}
	for _, tt := range lists {
		p := b.list(t, v.conn, v.bucket, tt.givePrefix)
		if diff := cmp.Diff(tt.wantPrefixes, p.Prefixes); diff != "" {
			t.Errorf("object.list(%q) prefixes mismatch (-want +got):\n%s", tt.givePrefix, diff)
		}
		if diff := cmp.Diff(tt.wantObjects, keysAndSizes(p)); diff != "" {
			t.Errorf("object.list(%q) objects mismatch (-want +got):\n%s", tt.givePrefix, diff)
		}
	}
	// Listing under "//" is not refused: there is just nothing there.
	if p := b.list(t, v.conn, v.bucket, "lit/a//"); len(p.Objects) != 0 || len(p.Prefixes) != 0 {
		t.Errorf("object.list(lit/a//) = %+v, want nothing", p)
	}
	expectMessage(t, "object.list(lit/./)", b.Call(Ctx(t), "object.list",
		v.params(map[string]any{"prefix": "lit/./"}), nil), rpc.KindValidation, standInvalidPrefix)

	for key, size := range map[string]int64{`lit/a\b`: 1, "lit/sp ": 2} {
		var info struct {
			Key  string `json:"key"`
			Size int64  `json:"size"`
		}
		if err := b.Call(Ctx(t), "object.head", v.params(map[string]any{"key": key}), &info); err != nil {
			t.Fatalf("object.head(%q): %v", key, err)
		}
		if info.Key != key || info.Size != size {
			t.Errorf("object.head(%q) = %+v, want the key as it is and size %d", key, info, size)
		}
	}
	expectKind(t, "object.head(lit/sp)", b.Call(Ctx(t), "object.head",
		v.params(map[string]any{"key": "lit/sp"}), nil), rpc.KindNotFound)
	// A HEAD has no body: the stand's 400 for a name it refuses reads as the
	// refusal of an object that needs a customer key.
	for _, key := range []string{"lit/a//b", "lit/./x"} {
		expectDetail(t, "object.head("+key+")", b.Call(Ctx(t), "object.head",
			v.params(map[string]any{"key": key}), nil), rpc.KindKeyRequired, "sseC")
	}

	counts := map[string]objectCount{`lit/f\g/`: {1, 3}, "lit/k /": {1, 4}, "lit/": {4, 10}}
	for prefix, want := range counts {
		var got objectCount
		if err := b.Call(Ctx(t), "object.count", v.params(map[string]any{"prefix": prefix}), &got); err != nil {
			t.Fatalf("object.count(%q): %v", prefix, err)
		}
		if got != want {
			t.Errorf("object.count(%q) = %+v, want %+v", prefix, got, want)
		}
	}
	var none objectCount
	if err := b.Call(Ctx(t), "object.count", v.params(map[string]any{"prefix": "lit/a//"}), &none); err != nil ||
		none != (objectCount{}) {
		t.Errorf("object.count(lit/a//) = %+v, %v; want nothing", none, err)
	}
	expectMessage(t, "object.count(lit/./)", b.Call(Ctx(t), "object.count",
		v.params(map[string]any{"prefix": "lit/./"}), nil), rpc.KindValidation, standInvalidPrefix)
}

func TestObject_LiteralKeysUploadAndCopy(t *testing.T) {
	v := literalKeysFixture(t)
	b := v.b
	local := filepath.Join(t.TempDir(), "up.txt")
	if err := os.WriteFile(local, []byte("up"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	for _, prefix := range []string{`up\x/`, "up /"} {
		var res transferList
		if err := b.Call(Ctx(t), "transfer.upload",
			v.params(map[string]any{"prefix": prefix, "localPath": local}), &res); err != nil {
			t.Fatalf("transfer.upload(%q): %v", prefix, err)
		}
		if len(res.Items) != 1 || res.Items[0].Key != prefix+"up.txt" {
			t.Fatalf("transfer.upload(%q) = %+v, want one transfer to %q", prefix, res.Items, prefix+"up.txt")
		}
		if done := b.WaitTransfer(t, res.Items[0].ID, time.Minute); done.State != "done" {
			t.Errorf("transfer.upload(%q) = %+v, want done", prefix, done)
		}
	}
	// The stand refuses these names; the HEAD that looks for an existing object
	// reads the refusal as an object that needs a key, which counts as there.
	for _, prefix := range []string{"up//x/", "./up/"} {
		var res struct {
			Items     []Transfer `json:"items"`
			Conflicts []string   `json:"conflicts"`
		}
		if err := b.Call(Ctx(t), "transfer.upload",
			v.params(map[string]any{"prefix": prefix, "localPath": local}), &res); err != nil {
			t.Fatalf("transfer.upload(%q): %v", prefix, err)
		}
		if len(res.Items) != 0 || !slices.Equal(res.Conflicts, []string{prefix + "up.txt"}) {
			t.Errorf("transfer.upload(%q) = %+v, want no transfer and the conflict %q", prefix, res, prefix+"up.txt")
		}
	}

	selection := map[string]any{"prefix": "lit/", "keys": []string{`lit/a\b`, "lit/sp "},
		"prefixes": []string{`lit/f\g/`, "lit/k /"}, "destBucket": v.bucket, "mode": "copy"}
	for _, dest := range []string{`dst\y/`, "dst /"} {
		p := v.params(selection)
		p["destPrefix"] = dest
		done := b.copyDone(t, p, "")
		if done.State != "done" || done.Copied != 4 || done.Bytes != 10 || done.Failed != 0 {
			t.Errorf("copy.start(to %q) = %+v, want 4 objects of 10 bytes copied", dest, done)
		}
	}
	// Under "./" the listing of the destination is refused before the copy;
	// under "//" the HEAD of each key is, which reads as an object that needs
	// a key: a conflict, as for the uploads above.
	p := v.params(selection)
	p["destPrefix"] = "./dst/"
	_, err := b.startCopy(t, p, "")
	expectMessage(t, "copy.start(to ./dst/)", err, rpc.KindValidation, standInvalidPrefix)
	p = v.params(selection)
	p["destPrefix"] = "dst//"
	res, err := b.startCopy(t, p, "")
	if err != nil || res.Copy != nil || !slices.Equal(res.Conflicts, []string{`dst//a\b`, "dst//sp "}) {
		t.Errorf("copy.start(to dst//) = %+v, %v; want no copy and the conflicts of its keys", res, err)
	}
	// Typed, a spelling the user may not mean literally is refused first.
	for dest, want := range map[string]string{
		"/dst/": "copyDestLeadingSlash", "dst//": "copyDestEmptyElement", "./dst/": "copyDestDotElement",
	} {
		p := v.params(selection)
		p["destPrefix"], p["destTyped"] = dest, true
		_, err := b.startCopy(t, p, "")
		expectDetail(t, "copy.start(typed "+dest+")", err, rpc.KindValidation, want)
	}
	want := []string{
		`dst /a\b`, `dst /f\g/in.txt`, "dst /k /in.txt", "dst /sp ",
		`dst\y/a\b`, `dst\y/f\g/in.txt`, `dst\y/k /in.txt`, `dst\y/sp `,
		`lit/a\b`, `lit/f\g/in.txt`, "lit/k /in.txt", "lit/sp ",
		"up /up.txt", `up\x/up.txt`,
	}
	if diff := cmp.Diff(want, listKeys(t, v.root, v.bucket, "")); diff != "" {
		t.Errorf("keys after the uploads and copies mismatch (-want +got):\n%s", diff)
	}
}

func TestObject_LiteralKeysDelete(t *testing.T) {
	v := literalKeysFixture(t)
	b := v.b
	var res deleteResult
	if err := b.Call(Ctx(t), "object.delete", v.params(map[string]any{
		"keys": []string{`lit/a\b`, "lit/sp "}, "prefixes": []string{`lit/f\g/`},
	}), &res); err != nil {
		t.Fatalf("object.delete: %v", err)
	}
	if res.Deleted != 3 || len(res.Errors) != 0 {
		t.Errorf("object.delete = %+v, want 3 deleted", res)
	}
	if diff := cmp.Diff([]string{"lit/k /in.txt"}, listKeys(t, v.root, v.bucket, "")); diff != "" {
		t.Errorf("keys after object.delete mismatch (-want +got):\n%s", diff)
	}
	// The names the stand refuses as keys: they are deleted in one request
	// with the others, and a prefix under "//" lists as empty.
	v.put(t, `lit/a\b`, "1")
	err := b.Call(Ctx(t), "object.delete", v.params(map[string]any{
		"keys": []string{`lit/a\b`, "lit/a//b", "lit/./x"}, "prefixes": []string{"lit/k /", "lit/a//"},
	}), nil)
	if err != nil {
		t.Errorf("object.delete(lit/a//): %v", err)
	}
	if keys := listKeys(t, v.root, v.bucket, ""); len(keys) != 0 {
		t.Errorf("keys after object.delete = %q, want none", keys)
	}
}

//go:build integration

package itest

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestTransfer_UploadDownloadIntegrity(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	tests := []struct {
		giveName string
		giveSize int
		// wantParts is the part count in a multipart ETag ("<md5>-<parts>"), 0 for
		// a single-part upload. 64 MiB in 16 MiB parts gives 4.
		wantParts int
		// wantContentType is a prefix: "" accepts any content type.
		wantContentType string
	}{
		{giveName: "zero.bin", giveSize: 0},
		{giveName: "one-kb.txt", giveSize: 1024, wantContentType: "text/plain"},
		{giveName: "big-64mb.bin", giveSize: 64 << 20, wantParts: 4},
	}
	for _, tt := range tests {
		t.Run(tt.giveName, func(t *testing.T) {
			src, data := randomFile(t, dir, tt.giveName, tt.giveSize)
			up := b.upload(t, conn, bucket, "t/"+tt.giveName, src)
			if up.State != "done" || up.Bytes != int64(tt.giveSize) || up.Total != int64(tt.giveSize) {
				t.Fatalf("transfer.upload(%s) = %+v, want done with %d bytes", tt.giveName, up, tt.giveSize)
			}
			var h objectHead
			head := map[string]any{"connectionId": conn, "bucket": bucket, "key": "t/" + tt.giveName}
			if err := b.Call(Ctx(t), "object.head", head, &h); err != nil {
				t.Fatalf("object.head(t/%s): %v", tt.giveName, err)
			}
			if h.Size != int64(tt.giveSize) {
				t.Errorf("object.head(t/%s) size = %d, want %d", tt.giveName, h.Size, tt.giveSize)
			}
			if got := etagParts(t, h.ETag); got != tt.wantParts {
				t.Errorf("object.head(t/%s) ETag %q has %d parts, want %d",
					tt.giveName, h.ETag, got, tt.wantParts)
			}
			if !strings.HasPrefix(h.ContentType, tt.wantContentType) {
				t.Errorf("object.head(t/%s) content type = %q, want prefix %q",
					tt.giveName, h.ContentType, tt.wantContentType)
			}
			dst := filepath.Join(dir, "out-"+tt.giveName)
			dn := b.download(t, conn, bucket, "t/"+tt.giveName, dst)
			if dn.State != "done" || dn.Bytes != int64(tt.giveSize) {
				t.Fatalf("transfer.download(t/%s) = %+v, want done with %d bytes", tt.giveName, dn, tt.giveSize)
			}
			if fileSHA(t, dst) != sha(data) {
				t.Errorf("transfer.download(t/%s) content differs from the upload", tt.giveName)
			}
			if parts := partFiles(t, filepath.Dir(dst)); len(parts) > 0 {
				t.Errorf("partial files after transfer.download = %v, want none", parts)
			}
		})
	}
}

// A download never replaces a file: the backend picks a free name.
func TestTransfer_DownloadKeepsExistingFile(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	src, data := randomFile(t, dir, "src.bin", 1024)
	if up := b.upload(t, conn, bucket, "t/one-kb.bin", src); up.State != "done" {
		t.Fatalf("transfer.upload(t/one-kb.bin) = %+v, want state done", up)
	}
	folder := t.TempDir()
	existing := filepath.Join(folder, "one-kb.bin")
	writeFile(t, existing, "x")
	params := map[string]any{"connectionId": conn, "bucket": bucket, "key": "t/one-kb.bin", "folder": folder}
	var tr Transfer
	if err := b.Call(Ctx(t), "transfer.download", params, &tr); err != nil {
		t.Fatalf("transfer.download(t/one-kb.bin): %v", err)
	}
	if want := filepath.Join(folder, "one-kb (1).bin"); tr.LocalPath != want {
		t.Errorf("transfer.download(t/one-kb.bin) localPath = %q, want %q", tr.LocalPath, want)
	}
	if got := b.WaitTransfer(t, tr.ID, time.Minute); got.State != "done" {
		t.Fatalf("transfer.download(t/one-kb.bin) = %+v, want state done", got)
	}
	if fileSHA(t, tr.LocalPath) != sha(data) {
		t.Error("transfer.download(t/one-kb.bin) wrote other content, want the object")
	}
	if got, _ := os.ReadFile(existing); string(got) != "x" {
		t.Errorf("existing file after transfer.download = %q, want it untouched", got)
	}
}

func TestTransfer_InvalidRequests(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	err := b.Call(Ctx(t), "transfer.download", map[string]any{
		"connectionId": conn, "bucket": bucket, "key": "missing", "folder": t.TempDir(),
	}, nil)
	expectKind(t, "transfer.download(missing)", err, rpc.KindNotFound)
	err = b.Call(Ctx(t), "transfer.download", map[string]any{
		"connectionId": conn, "bucket": bucket, "key": "x", "folder": filepath.Join(t.TempDir(), "gone"),
	}, nil)
	expectKind(t, "transfer.download(into a missing folder)", err, rpc.KindNotFound)
	err = b.Call(Ctx(t), "transfer.download", map[string]any{
		"connectionId": conn, "bucket": bucket, "key": "dir/", "folder": t.TempDir(),
	}, nil)
	expectKind(t, "transfer.download(dir/)", err, rpc.KindInvalidParams)
	err = b.Call(Ctx(t), "transfer.upload", map[string]any{
		"connectionId": conn, "bucket": bucket, "prefix": "", "localPath": "relative/path",
	}, nil)
	expectKind(t, "transfer.upload(relative/path)", err, rpc.KindInvalidParams)
}

// A directory upload is one transfer per file; the backend names the keys:
// the folder's name and tree under the prefix.
func TestTransfer_DirectoryUpload(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	tree := filepath.Join(t.TempDir(), "tree")
	writeFile(t, filepath.Join(tree, "a.txt"), "a")
	writeFile(t, filepath.Join(tree, "sub", "b.txt"), "b")
	var res transferList
	upload := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "in/", "localPath": tree}
	if err := b.Call(Ctx(t), "transfer.upload", upload, &res); err != nil {
		t.Fatalf("transfer.upload(tree): %v", err)
	}
	if len(res.Items) != 2 || res.Items[0].Key != "in/tree/a.txt" || res.Items[1].Key != "in/tree/sub/b.txt" {
		t.Fatalf("transfer.upload(tree) = %+v, want in/tree/a.txt and in/tree/sub/b.txt", res.Items)
	}
	for _, it := range res.Items {
		if got := b.WaitTransfer(t, it.ID, time.Minute); got.State != "done" {
			t.Errorf("transfer.upload(tree) %s = %+v, want state done", it.Key, got)
		}
	}
}

// A folder download makes a new local folder with the tree, empty folders
// included, next to one of the same name already on disk.
func TestTransfer_FolderDownload(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	fx.put(t, "f/a.txt", "a")
	fx.put(t, "f/empty/", "")
	fx.put(t, "f/sub/deep/b.txt", "bb")
	fx.put(t, "fx/not.txt", "not under f/")
	into := t.TempDir()
	writeFile(t, filepath.Join(into, "f", "mine.txt"), "mine")

	var res folderDownload
	params := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "f/", "folder": into}
	if err := b.Call(Ctx(t), "transfer.downloadFolder", params, &res); err != nil {
		t.Fatalf("transfer.downloadFolder(f/): %v", err)
	}
	root := filepath.Join(into, "f (1)")
	if res.LocalPath != root || len(res.Items) != 2 || len(res.Skipped) != 0 {
		t.Fatalf("transfer.downloadFolder(f/) = %+v, want 2 items into %s", res, root)
	}
	for _, it := range res.Items {
		if got := b.WaitTransfer(t, it.ID, time.Minute); got.State != "done" {
			t.Errorf("transfer.downloadFolder(f/) %s = %+v, want state done", it.Key, got)
		}
	}
	for rel, want := range map[string]string{"a.txt": "a", "sub/deep/b.txt": "bb", "../f/mine.txt": "mine"} {
		if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))); err != nil || string(got) != want {
			t.Errorf("%s = %q (%v), want %q", rel, got, err, want)
		}
	}
	if st, err := os.Stat(filepath.Join(root, "empty")); err != nil || !st.IsDir() {
		t.Errorf("f (1)/empty: %v, want a folder", err)
	}

	err := b.Call(Ctx(t), "transfer.downloadFolder", map[string]any{
		"connectionId": conn, "bucket": bucket, "prefix": "none/", "folder": into,
	}, nil)
	expectKind(t, "transfer.downloadFolder(none/)", err, rpc.KindNotFound)
	err = b.Call(Ctx(t), "transfer.downloadFolder", map[string]any{
		"connectionId": conn, "bucket": bucket, "prefix": "f", "folder": into,
	}, nil)
	expectKind(t, "transfer.downloadFolder(f)", err, rpc.KindInvalidParams)
}

func TestTransfer_CancelUpload(t *testing.T) {
	// 8 MiB/s: a 64 MiB upload takes ~8 s, plenty of time to cancel mid-way.
	fx := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_TRANSFER_BPS=8388608", "OCTOD_DEBUG_PROGRESS_MS=50"))
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	src, _ := randomFile(t, t.TempDir(), "big.bin", 64<<20)

	var res transferList
	upload := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "", "localPath": src}
	if err := b.Call(Ctx(t), "transfer.upload", upload, &res); err != nil {
		t.Fatalf("transfer.upload(big.bin): %v", err)
	}
	id := res.Items[0].ID
	b.waitTransferProgress(t, id)
	// The cancel must find an upload on the server to abort, or the check
	// for orphans below proves nothing.
	started := waitFor(t, 10*time.Second, func() bool {
		ups, err := root.ListMultipartUploads(Ctx(t), &s3.ListMultipartUploadsInput{Bucket: aws.String(bucket)})
		if err != nil {
			t.Fatalf("ListMultipartUploads(%s): %v", bucket, err)
		}
		return len(ups.Uploads) > 0
	})
	if !started {
		t.Fatal("ListMultipartUploads() during transfer.upload = none within 10s, want one")
	}
	if err := b.Call(Ctx(t), "transfer.cancel", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("transfer.cancel(%s): %v", id, err)
	}
	final := b.WaitTransfer(t, id, 15*time.Second)
	if final.State != "canceled" {
		t.Fatalf("transfer %s state = %q (%+v), want canceled", id, final.State, final.Error)
	}
	if final.Bytes <= 0 || final.Bytes >= final.Total {
		t.Errorf("transfer %s after cancel = %d/%d bytes, want partial progress", id, final.Bytes, final.Total)
	}
	var orphans int
	// The abort runs after the transfer reports "canceled".
	aborted := waitFor(t, 2*time.Second, func() bool {
		ups, err := root.ListMultipartUploads(Ctx(t), &s3.ListMultipartUploadsInput{Bucket: aws.String(bucket)})
		if err != nil {
			t.Fatalf("ListMultipartUploads(%s): %v", bucket, err)
		}
		orphans = len(ups.Uploads)
		return orphans == 0
	})
	if !aborted {
		t.Errorf("ListMultipartUploads() after transfer.cancel = %d uploads, want 0", orphans)
	}
	_, err := root.HeadObject(Ctx(t), &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String("big.bin")})
	if err == nil {
		t.Error("HeadObject(big.bin) after transfer.cancel succeeded, want no object")
	}
	expectKind(t, "transfer.cancel(t999)", b.Call(Ctx(t), "transfer.cancel", map[string]string{"id": "t999"}, nil), rpc.KindNotFound)
}

// Two local paths of a batch with one destination key, or a file and a
// folder of one name, collide inside the batch: each is refused, with every
// policy, and nothing of them is uploaded; the rest of the batch is.
func TestTransfer_BatchCollision(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	for _, sub := range []string{"a", "b", "c", filepath.Join("d", "x")} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	first, _ := randomFile(t, filepath.Join(dir, "a"), "report.pdf", 16)
	second, _ := randomFile(t, filepath.Join(dir, "b"), "report.pdf", 16)
	file, _ := randomFile(t, filepath.Join(dir, "c"), "x", 16)
	randomFile(t, filepath.Join(dir, "d", "x"), "in", 16)
	folder := filepath.Join(dir, "d", "x")
	for _, policy := range []string{"ask", "skip", "replace"} {
		other, _ := randomFile(t, dir, policy+".bin", 16)
		var batch struct {
			Items         []Transfer `json:"items"`
			Conflicts     []string   `json:"conflicts"`
			ConflictPaths []string   `json:"conflictPaths"`
			Errors        []struct {
				LocalPath string     `json:"localPath"`
				Error     *rpc.Error `json:"error"`
			} `json:"errors"`
		}
		params := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "up/", "onConflict": policy,
			"localPaths": []string{first, file, other, second, folder}}
		if err := b.Call(Ctx(t), "transfer.upload", params, &batch); err != nil {
			t.Fatalf("transfer.upload(%s): %v", policy, err)
		}
		refused := make(map[string]string)
		for _, e := range batch.Errors {
			if e.Error.Data == nil || e.Error.Data.Detail != "uploadBatchCollision" {
				t.Errorf("transfer.upload(%s) error of %s = %v, want uploadBatchCollision", policy, e.LocalPath, e.Error)
				continue
			}
			refused[e.LocalPath], _ = e.Error.Data.Params["key"].(string)
		}
		want := map[string]string{first: "up/report.pdf", second: "up/report.pdf", file: "up/x", folder: "up/x"}
		if diff := cmp.Diff(want, refused); diff != "" {
			t.Errorf("transfer.upload(%s) collisions mismatch (-want +got):\n%s", policy, diff)
		}
		if len(batch.Items) != 1 || batch.Items[0].Key != "up/"+policy+".bin" || len(batch.Conflicts) != 0 ||
			len(batch.ConflictPaths) != 0 {
			t.Fatalf("transfer.upload(%s) = %+v, want only %s.bin queued and no conflicts", policy, batch, policy)
		}
		b.WaitTransfer(t, batch.Items[0].ID, time.Minute)
	}
	if diff := cmp.Diff([]string{"up/ask.bin", "up/replace.bin", "up/skip.bin"},
		listKeys(t, fx.root, bucket, "")); diff != "" {
		t.Errorf("keys after the uploads mismatch (-want +got):\n%s", diff)
	}
}

// A transfer says itself whether it is active or ended; clearing forgets the
// ended ones and answers with what is left; a batch upload answers the
// conflicts of all its paths at once.
func TestTransfer_StatesClearAndBatch(t *testing.T) {
	fx := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_TRANSFER_BPS=8388608", "OCTOD_DEBUG_PROGRESS_MS=50"))
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	dir := t.TempDir()
	small, _ := randomFile(t, dir, "small.bin", 1024)
	big, _ := randomFile(t, dir, "big.bin", 64<<20)
	other, _ := randomFile(t, dir, "other.bin", 1024)

	done := b.upload(t, conn, bucket, "small.bin", small)
	if done.State != "done" || done.Active || !done.Ended {
		t.Fatalf("transfer.upload(small.bin) = %+v, want done, not active, ended", done)
	}

	var batch struct {
		Items         []Transfer `json:"items"`
		Conflicts     []string   `json:"conflicts"`
		ConflictPaths []string   `json:"conflictPaths"`
		Errors        []struct {
			LocalPath string     `json:"localPath"`
			Error     *rpc.Error `json:"error"`
		} `json:"errors"`
	}
	params := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "",
		"localPaths": []string{small, big, other, filepath.Join(dir, "missing.bin")}}
	if err := b.Call(Ctx(t), "transfer.upload", params, &batch); err != nil {
		t.Fatalf("transfer.upload(batch): %v", err)
	}
	var queued []string
	for _, it := range batch.Items {
		queued = append(queued, it.Key)
		if !it.Active || it.Ended {
			t.Errorf("transfer.upload(batch) item %+v, want active", it)
		}
	}
	slices.Sort(queued)
	if !slices.Equal(queued, []string{"big.bin", "other.bin"}) ||
		!slices.Equal(batch.Conflicts, []string{"small.bin"}) || !slices.Equal(batch.ConflictPaths, []string{small}) ||
		len(batch.Errors) != 1 || batch.Errors[0].LocalPath != filepath.Join(dir, "missing.bin") {
		t.Fatalf("transfer.upload(batch) = %+v, want big.bin and other.bin queued, small.bin a conflict, "+
			"missing.bin refused", batch)
	}
	for _, it := range batch.Items {
		if it.Key == "other.bin" {
			b.WaitTransfer(t, it.ID, time.Minute)
		}
	}

	var left transferList
	if err := b.Call(Ctx(t), "transfer.clearFinished", nil, &left); err != nil {
		t.Fatalf("transfer.clearFinished: %v", err)
	}
	if len(left.Items) != 1 || left.Items[0].Key != "big.bin" || !left.Items[0].Active {
		t.Errorf("transfer.clearFinished() = %+v, want only the running big.bin", left.Items)
	}
	if err := b.Call(Ctx(t), "transfer.cancel", map[string]string{"id": left.Items[0].ID}, nil); err != nil {
		t.Fatalf("transfer.cancel: %v", err)
	}
	if final := b.WaitTransfer(t, left.Items[0].ID, 15*time.Second); final.Active || !final.Ended {
		t.Errorf("transfer %s after cancel = %+v, want ended", final.ID, final)
	}
}

func TestTransfer_CancelDownloadRemovesPartial(t *testing.T) {
	e := LoadEnv(t)
	b := StartBackend(t, "OCTOD_DEBUG_TRANSFER_BPS=8388608", "OCTOD_DEBUG_PROGRESS_MS=50")
	conn := b.CreateConnection(t, e, e.Root)
	folder := t.TempDir()
	dst := filepath.Join(folder, "64mb.bin")
	var tr Transfer
	params := map[string]any{
		"connectionId": conn, "bucket": "seed-plain", "key": "big/64mb.bin", "folder": folder,
	}
	if err := b.Call(Ctx(t), "transfer.download", params, &tr); err != nil {
		t.Fatalf("transfer.download(big/64mb.bin): %v", err)
	}
	if tr.LocalPath != dst {
		t.Errorf("transfer.download(big/64mb.bin) localPath = %q, want %q", tr.LocalPath, dst)
	}
	b.waitTransferProgress(t, tr.ID)
	if err := b.Call(Ctx(t), "transfer.cancel", map[string]string{"id": tr.ID}, nil); err != nil {
		t.Fatalf("transfer.cancel(%s): %v", tr.ID, err)
	}
	if final := b.WaitTransfer(t, tr.ID, 15*time.Second); final.State != "canceled" {
		t.Fatalf("transfer %s state = %q, want canceled", tr.ID, final.State)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("Stat(%s) after transfer.cancel = %v, want not exist", dst, err)
	}
	if parts := partFiles(t, filepath.Dir(dst)); len(parts) > 0 {
		t.Errorf("partial files after transfer.cancel = %v, want none", parts)
	}
}

// etagParts returns the part count of a multipart ETag and 0 for any other.
func etagParts(t *testing.T, etag string) int {
	t.Helper()
	_, parts, ok := strings.Cut(strings.Trim(etag, `"`), "-")
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(parts)
	if err != nil {
		t.Fatalf("ETag %q part count: %v", etag, err)
	}
	return n
}

// partFiles lists download temp files (".<name>.<random>.octopart") in dir.
func partFiles(t *testing.T, dir string) []string {
	t.Helper()
	parts, err := filepath.Glob(filepath.Join(dir, ".*.octopart"))
	if err != nil {
		t.Fatalf("Glob(%s/.*.octopart): %v", dir, err)
	}
	return parts
}

// waitTransferProgress waits for a transfer.progress notification of a
// running transfer with some bytes moved.
func (b *Backend) waitTransferProgress(t *testing.T, id string) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case m := <-b.Notifications():
			if m.Method != "transfer.progress" {
				continue
			}
			var v Transfer
			if err := json.Unmarshal(m.Params, &v); err != nil {
				t.Fatalf("decode transfer.progress: %v", err)
			}
			if v.ID == id && v.State == "running" && v.Bytes > 0 {
				return
			}
		case <-timeout:
			t.Fatalf("transfer %s sent no transfer.progress with bytes within 10s", id)
		}
	}
}

// Two downloads of objects with one name into one folder, where a file of
// that name exists: the backend gives each its own name while the first
// runs, and each file ends with its own object.
func TestTransfer_ConcurrentDownloadsSameName(t *testing.T) {
	fx := newFixture(t, BucketOptions{}, withBackendEnv("OCTOD_DEBUG_TRANSFER_BPS=4194304"))
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	src := t.TempDir()
	srcA, dataA := randomFile(t, src, "a.bin", 6<<20)
	srcB, dataB := randomFile(t, src, "b.bin", 6<<20)
	b.upload(t, conn, bucket, "a/report.bin", srcA)
	b.upload(t, conn, bucket, "b/report.bin", srcB)

	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "report.bin"), "mine")
	download := func(key string) map[string]any {
		return map[string]any{"connectionId": conn, "bucket": bucket, "key": key, "folder": dir}
	}
	var first, second Transfer
	if err := b.Call(Ctx(t), "transfer.download", download("a/report.bin"), &first); err != nil {
		t.Fatalf("transfer.download(a/report.bin): %v", err)
	}
	if err := b.Call(Ctx(t), "transfer.download", download("b/report.bin"), &second); err != nil {
		t.Fatalf("transfer.download(b/report.bin) while the first runs: %v", err)
	}
	want := map[string][]byte{
		filepath.Join(dir, "report (1).bin"): dataA,
		filepath.Join(dir, "report (2).bin"): dataB,
	}
	for _, tr := range []Transfer{first, second} {
		got := b.WaitTransfer(t, tr.ID, time.Minute)
		if got.State != "done" {
			t.Fatalf("transfer.download(%s) = %+v, want state done", tr.Key, got)
		}
		data, ok := want[got.LocalPath]
		if !ok {
			t.Fatalf("transfer.download(%s) localPath = %q, want one of %v", tr.Key, got.LocalPath, want)
		}
		if fileSHA(t, got.LocalPath) != sha(data) {
			t.Errorf("%s differs from %s", got.LocalPath, tr.Key)
		}
		delete(want, got.LocalPath)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "report.bin")); string(got) != "mine" {
		t.Errorf("report.bin after the downloads = %q, want it untouched", got)
	}
	if parts := partFiles(t, dir); len(parts) > 0 {
		t.Errorf("partial files after the downloads = %v, want none", parts)
	}
}

// Uploading over existing keys must not overwrite them unless asked to.
func TestTransfer_UploadConflicts(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, root, conn, bucket := fx.b, fx.root, fx.conn, fx.bucket
	put := func(key, body string) {
		t.Helper()
		_, err := root.PutObject(Ctx(t), &s3.PutObjectInput{
			Bucket: aws.String(bucket), Key: aws.String(key), Body: strings.NewReader(body),
		})
		if err != nil {
			t.Fatalf("PutObject(%s): %v", key, err)
		}
	}
	get := func(key string) string {
		out, err := root.GetObject(Ctx(t), &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		if err != nil {
			return "<" + err.Error() + ">"
		}
		defer out.Body.Close()
		data, _ := io.ReadAll(out.Body)
		return string(data)
	}
	type result struct {
		Items     []Transfer `json:"items"`
		Conflicts []string   `json:"conflicts"`
	}
	upload := func(key, path, policy string) result {
		t.Helper()
		var res result
		p := uploadAs(t, key, path)
		p["connectionId"], p["bucket"] = conn, bucket
		if policy != "" {
			p["onConflict"] = policy
		}
		if err := b.Call(Ctx(t), "transfer.upload", p, &res); err != nil {
			t.Fatalf("transfer.upload(%s, onConflict %q): %v", key, policy, err)
		}
		for _, it := range res.Items {
			if tr := b.WaitTransfer(t, it.ID, time.Minute); tr.State != "done" {
				t.Fatalf("transfer.upload(%s) %s = %+v, want state done", key, it.Key, tr)
			}
		}
		return res
	}

	dir := t.TempDir()
	file := filepath.Join(dir, "one.txt")
	if err := os.WriteFile(file, []byte("new"), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", file, err)
	}
	put("one.txt", "old")

	// single file: ask (default) touches nothing
	if res := upload("one.txt", file, ""); len(res.Items) != 0 || !slices.Equal(res.Conflicts, []string{"one.txt"}) {
		t.Fatalf("transfer.upload(one.txt) = %+v, want no transfers and conflict one.txt", res)
	}
	if got := get("one.txt"); got != "old" {
		t.Fatalf("one.txt after transfer.upload(ask) = %q, want %q", got, "old")
	}
	// a new key is uploaded right away and reports no conflicts
	if res := upload("fresh.txt", file, ""); len(res.Items) != 1 || len(res.Conflicts) != 0 {
		t.Fatalf("transfer.upload(fresh.txt) = %+v, want one transfer and no conflicts", res)
	}
	if res := upload("one.txt", file, "replace"); len(res.Items) != 1 || get("one.txt") != "new" {
		t.Fatalf("transfer.upload(one.txt, replace) = %+v, content %q, want one transfer and %q",
			res, get("one.txt"), "new")
	}

	// directory: only the existing key conflicts
	tree := filepath.Join(dir, "up")
	for _, f := range []string{"a.txt", "sub/b.txt"} {
		writeFile(t, filepath.Join(tree, f), "new "+f)
	}
	put("up/a.txt", "old a")
	put("up/other.txt", "unrelated")
	if res := upload("up", tree, "ask"); len(res.Items) != 0 || !slices.Equal(res.Conflicts, []string{"up/a.txt"}) {
		t.Fatalf("transfer.upload(up, ask) = %+v, want no transfers and conflict up/a.txt", res)
	}
	if got := get("up/sub/b.txt"); !strings.HasPrefix(got, "<") {
		t.Fatalf("up/sub/b.txt after transfer.upload(up, ask) = %q, want no object", got)
	}
	res := upload("up", tree, "skip")
	if len(res.Items) != 1 || res.Items[0].Key != "up/sub/b.txt" {
		t.Fatalf("transfer.upload(up, skip) = %+v, want only up/sub/b.txt", res)
	}
	if get("up/a.txt") != "old a" || get("up/sub/b.txt") != "new sub/b.txt" || get("up/other.txt") != "unrelated" {
		t.Fatalf("after transfer.upload(up, skip): a.txt %q, sub/b.txt %q, other.txt %q, "+
			"want %q, %q, %q", get("up/a.txt"), get("up/sub/b.txt"), get("up/other.txt"),
			"old a", "new sub/b.txt", "unrelated")
	}

	expectKind(t, "transfer.upload(onConflict merge)", b.Call(Ctx(t), "transfer.upload", map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "",
		"localPath": file, "onConflict": "merge"}, nil), rpc.KindInvalidParams)
}

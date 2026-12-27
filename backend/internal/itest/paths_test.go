//go:build integration

package itest

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// The path scenarios: what every kind addressed by paths (FTP, testpaths)
// does through the browser, transfers, copies and jobs. Each takes the
// connections it works on; the tests of a kind create them.

// pathSide is a connection with paths as a scenario sees it: its id in the
// backend, its files opened directly (to set up and check what the scenario
// expects, not through the backend) and a scratch folder of the test in it.
type pathSide struct {
	conn  string
	files source.Files
	dir   string
}

// pathBrowse: the methods of S3 objects answer with paths as keys and
// folders as prefixes, without a bucket.
func pathBrowse(t *testing.T, b *Backend, s pathSide) {
	t.Helper()
	fa, da, c := s.files, s.dir, s.conn
	ref := func(extra map[string]any) map[string]any {
		extra["connectionId"] = c
		return extra
	}

	var folder struct {
		Key string `json:"key"`
	}
	if err := b.Call(Ctx(t), "object.createFolder", ref(map[string]any{"prefix": da + "/", "name": "new folder"}), &folder); err != nil {
		t.Fatalf("object.createFolder: %v", err)
	}
	// A path element is judged as a path: ".." would leave the folder.
	expectDetail(t, "object.createFolder(..)", b.Call(Ctx(t), "object.createFolder",
		ref(map[string]any{"prefix": da + "/", "name": ".."}), nil), rpc.KindValidation, "folderNameUnsupported")
	if folder.Key != da+"/new folder/" {
		t.Errorf("object.createFolder() key = %q", folder.Key)
	}
	expectKind(t, "object.list(with a bucket)",
		b.Call(Ctx(t), "object.list", ref(map[string]any{"bucket": "x", "prefix": ""}), nil), rpc.KindInvalidParams)

	// The backend names the files: the folder keeps its name and tree.
	local := filepath.Join(t.TempDir(), "up")
	want := ftpSource()
	writeTree(t, local, want)
	_, exclusive := fa.(source.ExclusiveWriter)
	res := b.ftpUpload(t, c, da, local, "")
	if !exclusive {
		if len(res.Items) != 0 || !res.RequiresReplace {
			t.Fatalf("unguarded upload should require confirmation: %+v", res)
		}
		res = b.ftpUpload(t, c, da, local, "replace")
	}
	if len(res.Items) != len(want) {
		t.Fatalf("transfer.upload(folder) = %d items, want %d", len(res.Items), len(want))
	}
	var uploaded []string
	for _, it := range res.Items {
		uploaded = append(uploaded, it.Key)
	}
	var wantKeys []string
	for p := range want {
		wantKeys = append(wantKeys, da+"/up/"+p)
	}
	slices.Sort(uploaded)
	slices.Sort(wantKeys)
	if diff := cmp.Diff(wantKeys, uploaded); diff != "" {
		t.Errorf("transfer.upload(folder) keys mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(want, ftpTree(t, fa, da+"/up")); diff != "" {
		t.Fatalf("server after the upload mismatch (-want +got):\n%s", diff)
	}
	prefixes, keys := b.ftpList(t, c, da+"/up/")
	if diff := cmp.Diff([]string{"sub/", "папка/"}, prefixes); diff != "" {
		t.Errorf("object.list() prefixes mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{".hidden", "a.txt", "b.txt", "big.bin"}, keys); diff != "" {
		t.Errorf("object.list() keys mismatch (-want +got):\n%s", diff)
	}
	// A search is the files whose path goes on with the text, as keys do:
	// the start of a name, at any depth, case and all.
	for search, wantFound := range map[string][]string{
		"b":            {"b.txt", "big.bin"},
		"B":            {},
		"sub":          {"sub/c.txt"},
		"папка/фа":     {"папка/файл 1.txt"},
		"папка/файл 1": {"папка/файл 1.txt"},
		"none/x":       {},
	} {
		var p listPage
		if err := b.Call(Ctx(t), "object.list", ref(map[string]any{"prefix": da + "/up/", "search": search}), &p); err != nil {
			t.Errorf("object.list(search %q): %v", search, err)
			continue
		}
		found := []string{}
		for _, o := range p.Objects {
			found = append(found, strings.TrimPrefix(o.Key, da+"/up/"))
		}
		if diff := cmp.Diff(wantFound, found); diff != "" || len(p.Prefixes) != 0 || !p.Complete {
			t.Errorf("object.list(search %q) = prefixes %q, complete %v, keys mismatch (-want +got):\n%s",
				search, p.Prefixes, p.Complete, diff)
		}
	}
	var usage struct {
		Objects int64 `json:"objects"`
		Bytes   int64 `json:"bytes"`
	}
	if err := b.Call(Ctx(t), "object.count", ref(map[string]any{"prefix": da + "/up/"}), &usage); err != nil {
		t.Fatalf("object.count: %v", err)
	}
	var wantBytes int64
	for _, v := range want {
		wantBytes += int64(len(v))
	}
	if usage.Objects != int64(len(want)) || usage.Bytes != wantBytes {
		t.Errorf("object.count() = %+v, want %d files of %d bytes", usage, len(want), wantBytes)
	}
	var head objectHead
	if err := b.Call(Ctx(t), "object.head", ref(map[string]any{"key": da + "/up/a.txt"}), &head); err != nil {
		t.Fatalf("object.head: %v", err)
	}
	if head.Size != int64(len(want["a.txt"])) {
		t.Errorf("object.head() = %+v", head)
	}

	// Existing files are asked about, skipped or replaced.
	if res := b.ftpUpload(t, c, da, local, ""); len(res.Items) != 0 || len(res.Conflicts) != len(want) {
		t.Errorf("transfer.upload(again) = %d items, %d conflicts; want 0 and %d", len(res.Items), len(res.Conflicts), len(want))
	}
	if res := b.ftpUpload(t, c, da, local, "skip"); len(res.Items) != 0 {
		t.Errorf("transfer.upload(skip) = %d items, want 0", len(res.Items))
	}
	writeFile(t, filepath.Join(local, "a.txt"), "alpha, replaced")
	if exclusive {
		if res := b.ftpUpload(t, c, da, local, "replace"); len(res.Items) != len(want) {
			t.Errorf("transfer.upload(replace) = %d items, want %d", len(res.Items), len(want))
		}
		want["a.txt"] = "alpha, replaced"
	} else {
		var refused ftpUploadResult
		err := b.Call(Ctx(t), "transfer.upload", ref(map[string]any{"prefix": da + "/up/", "localPath": filepath.Join(local, "a.txt"), "onConflict": "replace"}), &refused)
		if err != nil || len(refused.Items) != 1 {
			t.Fatalf("explicit replace request: %+v, %v", refused, err)
		}
		if result := b.WaitTransfer(t, refused.Items[0].ID, time.Minute); result.State != "failed" || result.Error == nil || result.Error.Kind() != rpc.KindAccessDenied {
			t.Fatalf("replace existing private file: %+v", result)
		}
	}
	if got := ftpGet(t, fa, da+"/up/a.txt"); got != want["a.txt"] {
		t.Errorf("a.txt after replace = %q", got)
	}

	into := t.TempDir()
	dst := filepath.Join(into, "big.bin")
	var tr Transfer
	if err := b.Call(Ctx(t), "transfer.download", ref(map[string]any{"key": da + "/up/big.bin", "folder": into}), &tr); err != nil {
		t.Fatalf("transfer.download: %v", err)
	}
	if got := b.WaitTransfer(t, tr.ID, time.Minute); got.State != "done" || got.Bytes != int64(len(want["big.bin"])) {
		t.Fatalf("download = %+v", got)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != want["big.bin"] {
		t.Fatalf("downloaded file = %d bytes, %v; want the uploaded one", len(data), err)
	}
	// The same name again gets a number; the first file stays.
	if err := b.Call(Ctx(t), "transfer.download", ref(map[string]any{"key": da + "/up/big.bin", "folder": into}), &tr); err != nil {
		t.Fatalf("transfer.download(again): %v", err)
	}
	if again := b.WaitTransfer(t, tr.ID, time.Minute); again.State != "done" || again.LocalPath != filepath.Join(into, "big (1).bin") {
		t.Errorf("transfer.download(again) = %+v, want done into big (1).bin", again)
	}
	expectKind(t, "transfer.download(missing)", b.Call(Ctx(t), "transfer.download",
		ref(map[string]any{"key": da + "/up/none", "folder": into}), nil), rpc.KindNotFound)
	// A folder comes down as a tree, one transfer per file.
	var tree folderDownload
	if err := b.Call(Ctx(t), "transfer.downloadFolder", ref(map[string]any{"prefix": da + "/up/", "folder": into}), &tree); err != nil {
		t.Fatalf("transfer.downloadFolder: %v", err)
	}
	if tree.LocalPath != filepath.Join(into, "up") || len(tree.Skipped) != 0 {
		t.Errorf("transfer.downloadFolder = %+v, want into up with nothing skipped", tree)
	}
	for _, it := range tree.Items {
		if got := b.WaitTransfer(t, it.ID, time.Minute); got.State != "done" {
			t.Errorf("transfer.downloadFolder %s = %+v, want done", it.Key, got)
		}
	}
	if data, err := os.ReadFile(filepath.Join(tree.LocalPath, "big.bin")); err != nil || string(data) != want["big.bin"] {
		t.Errorf("up/big.bin = %d bytes, %v; want the uploaded one", len(data), err)
	}

	// Copy through this computer and move on the server.
	b.ftpCopy(t, ref(map[string]any{"mode": "copy", "onConflict": "replace", "prefix": da + "/up/",
		"keys": []string{da + "/up/a.txt"}, "prefixes": []string{da + "/up/sub/"},
		"destPrefix": da + "/copy/"}))
	if diff := cmp.Diff(map[string]string{"a.txt": want["a.txt"], "sub/c.txt": "charlie"},
		ftpTree(t, fa, da+"/copy")); diff != "" {
		t.Errorf("copy mismatch (-want +got):\n%s", diff)
	}
	moved := b.ftpCopy(t, ref(map[string]any{"mode": "move", "onConflict": "replace", "prefix": da + "/up/",
		"keys": []string{da + "/up/b.txt"}, "prefixes": []string{da + "/up/папка/"},
		"destPrefix": da + "/moved/"}))
	if moved.Copied != 2 || moved.Deleted != 2 {
		t.Errorf("move = %+v, want 2 moved", moved)
	}
	if diff := cmp.Diff(map[string]string{"b.txt": "bravo", "папка/файл 1.txt": "юникод"},
		ftpTree(t, fa, da+"/moved")); diff != "" {
		t.Errorf("move mismatch (-want +got):\n%s", diff)
	}
	if prefixes, keys := b.ftpList(t, c, da+"/up/"); slices.Contains(prefixes, "папка/") || slices.Contains(keys, "b.txt") {
		t.Errorf("source after the move = %v %v, want b.txt and папка/ gone", prefixes, keys)
	}
	var chk struct {
		Reason string `json:"reason"`
	}
	if err := b.Call(Ctx(t), "copy.check", ref(map[string]any{"mode": "copy", "prefix": da + "/",
		"prefixes": []string{da + "/up/"}, "destPrefix": da + "/up/inside/"}), &chk); err != nil {
		t.Fatalf("copy.check: %v", err)
	}
	if chk.Reason != "copyIntoItself" {
		t.Errorf("copy.check(into itself) = %+v, want copyIntoItself", chk)
	}
	// A typed folder whose spelling would be a guess is refused with its reason.
	typed := func(dest string, isTyped bool) map[string]any {
		return ref(map[string]any{"mode": "copy", "prefix": da + "/up/", "keys": []string{da + "/up/a.txt"},
			"destPrefix": dest, "destTyped": isTyped})
	}
	for dest, want := range map[string]string{
		"/" + da + "/copy/":    "copyDestLeadingSlash",
		da + "//copy/":         "copyDestEmptyElement",
		da + "/../" + da + "/": "copyDestDotElement",
	} {
		chk.Reason = ""
		if err := b.Call(Ctx(t), "copy.check", typed(dest, true), &chk); err != nil || chk.Reason != want {
			t.Errorf("copy.check(typed %q) = %+v, %v; want %s", dest, chk, err, want)
		}
		_, err := b.startCopy(t, typed(dest, true), "")
		expectDetail(t, "copy.start(typed "+dest+")", err, rpc.KindValidation, want)
	}
	_, err := b.startCopy(t, typed("/"+da+"/copy/", false), "")
	expectKind(t, "copy.start(listed /"+da+"/copy/)", err, rpc.KindInvalidParams)

	// A storage that deletes only empty folders says so before the delete.
	_, limited := fa.(source.FolderDeleteChecker)
	var counted struct {
		Objects      int64  `json:"objects"`
		DeleteReason string `json:"deleteReason"`
	}
	if err := b.Call(Ctx(t), "object.count", ref(map[string]any{"prefix": da + "/copy/"}), &counted); err != nil {
		t.Fatalf("object.count(copy/): %v", err)
	}
	if wantReason := map[bool]string{true: "folderNotEmpty"}[limited]; counted.Objects != 2 ||
		counted.DeleteReason != wantReason {
		t.Errorf("object.count(copy/) = %+v, want 2 objects, deleteReason %q", counted, wantReason)
	}

	var del struct {
		Deleted int `json:"deleted"`
		Errors  []struct {
			Key    string `json:"key"`
			Detail string `json:"detail"`
		} `json:"errors"`
	}
	if err := b.Call(Ctx(t), "object.delete", ref(map[string]any{"keys": []string{da + "/up/.hidden"},
		"prefixes": []string{da + "/copy/", da + "/new folder/"}}), &del); err != nil {
		t.Fatalf("object.delete: %v", err)
	}
	remaining := []string{"moved/", "up/"}
	if _, remover := fa.(source.FolderRemover); remover != limited {
		t.Errorf("%T: FolderRemover %v, FolderDeleteChecker %v, want both or neither", fa, remover, limited)
	}
	if limited {
		if del.Deleted != 1 || len(del.Errors) != 1 || del.Errors[0].Key != da+"/copy/" ||
			del.Errors[0].Detail != "folderNotEmpty" {
			t.Errorf("delete nonempty folder: %+v, want copy/ refused with folderNotEmpty", del)
		}
		remaining = append([]string{"copy/"}, remaining...)
		if diff := cmp.Diff(map[string]string{"a.txt": want["a.txt"], "sub/c.txt": "charlie"}, ftpTree(t, fa, da+"/copy")); diff != "" {
			t.Error(diff)
		}
	} else if del.Deleted != 3 || len(del.Errors) != 0 {
		t.Errorf("object.delete() = %+v, want 3 files deleted", del)
	}
	prefixes, keys = b.ftpList(t, c, da+"/")
	if diff := cmp.Diff(remaining, prefixes); diff != "" || len(keys) != 0 {
		t.Errorf("scratch after the delete = %v %v (-want +got):\n%s", prefixes, keys, diff)
	}
}

// pathCancelUpload: a canceled upload leaves no partial file behind, and the
// connection keeps working. b paces transfers (OCTOD_DEBUG_TRANSFER_BPS).
func pathCancelUpload(t *testing.T, b *Backend, s pathSide) {
	t.Helper()
	big := filepath.Join(t.TempDir(), "big.bin")
	writeFile(t, big, strings.Repeat("x", 16<<20))
	var res ftpUploadResult
	if err := b.Call(Ctx(t), "transfer.upload", map[string]any{"connectionId": s.conn,
		"prefix": s.dir, "localPath": big, "onConflict": "replace"}, &res); err != nil || len(res.Items) != 1 {
		t.Fatalf("transfer.upload = %+v, %v", res, err)
	}
	id := res.Items[0].ID
	waitFor(t, 30*time.Second, func() bool {
		var l transferList
		_ = b.Call(Ctx(t), "transfer.list", nil, &l)
		for _, tr := range l.Items {
			if tr.ID == id && tr.Bytes > 0 {
				return true
			}
		}
		return false
	})
	if err := b.Call(Ctx(t), "transfer.cancel", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("transfer.cancel: %v", err)
	}
	if got := b.WaitTransfer(t, id, 30*time.Second); got.State != "canceled" {
		t.Fatalf("canceled upload = %+v", got)
	}
	if _, keys := b.ftpList(t, s.conn, s.dir+"/"); len(keys) != 0 {
		t.Errorf("server after the canceled upload = %v, want no file", keys)
	}
}

// pathSyncBetween: a sync from src to dst (different connections); a second
// dry run finds nothing to do, changes come through as adds, updates and
// deletes; then a filtered copy the other way round.
func pathSyncBetween(t *testing.T, b *Backend, src, dst pathSide) {
	t.Helper()
	fa, fb, da, db, ca, cb := src.files, dst.files, src.dir, dst.dir, src.conn, dst.conn
	want := ftpSource()
	for p, c := range want {
		ftpPut(t, fa, da+"/src/"+p, c)
	}
	j := b.createJob(t, "paths-sync", "sync", ftpEP(ca, da+"/src"), ftpEP(cb, db+"/dst"), nil)

	p := b.dryRun(t, j.ID)
	if p.Add != len(want) || p.Update+p.Delete != 0 {
		t.Fatalf("job.dryRun() = %+v, want %d adds", p, len(want))
	}
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" ||
		got.Run.Stats.Transfers != int64(len(want)) {
		t.Fatalf("job.run() = %+v, want done with %d transfers", got.Run, len(want))
	}
	if diff := cmp.Diff(want, ftpTree(t, fb, db+"/dst")); diff != "" {
		t.Fatalf("destination after the sync mismatch (-want +got):\n%s", diff)
	}
	if p := b.dryRun(t, j.ID); p.Add+p.Update+p.Delete != 0 || p.Same != len(want) {
		t.Fatalf("job.dryRun() after the sync = %+v, want nothing to do and %d same", p, len(want))
	}

	ftpPut(t, fa, da+"/src/a.txt", "alpha, changed")
	if err := fa.Remove(Ctx(t), da+"/src/b.txt"); err != nil {
		t.Fatal(err)
	}
	ftpPut(t, fa, da+"/src/new/d.txt", "delta")
	p = b.dryRun(t, j.ID)
	gotOps := map[string][]string{
		"add": items(p, "add"), "update": items(p, "update"), "delete": items(p, "delete"),
	}
	wantOps := map[string][]string{"add": {"new/d.txt"}, "update": {"a.txt"}, "delete": {"b.txt"}}
	if diff := cmp.Diff(wantOps, gotOps); diff != "" {
		t.Fatalf("job.dryRun() after changes mismatch (-want +got):\n%s", diff)
	}
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" || got.Run.Stats.Deletes != 1 {
		t.Fatalf("job.run() = %+v, want done with 1 delete", got.Run)
	}
	want["a.txt"], want["new/d.txt"] = "alpha, changed", "delta"
	delete(want, "b.txt")
	if diff := cmp.Diff(want, ftpTree(t, fb, db+"/dst")); diff != "" {
		t.Fatalf("destination after the second sync mismatch (-want +got):\n%s", diff)
	}
	if p := b.dryRun(t, j.ID); p.Add+p.Update+p.Delete != 0 {
		t.Fatalf("job.dryRun() after the second sync = %+v, want nothing to do", p)
	}

	// The other way round, into a folder of its own, with filters.
	back := b.createJob(t, "paths-sync-back", "copy", ftpEP(cb, db+"/dst"), ftpEP(ca, da+"/back"), nil)
	if err := b.Call(Ctx(t), "job.update", map[string]any{
		"id": back.ID, "name": back.Name, "mode": "copy",
		"source": ftpEP(cb, db+"/dst"), "dest": ftpEP(ca, da+"/back"),
		"filters": map[string]any{"include": []string{"*.txt"}, "exclude": []string{"new/**"}},
	}, nil); err != nil {
		t.Fatalf("job.update(filters): %v", err)
	}
	if got := b.runJob(t, back.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(back) = %+v", got.Run)
	}
	wantBack := map[string]string{"a.txt": "alpha, changed", "sub/c.txt": "charlie",
		"папка/файл 1.txt": "юникод"}
	if diff := cmp.Diff(wantBack, ftpTree(t, fa, da+"/back")); diff != "" {
		t.Errorf("source after the filtered copy back mismatch (-want +got):\n%s", diff)
	}
}

// pathCopyMoveWithLocal: copy and move between a connection and a local
// folder, both ways, and a move from one connection to another; a move
// empties its source.
func pathCopyMoveWithLocal(t *testing.T, b *Backend, a, c pathSide) {
	t.Helper()
	fa, fb, da, db, ca, cb := a.files, c.files, a.dir, c.dir, a.conn, c.conn
	want := ftpSource()
	for p, c := range want {
		ftpPut(t, fa, da+"/src/"+p, c)
	}

	down := t.TempDir()
	j := b.createJob(t, "down", "copy", ftpEP(ca, da+"/src"), local(down), nil)
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(copy to local) = %+v", got.Run)
	}
	if diff := cmp.Diff(want, localTree(t, down)); diff != "" {
		t.Fatalf("local folder after the copy mismatch (-want +got):\n%s", diff)
	}

	j = b.createJob(t, "up", "move", local(down), ftpEP(cb, db+"/moved"), nil)
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(move to the connection) = %+v", got.Run)
	}
	if diff := cmp.Diff(want, ftpTree(t, fb, db+"/moved")); diff != "" {
		t.Fatalf("second connection after the move mismatch (-want +got):\n%s", diff)
	}
	if left := localTree(t, down); len(left) != 0 {
		t.Errorf("local folder after the move = %v, want empty", left)
	}

	j = b.createJob(t, "across", "move", ftpEP(cb, db+"/moved"), ftpEP(ca, da+"/arrived"), nil)
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(move between connections) = %+v", got.Run)
	}
	if diff := cmp.Diff(want, ftpTree(t, fa, da+"/arrived")); diff != "" {
		t.Fatalf("first connection after the move mismatch (-want +got):\n%s", diff)
	}
	if left := ftpTree(t, fb, db+"/moved"); len(left) != 0 {
		t.Errorf("second connection after the move away = %v, want no files", left)
	}
}

// pathBackslashFolder: a job at a folder whose name has a "\", given as its
// listing names it, works on that folder and not on the folders "\" would
// split it into; the same path typed is the nested folder.
func pathBackslashFolder(t *testing.T, b *Backend, s pathSide) {
	t.Helper()
	literal, nested := s.dir+`/reports\2026`, s.dir+"/reports/2026"
	ftpPut(t, s.files, literal+"/literal.txt", "literal")
	ftpPut(t, s.files, nested+"/nested.txt", "nested")

	var page listPage
	if err := b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": s.conn, "prefix": s.dir + "/"}, &page); err != nil {
		t.Fatalf("object.list: %v", err)
	}
	if !slices.Contains(page.Prefixes, literal+"/") {
		t.Fatalf("object.list prefixes = %q, want %q among them", page.Prefixes, literal+"/")
	}

	down := t.TempDir()
	j := b.createJob(t, "listed", "copy", ftpEP(s.conn, literal+"/"), local(down), nil)
	if got := j.Source.Prefix; got != literal+"/" {
		t.Fatalf("job.create source prefix = %q, want the listed %q", got, literal+"/")
	}
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(listed folder) = %+v", got.Run)
	}
	if diff := cmp.Diff(map[string]string{"literal.txt": "literal"}, localTree(t, down)); diff != "" {
		t.Errorf("local folder after the copy of the listed folder mismatch (-want +got):\n%s", diff)
	}

	typed := ftpEP(s.conn, literal)
	typed["prefixTyped"] = true
	down = t.TempDir()
	j = b.createJob(t, "typed", "copy", typed, local(down), nil)
	if got := j.Source.Prefix; got != nested+"/" {
		t.Fatalf("job.create source prefix = %q, want the typed path as %q", got, nested+"/")
	}
	if got := b.runJob(t, j.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(typed path) = %+v", got.Run)
	}
	if diff := cmp.Diff(map[string]string{"nested.txt": "nested"}, localTree(t, down)); diff != "" {
		t.Errorf("local folder after the copy of the typed path mismatch (-want +got):\n%s", diff)
	}
}

// pathSyncWithS3: to S3 and back, the sync between kinds keeps the content,
// and a second dry run finds nothing to do.
func pathSyncWithS3(t *testing.T, fx fixture, a, c pathSide) {
	t.Helper()
	b := fx.b
	fa, fb, da, db, ca, cb := a.files, c.files, a.dir, c.dir, a.conn, c.conn
	want := ftpSource()
	for p, c := range want {
		ftpPut(t, fa, da+"/src/"+p, c)
	}

	up := b.createJob(t, "paths-s3", "sync", ftpEP(ca, da+"/src"), bucketEP(fx.conn, fx.bucket, "from-paths"), nil)
	if got := b.runJob(t, up.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(to s3) = %+v", got.Run)
	}
	keys := listKeys(t, fx.root, fx.bucket, "from-paths/")
	wantKeys := make([]string, 0, len(want))
	for p := range want {
		wantKeys = append(wantKeys, p)
	}
	slices.Sort(wantKeys)
	slices.Sort(keys)
	if diff := cmp.Diff(wantKeys, keys); diff != "" {
		t.Fatalf("bucket after the sync mismatch (-want +got):\n%s", diff)
	}
	if p := b.dryRun(t, up.ID); p.Add+p.Update+p.Delete != 0 {
		t.Fatalf("job.dryRun(to s3) after the sync = %+v, want nothing to do", p)
	}

	down := b.createJob(t, "s3-paths", "sync", bucketEP(fx.conn, fx.bucket, "from-paths"), ftpEP(cb, db+"/from-s3"), nil)
	if got := b.runJob(t, down.ID, 2*time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(s3 to the connection) = %+v", got.Run)
	}
	if diff := cmp.Diff(want, ftpTree(t, fb, db+"/from-s3")); diff != "" {
		t.Fatalf("connection after the sync from S3 mismatch (-want +got):\n%s", diff)
	}
	if p := b.dryRun(t, down.ID); p.Add+p.Update+p.Delete != 0 {
		t.Fatalf("job.dryRun(s3 to the connection) after the sync = %+v, want nothing to do", p)
	}
}

// pathJobChecks: nested folders of one storage are refused, also through
// two connections (same is a second connection to the storage of a, with
// its files and scratch folder); a sync from an emptied folder is flagged
// before it deletes.
func pathJobChecks(t *testing.T, b *Backend, a, same pathSide) {
	t.Helper()
	fa, da, ca, ca2 := a.files, a.dir, a.conn, same.conn
	var res struct {
		OK     bool   `json:"ok"`
		Field  string `json:"field"`
		Reason string `json:"reason"`
	}
	if err := b.Call(Ctx(t), "job.validate", map[string]any{"name": "n", "mode": "sync",
		"source": ftpEP(ca, da), "dest": ftpEP(ca2, da+"/inside")}, &res); err != nil {
		t.Fatalf("job.validate: %v", err)
	}
	if res.OK || res.Reason != "jobOverlap" {
		t.Errorf("job.validate(nested in one storage) = %+v, want jobOverlap", res)
	}
	expectDetail(t, "job.create(path outside)", b.Call(Ctx(t), "job.create", map[string]any{
		"name": "n", "mode": "copy", "source": local(t.TempDir()), "dest": ftpEP(ca, "../x")}, nil),
		rpc.KindValidation, "jobPathOutside")

	ftpPut(t, fa, da+"/dst/keep.txt", "k")
	if err := fa.Mkdir(Ctx(t), da+"/empty"); err != nil {
		t.Fatal(err)
	}
	j := b.createJob(t, "empty", "sync", ftpEP(ca, da+"/empty"), ftpEP(ca, da+"/dst"), nil)
	if p := b.dryRun(t, j.ID); !p.SourceEmpty || p.Delete != 1 {
		t.Errorf("job.dryRun(empty source) = %+v, want sourceEmpty with 1 delete", p)
	}
	if !bytes.Equal([]byte(ftpGet(t, fa, da+"/dst/keep.txt")), []byte("k")) {
		t.Error("a dry run changed the destination")
	}
}

// pathLoginAgainstRoot: a connection starting in the login folder (home,
// which the server logs into at login, an absolute folder on the server) and
// one whose root is set to a folder in it (made by rooted) reach the same
// files. Only the server knows the login folder, so such jobs are saved,
// but their dry runs are refused; a folder that only shares the start of
// a name is not nested.
func pathLoginAgainstRoot(t *testing.T, b *Backend, home pathSide, login string, rooted func(root string) string) {
	t.Helper()
	fa, da := home.files, home.dir
	ftpPut(t, fa, da+"/b/x.txt", "x")
	ftpPut(t, fa, da+"/bc/y.txt", "y")
	inside := rooted(strings.TrimSuffix(login, "/") + "/" + da + "/b")
	for _, tt := range []struct {
		name     string
		src, dst map[string]any
	}{
		{name: "login folder into the root", src: ftpEP(home.conn, da), dst: ftpEP(inside, "")},
		{name: "root into the login folder", src: ftpEP(inside, ""), dst: ftpEP(home.conn, da+"/b/sub")},
		{name: "same folder", src: ftpEP(home.conn, da+"/b"), dst: ftpEP(inside, "")},
	} {
		j := b.createJob(t, tt.name, "sync", tt.src, tt.dst, nil)
		expectDetail(t, "job.dryRun("+tt.name+")",
			b.Call(Ctx(t), "job.dryRun", map[string]string{"id": j.ID}, nil),
			rpc.KindValidation, "jobOverlap")
	}
	j := b.createJob(t, "sibling", "sync", ftpEP(home.conn, da+"/bc"), ftpEP(inside, ""), nil)
	if p := b.dryRun(t, j.ID); p.Add != 1 || p.Delete != 1 {
		t.Errorf("job.dryRun(%s/bc into %s/b) = %+v, want 1 add and 1 delete", da, da, p)
	}
}

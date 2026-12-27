// Package sourcetest checks that a kind's source.Files keeps the contract the
// core relies on. Every kind with Files runs RunFiles in its tests.
package sourcetest

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// NewFiles opens a Files whose root is a new, empty folder.
type NewFiles func(t *testing.T) source.Files

// Option adds to RunFiles what only the kind can provide; a check that needs
// an option the kind did not pass is reported as skipped.
type Option interface {
	apply(*options)
}

type options struct {
	noReplace     bool
	emptyDirsOnly bool
	sameRoot      func(t *testing.T, f source.Files) source.Files
	denied        NewFiles
	lock          func(t *testing.T, f source.Files)
	symlink       func(t *testing.T, f source.Files, link, target string)
}

type limitedReplacement struct{}

func (limitedReplacement) apply(o *options)               { o.noReplace = true }
func (limitedReplacement) applyObjects(o *objectsOptions) { o.noReplace = true }
func WithoutFileReplacement() limitedReplacement          { return limitedReplacement{} }

type emptyDirsOnly struct{}

func (emptyDirsOnly) apply(o *options)               { o.emptyDirsOnly = true }
func (emptyDirsOnly) applyObjects(o *objectsOptions) { o.emptyDirsOnly = true }
func WithEmptyDirectoryRemovalOnly() emptyDirsOnly   { return emptyDirsOnly{} }

type sameRootOption func(t *testing.T, f source.Files) source.Files

func (o sameRootOption) apply(opts *options) { opts.sameRoot = o }

// WithSameRoot gives another Files on the root of f, as a second operation of
// the same connection opens one: the concurrent folder creation check runs
// two of them at once.
func WithSameRoot(open func(t *testing.T, f source.Files) source.Files) Option {
	return sameRootOption(open)
}

type deniedOption NewFiles

func (o deniedOption) apply(opts *options) { opts.denied = NewFiles(o) }

// WithDenied opens a Files whose root the user may read but not change (a
// read-only folder), to check that the kind reports ErrPermission. It skips
// the test itself where it cannot make such a folder.
func WithDenied(newDenied NewFiles) Option { return deniedOption(newDenied) }

type lockOption func(t *testing.T, f source.Files)

func (o lockOption) apply(opts *options) { opts.lock = o }

// WithLock makes the root of f a folder that takes no new file while its
// files may still be changed (a read-only folder), until the test ends: a
// write over a file there has no room for a temporary file, and must
// refuse instead of writing the file in place. It skips the test itself
// where it cannot make such a folder.
func WithLock(lock func(t *testing.T, f source.Files)) Option { return lockOption(lock) }

type symlinkOption func(t *testing.T, f source.Files, link, target string)

func (o symlinkOption) apply(opts *options) { opts.symlink = o }

// WithSymlink makes a symbolic link at the path link of f that points to
// target, a path relative to the folder of link, by means outside the kind
// where it has none (the folder of a test server). It skips the test itself
// where it cannot make one.
func WithSymlink(symlink func(t *testing.T, f source.Files, link, target string)) Option {
	return symlinkOption(symlink)
}

// RunFiles runs the contract checks, each on a Files from newFiles.
func RunFiles(t *testing.T, newFiles NewFiles, opts ...Option) {
	var o options
	for _, opt := range opts {
		opt.apply(&o)
	}
	tests := []struct {
		name string
		// open is where the check gets its Files from, newFiles by default.
		open NewFiles
		run  func(t *testing.T, f source.Files)
	}{
		{name: "EmptyRoot", run: testEmptyRoot},
		{name: "WriteRead", run: testWriteRead},
		{name: "EmptyFile", run: testEmptyFile},
		{name: "LargeFile", run: testLargeFile},
		{name: "Overwrite", run: o.testOverwrite},
		{name: "Mkdir", run: testMkdir},
		{name: "ConcurrentMkdir", run: o.testConcurrentMkdir},
		{name: "Names", run: testNames},
		{name: "SpecialNames", run: testSpecialNames},
		{name: "BackslashNames", run: testBackslashNames},
		{name: "OpenBeyondEnd", run: testOpenBeyondEnd},
		{name: "ListOfFile", run: testListOfFile},
		{name: "PermissionDenied", open: o.denied, run: o.testPermissionDenied},
		{name: "NotFound", run: testNotFound},
		{name: "Remove", run: testRemove},
		{name: "Rename", run: testRename},
		{name: "RenameOntoExisting", run: testRenameOntoExisting},
		{name: "ModTime", run: testModTime},
		{name: "PathOutside", run: testPathOutside},
		{name: "CanceledWrite", run: testCanceledWrite},
		{name: "FailedReplace", run: testFailedReplace},
		{name: "ReplaceInLockedFolder", run: o.testReplaceInLockedFolder},
		{name: "ReadWhileWrite", run: testReadWhileWrite},
		{name: "RemoveAll", run: o.testRemoveAll},
		{name: "CopyTree", run: testCopyTree},
		{name: "Walk", run: testWalk},
		{name: "Symlinks", run: o.testSymlinks},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			open := newFiles
			if tt.open != nil {
				open = tt.open
			}
			f := open(t)
			t.Cleanup(func() {
				if err := f.Close(); err != nil {
					t.Errorf("Close() = %v", err)
				}
			})
			tt.run(t, f)
		})
	}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)
	return c
}

func write(t *testing.T, f source.Files, p string, data []byte) {
	t.Helper()
	if err := f.Write(ctx(t), p, bytes.NewReader(data)); err != nil {
		t.Fatalf("Write(%q) = %v", p, err)
	}
}

func mkdir(t *testing.T, f source.Files, p string) {
	t.Helper()
	if err := f.Mkdir(ctx(t), p); err != nil {
		t.Fatalf("Mkdir(%q) = %v", p, err)
	}
}

func read(t *testing.T, f source.Files, p string, offset int64) []byte {
	t.Helper()
	r, err := f.Open(ctx(t), p, offset)
	if err != nil {
		t.Fatalf("Open(%q, %d) = %v", p, offset, err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("read %q: %v", p, err)
	}
	return data
}

func stat(t *testing.T, f source.Files, p string) source.Entry {
	t.Helper()
	e, err := f.Stat(ctx(t), p)
	if err != nil {
		t.Fatalf("Stat(%q) = %v", p, err)
	}
	return e
}

// names lists dir as "name" for files and "name/" for folders, sorted.
func names(t *testing.T, f source.Files, dir string) []string {
	t.Helper()
	es, err := f.List(ctx(t), dir)
	if err != nil {
		t.Fatalf("List(%q) = %v", dir, err)
	}
	out := make([]string, 0, len(es))
	for _, e := range es {
		if source.ParentPath(e.Path) != dir {
			t.Errorf("List(%q) has %q, not directly in the folder", dir, e.Path)
		}
		n := e.Name()
		if e.IsDir {
			n += "/"
		}
		out = append(out, n)
	}
	slices.Sort(out)
	return out
}

func wantNames(t *testing.T, f source.Files, dir string, want ...string) {
	t.Helper()
	slices.Sort(want)
	if got := names(t, f, dir); !slices.Equal(got, want) {
		t.Errorf("List(%q) = %q, want %q", dir, got, want)
	}
}

func wantErr(t *testing.T, op string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Errorf("%s = %v, want %v", op, err, want)
	}
}

func testEmptyRoot(t *testing.T, f source.Files) {
	wantNames(t, f, "")
	if e := stat(t, f, ""); !e.IsDir {
		t.Errorf("Stat(root) = %+v, want a folder", e)
	}
}

func testWriteRead(t *testing.T, f source.Files) {
	write(t, f, "a.txt", []byte("hello, world"))
	if got := string(read(t, f, "a.txt", 0)); got != "hello, world" {
		t.Errorf("read = %q", got)
	}
	if got := string(read(t, f, "a.txt", 7)); got != "world" {
		t.Errorf("read from 7 = %q", got)
	}
	e := stat(t, f, "a.txt")
	if e.Path != "a.txt" || e.IsDir || e.Size != 12 {
		t.Errorf("Stat = %+v, want file a.txt of 12 bytes", e)
	}
	es, err := f.List(ctx(t), "")
	if err != nil || len(es) != 1 || es[0].Size != 12 || es[0].Path != "a.txt" {
		t.Errorf("List = %+v, %v; want a.txt of 12 bytes", es, err)
	}
}

func testEmptyFile(t *testing.T, f source.Files) {
	write(t, f, "empty", nil)
	if e := stat(t, f, "empty"); e.Size != 0 || e.IsDir {
		t.Errorf("Stat = %+v, want an empty file", e)
	}
	if got := read(t, f, "empty", 0); len(got) != 0 {
		t.Errorf("read = %d bytes, want 0", len(got))
	}
}

func testLargeFile(t *testing.T, f source.Files) {
	data := make([]byte, 5<<20+123)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	write(t, f, "big.bin", data)
	if e := stat(t, f, "big.bin"); e.Size != int64(len(data)) {
		t.Errorf("Stat size = %d, want %d", e.Size, len(data))
	}
	if got := read(t, f, "big.bin", 0); !bytes.Equal(got, data) {
		t.Errorf("read back %d bytes, differs from the %d written", len(got), len(data))
	}
	if got := read(t, f, "big.bin", 3<<20); !bytes.Equal(got, data[3<<20:]) {
		t.Errorf("read from 3 MiB: %d bytes, differs", len(got))
	}
}

func (o options) testOverwrite(t *testing.T, f source.Files) {
	write(t, f, "a.txt", []byte("a long first version"))
	if o.noReplace {
		wantErr(t, "replace", f.Write(ctx(t), "a.txt", strings.NewReader("short")), source.ErrPermission)
		if got := string(read(t, f, "a.txt", 0)); got != "a long first version" {
			t.Fatalf("replacement changed the original: %q", got)
		}
		return
	}
	write(t, f, "a.txt", []byte("short"))
	if got := string(read(t, f, "a.txt", 0)); got != "short" {
		t.Errorf("read = %q, want the second version", got)
	}
	if e := stat(t, f, "a.txt"); e.Size != 5 {
		t.Errorf("size = %d, want 5", e.Size)
	}
}

func testMkdir(t *testing.T, f source.Files) {
	mkdir(t, f, "x/y/z")
	mkdir(t, f, "x/y") // exists
	wantNames(t, f, "", "x/")
	wantNames(t, f, "x", "y/")
	wantNames(t, f, "x/y", "z/")
	if e := stat(t, f, "x/y"); !e.IsDir || e.Path != "x/y" {
		t.Errorf("Stat(x/y) = %+v, want folder x/y", e)
	}
	write(t, f, "x/file", []byte("1"))
	wantErr(t, "Mkdir(over a file)", f.Mkdir(ctx(t), "x/file"), source.ErrExists)
}

func testNames(t *testing.T, f source.Files) {
	dir := "папка с пробелом"
	file := source.JoinPath(dir, "файл №1 (копия) & 'x'.txt")
	mkdir(t, f, dir)
	write(t, f, file, []byte("unicode"))
	wantNames(t, f, dir, "файл №1 (копия) & 'x'.txt")
	if got := string(read(t, f, file, 0)); got != "unicode" {
		t.Errorf("read = %q", got)
	}
	write(t, f, ".hidden", []byte("h"))
	wantNames(t, f, "", ".hidden", dir+"/")
}

// Copies run in parallel and make the same folders through several Files of
// one connection: all of them must succeed (vsftpd answers the loser of the
// race with 550).
func (o options) testConcurrentMkdir(t *testing.T, f source.Files) {
	if o.sameRoot == nil {
		t.Skip("the kind passed no WithSameRoot")
	}
	g := o.sameRoot(t, f)
	t.Cleanup(func() { _ = g.Close() })
	const rounds = 20
	for i := range rounds {
		dir := source.JoinPath("race", strconv.Itoa(i), "a", "b")
		start := make(chan struct{})
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for n, files := range []source.Files{f, g} {
			wg.Go(func() {
				<-start
				errs[n] = files.Mkdir(ctx(t), dir)
			})
		}
		close(start)
		wg.Wait()
		for n, err := range errs {
			if err != nil {
				t.Errorf("Mkdir(%q) of Files %d, racing another = %v, want nil", dir, n, err)
			}
		}
	}
	wantNames(t, f, "race/"+strconv.Itoa(rounds-1)+"/a", "b/")
}

// namesWithSyntax are written as files and as folders: characters that a URL
// or a shell treats specially, spaces inside and at the edges, non-ASCII.
var namesWithSyntax = []string{
	"#hash", "a#b", "%41", "100%", "50% off #1", "a b", "two  spaces", " lead", "trail ", " both ",
	"Ünïcödé", "日本語 файл", "emoji 😀",
}

func testSpecialNames(t *testing.T, f source.Files) {
	mkdir(t, f, "dirs")
	var wantFiles, wantDirs []string
	for _, n := range namesWithSyntax {
		write(t, f, n, []byte("file "+n))
		wantFiles = append(wantFiles, n)
		dir := source.JoinPath("dirs", n)
		mkdir(t, f, dir)
		write(t, f, source.JoinPath(dir, n), []byte("in "+n))
		wantDirs = append(wantDirs, n+"/")
	}
	wantNames(t, f, "", append(wantFiles, "dirs/")...)
	wantNames(t, f, "dirs", wantDirs...)
	for _, n := range namesWithSyntax {
		if got := string(read(t, f, n, 0)); got != "file "+n {
			t.Errorf("read(%q) = %q", n, got)
		}
		if e := stat(t, f, n); e.Path != n || e.IsDir {
			t.Errorf("Stat(%q) = %+v, want that file", n, e)
		}
		dir := source.JoinPath("dirs", n)
		if e := stat(t, f, dir); e.Path != dir || !e.IsDir {
			t.Errorf("Stat(%q) = %+v, want that folder", dir, e)
		}
		wantNames(t, f, dir, n)
		if got := string(read(t, f, source.JoinPath(dir, n), 0)); got != "in "+n {
			t.Errorf("read(%q in its folder) = %q", n, got)
		}
	}
	c := ctx(t)
	if err := f.Rename(c, " lead", "moved #%"); err != nil {
		t.Fatalf("Rename(%q) = %v", " lead", err)
	}
	if got := string(read(t, f, "moved #%", 0)); got != "file  lead" {
		t.Errorf("renamed file = %q", got)
	}
	if err := f.Remove(c, "trail "); err != nil {
		t.Errorf("Remove(%q) = %v", "trail ", err)
	}
	_, err := f.Stat(c, "trail ")
	wantErr(t, "Stat(removed name with a trailing space)", err, source.ErrNotFound)
}

// testBackslashNames: "\" is a character of a name on servers of paths. The
// path a listing gives reaches that entry, never the one in the folder of
// the same name.
func testBackslashNames(t *testing.T, f source.Files) {
	const name, moved = `reports\2026`, `moved\2026`
	mkdir(t, f, "reports")
	write(t, f, "reports/2026", []byte("nested"))
	write(t, f, name, []byte("literal"))
	wantNames(t, f, "", name, "reports/")
	wantNames(t, f, "reports", "2026")
	es, err := f.List(ctx(t), "")
	if err != nil {
		t.Fatalf("List = %v", err)
	}
	listed := ""
	for _, e := range es {
		if !e.IsDir {
			listed = e.Path
		}
	}
	if listed != name {
		t.Fatalf("List has the file as %q, want %q", listed, name)
	}
	if e := stat(t, f, listed); e.Path != name || e.Size != int64(len("literal")) {
		t.Errorf("Stat(%q) = %+v, want that file", listed, e)
	}
	if got := string(read(t, f, listed, 0)); got != "literal" {
		t.Errorf("read(%q) = %q, want %q", listed, got, "literal")
	}
	c := ctx(t)
	if err := f.Rename(c, listed, moved); err != nil {
		t.Fatalf("Rename(%q) = %v", listed, err)
	}
	wantNames(t, f, "", moved, "reports/")
	if err := f.Remove(c, moved); err != nil {
		t.Errorf("Remove(%q) = %v", moved, err)
	}
	wantErr(t, "Remove(removed name with a backslash)", f.Remove(c, moved), source.ErrNotFound)
	if got := string(read(t, f, "reports/2026", 0)); got != "nested" {
		t.Errorf("reports/2026 = %q, want it kept", got)
	}

	mkdir(t, f, `dir\sub`)
	write(t, f, `dir\sub/in`, []byte("in"))
	wantNames(t, f, "", `dir\sub/`, "reports/")
	wantNames(t, f, `dir\sub`, "in")
}

// The core reads from offset 0 and, resuming, from the size of what it has;
// reading from the end gives nothing, from beyond it never gives data.
func testOpenBeyondEnd(t *testing.T, f source.Files) {
	write(t, f, "five", []byte("12345"))
	if got := read(t, f, "five", 5); len(got) != 0 {
		t.Errorf("read from the end = %q, want nothing", got)
	}
	r, err := f.Open(ctx(t), "five", 100)
	if err != nil {
		return
	}
	defer r.Close()
	if got, err := io.ReadAll(r); err == nil && len(got) != 0 {
		t.Errorf("read from offset 100 of 5 bytes = %q, want an error or nothing", got)
	}
}

func testListOfFile(t *testing.T, f source.Files) {
	write(t, f, "file.txt", []byte("1"))
	es, err := f.List(ctx(t), "file.txt")
	if err == nil {
		t.Fatalf("List(a file) = %+v, nil; want an error", es)
	}
	if len(es) != 0 {
		t.Errorf("List(a file) = %+v with %v, want no entries", es, err)
	}
	if errors.Is(err, source.ErrPermission) {
		t.Errorf("List(a file) = %v, want a refusal that is not a permission one", err)
	}
}

func (o options) testPermissionDenied(t *testing.T, f source.Files) {
	if o.denied == nil {
		t.Skip("the kind passed no WithDenied")
	}
	c := ctx(t)
	wantErr(t, "Write(into a read-only folder)", f.Write(c, "new.txt", strings.NewReader("x")), source.ErrPermission)
	wantErr(t, "Mkdir(in a read-only folder)", f.Mkdir(c, "new"), source.ErrPermission)
	wantNames(t, f, "")
}

func testNotFound(t *testing.T, f source.Files) {
	c := ctx(t)
	_, err := f.Stat(c, "missing")
	wantErr(t, "Stat", err, source.ErrNotFound)
	_, err = f.Open(c, "missing", 0)
	wantErr(t, "Open", err, source.ErrNotFound)
	_, err = f.List(c, "missing")
	wantErr(t, "List", err, source.ErrNotFound)
	wantErr(t, "Remove", f.Remove(c, "missing"), source.ErrNotFound)
	wantErr(t, "Rename", f.Rename(c, "missing", "other"), source.ErrNotFound)
	_, err = f.Stat(c, "missing/deeper")
	wantErr(t, "Stat(deeper)", err, source.ErrNotFound)
}

func testRemove(t *testing.T, f source.Files) {
	write(t, f, "a.txt", []byte("1"))
	mkdir(t, f, "empty")
	mkdir(t, f, "full")
	write(t, f, "full/b.txt", []byte("2"))
	c := ctx(t)
	if err := f.Remove(c, "a.txt"); err != nil {
		t.Errorf("Remove(file) = %v", err)
	}
	if err := f.Remove(c, "empty"); err != nil {
		t.Errorf("Remove(empty folder) = %v", err)
	}
	wantErr(t, "Remove(full folder)", f.Remove(c, "full"), source.ErrNotEmpty)
	wantNames(t, f, "", "full/")
}

func testRename(t *testing.T, f source.Files) {
	write(t, f, "a.txt", []byte("1"))
	mkdir(t, f, "dir/sub")
	write(t, f, "dir/sub/b.txt", []byte("22"))
	mkdir(t, f, "target")
	c := ctx(t)
	if err := f.Rename(c, "a.txt", "target/renamed.txt"); err != nil {
		t.Fatalf("Rename(file) = %v", err)
	}
	if err := f.Rename(c, "dir", "target/dir2"); err != nil {
		t.Fatalf("Rename(folder) = %v", err)
	}
	wantNames(t, f, "", "target/")
	wantNames(t, f, "target", "dir2/", "renamed.txt")
	if got := string(read(t, f, "target/dir2/sub/b.txt", 0)); got != "22" {
		t.Errorf("moved file = %q", got)
	}
}

func testRenameOntoExisting(t *testing.T, f source.Files) {
	write(t, f, "src.txt", []byte("source"))
	write(t, f, "dst.txt", []byte("destination"))
	c := ctx(t)
	if err := f.Rename(c, "src.txt", "dst.txt"); err != nil {
		if got := string(read(t, f, "src.txt", 0)); got != "source" {
			t.Errorf("src.txt after the refused rename = %q, want it kept", got)
		}
		if got := string(read(t, f, "dst.txt", 0)); got != "destination" {
			t.Errorf("dst.txt after the refused rename = %q, want it kept", got)
		}
	} else {
		if got := string(read(t, f, "dst.txt", 0)); got != "source" {
			t.Errorf("dst.txt after the rename = %q, want the source", got)
		}
		_, err := f.Stat(c, "src.txt")
		wantErr(t, "Stat(src.txt after the rename)", err, source.ErrNotFound)
	}

	// What the core does to replace a file where the rename refuses to:
	// the target stands aside, the file takes its name, the target goes.
	write(t, f, "from.txt", []byte("new content"))
	write(t, f, "to.txt", []byte("old"))
	backup := source.BackupName("to.txt")
	if err := f.Rename(c, "to.txt", backup); err != nil {
		t.Fatalf("Rename(to.txt aside) = %v", err)
	}
	if err := f.Rename(c, "from.txt", "to.txt"); err != nil {
		t.Fatalf("Rename(onto the name of a file that stood aside) = %v", err)
	}
	if got := string(read(t, f, backup, 0)); got != "old" {
		t.Errorf("%s = %q, want the file that stood aside", backup, got)
	}
	if err := f.Remove(c, backup); err != nil {
		t.Fatalf("Remove(%s) = %v", backup, err)
	}
	if got := string(read(t, f, "to.txt", 0)); got != "new content" {
		t.Errorf("to.txt = %q, want the renamed file", got)
	}
	_, err := f.Stat(c, "from.txt")
	wantErr(t, "Stat(from.txt after the rename)", err, source.ErrNotFound)
}

func testModTime(t *testing.T, f source.Files) {
	before := time.Now().Add(-5 * time.Minute)
	write(t, f, "a.txt", []byte("1"))
	e := stat(t, f, "a.txt")
	if !e.ModTime.IsZero() && (e.ModTime.Before(before) || e.ModTime.After(time.Now().Add(5*time.Minute))) {
		t.Errorf("ModTime of a new file = %v, want about now", e.ModTime)
	}
	ts, ok := f.(source.TimeSetter)
	if !ok {
		return
	}
	want := time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
	err := ts.SetModTime(ctx(t), "a.txt", want)
	if errors.Is(err, errors.ErrUnsupported) {
		return
	}
	if err != nil {
		t.Fatalf("SetModTime() = %v", err)
	}
	if got := stat(t, f, "a.txt").ModTime; !got.Equal(want) {
		t.Errorf("ModTime after SetModTime = %v, want %v", got, want)
	}
	es, err := f.List(ctx(t), "")
	if err != nil || len(es) != 1 {
		t.Fatalf("List = %+v, %v", es, err)
	}
	// Listings may round: LIST without MLSD shows minutes, and only the day
	// for files older than half a year.
	if d := es[0].ModTime.Sub(want); d < -24*time.Hour || d > 24*time.Hour {
		t.Errorf("listed ModTime = %v, want %v", es[0].ModTime, want)
	}
}

func testPathOutside(t *testing.T, f source.Files) {
	c := ctx(t)
	_, err := f.Stat(c, "../x")
	wantErr(t, "Stat(../x)", err, source.ErrPathOutside)
	wantErr(t, "Write(a/../../x)", f.Write(c, "a/../../x", strings.NewReader("")), source.ErrPathOutside)
}

// cancelingReader cancels its context after the first read.
type cancelingReader struct {
	cancel context.CancelFunc
	n      int
}

func (r *cancelingReader) Read(p []byte) (int, error) {
	r.n++
	if r.n > 1 {
		r.cancel()
		time.Sleep(10 * time.Millisecond)
	}
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

func testCanceledWrite(t *testing.T, f source.Files) {
	c, cancel := context.WithCancel(ctx(t))
	defer cancel()
	err := f.Write(c, "never.bin", &cancelingReader{cancel: cancel})
	if err == nil {
		t.Fatal("Write with a canceled context = nil, want an error")
	}
	// The storage stays usable after a canceled transfer.
	write(t, f, "after.txt", []byte("ok"))
	if got := string(read(t, f, "after.txt", 0)); got != "ok" {
		t.Errorf("read after cancel = %q", got)
	}
}

var errBroken = errors.New("transfer broken")

// brokenReader returns some data, then fails as a dropped transfer does.
type brokenReader struct{ n int }

func (r *brokenReader) Read(p []byte) (int, error) {
	r.n++
	if r.n > 1 {
		return 0, errBroken
	}
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// A write over a file that does not complete keeps the file as it was and
// leaves nothing of its own behind.
func testFailedReplace(t *testing.T, f source.Files) {
	const original = "the original content"
	write(t, f, "a.txt", []byte(original))
	canceled, cancel := context.WithCancel(ctx(t))
	cancel()
	midway, cancelMidway := context.WithCancel(ctx(t))
	defer cancelMidway()
	writes := []struct {
		name string
		ctx  context.Context
		r    io.Reader
	}{
		{name: "canceled before it starts", ctx: canceled, r: strings.NewReader("new")},
		{name: "canceled while writing", ctx: midway, r: &cancelingReader{cancel: cancelMidway}},
		{name: "broken while writing", ctx: ctx(t), r: &brokenReader{}},
	}
	for _, w := range writes {
		if err := f.Write(w.ctx, "a.txt", w.r); err == nil {
			t.Errorf("Write(a.txt) %s = nil, want an error", w.name)
		}
		if got := string(read(t, f, "a.txt", 0)); got != original {
			t.Errorf("a.txt after a write %s = %d bytes %.20q, want the original kept", w.name, len(got), got)
		}
		wantNames(t, f, "", "a.txt")
	}
}

// A file in a folder that takes no new file cannot be written next to: the
// write is refused before the file is touched, whether its data would have
// arrived or not, and never written in place.
func (o options) testReplaceInLockedFolder(t *testing.T, f source.Files) {
	if o.lock == nil {
		t.Skip("the kind passed no WithLock")
	}
	const original = "the original content"
	write(t, f, "a.txt", []byte(original))
	o.lock(t, f)
	writes := []struct {
		name string
		r    io.Reader
	}{
		{name: "of all its data", r: strings.NewReader("new")},
		{name: "broken while writing", r: &brokenReader{}},
	}
	for _, w := range writes {
		wantErr(t, "Write(a.txt in a locked folder) "+w.name, f.Write(ctx(t), "a.txt", w.r), source.ErrPermission)
		if got := string(read(t, f, "a.txt", 0)); got != original {
			t.Errorf("a.txt after a write %s = %d bytes %.20q, want the original kept", w.name, len(got), got)
		}
		wantNames(t, f, "", "a.txt")
	}
}

func testReadWhileWrite(t *testing.T, f source.Files) {
	write(t, f, "src.txt", []byte("streamed content"))
	r, err := f.Open(ctx(t), "src.txt", 0)
	if err != nil {
		t.Fatalf("Open() = %v", err)
	}
	defer r.Close()
	if err := f.Write(ctx(t), "dst.txt", r); err != nil {
		t.Fatalf("Write(from an open reader) = %v", err)
	}
	if got := string(read(t, f, "dst.txt", 0)); got != "streamed content" {
		t.Errorf("copied = %q", got)
	}
}

func tree(t *testing.T, f source.Files) {
	t.Helper()
	mkdir(t, f, "t/a/b")
	mkdir(t, f, "t/empty")
	write(t, f, "t/1.txt", []byte("1"))
	write(t, f, "t/a/2.txt", []byte("22"))
	write(t, f, "t/a/b/3.txt", []byte("333"))
}

func (o options) testRemoveAll(t *testing.T, f source.Files) {
	tree(t, f)
	write(t, f, "keep.txt", []byte("k"))
	var removed []string
	err := fsops.RemoveAll(ctx(t), f, "t", func(e source.Entry) { removed = append(removed, e.Path) })
	if o.emptyDirsOnly {
		wantErr(t, "RemoveAll(nonempty)", err, source.ErrNotEmpty)
		if len(removed) != 0 || string(read(t, f, "t/a/b/3.txt", 0)) != "333" {
			t.Fatal("partially removed a tree")
		}
		return
	}
	if err != nil {
		t.Fatalf("RemoveAll() = %v", err)
	}
	slices.Sort(removed)
	if want := []string{"t/1.txt", "t/a/2.txt", "t/a/b/3.txt"}; !slices.Equal(removed, want) {
		t.Errorf("removed = %q, want %q", removed, want)
	}
	wantNames(t, f, "", "keep.txt")
	if err := fsops.RemoveAll(ctx(t), f, "t", nil); err != nil {
		t.Errorf("RemoveAll(missing) = %v, want nil", err)
	}
}

func testCopyTree(t *testing.T, f source.Files) {
	tree(t, f)
	if err := fsops.CopyTree(ctx(t), f, "t", "copy", nil); err != nil {
		t.Fatalf("CopyTree() = %v", err)
	}
	wantNames(t, f, "copy", "1.txt", "a/", "empty/")
	if got := string(read(t, f, "copy/a/b/3.txt", 0)); got != "333" {
		t.Errorf("copy/a/b/3.txt = %q", got)
	}
	wantNames(t, f, "t", "1.txt", "a/", "empty/")
	if err := fsops.CopyTree(ctx(t), f, "t", "t/a/inside", nil); err == nil {
		t.Error("CopyTree(into itself) = nil, want an error")
	}
	if err := fsops.CopyTree(ctx(t), f, "t/1.txt", "one.txt", nil); err != nil {
		t.Fatalf("CopyTree(file) = %v", err)
	}
	if got := string(read(t, f, "one.txt", 0)); got != "1" {
		t.Errorf("one.txt = %q", got)
	}
}

func testWalk(t *testing.T, f source.Files) {
	tree(t, f)
	var got []string
	err := fsops.Walk(ctx(t), f, "t", func(e source.Entry) error {
		got = append(got, e.Path)
		if e.Path == "t/empty" {
			return fsops.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatalf("Walk() = %v", err)
	}
	want := []string{"t/1.txt", "t/a", "t/a/2.txt", "t/a/b", "t/a/b/3.txt", "t/empty"}
	if !slices.Equal(got, want) {
		t.Errorf("Walk = %q, want %q", got, want)
	}
}

// A link to a folder inside the tree of a recursive operation leads out of
// it: walks, counts, copies and removals never go through it, whatever the
// kind can tell of it, and what it points to stays as it was.
func (o options) testSymlinks(t *testing.T, f source.Files) {
	if o.symlink == nil {
		t.Skip("the kind passed no WithSymlink")
	}
	mkdir(t, f, "outside/deep")
	write(t, f, "outside/keep.txt", []byte("keep"))
	write(t, f, "outside/deep/keep.txt", []byte("deep"))
	mkdir(t, f, "t/sub")
	write(t, f, "t/own.txt", []byte("own"))
	write(t, f, "t/sub/own.txt", []byte("own"))
	o.symlink(t, f, "t/link", "../outside")
	o.symlink(t, f, "t/sub/up", "../../outside")
	through := func(p string) bool {
		return strings.HasPrefix(p, "t/link/") || strings.HasPrefix(p, "t/sub/up/")
	}
	c := ctx(t)

	var (
		walked  []string
		folders []string
	)
	err := fsops.Walk(c, f, "t", func(e source.Entry) error {
		walked = append(walked, e.Path)
		if e.IsDir {
			folders = append(folders, e.Path)
		}
		return nil
	})
	switch {
	case err == nil && !slices.Contains(walked, "t/sub/up"):
		t.Errorf("Walk(t) = %q, want the link t/sub/up among them", walked)
	case err == nil && (slices.Contains(folders, "t/link") || slices.Contains(folders, "t/sub/up")):
		t.Errorf("Walk(t) has a link among the folders %q", folders)
	case err != nil && !errors.Is(err, source.ErrLinkedFolder):
		t.Errorf("Walk(t) = %v, want nil or ErrLinkedFolder", err)
	}
	if i := slices.IndexFunc(walked, through); i >= 0 {
		t.Errorf("Walk(t) went through a link to %s", walked[i])
	}
	err = fsops.Walk(c, f, "t/link", func(e source.Entry) error {
		t.Errorf("Walk(t/link) visits %s", e.Path)
		return nil
	})
	wantErr(t, "Walk(a link to a folder)", err, source.ErrLinkedFolder)

	objs := fsops.ObjectsOn(f)
	page, err := objs.List(c, source.ListRequest{Prefix: "t/", Recursive: true})
	if err != nil && rpc.AsError(err).Kind() != rpc.KindConflict {
		t.Errorf("recursive List(t/) = %v, want nil or a conflict", err)
	}
	for _, obj := range page.Objects {
		if through(obj.Key) {
			t.Errorf("recursive List(t/) went through a link to %s", obj.Key)
		}
	}
	if cv, ok := objs.(fsops.CopyView); ok {
		err := cv.ListTree(c, "t/", func(page []source.Object) error {
			for _, obj := range page {
				if through(obj.Key) {
					t.Errorf("ListTree(t/) went through a link to %s", obj.Key)
				}
			}
			return nil
		})
		if err != nil && rpc.AsError(err).Kind() != rpc.KindConflict {
			t.Errorf("ListTree(t/) = %v, want nil or a conflict", err)
		}
	}

	_ = fsops.CopyTree(c, f, "t", "copy", nil)
	for _, p := range []string{"copy/link/keep.txt", "copy/sub/up/keep.txt"} {
		if _, err := f.Stat(c, p); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("Stat(%s) after CopyTree(t) = %v, want ErrNotFound", p, err)
		}
	}

	keep := func(when string) {
		t.Helper()
		for p, want := range map[string]string{"outside/keep.txt": "keep", "outside/deep/keep.txt": "deep"} {
			if got := string(read(t, f, p, 0)); got != want {
				t.Fatalf("%s after %s = %q, want %q", p, when, got, want)
			}
		}
	}
	err = fsops.RemoveAll(c, f, "t/link", nil)
	if err != nil && !errors.Is(err, source.ErrLinkedFolder) && !errors.Is(err, source.ErrExists) {
		t.Errorf("RemoveAll(a link to a folder) = %v, want nil, ErrLinkedFolder or ErrExists", err)
	}
	keep("RemoveAll(t/link)")

	res, err := objs.Delete(c, nil, []string{"t/"}, nil)
	if err != nil {
		t.Fatalf("Delete(t/) = %v", err)
	}
	keep("Delete(t/)")
	switch {
	case o.emptyDirsOnly:
		if len(res.Errors) == 0 {
			t.Error("Delete(t/) = no failure, want the folder kept as not empty")
		}
	case len(res.Errors) == 0:
		if _, err := f.Stat(c, "t"); !errors.Is(err, source.ErrNotFound) {
			t.Errorf("Stat(t) after Delete(t/) = %v, want ErrNotFound", err)
		}
	case res.Errors[0].Detail != source.ProblemFolderLinked:
		t.Errorf("Delete(t/) failed with %+v, want detail %s", res.Errors[0], source.ProblemFolderLinked)
	}
}

package transfer

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// DownloadRequest downloads one object (optionally a specific version) into
// a local folder, under the last element of its key; a name taken on disk or
// by another download gets a number ("report (1).pdf").
type DownloadRequest struct {
	ConnID    string
	Bucket    string
	Key       string
	VersionID string
	Folder    string
	// Open opens the storage of the object once the request is checked. Its
	// Objects serves the request and the transfer, and is closed after it.
	Open func(ctx context.Context) (source.Objects, error)
	// Read is how the object is read (a customer key, if any).
	Read source.ReadOptions
	// Found, if set, receives what the HEAD before the download has shown.
	Found func(info source.ObjectInfo)
	// Hold is as of UploadRequest.
	Hold func() (release func())
}

func (m *Manager) Download(ctx context.Context, r DownloadRequest) (View, error) {
	folder, err := checkFolder(r.Folder)
	if err != nil {
		return View{}, err
	}
	r.Folder = folder
	if _, err := downloadName(runtime.GOOS, r.Key); err != nil {
		return View{}, err
	}
	objs, err := r.Open(ctx)
	if err != nil {
		return View{}, err
	}
	ref := source.ObjectRef{Key: r.Key, VersionID: r.VersionID}
	info, err := objs.Head(ctx, ref, r.Read)
	if err != nil {
		_ = objs.Close()
		return View{}, err
	}
	if r.Found != nil {
		r.Found(info)
	}
	s := share(objs, 1)
	release := holdFor(r.Hold, s.release)
	j, err := m.reserveDownload(r, info.Size, release)
	if err != nil {
		release()
		return View{}, err
	}
	m.start(j, func(ctx context.Context) error { return download(ctx, s.objs, ref, r.Read, j) })
	return j.view(), nil
}

// downloadName is the local file name of a key on the given OS (a runtime.GOOS
// value): its last element, which must be one name that OS can write.
func downloadName(goos, key string) (string, error) {
	name := path.Base(key)
	if key == "" || strings.HasSuffix(key, "/") || name == "." || name == ".." {
		return "", rpc.InvalidParamsf("key %q names no file", key)
	}
	if !validLocalName(goos, name) {
		return "", rpc.InvalidParamsf("the last element of key %q is not a file name %s can store", key, goos)
	}
	return name, nil
}

// windowsReserved are the device names Windows takes for a file, with or
// without an extension.
var windowsReserved = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true, "CONIN$": true, "CONOUT$": true,
}

// validLocalName reports whether name is one file name goos can store: no
// separator, no NUL and, on Windows, none of its forbidden characters,
// trailing dot or space, stream (":") or device names.
func validLocalName(goos, name string) bool {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return false
	}
	if goos != "windows" {
		return true
	}
	if strings.ContainsAny(name, "<>:\"\\|?*") || strings.IndexFunc(name, func(r rune) bool { return r < ' ' }) >= 0 {
		return false
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return false
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	if windowsReserved[stem] {
		return false
	}
	if digit, ok := windowsDeviceNumber(stem); ok {
		return !strings.ContainsRune("123456789\u00b9\u00b2\u00b3", digit)
	}
	return true
}

// windowsDeviceNumber returns the last rune of a COMn or LPTn stem.
func windowsDeviceNumber(stem string) (rune, bool) {
	if !strings.HasPrefix(stem, "COM") && !strings.HasPrefix(stem, "LPT") {
		return 0, false
	}
	rest := []rune(stem[3:])
	if len(rest) != 1 {
		return 0, false
	}
	return rest[0], true
}

// reserveDownload picks the local file of a download and adds its transfer,
// holding the file until the transfer ends: two downloads must never write
// the same file, and none replaces a file on disk.
func (m *Manager) reserveDownload(r DownloadRequest, size int64, release func()) (*job, error) {
	name, err := downloadName(runtime.GOOS, r.Key)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	dst, err := freeName(name, func(candidate string) bool {
		p := filepath.Join(r.Folder, candidate)
		if _, busy := m.reserved[p]; busy {
			return true
		}
		_, err := os.Lstat(p)
		return err == nil || !errors.Is(err, fs.ErrNotExist)
	})
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	dst = filepath.Join(r.Folder, dst)
	if !filepath.IsLocal(filepath.Base(dst)) || filepath.Dir(dst) != r.Folder {
		m.mu.Unlock()
		return nil, rpc.InvalidParamsf("key %q does not name a file inside the folder", r.Key)
	}
	m.reserved[dst] = "" // held until the transfer exists
	m.mu.Unlock()
	j := m.add(View{
		Kind:      KindDownload,
		ConnID:    r.ConnID,
		Bucket:    r.Bucket,
		Key:       r.Key,
		LocalPath: dst,
		Total:     size,
	}, release)
	m.mu.Lock()
	m.reserved[dst] = j.v.ID
	m.mu.Unlock()
	return j, nil
}

// maxNameNumber bounds the search for a free name.
const maxNameNumber = 10000

// freeName returns name if it is not taken, else "stem (n).suffix" with the
// smallest free n: "report.tar.gz" → "report (1).tar.gz", ".bashrc" →
// ".bashrc (1)".
func freeName(name string, taken func(string) bool) (string, error) {
	if !taken(name) {
		return name, nil
	}
	stem, suffix := name, ""
	if dot := strings.Index(name[1:], "."); dot >= 0 {
		stem, suffix = name[:dot+1], name[dot+1:]
	}
	for n := 1; n <= maxNameNumber; n++ {
		candidate := fmt.Sprintf("%s (%d)%s", stem, n, suffix)
		if !taken(candidate) {
			return candidate, nil
		}
	}
	return "", rpc.Errorf(rpc.KindConflict, "no free name for %s", name)
}

// createPart creates a new, private-named temp file next to dst (mode 0644
// minus umask, like the final file).
func createPart(dst string) (*os.File, error) {
	dir, base := filepath.Split(dst)
	var err error
	for range 100 {
		b := make([]byte, 6)
		_, _ = rand.Read(b)
		name := filepath.Join(dir, "."+base+"."+hex.EncodeToString(b)+".octopart")
		var f *os.File
		f, err = os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if !errors.Is(err, fs.ErrExist) {
			return f, err
		}
	}
	return nil, fmt.Errorf("no free name next to %s: %w", dst, err)
}

// place moves the finished temp file to dst. It never replaces a file that
// appeared meanwhile (see moveNoReplace per OS).
func place(part, dst string) error {
	err := moveNoReplace(part, dst)
	if errors.Is(err, fs.ErrExist) {
		return rpc.Errorf(rpc.KindConflict, "%s already exists", dst)
	}
	return err
}

func linkThenRemove(part, dst string) error {
	if err := os.Link(part, dst); err != nil {
		return err
	}
	return os.Remove(part)
}

func download(
	ctx context.Context, objs source.Objects, ref source.ObjectRef, o source.ReadOptions, j *job,
) error {
	dst := j.view().LocalPath
	f, err := createPart(dst)
	if err != nil {
		return rpc.Errorf(rpc.KindInternal, "create temp file: %v", err)
	}
	part := f.Name()
	d, err := objs.Download(ctx, ref, &countingWriterAt{ctx: ctx, w: f, c: j.progress, lim: j.limit}, o)
	cerr := f.Close()
	if err == nil {
		err = cerr
	}
	if err == nil {
		err = ctx.Err()
	}
	if err == nil && !j.progress.complete(j.v.Total) {
		err = rpc.Errorf(rpc.KindConflict, "download returned different content length than expected (%d bytes)", j.v.Total)
	}
	if err == nil && !d.ModTime.IsZero() {
		_ = os.Chtimes(part, d.ModTime, d.ModTime)
	}
	if err == nil {
		err = place(part, dst)
	}
	if err != nil {
		os.Remove(part)
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return err
}

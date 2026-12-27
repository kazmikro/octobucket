package source

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// Errors of Files that callers tell apart. Kinds wrap their protocol's errors
// in them (fmt.Errorf("%w: ...", ErrNotFound)) so the core never reads a
// protocol's messages.
var (
	ErrNotFound   = errors.New("not found")
	ErrExists     = errors.New("already exists")
	ErrNotEmpty   = errors.New("folder is not empty")
	ErrPermission = errors.New("permission denied")
)

// Entry is a file or folder of a Files storage.
type Entry struct {
	// Path is relative to the root of the connection, "/"-separated, without
	// a leading or trailing "/".
	Path  string
	IsDir bool
	Size  int64
	// ModTime is zero where the storage does not tell it. Listings may round
	// it (FTP servers without MLSD: to the minute, or to the day for older
	// files); Stat has it as exact as the storage keeps it.
	ModTime time.Time
}

// Name is the last element of the path.
func (e Entry) Name() string { return path.Base(e.Path) }

// Files is a storage of files and folders addressed by paths: the data access
// of kinds without buckets. Paths are clean (CleanPath) and relative to the
// root of the connection; "" is the root. Callers open one Files per
// operation and close it. Calls are not made concurrently, except that the
// reader of Open stays usable while other calls run (a stream copy within
// one storage reads and writes at once).
type Files interface {
	// List returns the entries directly in dir, in no particular order.
	List(ctx context.Context, dir string) ([]Entry, error)
	Stat(ctx context.Context, p string) (Entry, error)
	// Mkdir creates the folder and its missing parents; an existing folder is
	// not an error, an existing file is ErrExists.
	Mkdir(ctx context.Context, p string) error
	// Remove deletes a file, a link (never what it points to) or an empty
	// folder; a folder with entries is ErrNotEmpty.
	Remove(ctx context.Context, p string) error
	// Rename moves a file or folder within the storage. The parent of to must
	// exist; what happens to an existing to depends on the storage, so
	// callers check for it first.
	Rename(ctx context.Context, from, to string) error
	// Open reads a file from offset on.
	Open(ctx context.Context, p string, offset int64) (io.ReadCloser, error)
	// Write creates or replaces a file with what r returns. The parent must
	// exist. A failed or canceled write leaves an existing file as it was
	// and removes what it wrote: kinds write next to p (TempName) and
	// replace p only once all of r is written, never writing p in place and
	// never removing it first. Where that cannot be done (a folder that
	// takes no new file), the write is refused with ErrPermission. Only a
	// storage whose rename refuses an existing file replaces in steps
	// (Swap), and where even putting p back fails, the error is a
	// *DisplacedError naming the file that holds the content of p.
	Write(ctx context.Context, p string, r io.Reader) error
	Close() error
}

// ExclusiveWriter publishes a complete new file only if the name is still free.
// An existing destination is preserved and reported as ErrExists.
type ExclusiveWriter interface {
	WriteNew(ctx context.Context, p string, r io.Reader) error
}

// ServerCopier is a Files that copies a file without the data passing
// through this computer.
type ServerCopier interface {
	Copy(ctx context.Context, from, to string) error
}

// TimeSetter is a Files that can set the modification time of a file.
type TimeSetter interface {
	SetModTime(ctx context.Context, p string, t time.Time) error
}

// FilesRuntime is the Runtime of a kind with Files.
type FilesRuntime interface {
	// Files opens the storage of the target. The caller closes it.
	Files(ctx context.Context, t Target) (Files, error)
}

// ErrPathOutside is a path that leaves the root of the connection.
var ErrPathOutside = errors.New("path is outside the connection's root")

// CleanPath makes p a path Files take: "/"-separated, relative, without "."
// and ".." elements, leading or trailing "/". "", "/" and "." are the root.
// "\" is a character of a name: servers list names with it, and the path of
// a listing must reach that entry. A ".." between "\" is refused all the
// same, as servers on Windows would go up a folder.
func CleanPath(p string) (string, error) {
	for _, el := range strings.FieldsFunc(p, func(r rune) bool { return r == '/' || r == '\\' }) {
		if el == ".." {
			return "", ErrPathOutside
		}
	}
	p = strings.Trim(path.Clean("/"+p), "/")
	return p, nil
}

// TypedPath is the path a person means by the text they typed (a folder in
// the settings, the path of a job), where "\" separates folders as "/" does.
func TypedPath(text string) string { return strings.ReplaceAll(text, `\`, "/") }

// CleanTypedPath is CleanPath of a path a person typed.
func CleanTypedPath(p string) (string, error) { return CleanPath(TypedPath(p)) }

// JoinPath joins elements of a clean path.
func JoinPath(elem ...string) string {
	return strings.Trim(path.Join(elem...), "/")
}

// tempNameMax is the most of the name of a file its temporary name keeps:
// with the rest, it stays within the 255 bytes file systems allow.
const tempNameMax = 200

// TempName is a new hidden name for writing the file name next to it before
// it replaces the file.
func TempName(name string) string { return hiddenName(name, "octotmp") }

// BackupName is a new hidden name the file name stands aside under while
// another file takes its place (Swap): what a replacement that was cut off
// leaves under it is the earlier content of the file.
func BackupName(name string) string { return hiddenName(name, "octobak") }

func hiddenName(name, ext string) string {
	if len(name) > tempNameMax {
		name = strings.ToValidUTF8(name[:tempNameMax], "")
	}
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf(".%s.%x.%s", name, b, ext)
}

// ParentPath is the folder p is in; the root for an entry of the root.
func ParentPath(p string) string {
	dir := path.Dir(p)
	if dir == "." || dir == "/" {
		return ""
	}
	return dir
}

// ErrLinkedFolder is a folder a recursive operation was to go into that the
// kind cannot tell from a link to another folder.
var ErrLinkedFolder = errors.New("folder cannot be told from a link to another folder")

// DescentLister is a Files whose List may show a link to a folder as a
// folder (FTP servers that follow links in their listings). Recursive
// operations list with ListDescent instead, so that they never go through
// a link: dir must be a folder of its own within its parent, else the error
// is ErrLinkedFolder, and an entry the kind can tell is a link is listed as
// a file, as List of the other kinds lists links. A link it cannot tell
// from a folder by its entry fails the ListDescent of its own path.
type DescentLister interface {
	ListDescent(ctx context.Context, dir string) ([]Entry, error)
}

// FolderRemover overrides path-based recursive traversal where resolving a
// child path independently of its parent would risk removing another tree.
// emptyOnly requests cleanup after a move; a nonempty directory stays.
type FolderRemover interface {
	RemoveFolder(ctx context.Context, dir string, emptyOnly bool, removed func(Entry)) error
}

// FolderDeleteChecker is a Files whose RemoveAll refuses some folders (SFTP
// removes only empty ones): CheckRemoveFolder tells before anything is
// deleted why RemoveAll of dir would fail (ErrNotEmpty), nil if it would not.
type FolderDeleteChecker interface {
	CheckRemoveFolder(ctx context.Context, dir string) error
}

// ExclusiveRenamer moves an entry only if its destination does not exist.
type ExclusiveRenamer interface {
	RenameNew(ctx context.Context, from, to string) error
}

// EmptyDirRemover attempts to remove only this directory. Implementations
// never unlink a file in its place or recurse into entries created later.
type EmptyDirRemover interface {
	RemoveEmptyDir(ctx context.Context, dir string) error
}

// MoveReplacementGuard is implemented where replacing an existing file via
// rename could broaden the destination's permissions.
type MoveReplacementGuard interface {
	CheckMoveReplacement(ctx context.Context, from, to string) error
}

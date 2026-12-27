// Package objcopy copies and moves objects between folders and buckets in
// the background: within one connection on the server side, between two
// connections through the copier of the destination (StartAcross).
package objcopy

import (
	"context"
	"strings"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

type Mode string

const (
	ModeCopy Mode = "copy"
	// ModeMove copies, then deletes the sources that were copied.
	ModeMove Mode = "move"
)

type State string

const (
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// Problems of a request: the reason of copy.check and the detail of the
// validation errors of copy.start.
const (
	ProblemNothing     = "copyNothing"
	ProblemSameFolder  = "copySameFolder"
	ProblemIntoItself  = "copyIntoItself"
	ProblemUnsupported = "copyUnsupported"
	// ProblemOverlap means an object would be copied onto another selected
	// object (copy.start only: it takes a listing to see).
	ProblemOverlap = "copyOverlap"
	// ProblemKeyNotPath is the error of an object copied into a storage
	// with paths from one without: its key is not a path as it stands (an
	// empty, "." or ".." element), and the file would get another name or
	// the name of another object.
	ProblemKeyNotPath = "copyKeyNotPath"
	// A destination folder the user typed is refused where it would be read
	// differently by different storages (a literal key prefix on S3, another
	// folder or an error on a file storage): with a leading "/", with an
	// empty element ("//"), with a "." or ".." element.
	ProblemDestLeadingSlash = "copyDestLeadingSlash"
	ProblemDestEmptyElement = "copyDestEmptyElement"
	ProblemDestDotElement   = "copyDestDotElement"
)

func Problems() []string {
	return []string{
		ProblemNothing, ProblemSameFolder, ProblemIntoItself, ProblemUnsupported, ProblemOverlap,
		ProblemKeyNotPath,
		ProblemDestLeadingSlash, ProblemDestEmptyElement, ProblemDestDotElement,
	}
}

const (
	// MaxReportedErrors caps Copy.Errors.
	MaxReportedErrors = 100
	// maxFinished is how many finished copies List keeps showing.
	maxFinished = 50
	// parallel is how many objects one copy copies at once.
	parallel = 4
)

// Request copies or moves the selected keys and folders (prefixes) of the
// folder Prefix to the folder DestPrefix of DestBucket: an object keeps its
// path relative to Prefix.
type Request struct {
	ConnID string
	// DestConnID, if set and not ConnID, is the connection the destination
	// is in (Across).
	DestConnID string
	Bucket     string
	Prefix     string
	// Keys and Prefixes are under Prefix; Prefixes end with "/" and are
	// copied with everything under them.
	Keys       []string
	Prefixes   []string
	DestBucket string
	DestPrefix string
	// DestTyped tells that the user typed DestPrefix rather than picked it
	// from a listing: then it must not be ambiguous (checkTypedDest).
	DestTyped bool
	Mode      Mode
	// OnConflict is a conflict policy for destination keys that exist.
	OnConflict string
	// NoBuckets is a storage without buckets: Bucket and, within one
	// connection, DestBucket are empty, keys are paths.
	NoBuckets bool
	// DestNoBuckets is NoBuckets of the destination's connection: of a
	// request Across only.
	DestNoBuckets bool
}

// Across tells a request whose destination is in another connection.
func (r Request) Across() bool { return r.DestConnID != "" && r.DestConnID != r.ConnID }

func (r Request) destNoBuckets() bool {
	if r.Across() {
		return r.DestNoBuckets
	}
	return r.NoBuckets
}

// Copy is the progress and outcome of a request (the "copy" notification).
type Copy struct {
	ID     string `json:"id"`
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket"`
	Prefix string `json:"prefix"`
	// DestConnID is set where the destination is in another connection.
	DestConnID string `json:"destConnectionId,omitempty"`
	DestBucket string `json:"destBucket"`
	DestPrefix string `json:"destPrefix"`
	Mode       Mode   `json:"mode"`
	State      State  `json:"state"`
	// Total counts the objects to copy (without the skipped ones).
	Total int `json:"total"`
	// Copied counts the objects copied, Bytes their size.
	Copied int   `json:"copied"`
	Bytes  int64 `json:"bytes"`
	// Skipped counts existing destination keys left as they were.
	Skipped int `json:"skipped"`
	// Deleted counts the sources a move removed.
	Deleted int `json:"deleted"`
	// Kept counts the objects a stopped move had copied but not yet removed
	// the source of: they are in both places (counted in Copied, not Failed).
	Kept int `json:"kept"`
	// Failed counts objects with an error (a moved object whose source
	// stayed counts in Copied too).
	Failed          int        `json:"failed"`
	Errors          []Failure  `json:"errors"`
	ErrorsTruncated bool       `json:"errorsTruncated,omitempty"`
	Message         string     `json:"message,omitempty"`
	Started         time.Time  `json:"started"`
	Finished        *time.Time `json:"finished,omitempty"`
	// WaitingUntil is set while the storage asked the copy to wait (a rate
	// limit): until when, by the clock of the backend.
	WaitingUntil *time.Time `json:"waitingUntil,omitempty"`
}

// Failure is the error of one object.
type Failure struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"`
	Detail  string `json:"detail,omitempty"`
	Message string `json:"message"`
}

// StartResult answers Start: the copy that was started, or, when existing
// keys were to be asked about, none and the keys.
type StartResult struct {
	RequiresReplace    bool     `json:"requiresReplace,omitempty"`
	Copy               *Copy    `json:"copy,omitempty"`
	Conflicts          []string `json:"conflicts"`
	ConflictsTruncated bool     `json:"conflictsTruncated,omitempty"`
}

type Object struct {
	Key  string
	Size int64
}

type CopyOptions struct {
	IfAbsent bool
	Move     bool
}

// Storage is the connection a copy works on. The errors of Copy, Delete and
// a Mover are rpc errors. A Storage may be a source.KeyValidator (the
// destination keys are checked before each copy) and a source.DeleteGuard
// (a move keeps a source the storage would not really delete). Across
// connections the source's Storage lists and removes the sources, and the
// destination's checks and writes the destination; its Copy reads the
// source from the other connection.
type Storage interface {
	// List calls page with every object under prefix, recursively.
	List(ctx context.Context, bucket, prefix string, page func([]Object) error) error
	Exists(ctx context.Context, bucket, key string) (bool, error)
	// Copy copies src to dst, choosing the encryption keys.
	Copy(ctx context.Context, src, dst source.BucketObject, options CopyOptions) (source.Copied, error)
	DeleteCopied(ctx context.Context, bucket string, info source.ObjectInfo) error
}

// WriteChecker is a Storage that can refuse writes into a bucket for now
// (source.WriteGuard); a copy asks it once, before it lists anything.
type WriteChecker interface {
	CheckWrites(ctx context.Context, bucket string) error
}

// ExclusiveChecker preflights whether the storage can guard publication.
type ExclusiveChecker interface {
	CheckIfAbsent(ctx context.Context, bucket string, mode Mode) error
}

// Mover is a Storage that moves an object on the server (a rename) instead
// of copying and deleting it.
type Mover interface {
	FolderMaker
	FolderRemover

	// Move moves src to dst, replacing a file there, and returns its size.
	Move(ctx context.Context, bucket, src, dstBucket, dst string, ifAbsent bool) (int64, error)
}

// FolderMaker is a destination that makes the folders of a storage with
// folders of its own before the files are copied into them.
type FolderMaker interface {
	CreateFolder(ctx context.Context, bucket, prefix string) error
}

// FolderRemover is a source with folders of its own: they stay after the
// files have left, and a move removes those it has emptied.
type FolderRemover interface {
	RemoveEmptyFolders(ctx context.Context, bucket string, prefixes []string) error
}

// Check validates a request without asking the storage and returns it
// with a trailing slash on nonempty destination prefixes. Bucket keys are literal.
func Check(r Request) (Request, error) {
	switch {
	case r.ConnID == "":
		return r, rpc.InvalidParamsf("connectionId is required")
	case r.NoBuckets && r.Bucket != "":
		return r, rpc.InvalidParamsf("the connection has no buckets")
	case r.destNoBuckets() && r.DestBucket != "":
		return r, rpc.InvalidParamsf("the destination connection has no buckets")
	case !r.NoBuckets && r.Bucket == "":
		return r, rpc.InvalidParamsf("bucket is required")
	case !r.destNoBuckets() && r.DestBucket == "":
		return r, rpc.InvalidParamsf("destBucket is required")
	case r.Mode != ModeCopy && r.Mode != ModeMove:
		return r, rpc.InvalidParamsf("mode must be %s or %s", ModeCopy, ModeMove)
	case r.Prefix != "" && !strings.HasSuffix(r.Prefix, "/"):
		return r, rpc.InvalidParamsf("prefix must be empty or end with '/'")
	case len(r.Keys)+len(r.Prefixes) == 0:
		return r, rpc.Problemf("keys", ProblemNothing, "nothing is selected")
	}
	for _, k := range r.Keys {
		if r.NoBuckets && strings.HasSuffix(k, "/") {
			return r, rpc.InvalidParamsf("a file key cannot end in a slash")
		}
		if !strings.HasPrefix(k, r.Prefix) || k == r.Prefix {
			return r, rpc.InvalidParamsf("key %q is not in the folder %q", k, r.Prefix)
		}
	}
	for _, p := range r.Prefixes {
		if !strings.HasPrefix(p, r.Prefix) || p == r.Prefix || !strings.HasSuffix(p, "/") {
			return r, rpc.InvalidParamsf("prefix %q is not a folder in %q", p, r.Prefix)
		}
	}
	if r.DestTyped {
		if err := checkTypedDest(r.DestPrefix); err != nil {
			return r, err
		}
	}
	// Paths selected from a listing are already canonical. Reject ambiguous
	// spellings before testing for overlap; S3 prefixes are literal.
	var paths []string
	if r.NoBuckets {
		paths = append(append(append(paths, r.Prefix), r.Keys...), r.Prefixes...)
	}
	if r.destNoBuckets() {
		paths = append(paths, r.DestPrefix)
	}
	for _, p := range paths {
		clean, err := source.CleanPath(p)
		if err != nil || clean != strings.TrimSuffix(p, "/") || (clean == "" && p != "") {
			return r, rpc.InvalidParamsf("invalid storage path %q", p)
		}
	}
	if r.DestPrefix != "" && !strings.HasSuffix(r.DestPrefix, "/") {
		r.DestPrefix += "/"
	}
	if r.Across() || r.DestBucket != r.Bucket {
		return r, nil
	}
	if r.DestPrefix == r.Prefix {
		return r, rpc.Problemf("destPrefix", ProblemSameFolder,
			"the destination is the folder of the selection")
	}
	for _, p := range r.Prefixes {
		if strings.HasPrefix(r.DestPrefix, p) {
			return r, rpc.Problemf("destPrefix", ProblemIntoItself,
				"folder %s cannot be copied into itself", p)
		}
	}
	return r, nil
}

// checkTypedDest refuses a typed folder whose meaning would be a guess. A
// listed folder may be any of these: it is a real key prefix on S3.
func checkTypedDest(p string) error {
	if p == "" {
		return nil
	}
	if strings.HasPrefix(p, "/") {
		return rpc.Problemf("destPrefix", ProblemDestLeadingSlash,
			"the typed folder %q begins with a slash", p)
	}
	for _, el := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		switch el {
		case "":
			return rpc.Problemf("destPrefix", ProblemDestEmptyElement,
				"the typed folder %q has an empty element", p)
		case ".", "..":
			return rpc.Problemf("destPrefix", ProblemDestDotElement,
				"the typed folder %q has a %q element", p, el)
		}
	}
	return nil
}

// item is one object to copy.
type item struct {
	src string
	dst string
}

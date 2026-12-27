package source

import (
	"context"
	"io"
	"time"
)

// The data of objects addressed by keys, as the browser methods answer with
// it: the JSON is the wire format (docs/rpc.md).

type Object struct {
	Key          string    `json:"key"`
	Size         int64     `json:"size"`
	LastModified time.Time `json:"lastModified"`
	ETag         string    `json:"etag"`
	StorageClass string    `json:"storageClass"`
	// Encryption is set by the caller from what earlier checks remembered;
	// a listing itself does not know it.
	Encryption *Encryption `json:"encryption,omitempty"`
}

// ObjectPage is one page of object.list. Across the pages of a listing,
// Prefixes and Objects each come in ascending byte order of their keys (the
// order of an S3 listing): a client shows them as they come, folders first.
type ObjectPage struct {
	Prefixes  []string `json:"prefixes"`
	Objects   []Object `json:"objects"`
	NextToken string   `json:"nextToken"`
}

// ObjectInfo is the property panel content (object.head).
type ObjectInfo struct {
	Key          string            `json:"key"`
	Size         int64             `json:"size"`
	LastModified time.Time         `json:"lastModified"`
	ETag         string            `json:"etag"`
	StorageClass string            `json:"storageClass"`
	ContentType  string            `json:"contentType"`
	VersionID    string            `json:"versionId,omitempty"`
	Metadata     map[string]string `json:"metadata"`
	LockMode     string            `json:"lockMode,omitempty"`
	RetainUntil  *time.Time        `json:"retainUntil,omitempty"`
	LegalHold    bool              `json:"legalHold,omitempty"`
	Encryption   Encryption        `json:"encryption"`
}

// Encryption is what the server reports about the encryption of an object.
type Encryption struct {
	Mode     string `json:"mode"`
	KMSKeyID string `json:"kmsKeyId,omitempty"`
	// KeyID is the saved customer key the object was read with, or for
	// EncryptionKeyMismatch the one that did not fit (set by the caller
	// that chose the key).
	KeyID string `json:"keyId,omitempty"`
}

// Encryption modes. An object whose HEAD is refused for lack of a customer
// key has no ObjectInfo at all (rpc.KindKeyRequired).
const (
	// EncryptionCustomerKey is encryption with a customer key (S3: SSE-C),
	// confirmed by reading with the key.
	EncryptionCustomerKey = "sseC"
	// EncryptionServerKey is encryption with a key the server manages
	// (S3: SSE-S3).
	EncryptionServerKey = "sseS3"
	// EncryptionKMS is encryption with a key of a key management service.
	EncryptionKMS = "sseKms"
	// EncryptionNotDetected means the server reports none. It is no proof of
	// plain storage: providers encrypt at rest silently, clients encrypt before
	// uploading.
	EncryptionNotDetected = "notDetected"
	// EncryptionUnknown means the server names a scheme this build does not
	// know.
	EncryptionUnknown = "unknown"
	// EncryptionNoKey means the server wants a customer key and there is none
	// to try. Only a check reports it; a HEAD fails with rpc.KindKeyRequired.
	EncryptionNoKey = "sseCNoKey"
	// EncryptionKeyMismatch means the server wants a customer key and the one
	// that was tried (KeyID) is not it.
	EncryptionKeyMismatch = "sseCKeyMismatch"
)

type Usage struct {
	Objects int64 `json:"objects"`
	Bytes   int64 `json:"bytes"`
}

type Bucket struct {
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// Copied describes a finished copy.
type Copied struct {
	// VersionID ("" without versioning) and ETag of the new object.
	VersionID string
	ETag      string
	// WithoutKey is that of Written.
	WithoutKey bool
	// Source is the copied object as the HEAD before the copy showed it.
	Source ObjectInfo
}

type DeleteFailure struct {
	Key     string `json:"key"`
	Code    string `json:"code"`
	Message string `json:"message"`
	// Detail is a problem code clients translate, where the failure has one.
	Detail string `json:"detail,omitempty"`
	// Kind is the rpc error kind of the failure, as the storage classified
	// its Code ("" counts as internal).
	Kind string `json:"-"`
}

// MaxDeleteErrors is how many failures a DeleteResult lists.
const MaxDeleteErrors = 100

type DeleteResult struct {
	Deleted int `json:"deleted"`
	// Failed counts every key that could not be deleted; Errors lists the
	// first MaxDeleteErrors of them, ErrorsTruncated tells that there are more.
	Failed          int             `json:"failed"`
	Errors          []DeleteFailure `json:"errors"`
	ErrorsTruncated bool            `json:"errorsTruncated,omitempty"`
}

// Fail counts a key that could not be deleted.
func (r *DeleteResult) Fail(f DeleteFailure) {
	r.Failed++
	if len(r.Errors) < MaxDeleteErrors {
		r.Errors = append(r.Errors, f)
		return
	}
	r.ErrorsTruncated = true
}

// ObjectRef addresses an object of a bucket (or of a connection without
// buckets); an empty VersionID means the current version.
type ObjectRef struct {
	Key       string
	VersionID string
}

// BucketObject is an object of a bucket of a connection.
type BucketObject struct {
	Bucket string
	Ref    ObjectRef
}

// KeyValidator is a storage that refuses keys it cannot keep (S3: over 1024
// bytes); the error is an rpc error.
type KeyValidator interface {
	ValidateKey(key string) error
}

// DeleteGuard is a storage that tells whether deleting the object a copy
// reported (Copied.Source) would be refused or only hide it (S3: Object
// Lock); the error is an rpc error, nil when the delete would remove it.
type DeleteGuard interface {
	DeleteBlocked(info ObjectInfo, now time.Time) error
}

// Objects is the data of one bucket, or of a whole connection without
// buckets, addressed by keys: literal strings where "/" is only the
// convention of folders. Kinds with buckets implement it themselves; kinds
// with paths get it from their source.Files through the core (fsops). Its
// errors are rpc errors or the Err* of files.go. It is safe for concurrent
// use.
type Objects interface {
	// List returns one page; without Recursive the folders directly under
	// Prefix come back as Prefixes ending in "/". Prefix is a folder ("" or
	// ending in "/"), or, with Recursive, any start of the keys to list.
	List(ctx context.Context, r ListRequest) (ObjectPage, error)
	Head(ctx context.Context, ref ObjectRef, o ReadOptions) (ObjectInfo, error)
	// CreateFolder makes the folder prefix ("a/b/") and returns its key and,
	// where the folder is an object, what was stored.
	CreateFolder(ctx context.Context, prefix string, o WriteOptions) (string, Written, error)
	// Delete removes keys and everything under prefixes (ending in "/"),
	// going on past the keys that fail. progress, when not nil, receives
	// (done, total); total may grow while prefixes are expanded.
	Delete(ctx context.Context, keys, prefixes []string, progress func(done, total int)) (DeleteResult, error)
	// Upload stores size bytes of src at key, counting what it sends through
	// m (nil counts nothing). A failed or canceled upload leaves nothing
	// behind that is kept or billed.
	Upload(ctx context.Context, key string, src io.ReaderAt, size int64, m Meter, o WriteOptions) (Written, error)
	// Download writes the object into w, in parallel ranges where the
	// storage can.
	Download(ctx context.Context, ref ObjectRef, w io.WriterAt, o ReadOptions) (Downloaded, error)
	Close() error
}

// ExclusiveWriteChecker checks whether the storage supports IfAbsent at a
// given size. Publication must still enforce the condition independently.
type ExclusiveWriteChecker interface {
	CheckUploadIfAbsent(ctx context.Context, size int64) error
}

// ListRequest selects one page of a listing.
type ListRequest struct {
	Prefix    string
	Recursive bool
	// Token continues the listing where the page with this NextToken ended.
	Token string
	// PageSize is at most the storage's own maximum; 0 is that maximum.
	PageSize int
}

// ReadOptions is what reading an object takes besides its address.
type ReadOptions struct {
	CustomerKey *CustomerKey
}

// WriteOptions is what writing an object takes besides its key.
type WriteOptions struct {
	// IfAbsent requires publication to fail if the destination exists at commit.
	IfAbsent    bool
	CustomerKey *CustomerKey
	ContentType string
	// ModTime is kept as the modification time where the storage keeps one
	// of its own (files); zero keeps the time of writing.
	ModTime time.Time
}

// Meter counts what an upload has sent and paces it: an error (a canceled
// context) stops the upload.
type Meter interface {
	Sent(ctx context.Context, n int) error
}

// Written is the object a write stored ("" where the storage has no
// versions or ETags).
type Written struct {
	VersionID string
	ETag      string
	// WithoutKey: the storage kept the object without the customer key it
	// was written with, as its provider does for some objects; it is not
	// encrypted with the key and is read without one.
	WithoutKey bool
}

// Downloaded is what a download found besides the content: ModTime is zero
// where the local file should keep the time it was written.
type Downloaded struct {
	ModTime time.Time
}

// CopyOptions is how a copy reads its source and writes the copy.
// PartThreshold is the size above which the storage copies in parts (0: its
// own limit).
type CopyOptions struct {
	// ForMove requires a source that the provider can conditionally remove
	// after the copy, preserving version history.
	ForMove       bool
	Read          ReadOptions
	Write         WriteOptions
	PartThreshold int64
}

// ObjectCopier is an Objects that copies an object within itself (on the
// server, or through this computer where the storage cannot).
type ObjectCopier interface {
	Copy(ctx context.Context, src ObjectRef, dstKey string, o CopyOptions) (Copied, error)
}

// Mover is an Objects that renames within the storage instead of copying
// and deleting.
type Mover interface {
	// Move moves from to to, replacing an object there, and returns its size.
	Move(ctx context.Context, from, to string, ifAbsent bool) (int64, error)
	// RemoveEmptyFolders removes the folders under prefixes that a move has
	// left empty (storages with folders of their own keep them).
	RemoveEmptyFolders(ctx context.Context, prefixes []string) error
}

// Exister is an Objects that tells whether a key is taken: by an object or,
// where the storage has folders of its own, by a folder. An object whose
// HEAD is refused for lack of a customer key exists.
type Exister interface {
	Exists(ctx context.Context, key string) (bool, error)
}

// RecoverableDeletes is an Objects whose deleted objects can still be
// restored (versioning, a trash).
type RecoverableDeletes interface {
	DeletesRecoverable(ctx context.Context) (bool, error)
}

// CopiedSourceRemover can condition removal on the source identity recorded
// by Copy. Without this guarantee a move must retain its source.
type CopiedSourceRemover interface {
	DeleteCopied(ctx context.Context, info ObjectInfo) error
}

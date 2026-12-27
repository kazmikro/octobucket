package source

import (
	"context"
	"time"
)

// Versions is an Objects that keeps what an overwrite or a delete replaced
// as earlier versions of the key, a delete leaving a delete marker on top.
// Its errors are rpc errors.
type Versions interface {
	ListVersions(ctx context.Context, r VersionListRequest) (VersionPage, error)
	// ListDeleted returns the keys under a prefix, at any depth, whose
	// current version is a delete marker.
	ListDeleted(ctx context.Context, r DeletedListRequest) (DeletedPage, error)
	// Restore makes the newest version under the delete markers of each key
	// current again, going on past the keys that fail. progress, when not
	// nil, receives (done, total).
	Restore(ctx context.Context, keys []string, progress func(done, total int)) (RestoreResult, error)
	// DeleteVersion removes one version or delete marker for good.
	DeleteVersion(ctx context.Context, ref ObjectRef) error
	// PromoteVersion makes an earlier version current as a new version with
	// its content, read and written as o says, and returns the new version.
	PromoteVersion(ctx context.Context, ref ObjectRef, o CopyOptions) (Written, error)
}

// VersionListRequest selects one page of the versions under Prefix, or with
// Key of the history of that one key (Prefix and Recursive then do not
// apply).
type VersionListRequest struct {
	Prefix    string
	Key       string
	Recursive bool
	Token     string
	PageSize  int
}

// DeletedListRequest selects one page of ListDeleted.
type DeletedListRequest struct {
	Prefix   string
	Token    string
	PageSize int
}

// Version is one version of an object or a delete marker.
type Version struct {
	Key            string    `json:"key"`
	VersionID      string    `json:"versionId"`
	IsLatest       bool      `json:"isLatest"`
	IsDeleteMarker bool      `json:"isDeleteMarker"`
	Size           int64     `json:"size"`
	LastModified   time.Time `json:"lastModified"`
	ETag           string    `json:"etag,omitempty"`
	StorageClass   string    `json:"storageClass,omitempty"`
	// Encryption is set by the caller, as Object.Encryption is.
	Encryption *Encryption `json:"encryption,omitempty"`
}

// VersionPage is one page of object.listVersions: the keys in order, the
// newest version of each first.
type VersionPage struct {
	Prefixes  []string  `json:"prefixes"`
	Versions  []Version `json:"versions"`
	NextToken string    `json:"nextToken"`
}

// Deleted describes a key whose current version is a delete marker.
type Deleted struct {
	Key string `json:"key"`
	// When the newest delete marker was placed.
	DeletedAt time.Time `json:"deletedAt"`
	// Number of delete markers above the newest real version.
	Markers int `json:"markers"`
	// Real (data) versions still stored.
	VersionCount int `json:"versionCount"`
	// The newest real version — what a restore brings back.
	LastVersionID    string    `json:"lastVersionId,omitempty"`
	LastSize         int64     `json:"lastSize"`
	LastModified     time.Time `json:"lastModified,omitzero"`
	LastStorageClass string    `json:"lastStorageClass,omitempty"`
	// RestoreBlocked is why Restore would skip the key (SkipNoVersions), ""
	// when it can be restored.
	RestoreBlocked string `json:"restoreBlocked,omitempty"`
}

// DeletedPage is one page of object.listDeleted. NextToken may be set even
// when Items is short: the scan stops after a bounded amount of work.
type DeletedPage struct {
	Items     []Deleted `json:"items"`
	NextToken string    `json:"nextToken"`
	// Scanned is the number of versions examined for this page.
	Scanned int `json:"scanned"`
}

// RestoreResult reports what object.restore did for each key.
type RestoreResult struct {
	Restored int              `json:"restored"`
	Skipped  []RestoreSkip    `json:"skipped"`
	Errors   []RestoreFailure `json:"errors"`
}

// Reasons for RestoreSkip: SkipNotDeleted, the key is current (nothing to
// restore); SkipNoVersions, only delete markers are left (nothing can be).
const (
	SkipNotDeleted = "notDeleted"
	SkipNoVersions = "noVersions"
)

func RestoreSkipReasons() []string { return []string{SkipNotDeleted, SkipNoVersions} }

// RestoreSkip is a key that was not restored, and why.
type RestoreSkip struct {
	Key    string `json:"key"`
	Reason string `json:"reason"` // SkipNotDeleted | SkipNoVersions
}

type RestoreFailure struct {
	Key     string `json:"key"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
}

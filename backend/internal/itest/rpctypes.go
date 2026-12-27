//go:build integration || realprovider

package itest

import (
	"slices"
	"time"

	"octobucket/backend/internal/rpc"
)

// Mirrors of the RPC params and answers the tests work with.

// Connection mirrors connection.get / connection.list items.
type Connection struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Provider       string         `json:"provider"`
	Kind           string         `json:"kind"`
	Settings       map[string]any `json:"settings"`
	Secrets        []string       `json:"secrets"`
	SecretsMissing []string       `json:"secretsMissing"`
	Summary        string         `json:"summary"`
}

// HasSecret reports whether the connection lists the secret.
func (c Connection) HasSecret(name string) bool { return slices.Contains(c.Secrets, name) }

// Transfer mirrors transfer.View.
type Transfer struct {
	ID        string     `json:"id"`
	Kind      string     `json:"kind"`
	Key       string     `json:"key"`
	LocalPath string     `json:"localPath"`
	State     string     `json:"state"`
	Bytes     int64      `json:"bytes"`
	Total     int64      `json:"total"`
	Error     *rpc.Error `json:"error"`
	Active    bool       `json:"active"`
	Ended     bool       `json:"ended"`
}

type transferList struct {
	Items []Transfer `json:"items"`
}

type folderDownload struct {
	LocalPath     string         `json:"localPath"`
	Items         []Transfer     `json:"items"`
	Skipped       []skippedKey   `json:"skipped"`
	SkippedCounts map[string]int `json:"skippedCounts"`
}

type skippedKey struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type testResult struct {
	BucketCount int      `json:"bucketCount"`
	LatencyMS   int64    `json:"latencyMs"`
	Warnings    []string `json:"warnings"`
	Profile     profile  `json:"profile"`
}

type objectHead struct {
	Key         string     `json:"key"`
	Size        int64      `json:"size"`
	ETag        string     `json:"etag"`
	ContentType string     `json:"contentType"`
	LockMode    string     `json:"lockMode"`
	RetainUntil *time.Time `json:"retainUntil"`
	VersionID   string     `json:"versionId"`
	Encryption  struct {
		Mode  string `json:"mode"`
		KeyID string `json:"keyId"`
	} `json:"encryption"`
}

type warningList struct {
	Warnings []string `json:"warnings"`
}

type listPage struct {
	Prefixes []string `json:"prefixes"`
	Objects  []struct {
		Key          string `json:"key"`
		Size         int64  `json:"size"`
		ETag         string `json:"etag"`
		StorageClass string `json:"storageClass"`
		LastModified string `json:"lastModified"`
	} `json:"objects"`
	NextToken string `json:"nextToken"`
	Order     string `json:"order"`
	Complete  bool   `json:"complete"`
}

type deleted struct {
	Key           string `json:"key"`
	Markers       int    `json:"markers"`
	VersionCount  int    `json:"versionCount"`
	LastVersionID string `json:"lastVersionId"`
	LastSize      int64  `json:"lastSize"`
	// RestoreBlocked: the reason object.restore would skip the key.
	RestoreBlocked string `json:"restoreBlocked"`
}

type deletedPage struct {
	Items     []deleted `json:"items"`
	NextToken string    `json:"nextToken"`
}

type restoreResult struct {
	Restored int `json:"restored"`
	Skipped  []struct {
		Key    string `json:"key"`
		Reason string `json:"reason"`
	} `json:"skipped"`
	Errors []struct {
		Key  string `json:"key"`
		Kind string `json:"kind"`
	} `json:"errors"`
}

type profile struct {
	Kind     string `json:"kind"`
	Provider struct {
		ID   string `json:"id"`
		Name struct {
			Key  string `json:"key"`
			Text string `json:"text"`
		} `json:"name"`
	} `json:"provider"`
	Addressing string           `json:"addressing"`
	Features   []profileFeature `json:"features"`
}

type profileFeature struct {
	ID     string         `json:"id"`
	Status string         `json:"status"`
	Reason string         `json:"reason"`
	Source string         `json:"source"`
	Params map[string]any `json:"params"`
}

func (p profile) feature(id string) profileFeature {
	for _, f := range p.Features {
		if f.ID == id {
			return f
		}
	}
	return profileFeature{}
}

type planItem struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type plan struct {
	Add                int        `json:"add"`
	Update             int        `json:"update"`
	Delete             int        `json:"delete"`
	Same               int        `json:"same"`
	Bytes              int64      `json:"bytes"`
	Items              []planItem `json:"items"`
	DeletesRecoverable bool       `json:"deletesRecoverable"`
	SourceEmpty        bool       `json:"sourceEmpty"`
	OverThreshold      bool       `json:"overThreshold"`
	ConfirmReason      string     `json:"confirmReason"`
	ExpiresAt          time.Time  `json:"expiresAt"`
	KeyChecks          []keyCheck `json:"keyChecks"`
}

type keyCheck struct {
	Side     string   `json:"side"`
	KeyID    string   `json:"keyId"`
	Checked  int      `json:"checked"`
	NeedKey  int      `json:"needKey"`
	OtherKey int      `json:"otherKey"`
	Examples []string `json:"examples"`
}

type jobStats struct {
	Bytes          int64 `json:"bytes"`
	TotalBytes     int64 `json:"totalBytes"`
	Transfers      int64 `json:"transfers"`
	TotalTransfers int64 `json:"totalTransfers"`
	Deletes        int64 `json:"deletes"`
	Errors         int64 `json:"errors"`
}

type job struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Mode   string `json:"mode"`
	Source struct {
		Prefix string `json:"prefix"`
	} `json:"source"`
	Run struct {
		State   string   `json:"state"`
		Stats   jobStats `json:"stats"`
		Message string   `json:"message"`
		Detail  string   `json:"detail"`
		Errors  []struct {
			Path    string `json:"path"`
			Message string `json:"message"`
		} `json:"errors"`
		Verify *struct {
			KeyID       string   `json:"keyId"`
			Written     int      `json:"written"`
			Checked     int      `json:"checked"`
			Failed      []string `json:"failed"`
			FailedCount int      `json:"failedCount"`
		} `json:"verify"`
	} `json:"run"`
	Plan       *plan          `json:"plan"`
	Filters    map[string]any `json:"filters"`
	CanRun     bool           `json:"canRun"`
	RunBlocked string         `json:"runBlocked"`
}

// problem is the answer of the check methods.
type problem struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

type checkItem struct {
	Key        string `json:"key"`
	VersionID  string `json:"versionId"`
	Cached     bool   `json:"cached"`
	Encryption *struct {
		Mode  string `json:"mode"`
		KeyID string `json:"keyId"`
	} `json:"encryption"`
	Error *rpc.Error `json:"error"`
}

type checkReply struct {
	Items    []checkItem `json:"items"`
	Requests int         `json:"requests"`
}

type bucketInfo struct {
	Versioning    string   `json:"versioning"`
	ObjectLock    bool     `json:"objectLock"`
	EmptySince    string   `json:"emptySince"`
	EmptyExpected string   `json:"emptyExpected"`
	Unreadable    []string `json:"unreadable"`
	Revision      string   `json:"revision"`
}

type bucketList struct {
	Items []struct {
		Name string `json:"name"`
	} `json:"items"`
}

type deleteResult struct {
	Deleted int `json:"deleted"`
	Failed  int `json:"failed"`
	Errors  []struct {
		Key  string `json:"key"`
		Code string `json:"code"`
	} `json:"errors"`
	ErrorsTruncated bool `json:"errorsTruncated"`
}

type objectCount struct {
	Objects int64 `json:"objects"`
	Bytes   int64 `json:"bytes"`
}

type version struct {
	Key            string `json:"key"`
	VersionID      string `json:"versionId"`
	IsLatest       bool   `json:"isLatest"`
	IsDeleteMarker bool   `json:"isDeleteMarker"`
	Size           int64  `json:"size"`
}

type versionPage struct {
	Prefixes  []string  `json:"prefixes"`
	Versions  []version `json:"versions"`
	NextToken string    `json:"nextToken"`
}

type jobPid struct {
	Pid int `json:"pid"`
}

type rule struct {
	ID                      string            `json:"id"`
	Enabled                 bool              `json:"enabled"`
	Prefix                  string            `json:"prefix"`
	Tags                    map[string]string `json:"tags,omitempty"`
	ExpirationDays          int               `json:"expirationDays,omitempty"`
	ExpiredDeleteMarker     bool              `json:"expiredDeleteMarker,omitempty"`
	NoncurrentDays          int               `json:"noncurrentDays,omitempty"`
	NoncurrentNewerVersions int               `json:"noncurrentNewerVersions,omitempty"`
	AbortIncompleteDays     int               `json:"abortIncompleteDays,omitempty"`
	Extra                   []string          `json:"extra,omitempty"`
	Managed                 string            `json:"managed,omitempty"`
}

type lifecycle struct {
	Rules         []rule   `json:"rules"`
	EmptySince    string   `json:"emptySince"`
	EmptyExpected string   `json:"emptyExpected"`
	Unreadable    []string `json:"unreadable"`
	Revision      string   `json:"revision"`
}

type objectLockConfig struct {
	Enabled bool   `json:"enabled"`
	Mode    string `json:"mode"`
	Days    int    `json:"days"`
}

type retention struct {
	Mode          string     `json:"mode"`
	RetainUntil   *time.Time `json:"retainUntil"`
	LegalHold     bool       `json:"legalHold"`
	DeleteBlocked string     `json:"deleteBlocked"`
}

// retentionPlan is the answer of object.checkRetention and
// bucket.checkObjectLockDefault.
type retentionPlan struct {
	RetainUntil          *time.Time     `json:"retainUntil"`
	Modes                []string       `json:"modes"`
	Days                 int            `json:"days"`
	Years                int            `json:"years"`
	RequiresBypass       bool           `json:"requiresBypass"`
	RequiresConfirmation bool           `json:"requiresConfirmation"`
	Confirmation         map[string]any `json:"confirmation"`
	Field                string         `json:"field"`
	Reason               string         `json:"reason"`
	Params               map[string]any `json:"params"`
}

type emptyState struct {
	Scheduled bool   `json:"scheduled"`
	Since     string `json:"since"`
	Expected  string `json:"expected"`
	Empty     bool   `json:"empty"`
}

type scanState struct {
	ID       string         `json:"id"`
	State    string         `json:"state"`
	Listed   int            `json:"listed"`
	Selected int            `json:"selected"`
	Checked  int            `json:"checked"`
	Cached   int            `json:"cached"`
	Requests int            `json:"requests"`
	Counts   map[string]int `json:"counts"`
	Message  string         `json:"message"`
}

type copyFailure struct {
	Key    string `json:"key"`
	Kind   string `json:"kind"`
	Detail string `json:"detail"`
}

type copyView struct {
	ID      string        `json:"id"`
	State   string        `json:"state"`
	Total   int           `json:"total"`
	Copied  int           `json:"copied"`
	Bytes   int64         `json:"bytes"`
	Skipped int           `json:"skipped"`
	Deleted int           `json:"deleted"`
	Failed  int           `json:"failed"`
	Errors  []copyFailure `json:"errors"`
}

type copyStarted struct {
	Copy            *copyView `json:"copy"`
	Conflicts       []string  `json:"conflicts"`
	RequiresReplace bool      `json:"requiresReplace"`
}

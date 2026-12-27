package transfer

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
)

// Why a local entry of an upload was not uploaded (SkippedPath.Reason).
const (
	// SkipSymlink is a symbolic link inside a folder: following it could
	// leave the folder the user chose, so it is not.
	SkipSymlink = "symlink"
	// SkipSpecial is a socket, pipe, device or other entry that is not a
	// regular file.
	SkipSpecial = "special"
	// SkipEmptyFolder is a folder with nothing in it: no object is made for
	// it (on a storage with keys that would be a folder marker).
	SkipEmptyFolder = "emptyFolder"
)

const (
	// DetailNothingToUpload: the path has no file to upload (an empty folder,
	// or everything in it was skipped).
	DetailNothingToUpload = "nothingToUpload"
	// DetailBatchCollision: another local path of the same batch would be
	// stored under the same key, or a folder of one over a file of the other.
	DetailBatchCollision = "uploadBatchCollision"
	// DetailLocalFileChanged: the file to upload is no longer the one listed
	// when the upload was asked for (replaced, or reached through a link
	// now); nothing of it is sent.
	DetailLocalFileChanged = "localFileChanged"
)

func SkipReasons() []string {
	return []string{SkipSymlink, SkipSpecial, SkipEmptyFolder}
}

func Details() []string {
	return []string{DetailNothingToUpload, DetailBatchCollision, DetailLocalFileChanged, DetailNothingToDownload}
}

type SkippedPath struct {
	LocalPath string `json:"localPath"`
	Reason    string `json:"reason"`
}

// nothingError refuses a path with nothing to upload and keeps what was
// skipped in it for the batch's report.
type nothingError struct {
	err     *rpc.Error
	skipped []SkippedPath
}

func (e *nothingError) Error() string { return e.err.Error() }
func (e *nothingError) Unwrap() error { return e.err }

func nothingToUpload(path string, skipped []SkippedPath) error {
	counts := skipCounts(skipped)
	params := make(map[string]any, len(counts))
	var parts []string
	for _, reason := range SkipReasons() {
		if n := counts[reason]; n > 0 {
			params[reason] = n
			parts = append(parts, fmt.Sprintf("%d %s", n, reason))
		}
	}
	err := rpc.Problemf("localPath", DetailNothingToUpload, "%s has no file to upload (skipped: %s)",
		path, strings.Join(parts, ", ")).WithParams(params)
	return &nothingError{err: err, skipped: skipped}
}

func localFileChanged(path string) error {
	return rpc.Errorf(rpc.KindConflict, "%s changed since the upload was planned; not uploaded", path).
		WithDetail(DetailLocalFileChanged)
}

func skipCounts(skipped []SkippedPath) map[string]int {
	counts := make(map[string]int, len(SkipReasons()))
	for _, s := range skipped {
		counts[s.Reason]++
	}
	return counts
}

// skipReason is why an entry of a walked folder that is not a regular file
// or a folder is not uploaded.
func skipReason(mode fs.FileMode) string {
	if mode&fs.ModeSymlink != 0 {
		return SkipSymlink
	}
	return SkipSpecial
}

// reportSkipped caps the skipped entries for a result as conflicts are
// capped; counts cover them all. It never returns nil.
func reportSkipped(skipped []SkippedPath) (paths []SkippedPath, truncated bool, counts map[string]int) {
	return reportSorted(skipped, func(s SkippedPath) (string, string) { return s.LocalPath, s.Reason })
}

// reportSorted sorts skipped entries by what of returns first and caps
// them; counts, by reason, cover them all. It never returns nil.
func reportSorted[T any](skipped []T, of func(T) (name, reason string)) ([]T, bool, map[string]int) {
	counts := make(map[string]int)
	for _, s := range skipped {
		_, reason := of(s)
		counts[reason]++
	}
	sorted := slices.SortedFunc(slices.Values(skipped), func(a, b T) int {
		na, _ := of(a)
		nb, _ := of(b)
		return strings.Compare(na, nb)
	})
	if len(sorted) > conflict.MaxReported {
		return sorted[:conflict.MaxReported], true, counts
	}
	if sorted == nil {
		sorted = []T{}
	}
	return sorted, false, counts
}

// held tells that the plan waits for the user's decision on conflicts:
// nothing of it is queued yet, so what it skipped is reported when it is.
func (p *uploadPlan) held(policy conflict.Policy) bool {
	return policy == conflict.Ask && (len(p.existing) > 0 || p.requiresReplace)
}

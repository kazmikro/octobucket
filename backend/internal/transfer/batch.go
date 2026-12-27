package transfer

import (
	"context"
	"errors"
	"slices"
	"strings"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
)

type BatchResult struct {
	Items              []View      `json:"items"`
	Conflicts          []string    `json:"conflicts"`
	ConflictsTruncated bool        `json:"conflictsTruncated,omitempty"`
	ConflictPaths      []string    `json:"conflictPaths"`
	Errors             []PathError `json:"errors"`
	RequiresReplace    bool        `json:"requiresReplace,omitempty"`
	// Skipped is what the paths queued or refused as having nothing to
	// upload skipped (UploadResult.Skipped).
	Skipped          []SkippedPath  `json:"skipped"`
	SkippedTruncated bool           `json:"skippedTruncated,omitempty"`
	SkippedCounts    map[string]int `json:"skippedCounts"`
}

type PathError struct {
	LocalPath string     `json:"localPath"`
	Error     *rpc.Error `json:"error"`
}

func emptyBatch() BatchResult {
	return BatchResult{
		Items: []View{}, Conflicts: []string{}, ConflictPaths: []string{}, Errors: []PathError{},
		Skipped: []SkippedPath{}, SkippedCounts: map[string]int{},
	}
}

func RefusedBatch(paths []string, err error) BatchResult {
	res := emptyBatch()
	for _, path := range paths {
		res.Errors = append(res.Errors, PathError{path, rpc.AsError(err)})
	}
	return res
}

// Plan the whole batch before starting workers. Destination collisions between
// local inputs are deterministic even when the remote folder is empty.
func (m *Manager) UploadBatch(ctx context.Context, r UploadRequest, paths []string) (BatchResult, error) {
	res := emptyBatch()
	policy, err := conflict.ParsePolicy(r.OnConflict)
	if err != nil {
		return res, err
	}
	plans := make([]*uploadPlan, len(paths))
	defer func() {
		for _, p := range plans {
			if p != nil && p.objs != nil {
				_ = p.objs.Close()
			}
		}
	}()
	var skipped []SkippedPath
	for i, path := range paths {
		r.LocalPath = path
		p, err := prepareUpload(ctx, r, policy)
		plans[i] = p
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		if err != nil {
			res.Errors = append(res.Errors, PathError{path, rpc.AsError(err)})
			if nothing, ok := errors.AsType[*nothingError](err); ok {
				skipped = append(skipped, nothing.skipped...)
			}
		}
	}
	collisions := batchCollisions(plans, paths)
	var conflicts []string
	for i, p := range plans {
		if p == nil {
			continue
		}
		if err := collisions[i]; err != nil {
			res.Errors = append(res.Errors, PathError{paths[i], err})
			continue
		}
		conflicts = append(conflicts, p.existing...)
		res.RequiresReplace = res.RequiresReplace || p.requiresReplace
		if policy == conflict.Ask && (len(p.existing) > 0 || p.requiresReplace) {
			res.ConflictPaths = append(res.ConflictPaths, paths[i])
		}
		if !p.held(policy) {
			skipped = append(skipped, p.skipped...)
		}
		res.Items = append(res.Items, m.queueUpload(p, policy).Items...)
	}
	slices.Sort(conflicts)
	res.Conflicts, res.ConflictsTruncated = conflict.Report(slices.Compact(conflicts))
	res.Skipped, res.SkippedTruncated, res.SkippedCounts = reportSkipped(skipped)
	return res, nil
}

// batchCollisions refuses, by plan index, the local paths of a batch that
// would be stored under the key of another path of it, or as a folder over
// its file: whichever came last would win, so none of them is uploaded.
func batchCollisions(plans []*uploadPlan, paths []string) map[int]*rpc.Error {
	owners := make(map[string][]int)
	for i, p := range plans {
		if p == nil {
			continue
		}
		for _, it := range p.items {
			owners[it.key] = append(owners[it.key], i)
		}
	}
	var (
		with  = make(map[int]map[int]bool)
		keyOf = make(map[int]string)
	)
	collide := func(i int, key string) {
		for _, j := range owners[key] {
			if j == i {
				continue
			}
			for _, a := range []int{i, j} {
				if with[a] == nil {
					with[a] = map[int]bool{a: true}
					keyOf[a] = key
				}
			}
			with[i][j], with[j][i] = true, true
		}
	}
	for i, p := range plans {
		if p == nil {
			continue
		}
		for _, it := range p.items {
			collide(i, it.key)
			for k := strings.LastIndex(it.key, "/"); k > 0; k = strings.LastIndex(it.key[:k], "/") {
				collide(i, it.key[:k])
			}
		}
	}
	out := make(map[int]*rpc.Error, len(with))
	for i, others := range with {
		local := make([]string, 0, len(others))
		for j := range others {
			local = append(local, paths[j])
		}
		slices.Sort(local)
		out[i] = rpc.Problemf("localPaths", DetailBatchCollision,
			"these paths of the upload would be stored under %q: %s",
			keyOf[i], strings.Join(local, ", ")).
			WithParams(map[string]any{"key": keyOf[i], "paths": local})
	}
	return out
}

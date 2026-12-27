package app

import (
	"slices"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// bucketWrites is what the application is writing into one bucket: uploads
// and copies queued or running, and the names of the jobs queued or running
// with the bucket as their destination.
type bucketWrites struct {
	uploads int
	copies  int
	jobs    []string
}

func (w bucketWrites) refusal() error {
	if w.uploads == 0 && w.copies == 0 && len(w.jobs) == 0 {
		return nil
	}
	e := rpc.Errorf(rpc.KindConflict,
		"the application is writing into the bucket (%d uploads, %d copies, %d jobs); "+
			"wait for them or cancel them first", w.uploads, w.copies, len(w.jobs))
	jobNames := w.jobs
	if jobNames == nil {
		jobNames = []string{}
	}
	return e.WithDetail(source.DetailWritesActive).WithParams(map[string]any{
		"uploads": w.uploads, "copies": w.copies, "jobs": jobNames,
	})
}

var _ kindHooks = (*App)(nil)

func (a *App) writingInto(connID, bucket string) bucketWrites {
	return writesInto(a.activeOps(), connID, bucket)
}

func writesInto(ops []activeOp, connID, bucket string) bucketWrites {
	var w bucketWrites
	for _, op := range ops {
		if op.connID != connID || op.bucket != bucket || bucket == "" {
			continue
		}
		switch op.kind {
		case opUpload:
			w.uploads++
		case opCopy, opMove:
			w.copies++
		case opJob:
			w.jobs = append(w.jobs, op.name)
		}
	}
	slices.Sort(w.jobs)
	return w
}

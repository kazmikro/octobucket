package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"sync"

	"octobucket/backend/internal/encryption"
	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/transfer"
)

type opKind int

const (
	opUpload opKind = iota + 1
	opDownload
	opCopy
	opMove
	opScan
	opJob
	opDelete
	opRestore
)

// activeOp is an operation queued or running: what quitting would cancel.
type activeOp struct {
	kind   opKind
	connID string
	// bucket is the bucket written into: of an upload, the destination of
	// a copy, move or job; "" where nothing is written into a bucket.
	bucket string
	// name is a job's.
	name   string
	queued bool
}

func (a *App) activeOps() []activeOp {
	var ops []activeOp
	if a.transfers != nil {
		for _, t := range a.transfers.List() {
			if !t.State.Active() {
				continue
			}
			op := activeOp{kind: opDownload, connID: t.ConnID,
				queued: t.State == transfer.StateQueued}
			if t.Kind == transfer.KindUpload {
				op.kind, op.bucket = opUpload, t.Bucket
			}
			ops = append(ops, op)
		}
	}
	if a.copies != nil {
		for _, c := range a.copies.List() {
			if c.State != objcopy.StateRunning {
				continue
			}
			op := activeOp{kind: opCopy, connID: c.ConnID, bucket: c.DestBucket}
			if c.DestConnID != "" {
				op.connID = c.DestConnID
			}
			if c.Mode == objcopy.ModeMove {
				op.kind = opMove
			}
			ops = append(ops, op)
		}
	}
	if a.scanner != nil {
		for _, s := range a.scanner.List() {
			if s.State == encryption.StateRunning {
				ops = append(ops, activeOp{kind: opScan, connID: s.ConnID})
			}
		}
	}
	if a.jobs != nil {
		for _, j := range a.jobs.List() {
			if j.Run.State != jobs.StateQueued && j.Run.State != jobs.StateRunning {
				continue
			}
			op := activeOp{kind: opJob, name: j.Name, queued: j.Run.State == jobs.StateQueued}
			if j.Dest.Type == jobs.EndpointConnection {
				op.connID, op.bucket = j.Dest.ConnID, j.Dest.Bucket
			}
			ops = append(ops, op)
		}
	}
	return append(ops, a.calls.ops()...)
}

// inFlight counts the calls being answered that are operations of their own:
// unlike a transfer or a job, a deletion or a restore lives only as long as
// its request, so nothing else knows it is running.
type inFlight struct {
	mu     sync.Mutex
	counts map[opKind]int
}

func (f *inFlight) begin(kind opKind) (end func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.counts == nil {
		f.counts = make(map[opKind]int, 2)
	}
	f.counts[kind]++
	return sync.OnceFunc(func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.counts[kind]--
	})
}

func (f *inFlight) ops() []activeOp {
	f.mu.Lock()
	defer f.mu.Unlock()
	var ops []activeOp
	for _, kind := range []opKind{opDelete, opRestore} {
		for range f.counts[kind] {
			ops = append(ops, activeOp{kind: kind})
		}
	}
	return ops
}

// counted has app.activity report h as an operation of kind while it runs.
func (a *App) counted(kind opKind, h rpc.Handler) rpc.Handler {
	return func(ctx context.Context, params json.RawMessage) (any, error) {
		defer a.calls.begin(kind)()
		return h(ctx, params)
	}
}

func (a *App) deleting() (end func()) { return a.calls.begin(opDelete) }

// activity is the answer of app.activity: what is queued or running, so a
// client can tell the user what quitting would cancel.
type activity struct {
	Active    bool `json:"active"`
	Uploads   int  `json:"uploads"`
	Downloads int  `json:"downloads"`
	// Queued counts the uploads and downloads not started yet.
	Queued int `json:"queued"`
	Copies int `json:"copies"`
	Moves  int `json:"moves"`
	Scans  int `json:"scans"`
	// Deletions and Restores count the calls being answered now.
	Deletions int         `json:"deletions"`
	Restores  int         `json:"restores"`
	Jobs      []activeJob `json:"jobs"`
}

type activeJob struct {
	// Name is "" while the application is locked.
	Name   string `json:"name"`
	Queued bool   `json:"queued,omitempty"`
}

func (a *App) registerActivity() {
	a.srv.Handle("app.activity", rpc.Typed(a.activity))
}

// MakeWayMethod ends the backend of an agent for an application that starts:
// conflict, detail StartupAgentBusy, while it has something to do.
const MakeWayMethod = "app.makeWay"

// ServeMakeWay is for a backend no application runs. Call it before Serve.
func (a *App) ServeMakeWay() {
	a.srv.Handle(MakeWayMethod, rpc.Typed(func(context.Context, rpc.Empty) (rpc.Empty, error) {
		if !a.srv.StopIfIdle(func() bool { return len(a.activeOps()) > 0 }) {
			return rpc.Empty{}, rpc.Errorf(rpc.KindConflict, "an agent is using this backend").
				WithDetail(StartupAgentBusy)
		}
		return rpc.Empty{}, nil
	}))
}

func (a *App) activity(context.Context, rpc.Empty) (activity, error) {
	out := summarize(a.activeOps())
	if a.locked() {
		for i := range out.Jobs {
			out.Jobs[i].Name = ""
		}
	}
	return out, nil
}

func summarize(ops []activeOp) activity {
	out := activity{Jobs: []activeJob{}}
	for _, op := range ops {
		out.Active = true
		switch op.kind {
		case opUpload:
			out.Uploads++
		case opDownload:
			out.Downloads++
		case opCopy:
			out.Copies++
		case opMove:
			out.Moves++
		case opScan:
			out.Scans++
		case opDelete:
			out.Deletions++
		case opRestore:
			out.Restores++
		case opJob:
			out.Jobs = append(out.Jobs, activeJob{Name: op.name, Queued: op.queued})
		}
		if op.queued && (op.kind == opUpload || op.kind == opDownload) {
			out.Queued++
		}
	}
	slices.SortFunc(out.Jobs, func(x, y activeJob) int { return strings.Compare(x.Name, y.Name) })
	return out
}

type shutdowner interface{ Shutdown() }

// shutdownAll cancels the parts at once and waits for all of them: each
// cleans up after itself (aborting multipart uploads, removing temporary
// files), which may take a while, and one part's cleanup must not wait for
// another's.
func shutdownAll(parts []shutdowner) {
	var wg sync.WaitGroup
	for _, p := range parts {
		wg.Go(p.Shutdown)
	}
	wg.Wait()
}

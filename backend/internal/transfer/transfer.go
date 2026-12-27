// Package transfer uploads local files and folders and downloads objects
// and folders (multipart for large objects), one transfer per object, with
// a bounded queue, progress notifications and cancellation. Folder
// sync/copy/move goes through rclone (package jobs).
package transfer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/task"
)

type State string

const (
	StateQueued   State = "queued"
	StateRunning  State = "running"
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateCanceled State = "canceled"
)

// Active is whether a transfer in this state may still change.
func (s State) Active() bool { return s == StateQueued || s == StateRunning }

// Ended is whether a transfer in this state changes no more.
func (s State) Ended() bool { return s == StateDone || s == StateFailed || s == StateCanceled }

type Kind string

const (
	KindUpload   Kind = "upload"
	KindDownload Kind = "download"
)

// View is the JSON shape of a transfer (list result and progress notification).
type View struct {
	ID        string     `json:"id"`
	Kind      Kind       `json:"kind"`
	ConnID    string     `json:"connectionId"`
	Bucket    string     `json:"bucket"`
	Key       string     `json:"key"`
	LocalPath string     `json:"localPath"`
	State     State      `json:"state"`
	Bytes     int64      `json:"bytes"`
	Total     int64      `json:"total"`
	Error     *rpc.Error `json:"error,omitempty"`
	Started   time.Time  `json:"started"`
	Finished  *time.Time `json:"finished,omitempty"`
	// WaitingUntil is set while the storage asked the transfer to wait (a
	// rate limit): until when, by the clock of the backend.
	WaitingUntil *time.Time `json:"waitingUntil,omitempty"`
	// Active: queued or running, it may still change; Ended: done, failed
	// or canceled, it changes no more (a client counts and clears by them).
	Active bool `json:"active"`
	Ended  bool `json:"ended"`
}

// MarshalJSON writes Active and Ended as the state says, whoever built v.
func (v View) MarshalJSON() ([]byte, error) {
	type plain View
	p := plain(v)
	p.Active, p.Ended = v.State.Active(), v.State.Ended()
	return json.Marshal(p)
}

type job struct {
	seq      int // creation order (View.ID is "t<seq>")
	mu       sync.Mutex
	v        View
	progress *intervalCounter // downloads: distinct byte ranges written
	sent     atomic.Int64     // uploads: request body bytes sent over the wire
	limit    *limiter
	// release lets go of the storage of the transfer once it has finished.
	release func()
}

var _ source.Meter = (*job)(nil)

// Sent counts the bytes an upload has sent and paces it.
func (j *job) Sent(ctx context.Context, n int) error {
	j.sent.Add(int64(n))
	return j.limit.wait(ctx, n)
}

// waiting records what the storage asked the transfer to wait for (zero:
// no more).
func (j *job) waiting(until time.Time) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.v.WaitingUntil = nil
	if !until.IsZero() {
		u := until.UTC()
		j.v.WaitingUntil = &u
	}
}

func (j *job) view() View {
	j.mu.Lock()
	defer j.mu.Unlock()
	v := j.v
	v.Bytes = min(max(j.progress.total(), j.sent.Load()), v.Total)
	v.Active, v.Ended = v.State.Active(), v.State.Ended()
	return v
}

// Notifier receives "transfer.progress" notifications.
type Notifier func(method string, params any)

// Manager owns all transfers of the process.
type Manager struct {
	notify           Notifier
	runner           *task.Runner
	progressInterval time.Duration // throttles running-progress notifications
	rateLimitBps     int64         // per transfer; 0 = unlimited

	mu   sync.Mutex
	jobs map[string]*job
	seq  int
	// reserved maps the destination of each unfinished download to its
	// transfer id: two downloads must never write the same file.
	reserved map[string]string
}

type Option interface {
	apply(*options)
}

type options struct {
	concurrency      int
	progressInterval time.Duration
	rateLimitBps     int64
}

type concurrencyOption int

func (n concurrencyOption) apply(o *options) { o.concurrency = int(n) }

// WithConcurrency sets how many transfers run at once (default 3).
func WithConcurrency(n int) Option { return concurrencyOption(n) }

type progressIntervalOption time.Duration

func (d progressIntervalOption) apply(o *options) { o.progressInterval = time.Duration(d) }

// WithProgressInterval sets the interval of running-progress notifications
// (default 250ms).
func WithProgressInterval(d time.Duration) Option { return progressIntervalOption(d) }

type rateLimitOption int64

func (bps rateLimitOption) apply(o *options) { o.rateLimitBps = int64(bps) }

// WithRateLimit caps each transfer's throughput in bytes per second (tests).
func WithRateLimit(bps int64) Option { return rateLimitOption(bps) }

func NewManager(notify Notifier, opts ...Option) *Manager {
	o := options{concurrency: 3, progressInterval: 250 * time.Millisecond}
	for _, opt := range opts {
		opt.apply(&o)
	}
	if o.concurrency <= 0 {
		o.concurrency = 3
	}
	if o.progressInterval <= 0 {
		o.progressInterval = 250 * time.Millisecond
	}
	return &Manager{
		notify:           notify,
		runner:           task.NewRunner(o.concurrency),
		progressInterval: o.progressInterval,
		rateLimitBps:     o.rateLimitBps,
		jobs:             make(map[string]*job),
		reserved:         make(map[string]string),
	}
}

// shared is the storage of the transfers of one request: it is closed once
// the last of them has finished.
type shared struct {
	objs source.Objects
	left atomic.Int64
}

func share(objs source.Objects, transfers int) *shared {
	s := &shared{objs: objs}
	s.left.Store(int64(transfers))
	if transfers == 0 {
		_ = objs.Close()
	}
	return s
}

func (s *shared) release() {
	if s.left.Add(-1) == 0 {
		_ = s.objs.Close()
	}
}

// holdFor takes hold (nil: nothing to hold) for one transfer and returns
// the release of the transfer: its storage, then the hold.
func holdFor(hold func() func(), storage func()) func() {
	if hold == nil {
		return storage
	}
	held := hold()
	return func() {
		storage()
		held()
	}
}

func (m *Manager) add(v View, release func()) *job {
	m.mu.Lock()
	m.seq++
	v.ID = fmt.Sprintf("t%d", m.seq)
	v.State = StateQueued
	v.Started = time.Now().UTC()
	j := &job{
		seq:      m.seq,
		v:        v,
		progress: &intervalCounter{},
		limit:    &limiter{rate: m.rateLimitBps},
		release:  release,
	}
	m.jobs[v.ID] = j
	m.mu.Unlock()
	return j
}

func (m *Manager) emit(j *job) {
	if m.notify != nil {
		m.notify("transfer.progress", j.view())
	}
}

func (m *Manager) finish(j *job, err error) {
	j.mu.Lock()
	now := time.Now().UTC()
	j.v.Finished = &now
	j.v.WaitingUntil = nil
	switch {
	case err == nil:
		j.v.State = StateDone
		j.progress.add(0, j.v.Total) // complete even for 0-byte objects
	case errors.Is(err, context.Canceled):
		j.v.State = StateCanceled
	default:
		j.v.State = StateFailed
		var re *rpc.Error
		if !errors.As(fsops.DataError(err), &re) {
			re = rpc.Errorf(rpc.KindInternal, "%v", err)
		}
		j.v.Error = re
	}
	kind, dst, id := j.v.Kind, filepath.Clean(j.v.LocalPath), j.v.ID
	j.mu.Unlock()
	if kind == KindDownload {
		m.mu.Lock()
		if m.reserved[dst] == id {
			delete(m.reserved, dst)
		}
		m.mu.Unlock()
	}
	m.emit(j)
	if j.release != nil {
		j.release()
	}
}

func (m *Manager) start(j *job, run func(ctx context.Context) error) {
	h, err := m.runner.Reserve(j.v.ID)
	if err != nil {
		m.finish(j, context.Canceled) // shutting down
		return
	}
	m.emit(j)
	h.Start(func(ctx context.Context) error {
		j.mu.Lock()
		j.v.State = StateRunning
		j.mu.Unlock()
		m.emit(j)
		ctx = source.WithWaitReporter(ctx, func(until time.Time) {
			j.waiting(until)
			m.emit(j)
		})

		tick := time.NewTicker(m.progressInterval)
		stop := make(chan struct{})
		ticking := make(chan struct{})
		go func() {
			defer close(ticking)
			for {
				select {
				case <-tick.C:
					m.emit(j)
				case <-stop:
					return
				}
			}
		}()
		err := run(ctx)
		tick.Stop()
		close(stop)
		<-ticking // no progress event may follow the final one
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		return err
	}, func(err error) { m.finish(j, err) })
}

func (m *Manager) Cancel(id string) error {
	m.mu.Lock()
	j := m.jobs[id]
	m.mu.Unlock()
	if j == nil {
		return rpc.Errorf(rpc.KindNotFound, "transfer %s not found", id)
	}
	m.runner.Cancel(id)
	return nil
}

// List returns all transfers, oldest first.
func (m *Manager) List() []View {
	m.mu.Lock()
	jobs := make([]*job, 0, len(m.jobs))
	for _, j := range m.jobs {
		jobs = append(jobs, j)
	}
	m.mu.Unlock()
	slices.SortFunc(jobs, func(a, b *job) int { return cmp.Compare(a.seq, b.seq) })
	out := make([]View, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, j.view())
	}
	return out
}

// Shutdown cancels all transfers and waits for them to end (an interrupted
// multipart upload is still aborted).
func (m *Manager) Shutdown() { m.runner.Shutdown() }

// ClearFinished forgets the transfers that ended and returns the others,
// oldest first.
func (m *Manager) ClearFinished() []View {
	m.mu.Lock()
	for id, j := range m.jobs {
		if j.view().Ended {
			delete(m.jobs, id)
		}
	}
	m.mu.Unlock()
	return m.List()
}

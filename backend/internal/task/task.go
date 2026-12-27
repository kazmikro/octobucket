// Package task runs long operations in the background: a bounded number at
// a time, each cancellable by its id, all of them awaited on shutdown.
package task

import (
	"context"
	"errors"
	"sync"
)

var (
	// ErrBusy is returned when a task with this id is still queued or running.
	ErrBusy = errors.New("task is already active")
	// ErrClosed is returned once the runner has been shut down.
	ErrClosed = errors.New("task runner is shut down")
)

// Runner owns the tasks of one kind. Safe for concurrent use.
type Runner struct {
	sem chan struct{}
	wg  sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	cancels map[string]context.CancelFunc
}

// Handle is a reserved task that has not started yet.
type Handle struct {
	r      *Runner
	id     string
	ctx    context.Context
	cancel context.CancelFunc
}

// NewRunner returns a runner that executes up to concurrency tasks at once;
// further ones wait for a free slot.
func NewRunner(concurrency int) *Runner {
	return &Runner{
		sem:     make(chan struct{}, max(1, concurrency)),
		cancels: make(map[string]context.CancelFunc),
	}
}

// Reserve makes id active without starting anything, so the caller can
// publish the task as queued before its first progress can appear. Every
// reserved handle must be started: Shutdown waits for it.
func (r *Runner) Reserve(id string) (*Handle, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, ErrClosed
	}
	if _, busy := r.cancels[id]; busy {
		return nil, ErrBusy
	}
	// The task outlives the request that started it.
	ctx, cancel := context.WithCancel(context.Background())
	r.cancels[id] = cancel
	// Counted under the lock, so Shutdown (which closes under it) cannot
	// start waiting before this task is counted.
	r.wg.Add(1)
	return &Handle{r: r, id: id, ctx: ctx, cancel: cancel}, nil
}

// Start runs the task once a slot is free. ctx is canceled by Cancel and by
// Shutdown. done is called exactly once, with run's error or, for a task
// canceled while it was still waiting, with ctx's. The id stays active
// until done returns.
func (h *Handle) Start(run func(ctx context.Context) error, done func(err error)) {
	go func() {
		defer h.r.wg.Done()
		defer h.r.release(h.id)
		defer h.cancel()
		select {
		case h.r.sem <- struct{}{}:
		case <-h.ctx.Done():
			done(h.ctx.Err())
			return
		}
		defer func() { <-h.r.sem }()
		done(run(h.ctx))
	}()
}

func (r *Runner) release(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.cancels, id)
}

// Cancel asks the task to stop; it reports whether id was active.
func (r *Runner) Cancel(id string) bool {
	r.mu.Lock()
	cancel, ok := r.cancels[id]
	r.mu.Unlock()
	if ok {
		cancel()
	}
	return ok
}

// Active reports whether id is queued or running.
func (r *Runner) Active(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.cancels[id]
	return ok
}

// Shutdown refuses new tasks, cancels the active ones and waits for them.
func (r *Runner) Shutdown() {
	r.mu.Lock()
	r.closed = true
	for _, cancel := range r.cancels {
		cancel()
	}
	r.mu.Unlock()
	r.wg.Wait()
}

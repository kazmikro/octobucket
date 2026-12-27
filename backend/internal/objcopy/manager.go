package objcopy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/conflict"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/task"
)

const defaultProgressInterval = 250 * time.Millisecond

// Manager runs copies. Safe for concurrent use.
type Manager struct {
	notify           func(method string, params any)
	runner           *task.Runner
	progressInterval time.Duration
	copyDelay        time.Duration

	mu     sync.Mutex
	seq    int
	copies map[string]*Copy
	order  []string // ids in start order
}

type Option interface {
	apply(*options)
}

type options struct {
	concurrency      int
	progressInterval time.Duration
	copyDelay        time.Duration
}

type concurrencyOption int

func (n concurrencyOption) apply(o *options) { o.concurrency = int(n) }

// WithConcurrency sets how many copies run at once (default 1).
func WithConcurrency(n int) Option { return concurrencyOption(n) }

type progressIntervalOption time.Duration

func (d progressIntervalOption) apply(o *options) { o.progressInterval = time.Duration(d) }

// WithProgressInterval sets how often a running copy is reported at most.
func WithProgressInterval(d time.Duration) Option { return progressIntervalOption(d) }

type copyDelayOption time.Duration

func (d copyDelayOption) apply(o *options) { o.copyDelay = time.Duration(d) }

// WithCopyDelay makes every object wait d before it is copied (tests).
func WithCopyDelay(d time.Duration) Option { return copyDelayOption(d) }

func NewManager(notify func(method string, params any), opts ...Option) *Manager {
	o := options{concurrency: 1, progressInterval: defaultProgressInterval}
	for _, opt := range opts {
		opt.apply(&o)
	}
	if o.progressInterval <= 0 {
		o.progressInterval = defaultProgressInterval
	}
	return &Manager{
		notify: notify, runner: task.NewRunner(o.concurrency),
		progressInterval: o.progressInterval, copyDelay: o.copyDelay,
		copies: make(map[string]*Copy),
	}
}

// Start lists the selection, looks for destination keys that exist and,
// unless it is to ask about them, starts the copy. Listing a large folder
// takes a while; ctx cancels it.
func (m *Manager) Start(ctx context.Context, st Storage, r Request) (StartResult, error) {
	if r.Across() {
		return StartResult{Conflicts: []string{}},
			rpc.InvalidParamsf("a destination in another connection is copied with StartAcross")
	}
	return m.start(ctx, sides{src: st, dst: st}, r)
}

// StartAcross is Start for a request Across connections: src is the
// storage of the source's connection, dst that of the destination's.
func (m *Manager) StartAcross(ctx context.Context, src, dst Storage, r Request) (StartResult, error) {
	if !r.Across() {
		return StartResult{Conflicts: []string{}},
			rpc.InvalidParamsf("the destination is in the connection of the source")
	}
	return m.start(ctx, sides{src: src, dst: dst, across: true}, r)
}

// sides are the storages a copy reads from and writes into: one storage
// within a connection.
type sides struct {
	src, dst Storage
	across   bool
}

// mover is the storage that moves objects itself: within a connection only.
func (s sides) mover() (Mover, bool) {
	if s.across {
		return nil, false
	}
	mv, ok := s.dst.(Mover)
	return mv, ok
}

// realFolders tells that the selected folders are folders of their own,
// made in the destination before the files and not copied as objects.
func (s sides) realFolders(r Request) bool {
	if s.across {
		return r.NoBuckets
	}
	_, ok := s.mover()
	return ok
}

func (m *Manager) start(ctx context.Context, s sides, r Request) (StartResult, error) {
	res := StartResult{Conflicts: []string{}}
	r, err := Check(r)
	if err != nil {
		return res, err
	}
	policy, err := conflict.ParsePolicy(r.OnConflict)
	if err != nil {
		return res, err
	}
	if c, ok := s.dst.(WriteChecker); ok {
		if err := c.CheckWrites(ctx, r.DestBucket); err != nil {
			return res, err
		}
	}
	items, err := expand(ctx, s.src, r)
	if err != nil {
		return res, err
	}
	if err := CheckMoveSource(ctx, s.src, r); err != nil {
		return res, err
	}
	existing, err := existingKeys(ctx, s.dst, r, items)
	if err != nil {
		if rpc.AsError(err).Kind() != rpc.KindAccessDenied || policy == conflict.Skip {
			return res, err
		}
		if policy == conflict.Ask {
			res.RequiresReplace = true
			return res, nil
		}
	}
	conflicts := fileConflicts(existing)
	res.Conflicts, res.ConflictsTruncated = conflict.Report(conflicts)
	needsWrite := slices.ContainsFunc(items, func(it item) bool {
		if r.NoBuckets && strings.HasSuffix(it.src, "/") {
			return false
		}
		return policy != conflict.Skip || !existing[it.dst]
	})
	if needsWrite && policy != conflict.Replace {
		if c, ok := s.dst.(ExclusiveChecker); ok {
			if err := c.CheckIfAbsent(ctx, r.DestBucket, r.Mode); err != nil {
				if policy == conflict.Ask && rpc.AsError(err).Kind() == rpc.KindNotImplemented {
					res.RequiresReplace = true
					return res, nil
				}
				return res, err
			}
		}
	}
	if len(conflicts) > 0 && policy == conflict.Ask {
		return res, nil
	}
	n := len(items)
	items = slices.DeleteFunc(items, func(it item) bool {
		if r.NoBuckets && strings.HasSuffix(it.src, "/") {
			return false
		}
		return existing[it.dst] && (policy == conflict.Skip || strings.HasSuffix(it.dst, "/"))
	})

	total := len(items)
	if s.realFolders(r) {
		for _, it := range items {
			if strings.HasSuffix(it.src, "/") {
				total--
			}
		}
	}
	m.mu.Lock()
	m.seq++
	id := fmt.Sprintf("c%d", m.seq)
	m.mu.Unlock()
	h, err := m.runner.Reserve(id)
	if err != nil {
		return res, rpc.Errorf(rpc.KindConflict, "the backend is shutting down")
	}
	c := &Copy{
		ID: id, ConnID: r.ConnID, Bucket: r.Bucket, Prefix: r.Prefix,
		DestBucket: r.DestBucket, DestPrefix: r.DestPrefix, Mode: r.Mode, State: StateRunning,
		Total: total, Skipped: n - len(items), Errors: []Failure{},
		Started: time.Now().UTC(),
	}
	if r.Across() {
		c.DestConnID = r.DestConnID
	}
	m.add(c)
	first := m.emit(id)
	res.Copy = &first
	h.Start(func(ctx context.Context) error {
		ctx = source.WithWaitReporter(ctx, func(until time.Time) {
			m.update(id, func(c *Copy) {
				c.WaitingUntil = nil
				if !until.IsZero() {
					u := until.UTC()
					c.WaitingUntil = &u
				}
			})
			m.emit(id)
		})
		return m.run(ctx, s, id, r, items)
	}, func(err error) { m.finishCopy(id, err) })
	return res, nil
}

// MoveSourceChecker is a Storage that can tell, before anything is copied,
// that a move could not remove its sources from bucket.
type MoveSourceChecker interface {
	CheckMoveSource(ctx context.Context, bucket string) error
}

// CheckMoveSource is what Start refuses about the source bucket of a move;
// copy.check asks it too.
func CheckMoveSource(ctx context.Context, st Storage, r Request) error {
	c, ok := st.(MoveSourceChecker)
	if r.Mode != ModeMove || !ok {
		return nil
	}
	return c.CheckMoveSource(ctx, r.Bucket)
}

func fileConflicts(existing map[string]bool) []string {
	// An existing folder marker is no conflict: the folder is merged into.
	var conflicts []string
	for k := range existing {
		if !strings.HasSuffix(k, "/") {
			conflicts = append(conflicts, k)
		}
	}
	slices.Sort(conflicts)
	return conflicts
}

func (m *Manager) finishCopy(id string, err error) {
	m.update(id, func(c *Copy) {
		now := time.Now().UTC()
		c.Finished, c.WaitingUntil = &now, nil
		switch {
		case err == nil:
			c.State = StateDone
		case errors.Is(err, context.Canceled):
			c.State = StateCanceled
		default:
			c.State, c.Message = StateFailed, rpc.AsError(err).Message
		}
	})
	m.emit(id)
}

// Cancel stops a running copy; what it has copied (and, for a move, the
// sources it has deleted) stays as it is.
func (m *Manager) Cancel(id string) error {
	if !m.runner.Cancel(id) {
		return rpc.Errorf(rpc.KindConflict, "no copy %s is running", id)
	}
	return nil
}

// List returns the running copies and the last finished ones, oldest first.
func (m *Manager) List() []Copy {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Copy, 0, len(m.order))
	for _, id := range m.order {
		out = append(out, snapshot(m.copies[id]))
	}
	return out
}

func (m *Manager) Shutdown() { m.runner.Shutdown() }

func (m *Manager) add(c *Copy) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.copies[c.ID] = c
	m.order = append(m.order, c.ID)
	finished := 0
	for _, id := range m.order {
		if m.copies[id].Finished != nil {
			finished++
		}
	}
	m.order = slices.DeleteFunc(m.order, func(id string) bool {
		if finished <= maxFinished || m.copies[id].Finished == nil {
			return false
		}
		finished--
		delete(m.copies, id)
		return true
	})
}

func (m *Manager) update(id string, fn func(c *Copy)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c := m.copies[id]; c != nil {
		fn(c)
	}
}

func (m *Manager) emit(id string) Copy {
	m.mu.Lock()
	out := snapshot(m.copies[id])
	m.mu.Unlock()
	if m.notify != nil {
		m.notify("copy", out)
	}
	return out
}

func snapshot(c *Copy) Copy {
	out := *c
	out.Errors = slices.Clone(c.Errors)
	return out
}

// Package jobs manages saved sync/copy/move jobs between local folders and
// S3 prefixes, their dry runs and their runs through rclone.
package jobs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"octobucket/backend/internal/config"
	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/task"
)

// Notifier receives "job.event" and "job.removed" notifications.
type Notifier func(method string, params any)

// runner is what Manager needs of rclone; tests replace it.
type runner interface {
	DryRun(ctx context.Context, s rclone.Spec) (rclone.Plan, error)
	Run(
		ctx context.Context, s rclone.Spec, onStats func(rclone.Stats), onPID func(int),
	) (rclone.Result, error)
}

// WrittenFunc learns of each object a run wrote into a bucket, and the key
// it wrote with ("" for none).
type WrittenFunc func(ctx context.Context, connID, bucket, key, keyID string)

// Manager owns jobs and their runs. Safe for concurrent use.
type Manager struct {
	path    string
	conns   *conn.Manager
	store   Store
	keys    *keys.Vault
	written WrittenFunc
	// providers gives the runtimes that describe remotes of connections.
	providers *source.Registry
	notify    Notifier
	log       *slog.Logger
	runner    *task.Runner
	// findRunner locates rclone (rclone.Find unless a test replaces it).
	findRunner func(ctx context.Context) (runner, error)

	mu   sync.Mutex
	jobs []*Job
	pids map[string]int
	// expiry sends a job.event when a sync's dry run expires, by job id:
	// canRun changes then without anything else happening.
	expiry map[string]*planWatch
	gens   map[string]*planGen
	closed bool
}

type planWatch struct{ timer *time.Timer }

type fileFormat struct {
	Version int    `json:"version"`
	Jobs    []*Job `json:"jobs"`
}

type Option interface {
	apply(*options)
}

type options struct {
	log         *slog.Logger
	concurrency int
	rclonePath  string
	rcloneGuard string
	written     WrittenFunc
}

type loggerOption struct{ log *slog.Logger }

func (l loggerOption) apply(o *options) { o.log = l.log }

// WithLogger sets the logger for failures nobody can be told about (default:
// discard).
func WithLogger(l *slog.Logger) Option { return loggerOption{log: l} }

type concurrencyOption int

func (n concurrencyOption) apply(o *options) { o.concurrency = int(n) }

// WithConcurrency sets how many runs execute at once (default 3).
func WithConcurrency(n int) Option { return concurrencyOption(n) }

type rclonePathOption string

func (p rclonePathOption) apply(o *options) { o.rclonePath = string(p) }

// WithRclonePath uses this rclone binary instead of searching for one.
func WithRclonePath(path string) Option { return rclonePathOption(path) }

type rcloneGuardOption string

func (g rcloneGuardOption) apply(o *options) { o.rcloneGuard = string(g) }

// WithRcloneGuard runs rclone through this octod executable (rclone.Binary.Guarded).
func WithRcloneGuard(exe string) Option { return rcloneGuardOption(exe) }

type writtenOption WrittenFunc

func (w writtenOption) apply(o *options) { o.written = WrittenFunc(w) }

// WithWritten reports the objects runs write into buckets.
func WithWritten(fn WrittenFunc) Option { return writtenOption(fn) }

// Open loads <dir>/jobs.json; jobs that were queued or running when the
// backend stopped are marked interrupted.
func Open(
	dir string, conns *conn.Manager, store Store, providers *source.Registry,
	vault *keys.Vault, notify Notifier, opts ...Option,
) (*Manager, error) {
	var o options
	for _, opt := range opts {
		opt.apply(&o)
	}
	if o.concurrency <= 0 {
		o.concurrency = 3
	}
	if o.log == nil {
		o.log = slog.New(slog.DiscardHandler)
	}
	m := &Manager{
		path:      filepath.Join(dir, "jobs.json"),
		conns:     conns,
		store:     store,
		keys:      vault,
		written:   o.written,
		providers: providers,
		notify:    notify,
		log:       o.log,
		runner:    task.NewRunner(o.concurrency),
		pids:      make(map[string]int),
		expiry:    make(map[string]*planWatch),
		gens:      make(map[string]*planGen),
	}
	m.findRunner = func(ctx context.Context) (runner, error) {
		b, err := rclone.Find(ctx, o.rclonePath)
		if err != nil {
			return nil, err
		}
		return b.Guarded(o.rcloneGuard), nil
	}
	if err := m.load(); err != nil {
		return nil, err
	}
	return m, nil
}

func (m *Manager) load() error {
	data, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("%s: %w", m.path, err)
	}
	m.jobs = f.Jobs
	var changed bool
	for _, j := range m.jobs {
		if migrateLegacy(j) {
			changed = true
		}
		if j.Run.State == StateRunning || j.Run.State == StateQueued {
			j.Run.State = StateInterrupted
			j.Run.Message = "the backend stopped while this job was running; " +
				"run it again to finish"
			j.Plan = nil
			changed = true
		}
		// Derived from the rest, so that an older or edited file cannot
		// disagree with what checkPlan decides.
		if j.Plan != nil && !strings.HasPrefix(j.Plan.Basis, planFormat) {
			j.Plan = nil
			changed = true
		}
		if j.Plan != nil {
			annotate(j.Plan, j.Mode, j.Options)
		}
		m.watchPlanLocked(j)
	}
	if changed {
		m.persistLocked()
	}
	return nil
}

func (m *Manager) saveLocked() error {
	data, err := json.MarshalIndent(fileFormat{Version: 1, Jobs: m.jobs}, "", "  ")
	if err != nil {
		return err
	}
	return config.WriteFileAtomic(m.path, append(data, '\n'))
}

// persistLocked saves run state that has no caller to report a failure to.
func (m *Manager) persistLocked() {
	if err := m.saveLocked(); err != nil {
		m.log.Error("cannot save jobs", "path", m.path, "err", err)
	}
}

func (m *Manager) find(id string) (*Job, error) {
	for _, j := range m.jobs {
		if j.ID == id {
			return j, nil
		}
	}
	return nil, rpc.Errorf(rpc.KindNotFound, "job %s not found", id)
}

func (m *Manager) List() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	now := time.Now()
	for _, j := range m.jobs {
		out = append(out, m.viewLocked(j, now))
	}
	return out
}

func (m *Manager) Get(id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, err := m.find(id)
	if err != nil {
		return Job{}, err
	}
	return m.viewLocked(j, time.Now()), nil
}

func (m *Manager) Create(ctx context.Context, in Input) (Job, error) {
	if _, err := m.validate(ctx, "", &in); err != nil {
		return Job{}, err
	}
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	j := &Job{
		ID:      hex.EncodeToString(b),
		Name:    in.Name,
		Mode:    in.Mode,
		Source:  in.Source,
		Dest:    in.Dest,
		Options: in.Options,
		Filters: in.Filters,
		Run:     Run{State: StateIdle, Errors: []rclone.FileError{}},
	}
	m.mu.Lock()
	m.jobs = append(m.jobs, j)
	if err := m.saveLocked(); err != nil {
		m.jobs = m.jobs[:len(m.jobs)-1]
		m.mu.Unlock()
		return Job{}, rpc.Errorf(rpc.KindInternal, "cannot save jobs: %v", err)
	}
	out := m.viewLocked(j, time.Now())
	m.mu.Unlock()
	m.emitJob(out)
	return out, nil
}

func (m *Manager) Update(ctx context.Context, id string, in Input) (Job, error) {
	refused, err := m.validate(ctx, id, &in)
	if err != nil {
		return Job{}, err
	}
	m.mu.Lock()
	j, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return Job{}, err
	}
	if refused != nil && j.Dest != in.Dest { // changed by another update meanwhile
		m.mu.Unlock()
		return Job{}, refused
	}
	if m.runner.Active(id) {
		m.mu.Unlock()
		return Job{}, conflict(DetailActive, "the job is running")
	}
	old := *j
	if j.Mode != in.Mode || j.Source != in.Source || j.Dest != in.Dest ||
		j.Options != in.Options || !j.Filters.Equal(in.Filters) {
		j.Plan = nil // the old dry run no longer applies
	}
	j.Name, j.Mode, j.Source, j.Dest = in.Name, in.Mode, in.Source, in.Dest
	j.Options, j.Filters = in.Options, in.Filters
	if err := m.saveLocked(); err != nil {
		*j = old
		m.mu.Unlock()
		return Job{}, rpc.Errorf(rpc.KindInternal, "cannot save jobs: %v", err)
	}
	m.watchPlanLocked(j)
	out := m.viewLocked(j, time.Now())
	m.mu.Unlock()
	m.emitJob(out)
	return out, nil
}

func (m *Manager) Delete(id string) error {
	if err := m.delete(id); err != nil {
		return err
	}
	if m.notify != nil {
		m.notify("job.removed", map[string]string{"id": id})
	}
	return nil
}

func (m *Manager) delete(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.runner.Active(id) {
		return conflict(DetailActive, "the job is running; cancel it first")
	}
	idx := slices.IndexFunc(m.jobs, func(j *Job) bool { return j.ID == id })
	if idx < 0 {
		return rpc.Errorf(rpc.KindNotFound, "job %s not found", id)
	}
	removed := m.jobs[idx]
	m.jobs = slices.Delete(m.jobs, idx, idx+1)
	if err := m.saveLocked(); err != nil {
		m.jobs = slices.Insert(m.jobs, idx, removed)
		return rpc.Errorf(rpc.KindInternal, "cannot save jobs: %v", err)
	}
	m.unwatchPlanLocked(id)
	delete(m.gens, id)
	return nil
}

func (m *Manager) emit(id string) {
	if j, err := m.Get(id); err == nil {
		m.emitJob(j)
	}
}

func (m *Manager) emitJob(j Job) {
	if m.notify != nil {
		m.notify("job.event", j)
	}
}

func (m *Manager) setRun(id string, fn func(r *Run)) {
	m.modify(id, func(j *Job) { fn(&j.Run) })
}

// setStats publishes the live counters without saving: they change every
// second, and finish stores the final ones.
func (m *Manager) setStats(id string, st rclone.Stats) {
	m.mu.Lock()
	if j, err := m.find(id); err == nil {
		j.Run.Stats = st
	}
	m.mu.Unlock()
	m.emit(id)
}

// modify changes a job, saves it and sends one job.event.
func (m *Manager) modify(id string, fn func(j *Job)) {
	m.mu.Lock()
	if j, err := m.find(id); err == nil {
		fn(j)
		m.persistLocked()
		m.watchPlanLocked(j)
	}
	m.mu.Unlock()
	m.emit(id)
}

func (m *Manager) Cancel(id string) error {
	if m.runner.Cancel(id) {
		return nil
	}
	if _, err := m.Get(id); err != nil {
		return err
	}
	return rpc.Errorf(rpc.KindConflict, "the job is not running")
}

// PID returns the rclone process of a running job (debug/tests).
func (m *Manager) PID(id string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pids[id]
}

// Shutdown cancels all runs and waits for them (marks them canceled).
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closed = true
	for id := range m.expiry {
		m.unwatchPlanLocked(id)
	}
	m.mu.Unlock()
	m.runner.Shutdown()
}

// watchPlanLocked arranges the job.event for the expiry of a sync's dry run,
// replacing an earlier one of the job.
func (m *Manager) watchPlanLocked(j *Job) {
	m.unwatchPlanLocked(j.ID)
	if m.closed || j.Mode != rclone.ModeSync || j.Plan == nil {
		return
	}
	d := time.Until(planExpiry(j.Plan))
	if d <= 0 {
		return
	}
	id := j.ID
	w := &planWatch{}
	w.timer = time.AfterFunc(d, func() { m.planExpired(id, w) })
	m.expiry[id] = w
}

func (m *Manager) unwatchPlanLocked(id string) {
	if w, ok := m.expiry[id]; ok {
		w.timer.Stop()
		delete(m.expiry, id)
	}
}

func (m *Manager) planExpired(id string, w *planWatch) {
	m.mu.Lock()
	if m.expiry[id] != w {
		m.mu.Unlock()
		return // replaced or stopped meanwhile
	}
	delete(m.expiry, id)
	// A wall clock set back meanwhile leaves the plan valid a little longer.
	if j, err := m.find(id); err == nil {
		m.watchPlanLocked(j)
	}
	m.mu.Unlock()
	m.emit(id)
}

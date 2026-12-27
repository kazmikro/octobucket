package jobs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/task"
)

// prepared is a ready-to-run spec, the removal of its temp files, and the
// secrets to scrub from what rclone reports.
type prepared struct {
	canonical map[string]string
	spec      rclone.Spec
	clean     func()
	secrets   []creds.Secret
}

// scrub removes the run's credentials from what rclone reported: its
// messages are saved to jobs.json and shown in the UI.
func (p prepared) scrub(errs []rclone.FileError, err error) error {
	for i := range errs {
		errs[i].Message = p.scrubText(errs[i].Message)
	}
	var re *rpc.Error
	if !errors.As(err, &re) {
		return err
	}
	clean := *re
	clean.Message = p.scrubText(re.Message)
	return &clean
}

func (p prepared) scrubText(s string) string {
	for _, sec := range p.secrets {
		if !sec.IsEmpty() {
			s = strings.ReplaceAll(s, sec.Reveal(), sec.String())
		}
	}
	return s
}

// remoteSettings collects what the remotes of a job need besides their
// rclone environment.
type remoteSettings struct {
	canonical map[string]string
	cas       []string
	secrets   []creds.Secret
	files     runFiles
}

// Details of a refused job.run (data.detail of its conflict) and of a failed
// run (Run.Detail).
const (
	DetailActive           = "jobActive"
	DetailNoDryRun         = "jobNoDryRun"
	DetailDryRunStale      = "jobDryRunStale"
	DetailTooManyDeletes   = "jobTooManyDeletes"
	DetailSourceEmpty      = "jobSourceEmpty"
	DetailMostDeleted      = "jobMostDeleted"
	DetailMaxDeleteReached = "jobMaxDeleteReached"
	DetailSourceKeys       = "jobSourceKeys"
	DetailDestEncrypted    = "jobDestEncrypted"
	DetailDestKeys         = "jobDestKeys"
	DetailVerifyFailed     = "jobVerifyFailed"
	// DetailKeyInUse refuses key.delete for a key jobs read or write with.
	DetailKeyInUse = "jobKeyInUse"
)

func Details() []string {
	return []string{
		DetailActive, DetailNoDryRun, DetailDryRunStale, DetailTooManyDeletes, DetailMaxDeleteReached,
		DetailSourceKeys, DetailDestEncrypted, DetailDestKeys, DetailVerifyFailed,
		DetailKeyInUse, DetailSourceEmpty, DetailMostDeleted,
	}
}

// remote names the rclone remote of one side of a job; the kind of its
// connection describes it.
func (m *Manager) remote(
	ctx context.Context, name string, e Endpoint, s *rclone.Spec, rs *remoteSettings,
) (string, error) {
	if e.Type == EndpointLocal {
		return e.Path, nil
	}
	t, err := m.conns.Target(ctx, e.ConnID)
	if err != nil {
		return "", err
	}
	rt, ok := m.providers.Runtime(t.Provider.Kind())
	if !ok {
		return "", rpc.Errorf(rpc.KindNotImplemented,
			"connections of kind %s cannot be synchronized", t.Provider.Kind())
	}
	loc := source.Location{Bucket: e.Bucket, Prefix: e.Prefix}
	if e.KeyID != "" {
		k, err := m.keys.Material(ctx, e.KeyID)
		if err != nil {
			return "", err
		}
		loc.CustomerKey = k.Base64()
	}
	r, err := rt.Remote(ctx, t, loc)
	if err != nil {
		return "", err
	}
	config := maps.Clone(r.Config)
	for _, f := range r.Files {
		if _, dup := config[f.Option]; dup || f.Option == "" {
			return "", rpc.Errorf(rpc.KindInternal, "the remote of %q sets option %q twice",
				t.Name, f.Option)
		}
		path, err := rs.files.write(name+"_"+f.Option, f.Content)
		if err != nil {
			return "", rpc.Errorf(rpc.KindInternal, "write a file for rclone: %v", err)
		}
		config[f.Option] = path
		if f.Secret {
			rs.secrets = append(rs.secrets, creds.NewSecret(f.Content))
		}
	}
	p := "RCLONE_CONFIG_" + name + "_"
	for _, k := range slices.Sorted(maps.Keys(config)) {
		s.Env = append(s.Env, p+k+"="+config[k])
	}
	rs.secrets = append(rs.secrets, r.Secrets...)
	rs.cas = append(rs.cas, r.CACerts...)
	if r.CanonicalPath {
		if rs.canonical == nil {
			rs.canonical = make(map[string]string)
		}
		rs.canonical[name] = r.Path
	}
	return name + ":" + r.Path, nil
}

// prepare makes the spec of a run; the caller removes its files with
// clean once rclone has exited (on an error, prepare has removed them).
func (m *Manager) prepare(ctx context.Context, j Job) (_ prepared, err error) {
	// A saved or queued job may predate the current bucket key policy.
	for _, side := range []struct {
		name string
		e    Endpoint
	}{{"source", j.Source}, {"dest", j.Dest}} {
		if side.e.inBucket() {
			if err := m.validateKey(ctx, side.name, &side.e); err != nil {
				return prepared{}, err
			}
		}
	}
	if err := m.checkOverlapOnServer(ctx, j.Source, j.Dest); err != nil {
		return prepared{}, err
	}
	refused, err := m.checkDestWrites(ctx, j.Dest)
	if err != nil {
		return prepared{}, err
	}
	if refused != nil {
		return prepared{}, refused
	}
	s := rclone.Spec{
		Mode: j.Mode, Options: j.Options, Filters: j.Filters,
		SrcIsLocal: j.Source.Type == EndpointLocal,
	}
	var rs remoteSettings
	defer func() {
		if err != nil {
			rs.files.remove()
		}
	}()
	if s.Src, err = m.remote(ctx, "SRC", j.Source, &s, &rs); err != nil {
		return prepared{}, err
	}
	if s.Dst, err = m.remote(ctx, "DST", j.Dest, &s, &rs); err != nil {
		return prepared{}, err
	}
	if pa, pb, same := m.storagePaths(j.Source, j.Dest); same && len(rs.canonical) == 2 {
		pa.dir, pb.dir = joinDir(rs.canonical["SRC"]), joinDir(rs.canonical["DST"])
		if err := overlap(pa, pb); err != nil {
			return prepared{}, err
		}
	}
	// The disk may have changed since the job was saved (an unmounted drive).
	for _, side := range []struct {
		field string
		e     Endpoint
	}{{field: "source", e: j.Source}, {field: "dest", e: j.Dest}} {
		if side.e.Type != EndpointLocal {
			continue
		}
		if err := checkLocal(side.field, side.e.Path); err != nil {
			return prepared{}, err
		}
	}
	clean := rs.files.remove
	if len(rs.cas) > 0 {
		name, err := writeCAFile(rs.cas, systemCABundle())
		if err != nil {
			return prepared{}, rpc.Errorf(rpc.KindInternal, "write CA file: %v", err)
		}
		s.Flags = append(s.Flags, "--ca-cert", name)
		clean = func() {
			os.Remove(name)
			rs.files.remove()
		}
	}
	return prepared{spec: s, clean: clean, secrets: rs.secrets, canonical: rs.canonical}, nil
}

// runFiles are the files the remotes of one run point to (Remote.Files):
// in a folder of their own, made on the first file and removed with them.
//
// The folder is created 0700 and the files 0600 in the user's temporary
// folder. On Windows the modes mean nothing but read-only: what keeps others
// out there is the ACL the files inherit from the per-user %TEMP%
// (the user, SYSTEM and administrators). A backend that crashes during a
// run leaves the folder behind, as it leaves the CA file.
type runFiles struct {
	dir string
}

func (f *runFiles) write(name, content string) (string, error) {
	if f.dir == "" {
		dir, err := os.MkdirTemp("", "octobucket-run-*")
		if err != nil {
			return "", err
		}
		f.dir = dir
	}
	path := filepath.Join(f.dir, name)
	return path, os.WriteFile(path, []byte(content), 0o600)
}

func (f *runFiles) remove() {
	if f.dir != "" {
		_ = os.RemoveAll(f.dir)
	}
}

// DryRun computes the changes of a job and stores the summary, unless the
// job changed meanwhile (storePlan).
func (m *Manager) DryRun(ctx context.Context, id string) (_ PlanSummary, err error) {
	j, ticket, err := m.startDryRun(id)
	if err != nil {
		return PlanSummary{}, err
	}
	// A failed refresh must not leave the previous deletion allowance in
	// place. A newer completed preview or intervening run wins as usual.
	defer func() {
		if err != nil && m.storePlan(id, ticket, nil) == nil {
			m.emit(id)
		}
	}()
	bin, err := m.findRunner(ctx)
	if err != nil {
		return PlanSummary{}, err
	}
	p, err := m.prepare(ctx, j)
	if err != nil {
		return PlanSummary{}, err
	}
	defer p.clean()
	checks, err := m.checkKeys(ctx, j)
	if err != nil {
		return PlanSummary{}, err
	}
	plan, err := bin.DryRun(ctx, p.spec)
	if err = p.scrub(plan.Errors, err); err != nil {
		return PlanSummary{}, err
	}
	sum := newPlanSummary(time.Now().UTC(), plan)
	sum.KeyChecks = checks
	sum.Canonical = p.canonical
	annotate(&sum, j.Mode, j.Options)
	if j.Dest.inBucket() && plan.Delete > 0 {
		if ok, err := m.store.DeletesRecoverable(ctx, j.Dest.ConnID, j.Dest.Bucket); err == nil {
			sum.DeletesRecoverable = ok
		}
	}
	if err := m.storePlan(id, ticket, &sum); err != nil {
		return PlanSummary{}, err
	}
	m.emit(id)
	sum.Canonical = nil
	return sum, nil
}

// Run starts a job in the background (queued if the concurrency limit is
// reached). Progress arrives as job.event notifications. confirmDeletes is
// the number of deletions the user confirmed for a sync over its threshold
// (0 = none).
func (m *Manager) Run(ctx context.Context, id string, confirmDeletes int) (Job, error) {
	bin, err := m.findRunner(ctx)
	if err != nil {
		return Job{}, err
	}
	m.mu.Lock()
	j, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return Job{}, err
	}
	now := time.Now()
	basis := m.planBasis(j)
	if runBlock(j, now, basis) == DetailActive {
		m.mu.Unlock()
		return Job{}, conflict(DetailActive, "the job is already running")
	}
	if err := checkPlan(j, confirmDeletes, now, basis); err != nil {
		m.mu.Unlock()
		return Job{}, err
	}
	// Reserved under the lock: Update and Delete check Active under it.
	h, err := m.runner.Reserve(id)
	if err != nil {
		m.mu.Unlock()
		switch {
		case errors.Is(err, task.ErrBusy):
			return Job{}, conflict(DetailActive, "the job is already running")
		case errors.Is(err, task.ErrClosed):
			return Job{}, rpc.Errorf(rpc.KindConflict, "the backend is shutting down")
		}
		return Job{}, rpc.Errorf(rpc.KindInternal, "cannot start the job: %v", err)
	}
	// Dry runs still in progress describe the files before this run.
	m.genLocked(id).runs++
	j.Run = Run{State: StateQueued, Errors: []rclone.FileError{}}
	m.persistLocked()
	run := clone(j)
	snapshot := view(j, now, basis)
	m.mu.Unlock()
	// The run starts only after the "queued" event, so it cannot overtake
	// it with "running".
	m.emitJob(snapshot)

	var (
		res    rclone.Result
		verify *Verify
	)
	h.Start(func(runCtx context.Context) error {
		var err error
		res, verify, err = m.execute(runCtx, bin, id, run, confirmDeletes)
		return err
	}, func(err error) {
		m.finish(id, res, verify, err)
		m.mu.Lock()
		delete(m.pids, id)
		m.mu.Unlock()
	})
	return snapshot, nil
}

func (m *Manager) execute(
	ctx context.Context, bin runner, id string, snapshot Job, confirmDeletes int,
) (rclone.Result, *Verify, error) {
	p, err := m.prepare(ctx, snapshot)
	if err != nil {
		return rclone.Result{}, nil, err
	}
	defer p.clean()
	// A queued run may have waited long for a free slot, and its connections
	// may have changed meanwhile: checked once prepare has read them.
	if err := checkPlan(&snapshot, confirmDeletes, time.Now(), m.planBasis(&snapshot)); err != nil {
		return rclone.Result{}, nil, err
	}
	// Checked again even after a dry run: copy and move need none, and
	// the buckets may have changed since.
	checks, err := m.checkKeys(ctx, snapshot)
	if err != nil {
		return rclone.Result{}, nil, err
	}
	if err := m.keyConflict(snapshot, checks); err != nil {
		return rclone.Result{}, nil, err
	}
	if snapshot.Mode == rclone.ModeSync {
		if !maps.Equal(snapshot.Plan.Canonical, p.canonical) {
			return rclone.Result{}, nil, conflict(DetailDryRunStale, "a remote directory now resolves to a different location; repeat the dry run")
		}
		maxDelete := snapshot.Plan.Delete
		p.spec.MaxDelete = &maxDelete
	}
	var w written
	if d := snapshot.Dest; d.inBucket() {
		if d.KeyID == "" {
			release, ok := m.keys.ReservePlainJob(d.ConnID, d.Bucket)
			if !ok {
				return rclone.Result{}, nil, destinationKeyRequired()
			}
			defer release()
		}
		p.spec.Written = m.writtenHook(ctx, d, &w)
	}
	now := time.Now().UTC()
	m.setRun(id, func(r *Run) { r.State = StateRunning; r.Started = &now })
	res, err := bin.Run(ctx, p.spec, func(st rclone.Stats) {
		m.setStats(id, st)
	}, func(pid int) {
		m.mu.Lock()
		m.pids[id] = pid
		m.mu.Unlock()
	})
	if err = p.scrub(res.Errors, err); err != nil {
		return res, nil, err
	}
	var verify *Verify
	if snapshot.Dest.inBucket() && snapshot.Dest.KeyID != "" {
		verify, err = m.verify(ctx, snapshot.Dest, &w)
	}
	return res, verify, err
}

func (m *Manager) writtenHook(ctx context.Context, d Endpoint, w *written) func(path string) {
	return func(path string) {
		w.add(path)
		if m.written != nil {
			m.written(ctx, d.ConnID, d.Bucket, d.Prefix+path, d.KeyID)
		}
	}
}

func (m *Manager) finish(id string, res rclone.Result, verify *Verify, err error) {
	now := time.Now().UTC()
	// One event for the final state and the consumed dry run: the UI must
	// never see a finished run that still has its plan.
	m.modify(id, func(j *Job) {
		j.Plan = nil
		r := &j.Run
		r.Finished = &now
		st := res.Stats
		if st.TotalTransfers > 0 || st.Bytes > 0 || st.Deletes > 0 || st.Checks > 0 {
			r.Stats = res.Stats
		}
		r.Skipped = res.Skipped.Clone()
		r.Errors = res.Errors
		if r.Errors == nil {
			r.Errors = []rclone.FileError{}
		}
		r.Verify = verify
		switch {
		case errors.Is(err, context.Canceled):
			r.State = StateCanceled
		case res.MaxDeleteReached:
			r.State = StateFailed
			r.Message = "stopped: more files would be deleted than the dry run showed; " +
				"run the dry run again"
			r.Detail = DetailMaxDeleteReached
		case err != nil:
			r.State = StateFailed
			re := rpc.AsError(err)
			r.Message = re.Message
			if re.Data != nil && m.userCode(re.Data.Detail) {
				r.Detail = re.Data.Detail
			}
		case verify != nil && verify.FailedCount > 0:
			r.State = StateFailed
			r.Message = fmt.Sprintf("%d of %d written files cannot be read with the key",
				verify.FailedCount, verify.Checked)
			r.Detail = DetailVerifyFailed
		case len(res.Errors) > 0 || res.Stats.Errors > 0:
			r.State = StateFailed
			r.Message = fmt.Sprintf("%d errors", max(int64(len(res.Errors)), res.Stats.Errors))
		default:
			r.State = StateDone
			r.Message = ""
		}
	})
}

// userCode reports whether a detail is a code clients translate: one of this
// package or one a kind, provider or runtime of the registry sends (an
// untrusted server from the remote of a side, a problem of its settings).
// Other details, such as the error codes of a storage's API, stay out of
// the run: the message tells them.
func (m *Manager) userCode(detail string) bool {
	if detail == "" {
		return false
	}
	return slices.Contains(Details(), detail) || slices.Contains(Problems(), detail) ||
		slices.Contains(m.providers.Problems(), detail)
}

func conflict(detail, format string, args ...any) error {
	e := rpc.Errorf(rpc.KindConflict, format, args...)
	e.Data.Detail = detail
	return e
}

// checkPlan refuses a sync without a recent dry run of what it is now
// (basis), and one whose deletions need a confirmation (confirmReason)
// unless the user confirmed exactly the planned deletions.
func checkPlan(j *Job, confirmDeletes int, now time.Time, basis string) error {
	switch planBlock(j, now, basis) {
	case DetailNoDryRun:
		return conflict(DetailNoDryRun, "run a dry run first: a sync can delete files")
	case DetailDryRunStale:
		if j.Plan.Basis != basis {
			return conflict(DetailDryRunStale,
				"the job or its connections changed since the dry run; run it again")
		}
		return conflict(DetailDryRunStale, "the dry run is older than %d minutes; run it again",
			int(MaxPlanAge.Minutes()))
	}
	if j.Plan == nil || confirmDeletes == j.Plan.Delete {
		return nil
	}
	switch reason := confirmReason(j.Plan, j.Mode, j.Options); reason {
	case DetailSourceEmpty:
		return conflict(reason, "the source has no files: the sync would delete %d files; "+
			"an unmounted disk or share looks the same; confirm the number of deletions",
			j.Plan.Delete)
	case DetailMostDeleted:
		return conflict(reason, "the sync would delete %d of the %d files at the destination; "+
			"confirm the number of deletions",
			j.Plan.Delete, j.Plan.Delete+j.Plan.Same+j.Plan.Update)
	case DetailTooManyDeletes:
		return conflict(reason, "the sync would delete %d files, more than the threshold of %d; "+
			"confirm the number of deletions", j.Plan.Delete, j.Options.MaxDelete)
	}
	return nil
}

// writeCAFile writes the certificates for rclone's --ca-cert, after the
// system's: rclone trusts only that file then, for every side of the job, and
// the other side may be a public service (FTPS with its own CA to AWS).
func writeCAFile(cas []string, system []byte) (string, error) {
	f, err := os.CreateTemp("", "octobucket-ca-*.pem")
	if err != nil {
		return "", err
	}
	all := make([]string, 0, len(cas)+1)
	if len(system) > 0 {
		all = append(all, strings.TrimRight(string(system), "\n"))
	}
	_, werr := f.WriteString(strings.Join(append(all, cas...), "\n") + "\n")
	if err := errors.Join(werr, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// systemCAFiles are where Linux distributions keep the bundle of trusted
// certificates (the list of Go's crypto/x509).
var systemCAFiles = []string{
	"/etc/ssl/certs/ca-certificates.crt",                // Debian, Ubuntu, Gentoo, Flatpak runtimes
	"/etc/pki/tls/certs/ca-bundle.crt",                  // Fedora, RHEL
	"/etc/ssl/ca-bundle.pem",                            // OpenSUSE
	"/etc/pki/tls/cacert.pem",                           // OpenELEC
	"/etc/pki/ca-trust/extracted/pem/tls-ca-bundle.pem", // CentOS, RHEL 7
	"/etc/ssl/cert.pem",                                 // Alpine, macOS
}

// systemCABundle is the system's bundle of trusted certificates in PEM, nil
// where none is found.
func systemCABundle() []byte {
	files := systemCAFiles
	if f := os.Getenv("SSL_CERT_FILE"); f != "" {
		files = append([]string{f}, files...)
	}
	for _, f := range files {
		if data, err := os.ReadFile(f); err == nil && len(data) > 0 {
			return data
		}
	}
	return nil
}

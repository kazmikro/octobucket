package app

import (
	"context"
	"path/filepath"
	"time"

	"octobucket/backend/internal/jobs"
	"octobucket/backend/internal/localfs"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
)

type localStatParams struct {
	Path string `json:"path"`
	// The job's filters: only the files they select are counted.
	Filters rclone.Filters `json:"filters"`
}

func (p *localStatParams) Validate() error { return required("path", p.Path) }

type jobRunParams struct {
	ID             string `json:"id"`
	ConfirmDeletes int    `json:"confirmDeletes,omitempty"`
}

func (p *jobRunParams) Validate() error { return required("id", p.ID) }

// jobValidateParams checks a new job, or with id the edit of a saved one.
type jobValidateParams struct {
	jobs.Input

	ID string `json:"id,omitempty"`
}

type jobUpdateParams struct {
	jobs.Input

	ID string `json:"id"`
}

var (
	_ rpc.Validator = (*localStatParams)(nil)
	_ rpc.Validator = (*jobRunParams)(nil)
)

func (a *App) registerSync(debug bool) {
	s := a.srv

	s.Handle("local.stat", rpc.Typed(a.localStat))
	s.Handle("rclone.info", rpc.Typed(a.rcloneInfo))

	s.Handle("job.list", rpc.Typed(a.listJobs))
	s.Handle("job.get", rpc.Typed(a.getJob))
	s.Handle("job.defaults", rpc.Typed(a.jobDefaults))
	s.Handle("job.validate", rpc.Typed(a.validateJob))
	s.Handle("job.create", rpc.Typed(a.createJob))
	s.Handle("job.update", rpc.Typed(a.updateJob))
	s.Handle("job.delete", rpc.Typed(a.deleteJob))
	s.Handle("job.dryRun", rpc.Typed(a.dryRunJob))
	s.Handle("job.run", rpc.Typed(a.runJob))
	s.Handle("job.cancel", rpc.Typed(a.cancelJob))
	if debug {
		s.Handle("debug.jobPid", rpc.Typed(a.jobPID))
	}
}

func (a *App) localStat(ctx context.Context, p localStatParams) (localfs.Stat, error) {
	if !filepath.IsAbs(p.Path) {
		return localfs.Stat{}, rpc.InvalidParamsf("path must be absolute")
	}
	var match localfs.Match
	f := p.Filters
	f.Normalize()
	// Deleting excluded files changes what a sync does, not which files it takes.
	f.DeleteExcluded = false
	if !f.IsZero() {
		// job.validate reports the problem with its code; here it only
		// stops the count.
		if err := f.Validate(); err != nil {
			return localfs.Stat{}, rpc.InvalidParamsf("%v", err)
		}
		m, err := f.Matcher(time.Now())
		if err != nil {
			return localfs.Stat{}, rpc.InvalidParamsf("%v", err)
		}
		match = localfs.Match(m)
	}
	st, err := localfs.Summarize(ctx, p.Path, localfs.DefaultLimits(), match)
	if err != nil {
		return st, rpc.Errorf(rpc.KindInternal, "%v", err)
	}
	return st, nil
}

func (a *App) rcloneInfo(ctx context.Context, _ rpc.Empty) (rclone.Binary, error) {
	return rclone.Find(ctx, a.rclone)
}

func (a *App) listJobs(context.Context, rpc.Empty) (items[jobs.Job], error) {
	return newItems(a.jobs.List()), nil
}

func (a *App) getJob(_ context.Context, p idParams) (jobs.Job, error) {
	return a.jobs.Get(p.ID)
}

func (a *App) jobDefaults(context.Context, rpc.Empty) (jobs.Defaults, error) {
	return jobs.DefaultsOf(), nil
}

// validateJob checks a job as job.create does; no request is made.
// jobCheck is the answer of job.validate: the first problem that stops
// saving, and one that does not.
type jobCheck struct {
	check

	Warning *check `json:"warning,omitempty"`
}

func (a *App) validateJob(ctx context.Context, p jobValidateParams) (jobCheck, error) {
	warning, err := a.jobs.Validate(ctx, p.ID, p.Input)
	c, err := checkOf(err)
	if err != nil {
		return jobCheck{}, err
	}
	out := jobCheck{check: c}
	if warning != nil {
		w, err := checkOf(warning)
		if err != nil {
			return jobCheck{}, err
		}
		out.Warning = &w
	}
	return out, nil
}

func (a *App) createJob(ctx context.Context, in jobs.Input) (jobs.Job, error) {
	return a.jobs.Create(ctx, in)
}

func (a *App) updateJob(ctx context.Context, p jobUpdateParams) (jobs.Job, error) {
	if p.ID == "" {
		return jobs.Job{}, rpc.InvalidParamsf("id is required")
	}
	return a.jobs.Update(ctx, p.ID, p.Input)
}

func (a *App) deleteJob(_ context.Context, p idParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.jobs.Delete(p.ID)
}

func (a *App) dryRunJob(ctx context.Context, p idParams) (jobs.PlanSummary, error) {
	return a.jobs.DryRun(ctx, p.ID)
}

func (a *App) runJob(ctx context.Context, p jobRunParams) (jobs.Job, error) {
	return a.jobs.Run(ctx, p.ID, p.ConfirmDeletes)
}

func (a *App) cancelJob(_ context.Context, p idParams) (rpc.Empty, error) {
	return rpc.Empty{}, a.jobs.Cancel(p.ID)
}

func (a *App) jobPID(_ context.Context, p idParams) (map[string]int, error) {
	return map[string]int{"pid": a.jobs.PID(p.ID)}, nil
}

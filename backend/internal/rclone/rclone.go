// Package rclone runs the rclone binary for folder sync/copy/move.
//
// Security: credentials are passed only through the child's environment
// (RCLONE_CONFIG_<REMOTE>_*), never on the command line, and rclone runs with
// an empty config path (--config "") so it never reads or writes a config file.
package rclone

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strings"
	"time"

	"octobucket/backend/internal/rpc"
)

// logLine is one rclone --use-json-log record.
type logLine struct {
	Level   string `json:"level"`
	Msg     string `json:"msg"`
	Object  string `json:"object"`
	Skipped string `json:"skipped"`
	Size    *int64 `json:"size"`
	Stats   *Stats `json:"stats"`
}

// Stats is rclone's accounting snapshot.
type Stats struct {
	Bytes          int64    `json:"bytes"`
	TotalBytes     int64    `json:"totalBytes"`
	Transfers      int64    `json:"transfers"`
	TotalTransfers int64    `json:"totalTransfers"`
	Checks         int64    `json:"checks"`
	TotalChecks    int64    `json:"totalChecks"`
	Deletes        int64    `json:"deletes"`
	Errors         int64    `json:"errors"`
	SpeedBps       float64  `json:"speed"`
	ETASeconds     *float64 `json:"eta"`
	ElapsedSeconds float64  `json:"elapsedTime"`
}

// FileError is a per-file (or global, Path == "") error reported by rclone.
type FileError struct {
	Path    string `json:"path,omitempty"`
	Message string `json:"message"`
}

// PlanItem is one change a run would make.
type PlanItem struct {
	Op   string `json:"op"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type Plan struct {
	Add          int         `json:"add"`
	Update       int         `json:"update"`
	Delete       int         `json:"delete"`
	Same         int         `json:"same"`
	DeleteSource int         `json:"deleteSource,omitempty"`
	DeleteDirs   int         `json:"deleteDirs,omitempty"`
	Bytes        int64       `json:"bytes"` // to transfer
	Items        []PlanItem  `json:"items"`
	Truncated    bool        `json:"truncated"`
	Errors       []FileError `json:"errors"`
	Skipped      SkipReport  `json:"skipped"`
	weakMatch    bool        // a source deletion would rely on metadata alone
}

const (
	// MaxPlanItems caps the items returned to the UI.
	MaxPlanItems = 1000
	// MaxErrors caps the per-file errors kept for a run.
	MaxErrors = 100
)

func (b Binary) command(ctx context.Context, s Spec, kind runKind) (*exec.Cmd, error) {
	args, err := s.args(kind)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, b.Path, args...)
	cmd.Env = s.environment()
	// Cancellation: an interrupt lets rclone finish/abort uploads cleanly; kill after 5 s.
	cmd.WaitDelay = 5 * time.Second
	configureChild(cmd)
	return cmd, nil
}

// exitError turns rclone's exit error into a run error carrying the last
// error rclone logged.
func exitError(err error, last string) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		msg := strings.TrimSpace(last)
		if msg == "" {
			msg = ee.Error()
		}
		return rpc.Errorf(rpc.KindInternal, "rclone failed (exit %d): %s", ee.ExitCode(), msg)
	}
	return err
}

// DryRun computes what a run would change, using rclone's own comparison.
func (b Binary) DryRun(ctx context.Context, s Spec) (Plan, error) {
	plan, _, err := b.planSpec(ctx, s)
	return plan, err
}

func (b Binary) planSpec(ctx context.Context, s Spec) (Plan, Spec, error) {
	plan, err := b.compare(ctx, s)
	if err == nil && plan.weakMatch && !s.Options.Checksum {
		s.Options.Checksum = true
		plan, err = b.compare(ctx, s)
	}
	if err == nil && plan.weakMatch {
		// --checksum falls back to size when an object has no usable hash.
		// Transfer the bytes before removing the source in this case.
		s.forceMoveTransfers = true
		plan, err = b.compare(ctx, s)
		if err == nil && plan.Same != 0 {
			return Plan{}, s, rpc.Errorf(rpc.KindInternal, "rclone cannot guarantee transfer before source deletion")
		}
	}
	return plan, s, err
}

func (b Binary) compare(ctx context.Context, s Spec) (Plan, error) {
	cmd, err := b.command(ctx, s, dryRun)
	if err != nil {
		return Plan{}, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "cannot start rclone: %v", err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "cannot start rclone: %v", err)
	}
	if err := startChild(cmd, b.guard); err != nil {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "cannot start rclone: %v", err)
	}

	pl := newPlanLog(s.Mode)
	// The comparison report on stdout is unframed. The same records occur
	// individually in the JSON log, with embedded newlines escaped. Check
	// the byte count so an incompatible logger cannot authorize a sync.
	var reportBytes int64
	var reportErr error
	done := make(chan struct{})
	go func() {
		reportBytes, reportErr = io.Copy(io.Discard, stdout)
		close(done)
	}()
	logErr := scanLines(stderr, pl.line)
	<-done
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return Plan{}, ctx.Err()
	}
	if waitErr != nil {
		return pl.plan, exitError(waitErr, pl.lastErr)
	}
	if err := errors.Join(reportErr, logErr); err != nil {
		return Plan{}, rpc.Errorf(rpc.KindInternal, "read rclone output: %v", err)
	}
	return pl.finish(reportBytes)
}

type Result struct {
	Stats   Stats       `json:"stats"`
	Errors  []FileError `json:"errors"`
	Skipped SkipReport  `json:"skipped"`
	// MaxDeleteReached reports that the run wanted to delete more than Spec.MaxDelete.
	MaxDeleteReached bool `json:"maxDeleteReached,omitempty"`
}

// maxDeleteMsg is rclone's message when --max-delete stops a deletion.
const maxDeleteMsg = "max-delete threshold reached"

// Run executes the transfer, reporting stats (about once per second) and
// per-file errors as they happen.
func (b Binary) Run(
	ctx context.Context, s Spec, onStats func(Stats), onPID func(int),
) (Result, error) {
	if s.Mode == ModeMove {
		plan, safeSpec, err := b.planSpec(ctx, s)
		if err != nil {
			return Result{Errors: plan.Errors}, err
		}
		s = safeSpec
	}
	cmd, err := b.command(ctx, s, realRun)
	if err != nil {
		return Result{}, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return Result{}, rpc.Errorf(rpc.KindInternal, "cannot start rclone: %v", err)
	}
	cmd.Stdout = io.Discard
	if err := startChild(cmd, b.guard); err != nil {
		return Result{}, rpc.Errorf(rpc.KindInternal, "cannot start rclone: %v", err)
	}
	if onPID != nil {
		onPID(cmd.Process.Pid)
	}
	rl := runLog{spec: s, onStats: onStats, res: Result{Errors: []FileError{}}}
	logErr := scanLines(stderr, rl.line)
	res := rl.res
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	if waitErr != nil {
		return res, exitError(waitErr, rl.lastErr)
	}
	if logErr != nil {
		return res, rpc.Errorf(rpc.KindInternal, "read rclone output: %v", logErr)
	}
	return res, nil
}

// runLog collects what a real run reports on stderr.
type runLog struct {
	spec    Spec
	onStats func(Stats)
	res     Result
	lastErr string
}

func (r *runLog) line(line []byte) {
	var l logLine
	if json.Unmarshal(line, &l) != nil {
		return
	}
	if l.Stats != nil {
		r.res.Stats = *l.Stats
		if r.onStats != nil {
			r.onStats(r.res.Stats)
		}
	}
	if r.spec.Written != nil && l.Level == "info" && l.Object != "" &&
		(strings.HasPrefix(l.Msg, "Copied (") || strings.HasPrefix(l.Msg, "Moved (")) {
		r.spec.Written(l.Object)
	}
	r.res.Skipped.note(l)
	if l.Level == "error" || l.Level == "critical" {
		r.lastErr = l.Msg
		if strings.Contains(l.Msg, maxDeleteMsg) {
			r.res.MaxDeleteReached = true
		}
		if len(r.res.Errors) < MaxErrors {
			r.res.Errors = append(r.res.Errors, FileError{Path: l.Object, Message: l.Msg})
		}
	}
}

// scanLines calls fn for each line of r. After a scan error (a line over
// 4 MiB) it still drains r: rclone would block writing to a full pipe.
func scanLines(r io.Reader, fn func(line []byte)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		fn(sc.Bytes())
	}
	if err := sc.Err(); err != nil {
		_, _ = io.Copy(io.Discard, r)
		return err
	}
	return nil
}

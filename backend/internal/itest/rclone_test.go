//go:build integration && linux

package itest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
)

func (b *Backend) waitState(t *testing.T, id, state string, timeout time.Duration) {
	t.Helper()
	if !waitFor(t, timeout, func() bool { return b.getJob(t, id).Run.State == state }) {
		t.Fatalf("job %s did not reach state %q within %v", id, state, timeout)
	}
}

// rclonePid waits for the rclone process of a running job.
func (b *Backend) rclonePid(t *testing.T, id string) int {
	t.Helper()
	var pid jobPid
	found := waitFor(t, 5*time.Second, func() bool {
		_ = b.Call(Ctx(t), "debug.jobPid", map[string]string{"id": id}, &pid)
		return pid.Pid != 0
	})
	if !found {
		t.Fatalf("debug.jobPid(%s) = 0 for 5s, want the rclone pid", id)
	}
	return pid.Pid
}

// waitExited waits up to 5 s for a process to go away.
func waitExited(t *testing.T, pid int) bool {
	t.Helper()
	return waitFor(t, 5*time.Second, func() bool { return !procAlive(pid) })
}

func slowJob(
	t *testing.T, b *Backend, conn, bucket string, files, size int, opts map[string]any,
) (job, string) {
	t.Helper()
	dir := t.TempDir()
	for i := range files {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("big%d.bin", i)), randomBytes(size), 0o644); err != nil {
			t.Fatalf("WriteFile(big%d.bin): %v", i, err)
		}
	}
	j := b.createJob(t, "slow", "sync", local(dir), bucketEP(conn, bucket, "slow"), opts)
	b.dryRun(t, j.ID) // a sync needs one before job.run
	return j, dir
}

// runningSlowJob is a sync of 2×16 MiB at 4 MB/s, running in rclone.
type runningSlowJob struct {
	fx  fixture
	job job
	dir string
	pid int
	// home is HOME and XDG_CONFIG_HOME of the backend and rclone.
	home string
}

// startSlowJob runs a slow sync job with the given options and waits for
// its rclone process. The job is canceled at the end of the test if it still
// runs.
func startSlowJob(t *testing.T, opts map[string]any) runningSlowJob {
	t.Helper()
	home := t.TempDir()
	fx := newFixture(t, BucketOptions{},
		withBackendEnv("HOME="+home, "XDG_CONFIG_HOME="+filepath.Join(home, ".config")))
	b := fx.b
	opts["bwLimitMBps"] = 4
	j, dir := slowJob(t, b, fx.conn, fx.bucket, 2, 16<<20, opts)
	for len(b.Notifications()) > 0 {
		<-b.Notifications()
	}
	if err := b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil); err != nil {
		t.Fatalf("job.run(%s): %v", j.ID, err)
	}
	t.Cleanup(func() {
		if b.getJob(t, j.ID).Run.State == "running" {
			_ = b.Call(Ctx(t), "job.cancel", map[string]string{"id": j.ID}, nil)
			b.waitJob(t, j.ID, 15*time.Second)
		}
	})
	b.waitState(t, j.ID, "running", 10*time.Second)
	return runningSlowJob{fx: fx, job: j, dir: dir, pid: b.rclonePid(t, j.ID), home: home}
}

func procCmdline(pid int) (string, bool) {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		return "", false
	}
	return string(bytes.ReplaceAll(data, []byte{0}, []byte{' '})), true
}

func procAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	status, err := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	return err == nil && !bytes.Contains(status, []byte("State:\tZ"))
}

// Job options reach rclone's command line, credentials do not, and rclone
// writes no config file of its own.
func TestRclone_FlagsAndSecrets(t *testing.T) {
	s := startSlowJob(t, map[string]any{"transfers": 7, "retries": 2, "checksum": true})
	e, b := s.fx.e, s.fx.b
	cmdline, ok := procCmdline(s.pid)
	if !ok {
		t.Fatalf("/proc/%d/cmdline not readable, want the running rclone", s.pid)
	}
	for _, want := range []string{
		"--transfers 7", "--bwlimit 4M", "--checksum", "--retries 3", "--config  ", "--use-json-log",
	} {
		if !strings.Contains(cmdline+" ", want) {
			t.Errorf("rclone command line = %s, want %q in it", cmdline, want)
		}
	}
	for _, secret := range []string{e.Root.Secret, e.Root.Key + ":"} {
		if strings.Contains(cmdline, secret) {
			t.Error("rclone command line contains credentials, want none")
		}
	}

	if err := b.Call(Ctx(t), "job.cancel", map[string]string{"id": s.job.ID}, nil); err != nil {
		t.Fatalf("job.cancel(%s): %v", s.job.ID, err)
	}
	b.waitJob(t, s.job.ID, 15*time.Second)
	if !waitExited(t, s.pid) {
		t.Fatalf("rclone (pid %d) still running 5s after job.cancel", s.pid)
	}
	err := filepath.WalkDir(s.home, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if strings.Contains(d.Name(), "rclone") {
			t.Errorf("rclone left %s behind, want no rclone files in HOME", p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir(%s): %v", s.home, err)
	}
}

func TestRclone_Progress(t *testing.T) {
	s := startSlowJob(t, map[string]any{})
	b := s.fx.b
	var bytesSeen []int64
	collect := time.After(2500 * time.Millisecond)
loop:
	for {
		select {
		case m := <-b.Notifications():
			if m.Method != "job.event" {
				continue
			}
			var ev job
			_ = json.Unmarshal(m.Params, &ev)
			if ev.ID == s.job.ID && ev.Run.State == "running" && ev.Run.Stats.TotalBytes > 0 {
				bytesSeen = append(bytesSeen, ev.Run.Stats.Bytes)
			}
		case <-collect:
			break loop
		}
	}
	if len(bytesSeen) < 2 {
		t.Fatalf("job.event progress in 2.5s = %v, want at least 2 events", bytesSeen)
	}
	for i := 1; i < len(bytesSeen); i++ {
		if bytesSeen[i] < bytesSeen[i-1] {
			t.Fatalf("job.event progress bytes = %v, want non-decreasing", bytesSeen)
		}
	}
}

// A canceled job stops rclone, and a rerun without the bandwidth limit
// finishes what is left.
func TestRclone_CancelAndRerun(t *testing.T) {
	s := startSlowJob(t, map[string]any{})
	b, conn, bucket, id := s.fx.b, s.fx.conn, s.fx.bucket, s.job.ID
	if err := b.Call(Ctx(t), "job.cancel", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("job.cancel(%s): %v", id, err)
	}
	got := b.waitJob(t, id, 15*time.Second)
	if got.Run.State != "canceled" {
		t.Fatalf("job state after job.cancel = %q, want canceled", got.Run.State)
	}
	if !waitExited(t, s.pid) {
		t.Fatalf("rclone (pid %d) still running 5s after job.cancel", s.pid)
	}
	expectKind(t, "job.cancel", b.Call(Ctx(t), "job.cancel", map[string]string{"id": id}, nil), rpc.KindConflict)

	b.updateJob(t, id, "slow", "sync", local(s.dir), bucketEP(conn, bucket, "slow"),
		map[string]any{"transfers": 4})
	got = b.runJob(t, id, time.Minute)
	if got.Run.State != "done" || got.Run.Stats.Bytes != got.Run.Stats.TotalBytes {
		t.Fatalf("job.run(%s) after cancel = %+v, want state done with all bytes", id, got.Run)
	}
	if p := b.dryRun(t, id); p.Add+p.Update+p.Delete != 0 {
		t.Fatalf("job.dryRun(%s) after the rerun = %+v, want nothing to do", id, p)
	}
}

func TestRclone_ConcurrencyLimit(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	var ids []string
	for range 4 {
		j, _ := slowJob(t, b, conn, bucket, 1, 8<<20, map[string]any{"bwLimitMBps": 1})
		ids = append(ids, j.ID)
	}
	for _, id := range ids {
		if err := b.Call(Ctx(t), "job.run", map[string]string{"id": id}, nil); err != nil {
			t.Fatalf("job.run(%s): %v", id, err)
		}
	}
	ok := waitFor(t, 10*time.Second, func() bool {
		counts := make(map[string]int, 2)
		for _, id := range ids {
			counts[b.getJob(t, id).Run.State]++
		}
		return counts["running"] == 3 && counts["queued"] == 1
	})
	if !ok {
		t.Fatal("job states never became 3 running + 1 queued within 10s")
	}
	expectKind(t, "job.run", b.Call(Ctx(t), "job.run", map[string]string{"id": ids[0]}, nil), rpc.KindConflict)
	expectKind(t, "job.delete", b.Call(Ctx(t), "job.delete", map[string]string{"id": ids[0]}, nil), rpc.KindConflict)
	for _, id := range ids {
		_ = b.Call(Ctx(t), "job.cancel", map[string]string{"id": id}, nil)
	}
	for _, id := range ids {
		if s := b.waitJob(t, id, 15*time.Second).Run.State; s != "canceled" {
			t.Errorf("job %s state after job.cancel = %q, want canceled", id, s)
		}
	}
}

func TestRclone_CrashMarksInterrupted(t *testing.T) {
	cfg := t.TempDir()
	keyring := "OCTOD_KEYRING=file:" + filepath.Join(cfg, "test-keyring.json")
	fx := newFixture(t, BucketOptions{}, withConfigDir(cfg), withBackendEnv(keyring))
	b, conn, bucket := fx.b, fx.conn, fx.bucket
	j, dir := slowJob(t, b, conn, bucket, 1, 16<<20, map[string]any{"bwLimitMBps": 2})
	if err := b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil); err != nil {
		t.Fatalf("job.run(%s): %v", j.ID, err)
	}
	b.waitState(t, j.ID, "running", 10*time.Second)
	pid := b.rclonePid(t, j.ID)
	b.Kill()
	if !waitExited(t, pid) {
		t.Fatalf("rclone (pid %d) still running 5s after the backend was killed", pid)
	}

	b2 := StartBackendIn(t, cfg, keyring)
	got := b2.getJob(t, j.ID)
	if got.Run.State != "interrupted" || got.Run.Message == "" {
		t.Fatalf("job.get(%s) after restart = %+v, want state interrupted with a message",
			j.ID, got.Run)
	}
	b2.updateJob(t, j.ID, "slow", "sync", local(dir), bucketEP(conn, bucket, "slow"), nil)
	if got := b2.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(%s) after the crash = %+v, want state done", j.ID, got.Run)
	}
}

func TestRclone_MissingOrOld(t *testing.T) {
	e := LoadEnv(t)
	old := filepath.Join(t.TempDir(), "rclone")
	writeFile(t, old, "#!/bin/sh\necho 'rclone v1.50.2'\n")
	if err := os.Chmod(old, 0o755); err != nil {
		t.Fatalf("Chmod(%s): %v", old, err)
	}
	tests := []struct {
		name     string
		givePath string
		// wantMessage must appear in the dry run error; "" accepts any message.
		wantMessage string
	}{
		{name: "missing", givePath: "/nonexistent/rclone"},
		{name: "old", givePath: old, wantMessage: "too old"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := StartBackend(t, "OCTOD_RCLONE="+tt.givePath)
			conn := b.CreateConnection(t, e, e.Root)
			j := b.createJob(t, "j", "copy", local(t.TempDir()), bucketEP(conn, "seed-plain", "x"), nil)
			err := b.Call(Ctx(t), "job.dryRun", map[string]string{"id": j.ID}, nil)
			expectKind(t, "job.dryRun", err, rpc.KindNotImplemented)
			expectKind(t, "job.run", b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil), rpc.KindNotImplemented)
			expectKind(t, "rclone.info", b.Call(Ctx(t), "rclone.info", nil, nil), rpc.KindNotImplemented)
			if !strings.Contains(err.Error(), tt.wantMessage) {
				t.Errorf("job.dryRun() = %v, want message containing %q", err, tt.wantMessage)
			}
		})
	}
	b := StartBackend(t)
	var info struct {
		Path    string `json:"path"`
		Version string `json:"version"`
	}
	if err := b.Call(Ctx(t), "rclone.info", nil, &info); err != nil {
		t.Fatalf("rclone.info: %v", err)
	}
	if info.Version == "" {
		t.Errorf("rclone.info() = %+v, want a version", info)
	}
}

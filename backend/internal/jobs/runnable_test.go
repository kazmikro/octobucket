package jobs

import (
	"context"
	"os"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
)

func TestRunBlock(t *testing.T) {
	now := time.Now()
	fresh := &PlanSummary{At: now.Add(-time.Minute), Basis: "b"}
	tests := []struct {
		name    string
		giveJob Job
		want    string
	}{
		{"copy", Job{Mode: rclone.ModeCopy, Run: Run{State: StateIdle}}, ""},
		{"sync without dry run", Job{Mode: rclone.ModeSync, Run: Run{State: StateDone}}, DetailNoDryRun},
		{"sync with fresh dry run", Job{Mode: rclone.ModeSync, Plan: fresh}, ""},
		{"sync at expiry", Job{Mode: rclone.ModeSync, Plan: &PlanSummary{At: now.Add(-MaxPlanAge), Basis: "b"}},
			DetailDryRunStale},
		{"sync with a plan of another basis", Job{Mode: rclone.ModeSync,
			Plan: &PlanSummary{At: now.Add(-time.Minute), Basis: "other"}}, DetailDryRunStale},
		{"sync with a plan without basis", Job{Mode: rclone.ModeSync,
			Plan: &PlanSummary{At: now.Add(-time.Minute)}}, DetailDryRunStale},
		{"copy with a plan of another basis", Job{Mode: rclone.ModeCopy,
			Plan: &PlanSummary{At: now.Add(-time.Minute), Basis: "other"}}, ""},
		{"queued", Job{Mode: rclone.ModeCopy, Run: Run{State: StateQueued}}, DetailActive},
		{"running sync", Job{Mode: rclone.ModeSync, Plan: fresh, Run: Run{State: StateRunning}},
			DetailActive},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := view(&tt.giveJob, now, "b")
			if got.RunBlocked != tt.want || got.CanRun != (tt.want == "") {
				t.Errorf("view() canRun, runBlocked = %v, %q, want %v, %q",
					got.CanRun, got.RunBlocked, tt.want == "", tt.want)
			}
		})
	}
}

// eventLog records the job.event notifications of a manager.
type eventLog struct {
	mu     sync.Mutex
	events []Job
}

func (l *eventLog) notify(method string, params any) {
	j, ok := params.(Job)
	if method != "job.event" || !ok {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, j)
}

func (l *eventLog) last() (Job, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.events) == 0 {
		return Job{}, false
	}
	return l.events[len(l.events)-1], true
}

// The moment a dry run expires, a job.event says the sync cannot run: a
// client learns it without a clock of its own.
func TestPlanExpiryEmitsJobEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		var log eventLog
		m.notify = log.notify
		var ran rclone.Spec
		m.findRunner = func(context.Context) (runner, error) {
			return planRunner{plan: rclone.Plan{Add: 1}, ran: &ran}, nil
		}
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		j, err := m.Create(t.Context(), Input{
			Name: "j", Mode: rclone.ModeSync,
			Source: Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
			Dest:   Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		if j.CanRun || j.RunBlocked != DetailNoDryRun {
			t.Errorf("Create() canRun, runBlocked = %v, %q, want false, %q",
				j.CanRun, j.RunBlocked, DetailNoDryRun)
		}
		if _, err := m.DryRun(t.Context(), j.ID); err != nil {
			t.Fatalf("DryRun(): %v", err)
		}
		if got, _ := log.last(); !got.CanRun {
			t.Errorf("job.event after DryRun canRun = false (%q), want true", got.RunBlocked)
		}

		time.Sleep(MaxPlanAge)
		synctest.Wait()
		got, ok := log.last()
		if !ok || got.CanRun || got.RunBlocked != DetailDryRunStale {
			t.Errorf("job.event at expiry canRun, runBlocked = %v, %q, want false, %q",
				got.CanRun, got.RunBlocked, DetailDryRunStale)
		}
		_, err = m.Run(t.Context(), j.ID, 0)
		if e := rpc.AsError(err); e.Kind() != rpc.KindConflict || e.Data.Detail != DetailDryRunStale {
			t.Errorf("Run() after expiry = %v, want a conflict %s", err, DetailDryRunStale)
		}
		m.Shutdown()
	})
}

func TestRunRefusesActiveJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		m.findRunner = func(context.Context) (runner, error) { return blockingRunner{}, nil }
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		j, err := m.Create(t.Context(), Input{
			Name: "j", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
		})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		started, err := m.Run(t.Context(), j.ID, 0)
		if err != nil {
			t.Fatalf("Run(): %v", err)
		}
		if started.CanRun || started.RunBlocked != DetailActive {
			t.Errorf("Run() canRun, runBlocked = %v, %q, want false, %q",
				started.CanRun, started.RunBlocked, DetailActive)
		}
		synctest.Wait()
		_, err = m.Run(t.Context(), j.ID, 0)
		if e := rpc.AsError(err); e.Kind() != rpc.KindConflict || e.Data.Detail != DetailActive {
			t.Errorf("Run() of a running job = %v, want a conflict %s", err, DetailActive)
		}
		m.Shutdown()
	})
}

// canRun is derived for answers: jobs.json does not keep it.
func TestCanRunIsNotSaved(t *testing.T) {
	m, cm := newManager(t)
	c := addConn(t, cm, "c", "http://127.0.0.1:19000")
	j, err := m.Create(t.Context(), Input{
		Name: "j", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
	})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	if !j.CanRun {
		t.Errorf("Create() of a copy canRun = false (%q), want true", j.RunBlocked)
	}
	data, err := os.ReadFile(m.path)
	if err != nil {
		t.Fatalf("os.ReadFile(jobs.json): %v", err)
	}
	if strings.Contains(string(data), "canRun") || strings.Contains(string(data), "runBlocked") {
		t.Errorf("jobs.json = %s, want no canRun or runBlocked", data)
	}
}

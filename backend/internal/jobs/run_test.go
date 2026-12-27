package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/s3x"
	"octobucket/backend/internal/source"
)

// The remotes of a job are what the runtime of the connection's kind says,
// passed to rclone through its environment.
func TestPrepareTakesRemotesFromTheRuntime(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	b := addConn(t, cm, "b", "http://127.0.0.1:19001")
	j := Job{ID: "j", Name: "j", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "src", Prefix: "p/"},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: b, Bucket: "dst"}}
	p, err := m.prepare(t.Context(), j)
	if err != nil {
		t.Fatalf("prepare(): %v", err)
	}
	defer p.clean()
	want := []string{
		"RCLONE_CONFIG_SRC_AT=src", "RCLONE_CONFIG_SRC_TOKEN=s3cr3t-a", "RCLONE_CONFIG_SRC_TYPE=fake",
		"RCLONE_CONFIG_DST_AT=dst", "RCLONE_CONFIG_DST_TOKEN=s3cr3t-b", "RCLONE_CONFIG_DST_TYPE=fake",
	}
	if diff := cmp.Diff(want, p.spec.Env); diff != "" {
		t.Errorf("prepare().spec.Env mismatch (-want +got):\n%s", diff)
	}
	if got, want := p.spec.Src, "SRC:root/src/p/"; got != want {
		t.Errorf("prepare().spec.Src = %q, want %q", got, want)
	}
	if got, want := p.spec.Dst, "DST:root/dst/"; got != want {
		t.Errorf("prepare().spec.Dst = %q, want %q", got, want)
	}
	if !slices.Contains(p.spec.Flags, "--ca-cert") {
		t.Errorf("prepare().spec.Flags = %q, want it to contain --ca-cert", p.spec.Flags)
	}
	const raw = "denied for s3cr3t-a"
	if got := p.scrubText(raw); strings.Contains(got, "s3cr3t-a") {
		t.Errorf("scrubText(%q) = %q, want the secret removed", raw, got)
	}
}

// A side that skips TLS verification leaves the other one verified: the
// setting is in the remote of that side, never in rclone's global flags.
func TestPrepareKeepsInsecureTLSToItsSide(t *testing.T) {
	providers := builtin.Registry()
	m, cm := newManagerWith(t, providers)
	rt := s3x.NewRuntime(s3x.NewClients(cm, providers))
	if err := providers.SetRuntime(s3kind.KindID, rt); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	insecure := addTLSConn(t, cm, "insecure", true)
	verified := addTLSConn(t, cm, "verified", false)
	for _, tt := range []struct {
		name         string
		giveSrc      string
		giveDst      string
		wantOverride string
	}{
		{"insecure source", insecure, verified, "SRC"},
		{"insecure dest", verified, insecure, "DST"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			j := Job{ID: "j", Name: "j", Mode: rclone.ModeCopy,
				Source: Endpoint{Type: EndpointConnection, ConnID: tt.giveSrc, Bucket: "src"},
				Dest:   Endpoint{Type: EndpointConnection, ConnID: tt.giveDst, Bucket: "dst"}}
			p, err := m.prepare(t.Context(), j)
			if err != nil {
				t.Fatalf("prepare(): %v", err)
			}
			defer p.clean()
			var overrides []string
			for _, kv := range p.spec.Env {
				if strings.Contains(kv, "_OVERRIDE.") {
					overrides = append(overrides, kv)
				}
			}
			want := []string{"RCLONE_CONFIG_" + tt.wantOverride + "_OVERRIDE.NO_CHECK_CERTIFICATE=true"}
			if diff := cmp.Diff(want, overrides); diff != "" {
				t.Errorf("prepare().spec.Env overrides mismatch (-want +got):\n%s", diff)
			}
			args, err := p.spec.Args()
			if err != nil {
				t.Fatalf("Args(): %v", err)
			}
			if slices.Contains(args, "--no-check-certificate") {
				t.Errorf("Args() = %q, want no global --no-check-certificate", args)
			}
		})
	}
}

func addTLSConn(t *testing.T, cm *conn.Manager, name string, insecure bool) string {
	t.Helper()
	settings, _ := json.Marshal(map[string]any{"endpoint": "https://127.0.0.1:19443",
		"accessKeyId": "AK", "insecureTls": insecure})
	c, err := cm.Create(t.Context(), conn.Input{
		Name:     name,
		Provider: "minio",
		Settings: settings,
		Secrets:  map[string]*string{s3kind.SecretAccessKey: secret("s3cr3t-" + name)},
	})
	if err != nil {
		t.Fatalf("conn.Manager.Create(%q): %v", name, err)
	}
	return c.ID
}

func TestPrepareRejectsSavedOverlappingJob(t *testing.T) {
	m, cm := newManager(t)
	a := addConn(t, cm, "a", "http://127.0.0.1:19000")
	// as if saved by an older version, bypassing validate
	j := Job{ID: "old", Name: "old", Mode: rclone.ModeSync,
		Source: Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk", Prefix: "a/b/"},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: a, Bucket: "bk", Prefix: "a/"}}
	if _, err := m.prepare(t.Context(), j); err == nil {
		t.Fatal("prepare(overlapping job) = nil error, want an error")
	}
}

func TestCheckPlan(t *testing.T) {
	now := time.Now()
	fresh := now.Add(-time.Minute)
	overThreshold := &PlanSummary{At: fresh, Delete: 3, Same: 5, Basis: "b"}
	threshold := rclone.Options{MaxDelete: 2}
	emptySource := &PlanSummary{At: fresh, Delete: 3, Basis: "b"}
	mostDeleted := &PlanSummary{At: fresh, Add: 4, Delete: 10, Same: 6, Update: 3, Basis: "b"}
	tests := []struct {
		name        string
		giveJob     Job
		giveConfirm int
		wantDetail  string // "" = allowed; else the code of a conflict
	}{
		{
			name:    "copy needs no plan",
			giveJob: Job{Mode: rclone.ModeCopy},
		},
		{
			name:       "sync without plan",
			giveJob:    Job{Mode: rclone.ModeSync},
			wantDetail: DetailNoDryRun,
		},
		{
			name:    "fresh plan",
			giveJob: Job{Mode: rclone.ModeSync, Plan: &PlanSummary{At: fresh, Basis: "b"}},
		},
		{
			name: "old plan",
			giveJob: Job{
				Mode: rclone.ModeSync,
				Plan: &PlanSummary{At: now.Add(-MaxPlanAge - time.Second), Basis: "b"},
			},
			wantDetail: DetailDryRunStale,
		},
		{
			name:       "plan of another basis",
			giveJob:    Job{Mode: rclone.ModeSync, Plan: &PlanSummary{At: fresh, Basis: "other"}},
			wantDetail: DetailDryRunStale,
		},
		{
			name: "over threshold, confirmed, of another basis",
			giveJob: Job{
				Mode: rclone.ModeSync, Options: threshold,
				Plan: &PlanSummary{At: fresh, Delete: 3, Same: 5},
			},
			giveConfirm: 3,
			wantDetail:  DetailDryRunStale,
		},
		{
			name:       "over threshold, not confirmed",
			giveJob:    Job{Mode: rclone.ModeSync, Options: threshold, Plan: overThreshold},
			wantDetail: DetailTooManyDeletes,
		},
		{
			name:        "over threshold, wrong number",
			giveJob:     Job{Mode: rclone.ModeSync, Options: threshold, Plan: overThreshold},
			giveConfirm: 2,
			wantDetail:  DetailTooManyDeletes,
		},
		{
			name:        "over threshold, confirmed",
			giveJob:     Job{Mode: rclone.ModeSync, Options: threshold, Plan: overThreshold},
			giveConfirm: 3,
		},
		{
			name: "over threshold and old",
			giveJob: Job{Mode: rclone.ModeSync, Options: threshold, Plan: &PlanSummary{
				At: now.Add(-MaxPlanAge - time.Second), Delete: 3, Same: 5, Basis: "b",
			}},
			giveConfirm: 3,
			wantDetail:  DetailDryRunStale,
		},
		{
			name:    "deletes under the threshold",
			giveJob: Job{Mode: rclone.ModeSync, Options: rclone.Options{MaxDelete: 3}, Plan: overThreshold},
		},
		{
			name:       "empty source without a threshold, not confirmed",
			giveJob:    Job{Mode: rclone.ModeSync, Plan: emptySource},
			wantDetail: DetailSourceEmpty,
		},
		{
			name:        "empty source, wrong number",
			giveJob:     Job{Mode: rclone.ModeSync, Plan: emptySource},
			giveConfirm: 2,
			wantDetail:  DetailSourceEmpty,
		},
		{
			name:        "empty source, confirmed",
			giveJob:     Job{Mode: rclone.ModeSync, Plan: emptySource},
			giveConfirm: 3,
		},
		{
			name:       "empty source under a threshold",
			giveJob:    Job{Mode: rclone.ModeSync, Options: rclone.Options{MaxDelete: 5}, Plan: emptySource},
			wantDetail: DetailSourceEmpty,
		},
		{
			name: "empty source, confirmed, old",
			giveJob: Job{Mode: rclone.ModeSync, Plan: &PlanSummary{
				At: now.Add(-MaxPlanAge - time.Second), Delete: 3, Basis: "b",
			}},
			giveConfirm: 3,
			wantDetail:  DetailDryRunStale,
		},
		{
			name:       "most of the destination, not confirmed",
			giveJob:    Job{Mode: rclone.ModeSync, Plan: mostDeleted},
			wantDetail: DetailMostDeleted,
		},
		{
			name:        "most of the destination, confirmed",
			giveJob:     Job{Mode: rclone.ModeSync, Plan: mostDeleted},
			giveConfirm: 10,
		},
		{
			name:    "copy with a plan that would delete",
			giveJob: Job{Mode: rclone.ModeCopy, Plan: emptySource},
		},
		{
			name:    "move with a plan that would delete",
			giveJob: Job{Mode: rclone.ModeMove, Plan: mostDeleted},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkPlan(&tt.giveJob, tt.giveConfirm, now, "b")
			if tt.wantDetail == "" {
				if err != nil {
					t.Fatalf("checkPlan(confirm %d) = %v, want nil", tt.giveConfirm, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("checkPlan(confirm %d) = nil, want a conflict with detail %q",
					tt.giveConfirm, tt.wantDetail)
			}
			re := rpc.AsError(err)
			if re.Kind() != rpc.KindConflict || re.Data.Detail != tt.wantDetail {
				t.Errorf("checkPlan(confirm %d) = %v, want a conflict with detail %q",
					tt.giveConfirm, err, tt.wantDetail)
			}
		})
	}
}

func TestAnnotate(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name          string
		giveMode      rclone.Mode
		giveMaxDelete int
		giveDelete    int
		wantOver      bool
	}{
		{
			name:       "no threshold",
			giveMode:   rclone.ModeSync,
			giveDelete: 100,
		},
		{
			name:          "under",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 5,
			giveDelete:    4,
		},
		{
			name:          "at the threshold",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 5,
			giveDelete:    5,
		},
		{
			name:          "over",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 5,
			giveDelete:    6,
			wantOver:      true,
		},
		{
			name:          "copy never deletes",
			giveMode:      rclone.ModeCopy,
			giveMaxDelete: 5,
			giveDelete:    6,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := PlanSummary{At: at, Delete: tt.giveDelete}
			annotate(&p, tt.giveMode, rclone.Options{MaxDelete: tt.giveMaxDelete})
			if p.OverThreshold != tt.wantOver {
				t.Errorf("annotate(delete %d, %s, maxDelete %d) OverThreshold = %v, want %v",
					tt.giveDelete, tt.giveMode, tt.giveMaxDelete, p.OverThreshold, tt.wantOver)
			}
			if want := at.Add(MaxPlanAge); !p.ExpiresAt.Equal(want) {
				t.Errorf("annotate() ExpiresAt = %v, want %v", p.ExpiresAt, want)
			}
		})
	}
}

func TestAnnotateConfirmReason(t *testing.T) {
	tests := []struct {
		name          string
		giveMode      rclone.Mode
		giveMaxDelete int
		givePlan      PlanSummary
		wantReason    string
		wantEmpty     bool
	}{
		{
			name:     "nothing deleted",
			giveMode: rclone.ModeSync,
			givePlan: PlanSummary{Add: 3},
		},
		{
			name:       "empty source, one deletion",
			giveMode:   rclone.ModeSync,
			givePlan:   PlanSummary{Delete: 1},
			wantReason: DetailSourceEmpty,
			wantEmpty:  true,
		},
		{
			name:          "empty source over a threshold",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 2,
			givePlan:      PlanSummary{Delete: 30},
			wantReason:    DetailSourceEmpty,
			wantEmpty:     true,
		},
		{
			name:     "a source file only updated keeps the source nonempty",
			giveMode: rclone.ModeSync,
			givePlan: PlanSummary{Update: 1, Delete: 1},
		},
		{
			name:       "more than half deleted, at the floor",
			giveMode:   rclone.ModeSync,
			givePlan:   PlanSummary{Add: 50, Delete: MinMostDeleted, Same: MinMostDeleted - 1},
			wantReason: DetailMostDeleted,
		},
		{
			name:     "more than half deleted, under the floor",
			giveMode: rclone.ModeSync,
			givePlan: PlanSummary{Add: 50, Delete: MinMostDeleted - 1, Same: 1},
		},
		{
			name:     "exactly half deleted",
			giveMode: rclone.ModeSync,
			givePlan: PlanSummary{Delete: 20, Same: 15, Update: 5},
		},
		{
			name:       "updated files count as kept",
			giveMode:   rclone.ModeSync,
			givePlan:   PlanSummary{Delete: 21, Same: 15, Update: 5},
			wantReason: DetailMostDeleted,
		},
		{
			name:          "most deleted and over a threshold",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 5,
			givePlan:      PlanSummary{Delete: 20, Same: 1},
			wantReason:    DetailMostDeleted,
		},
		{
			name:          "over a threshold only",
			giveMode:      rclone.ModeSync,
			giveMaxDelete: 5,
			givePlan:      PlanSummary{Delete: 6, Same: 100},
			wantReason:    DetailTooManyDeletes,
		},
		{
			name:     "copy",
			giveMode: rclone.ModeCopy,
			givePlan: PlanSummary{Delete: 20},
		},
		{
			name:     "move",
			giveMode: rclone.ModeMove,
			givePlan: PlanSummary{Delete: 20, DeleteSource: 20},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := tt.givePlan
			annotate(&p, tt.giveMode, rclone.Options{MaxDelete: tt.giveMaxDelete})
			if p.ConfirmReason != tt.wantReason || p.SourceEmpty != tt.wantEmpty {
				t.Errorf("annotate(%+v, %s, maxDelete %d) = reason %q, sourceEmpty %v; "+
					"want %q, %v", tt.givePlan, tt.giveMode, tt.giveMaxDelete,
					p.ConfirmReason, p.SourceEmpty, tt.wantReason, tt.wantEmpty)
			}
		})
	}
}

// A sync from an empty source needs the confirmation without any threshold,
// for a run started now and for one that waited in the queue.
func TestRunFromEmptySourceNeedsConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		var ran rclone.Spec
		r := planRunner{plan: rclone.Plan{Delete: 4}, ran: &ran}
		m.findRunner = func(context.Context) (runner, error) { return r, nil }
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		j, err := m.Create(t.Context(), Input{
			Name: "j", Mode: rclone.ModeSync,
			Source: Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
			Dest:   Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		if j.Options.MaxDelete != 0 {
			t.Fatalf("Create().Options.MaxDelete = %d, want the default 0", j.Options.MaxDelete)
		}
		p, err := m.DryRun(t.Context(), j.ID)
		if err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		if !p.SourceEmpty || p.ConfirmReason != DetailSourceEmpty || p.OverThreshold {
			t.Fatalf("DryRun(%q) = %+v, want sourceEmpty with confirmReason %s",
				j.ID, p, DetailSourceEmpty)
		}
		for _, confirm := range []int{0, 3, 5} {
			_, err := m.Run(t.Context(), j.ID, confirm)
			if re := rpc.AsError(err); err == nil || re.Kind() != rpc.KindConflict ||
				re.Data.Detail != DetailSourceEmpty {
				t.Fatalf("Run(%q, %d) = %v, want a conflict with detail %s",
					j.ID, confirm, err, DetailSourceEmpty)
			}
		}
		if got, _ := m.Get(j.ID); got.Run.State != StateIdle || ran.Src != "" {
			t.Fatalf("after refused runs: state %s, rclone ran %q; want idle, not run",
				got.Run.State, ran.Src)
		}
		if _, err := m.Run(t.Context(), j.ID, 4); err != nil {
			t.Fatalf("Run(%q, 4): %v", j.ID, err)
		}
		synctest.Wait()
		if ran.MaxDelete == nil || *ran.MaxDelete != 4 {
			t.Errorf("Spec.MaxDelete of the run = %v, want the planned 4", ran.MaxDelete)
		}
		if got, _ := m.Get(j.ID); got.Run.State != StateDone {
			t.Errorf("Get(%q).Run = %+v, want state %s", j.ID, got.Run, StateDone)
		}
		m.Shutdown()
	})
}

// planRunner returns a fixed plan and records the spec of the real run.
type planRunner struct {
	plan    rclone.Plan
	planErr error
	result  rclone.Result
	ran     *rclone.Spec
}

func (r planRunner) DryRun(context.Context, rclone.Spec) (rclone.Plan, error) {
	return r.plan, r.planErr
}

func (r planRunner) Run(
	_ context.Context, s rclone.Spec, _ func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	*r.ran = s
	if r.result.MaxDeleteReached {
		return r.result, rpc.Errorf(rpc.KindInternal, "rclone failed (exit 1): max-delete")
	}
	return r.result, nil
}

func TestRunOverThresholdNeedsConfirmation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		var ran rclone.Spec
		r := planRunner{plan: rclone.Plan{Add: 1, Delete: 3}, ran: &ran}
		m.findRunner = func(context.Context) (runner, error) { return r, nil }
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		// a local destination: the dry run asks no bucket about versioning
		j, err := m.Create(t.Context(), Input{
			Name: "j", Mode: rclone.ModeSync,
			Source:  Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
			Dest:    Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Options: rclone.Options{MaxDelete: 2},
		})
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		p, err := m.DryRun(t.Context(), j.ID)
		if err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		if !p.OverThreshold {
			t.Fatalf("DryRun(%q) = %+v, want OverThreshold", j.ID, p)
		}
		if want := p.At.Add(MaxPlanAge); !p.ExpiresAt.Equal(want) {
			t.Errorf("DryRun(%q).ExpiresAt = %v, want %v", j.ID, p.ExpiresAt, want)
		}
		for _, confirm := range []int{0, 2, 4} {
			_, err := m.Run(t.Context(), j.ID, confirm)
			if err == nil {
				t.Fatalf("Run(%q, %d) = nil, want detail %s", j.ID, confirm, DetailTooManyDeletes)
			}
			if re := rpc.AsError(err); re.Data.Detail != DetailTooManyDeletes {
				t.Fatalf("Run(%q, %d) = %v, want detail %s",
					j.ID, confirm, err, DetailTooManyDeletes)
			}
		}
		if _, err := m.Run(t.Context(), j.ID, 3); err != nil {
			t.Fatalf("Run(%q, 3): %v", j.ID, err)
		}
		synctest.Wait()
		if ran.MaxDelete == nil || *ran.MaxDelete != 3 {
			t.Errorf("Spec.MaxDelete of the run = %v, want the planned 3", ran.MaxDelete)
		}
		if got, _ := m.Get(j.ID); got.Run.State != StateDone || got.Run.Detail != "" {
			t.Errorf("Get(%q).Run = %+v, want state %s without a detail",
				j.ID, got.Run, StateDone)
		}

		// rclone hit --max-delete: the run fails with a code
		r.result = rclone.Result{MaxDeleteReached: true}
		m.findRunner = func(context.Context) (runner, error) { return r, nil }
		if _, err := m.DryRun(t.Context(), j.ID); err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		if _, err := m.Run(t.Context(), j.ID, 3); err != nil {
			t.Fatalf("Run(%q, 3): %v", j.ID, err)
		}
		synctest.Wait()
		got, _ := m.Get(j.ID)
		if got.Run.State != StateFailed || got.Run.Detail != DetailMaxDeleteReached ||
			got.Run.Message == "" {
			t.Errorf("Get(%q).Run = %+v, want state %s with detail %s and a message",
				j.ID, got.Run, StateFailed, DetailMaxDeleteReached)
		}
		m.Shutdown()
	})
}

// blockingRunner runs until canceled.
type blockingRunner struct{}

func (blockingRunner) DryRun(context.Context, rclone.Spec) (rclone.Plan, error) {
	return rclone.Plan{}, nil
}

func (blockingRunner) Run(
	ctx context.Context, _ rclone.Spec, _ func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	<-ctx.Done()
	return rclone.Result{}, ctx.Err()
}

func TestRunQueuesAndShutdownWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t) // concurrency 1
		m.findRunner = func(context.Context) (runner, error) { return blockingRunner{}, nil }
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		newJob := func(name string) string {
			t.Helper()
			j, err := m.Create(t.Context(), Input{
				Name: name, Mode: rclone.ModeCopy,
				Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
				Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b", Prefix: name},
			})
			if err != nil {
				t.Fatalf("Create(%q): %v", name, err)
			}
			return j.ID
		}
		first, second := newJob("one"), newJob("two")
		for _, id := range []string{first, second} {
			if _, err := m.Run(t.Context(), id, 0); err != nil {
				t.Fatalf("Run(%q): %v", id, err)
			}
			// Both goroutines race for the one slot; let first take it.
			synctest.Wait()
		}
		state := func(id string) State {
			t.Helper()
			j, err := m.Get(id)
			if err != nil {
				t.Fatalf("Get(%q): %v", id, err)
			}
			return j.Run.State
		}
		if got := state(first); got != StateRunning {
			t.Errorf("state of the first job = %s, want %s", got, StateRunning)
		}
		if got := state(second); got != StateQueued {
			t.Errorf("state of the second job = %s, want %s (one slot)", got, StateQueued)
		}

		m.Shutdown() // returns only after both goroutines ended
		for _, id := range []string{first, second} {
			if got := state(id); got != StateCanceled {
				t.Errorf("state of %s after Shutdown = %s, want %s", id, got, StateCanceled)
			}
		}
		_, err := m.Run(t.Context(), first, 0)
		if err == nil || rpc.AsError(err).Kind() != rpc.KindConflict {
			t.Errorf("Run(%q) after Shutdown = %v, want a conflict", first, err)
		}
	})
}

func TestScrubRemovesCredentialsFromRcloneMessages(t *testing.T) {
	p := prepared{secrets: []creds.Secret{creds.NewSecret("hunter2"), creds.NewSecret("")}}
	errs := []rclone.FileError{{Path: "a.txt", Message: "denied for key hunter2"}}
	err := p.scrub(errs, rpc.Errorf(rpc.KindInternal, "rclone failed: bad secret hunter2"))

	if got, want := errs[0].Message, "denied for key REDACTED"; got != want {
		t.Errorf("scrub() file error = %q, want %q", got, want)
	}
	re := rpc.AsError(err)
	if want := "rclone failed: bad secret REDACTED"; re.Message != want {
		t.Errorf("scrub() error message = %q, want %q", re.Message, want)
	}
	if re.Kind() != rpc.KindInternal {
		t.Errorf("scrub() error kind = %s, want %s", re.Kind(), rpc.KindInternal)
	}
	if err := p.scrub(nil, context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("scrub(nil, context.Canceled) = %v, want %v passed through",
			err, context.Canceled)
	}
}

func TestFiltersReachRcloneAndResetThePlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm := newManager(t)
		var ran rclone.Spec
		m.findRunner = func(context.Context) (runner, error) {
			return planRunner{plan: rclone.Plan{Add: 1}, ran: &ran}, nil
		}
		c := addConn(t, cm, "c", "http://127.0.0.1:19000")
		in := Input{
			Name: "j", Mode: rclone.ModeCopy,
			Source:  Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
			Dest:    Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Filters: rclone.Filters{Exclude: []string{" *.tmp"}},
		}
		j, err := m.Create(t.Context(), in)
		if err != nil {
			t.Fatalf("Create(): %v", err)
		}
		if want := []string{"*.tmp"}; !slices.Equal(j.Filters.Exclude, want) {
			t.Errorf("Create().Filters.Exclude = %q, want %q", j.Filters.Exclude, want)
		}
		if _, err := m.DryRun(t.Context(), j.ID); err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(%q): %v", j.ID, err)
		}
		synctest.Wait()
		if !slices.Equal(ran.Filters.Exclude, []string{"*.tmp"}) {
			t.Errorf("rclone got filters %+v, want the job's", ran.Filters)
		}

		if _, err := m.DryRun(t.Context(), j.ID); err != nil {
			t.Fatalf("DryRun(%q): %v", j.ID, err)
		}
		in.Filters.Exclude = []string{"*.tmp"}
		if j, _ = m.Update(t.Context(), j.ID, in); j.Plan == nil {
			t.Errorf("Update() with the same filters dropped the plan")
		}
		in.Filters.Exclude = []string{"*.bak"}
		if j, _ = m.Update(t.Context(), j.ID, in); j.Plan != nil {
			t.Errorf("Update() with other filters kept the plan %+v, want none", j.Plan)
		}
		m.Shutdown()
	})
}

// refusingRuntime fails the remote of every location with the error its
// bucket names.
type refusingRuntime struct{}

func (refusingRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (refusingRuntime) Remote(_ context.Context, _ source.Target, loc source.Location) (source.Remote, error) {
	switch loc.Bucket {
	case "changed":
		return source.Remote{}, source.CheckPin("hostKey", &source.Pin{Fingerprint: "SHA256:old"},
			source.Pin{Value: "new", Fingerprint: "SHA256:new"})
	case "kind":
		return source.Remote{}, rpc.Problemf("tls", ftpkind.ProblemTLSUnknown, "unknown encryption")
	}
	e := rpc.Errorf(rpc.KindNotFound, "the storage answered NoSuchBucket")
	e.Data.Detail = "NoSuchBucket"
	return source.Remote{}, e
}

// A run that fails in the background keeps a code clients translate as its
// detail, whoever sends it: jobs, the shared codes of source or a kind of
// the registry. A detail nobody lists (an API's error code) stays out; the
// message tells it.
func TestRunKeepsCodesOfKindsAsDetail(t *testing.T) {
	tests := []struct {
		giveBucket string
		wantDetail string
	}{
		{"changed", source.ProblemIdentityChanged},
		{"kind", ftpkind.ProblemTLSUnknown},
		{"api", ""},
	}
	for _, tt := range tests {
		t.Run(tt.giveBucket, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				providers := builtin.Registry()
				if err := providers.SetRuntime(s3kind.KindID, refusingRuntime{}); err != nil {
					t.Fatalf("SetRuntime(s3): %v", err)
				}
				m, cm := newManagerWith(t, providers)
				m.findRunner = func(context.Context) (runner, error) { return blockingRunner{}, nil }
				c := addConn(t, cm, "c", "http://127.0.0.1:19000")
				j, err := m.Create(t.Context(), Input{
					Name: "j", Mode: rclone.ModeCopy,
					Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
					Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: tt.giveBucket},
				})
				if err != nil {
					t.Fatalf("Create(): %v", err)
				}
				if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
					t.Fatalf("Run(): %v", err)
				}
				synctest.Wait()
				got, _ := m.Get(j.ID)
				if got.Run.State != StateFailed || got.Run.Detail != tt.wantDetail || got.Run.Message == "" {
					t.Errorf("Get().Run = %+v, want state %s with detail %q and a message",
						got.Run, StateFailed, tt.wantDetail)
				}
				m.Shutdown()
			})
		})
	}
}

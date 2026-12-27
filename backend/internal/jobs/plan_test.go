package jobs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/ftpkind"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/sftpkind"
	"octobucket/backend/internal/source"
)

// gatedRunner holds each dry run until the test answers it with a plan:
// DryRun sends a channel on calls and returns the plan received on it. A run
// sends its spec on runs and lasts until canceled.
type gatedRunner struct {
	calls chan chan rclone.Plan
	runs  chan rclone.Spec
}

func newGatedRunner() gatedRunner {
	return gatedRunner{calls: make(chan chan rclone.Plan), runs: make(chan rclone.Spec, 4)}
}

func (r gatedRunner) DryRun(context.Context, rclone.Spec) (rclone.Plan, error) {
	reply := make(chan rclone.Plan)
	r.calls <- reply
	return <-reply, nil
}

func (r gatedRunner) Run(
	ctx context.Context, s rclone.Spec, _ func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	r.runs <- s
	<-ctx.Done()
	return rclone.Result{}, ctx.Err()
}

// dryRunResult is what a DryRun started in the background returned.
type dryRunResult struct {
	sum PlanSummary
	err error
}

func startDryRun(t *testing.T, m *Manager, id string) <-chan dryRunResult {
	t.Helper()
	done := make(chan dryRunResult, 1)
	go func() {
		sum, err := m.DryRun(t.Context(), id)
		done <- dryRunResult{sum: sum, err: err}
	}()
	return done
}

// dryRun runs a dry run of the job that finds plan.
func dryRun(t *testing.T, m *Manager, r gatedRunner, id string, plan rclone.Plan) {
	t.Helper()
	done := startDryRun(t, m, id)
	(<-r.calls) <- plan
	if res := <-done; res.err != nil {
		t.Fatalf("DryRun(%q): %v", id, res.err)
	}
}

func wantDetail(t *testing.T, what string, err error, kind, detail string) {
	t.Helper()
	if err == nil {
		t.Errorf("%s = nil, want a %s with detail %q", what, kind, detail)
		return
	}
	if e := rpc.AsError(err); e.Kind() != kind || e.Data.Detail != detail {
		t.Errorf("%s = %v, want a %s with detail %q", what, err, kind, detail)
	}
}

// gatedSync is a manager whose rclone is a gatedRunner, and the input of a
// sync from a bucket of connection c to a local folder.
func gatedSync(t *testing.T) (*Manager, *conn.Manager, gatedRunner, string, Input) {
	t.Helper()
	m, cm := newManager(t)
	r := newGatedRunner()
	m.findRunner = func(context.Context) (runner, error) { return r, nil }
	c := addConn(t, cm, "c", "http://127.0.0.1:19000")
	in := Input{
		Name: "j", Mode: rclone.ModeSync,
		Source: Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
		Dest:   Endpoint{Type: EndpointLocal, Path: t.TempDir()},
	}
	return m, cm, r, c, in
}

func mustCreate(t *testing.T, m *Manager, in Input) Job {
	t.Helper()
	j, err := m.Create(t.Context(), in)
	if err != nil {
		t.Fatalf("Create(%q): %v", in.Name, err)
	}
	return j
}

// A dry run that ends after the job changed describes the old job: its plan
// must not let the changed one run.
func TestDryRunOfAChangedJobIsDiscarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		done := startDryRun(t, m, j.ID)
		reply := <-r.calls
		in.Dest.Path = t.TempDir()
		if _, err := m.Update(t.Context(), j.ID, in); err != nil {
			t.Fatalf("Update() during the dry run: %v", err)
		}
		reply <- rclone.Plan{Add: 1, Delete: 1}
		res := <-done
		wantDetail(t, "DryRun() of a job changed meanwhile", res.err, rpc.KindConflict, DetailDryRunStale)

		got, _ := m.Get(j.ID)
		if got.CanRun || got.Plan != nil {
			t.Errorf("Get() after the discarded dry run canRun, plan = %v, %+v, want false, none",
				got.CanRun, got.Plan)
		}
		_, err := m.Run(t.Context(), j.ID, 0)
		wantDetail(t, "Run() after the discarded dry run", err, rpc.KindConflict, DetailNoDryRun)
		m.Shutdown()
	})
}

// A change of the definition between the dry run and the run drops the plan;
// a change of the name only keeps it.
func TestUpdateAfterDryRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		in.Name = "renamed"
		if got, err := m.Update(t.Context(), j.ID, in); err != nil || !got.CanRun {
			t.Errorf("Update(name) = canRun %v, %v; want the plan kept", got.CanRun, err)
		}
		in.Dest.Path = t.TempDir()
		if got, err := m.Update(t.Context(), j.ID, in); err != nil || got.CanRun || got.Plan != nil {
			t.Errorf("Update(dest) = canRun %v, plan %+v, %v; want the plan dropped",
				got.CanRun, got.Plan, err)
		}
		_, err := m.Run(t.Context(), j.ID, 0)
		wantDetail(t, "Run() after Update(dest)", err, rpc.KindConflict, DetailNoDryRun)
		m.Shutdown()
	})
}

// A queued or running job keeps its definition until it ends: update,
// delete and a dry run are refused with jobActive.
func TestActiveJobIsLocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(): %v", err)
		}
		ran := <-r.runs
		if ran.MaxDelete == nil || *ran.MaxDelete != 1 {
			t.Errorf("Spec.MaxDelete = %v, want the planned 1", ran.MaxDelete)
		}
		in.Dest.Path = t.TempDir()
		_, err := m.Update(t.Context(), j.ID, in)
		wantDetail(t, "Update() of a running job", err, rpc.KindConflict, DetailActive)
		wantDetail(t, "Delete() of a running job", m.Delete(j.ID), rpc.KindConflict, DetailActive)
		_, err = m.DryRun(t.Context(), j.ID)
		wantDetail(t, "DryRun() of a running job", err, rpc.KindConflict, DetailActive)

		if err := m.Cancel(j.ID); err != nil {
			t.Fatalf("Cancel(): %v", err)
		}
		synctest.Wait()
		got, _ := m.Get(j.ID)
		if got.Run.State != StateCanceled || got.Plan != nil || got.Dest != j.Dest {
			t.Errorf("Get() after the run = state %s, plan %+v, dest %+v; want canceled, "+
				"no plan, the dest it ran with", got.Run.State, got.Plan, got.Dest)
		}
		m.Shutdown()
	})
}

// A dry run that started before a run and ends after it describes the
// files before the run: the run consumed the plan, the late one is dropped.
func TestDryRunOverlappingARunIsDiscarded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		late := startDryRun(t, m, j.ID)
		reply := <-r.calls
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(): %v", err)
		}
		<-r.runs
		if err := m.Cancel(j.ID); err != nil {
			t.Fatalf("Cancel(): %v", err)
		}
		synctest.Wait()
		reply <- rclone.Plan{Same: 1, Delete: 5}
		res := <-late
		wantDetail(t, "DryRun() across a run", res.err, rpc.KindConflict, DetailDryRunStale)
		if got, _ := m.Get(j.ID); got.Plan != nil || got.CanRun {
			t.Errorf("Get() = canRun %v, plan %+v; want no plan", got.CanRun, got.Plan)
		}
		m.Shutdown()
	})
}

// A job deleted during its dry run stays deleted.
func TestDeleteDuringDryRun(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		done := startDryRun(t, m, j.ID)
		reply := <-r.calls
		if err := m.Delete(j.ID); err != nil {
			t.Fatalf("Delete() during the dry run: %v", err)
		}
		reply <- rclone.Plan{Same: 1, Delete: 1}
		res := <-done
		if res.err == nil || rpc.AsError(res.err).Kind() != rpc.KindNotFound {
			t.Errorf("DryRun() of a job deleted meanwhile = %v, want not found", res.err)
		}
		if got := m.List(); len(got) != 0 {
			t.Errorf("List() = %+v, want no jobs", got)
		}
		m.Shutdown()
	})
}

// Of two dry runs at once the later one counts, whichever ends first.
func TestConcurrentDryRunsKeepTheLater(t *testing.T) {
	for _, tt := range []struct {
		name       string
		earlyFirst bool
		wantEarly  string
	}{
		{name: "earlier ends first", earlyFirst: true},
		{name: "earlier ends last", wantEarly: DetailDryRunStale},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, _, r, _, in := gatedSync(t)
				j := mustCreate(t, m, in)
				early := startDryRun(t, m, j.ID)
				earlyReply := <-r.calls
				later := startDryRun(t, m, j.ID)
				laterReply := <-r.calls
				var earlyRes, laterRes dryRunResult
				if tt.earlyFirst {
					earlyReply <- rclone.Plan{Same: 1, Delete: 1}
					earlyRes = <-early
					laterReply <- rclone.Plan{Same: 1, Delete: 2}
					laterRes = <-later
				} else {
					laterReply <- rclone.Plan{Same: 1, Delete: 2}
					laterRes = <-later
					earlyReply <- rclone.Plan{Same: 1, Delete: 1}
					earlyRes = <-early
				}
				if laterRes.err != nil {
					t.Errorf("DryRun() started later: %v", laterRes.err)
				}
				if tt.wantEarly == "" && earlyRes.err != nil {
					t.Errorf("DryRun() started earlier: %v", earlyRes.err)
				}
				if tt.wantEarly != "" {
					wantDetail(t, "DryRun() started earlier", earlyRes.err, rpc.KindConflict, tt.wantEarly)
				}
				if got, _ := m.Get(j.ID); got.Plan == nil || got.Plan.Delete != 2 {
					t.Errorf("Get().Plan = %+v, want the later one (delete 2)", got.Plan)
				}
				m.Shutdown()
			})
		})
	}
}

// The plan is of the storage the connections address: another server or
// root, or a deleted connection, outdate it; another name does not.
func TestConnectionChangeOutdatesThePlan(t *testing.T) {
	settings := func(endpoint string) json.RawMessage {
		s, _ := json.Marshal(map[string]string{"endpoint": endpoint, "accessKeyId": "AK"})
		return s
	}
	for _, tt := range []struct {
		name   string
		change func(t *testing.T, cm *conn.Manager, id string)
		want   string
	}{
		{name: "renamed", change: func(t *testing.T, cm *conn.Manager, id string) {
			if _, err := cm.Update(t.Context(), id, conn.Input{
				Name: "other name", Provider: "minio", Settings: settings("http://127.0.0.1:19000"),
			}); err != nil {
				t.Fatalf("conn.Update(): %v", err)
			}
		}},
		{name: "other server", want: DetailDryRunStale, change: func(t *testing.T, cm *conn.Manager, id string) {
			if _, err := cm.Update(t.Context(), id, conn.Input{
				Name: "c", Provider: "minio", Settings: settings("http://127.0.0.1:19999"),
			}); err != nil {
				t.Fatalf("conn.Update(): %v", err)
			}
		}},
		{name: "deleted", want: DetailDryRunStale, change: func(t *testing.T, cm *conn.Manager, id string) {
			if err := cm.Delete(t.Context(), id); err != nil {
				t.Fatalf("conn.Delete(): %v", err)
			}
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, cm, r, c, in := gatedSync(t)
				j := mustCreate(t, m, in)
				dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
				var log eventLog
				m.notify = log.notify
				tt.change(t, cm, c)
				m.ConnectionChanged(c)
				if ev, ok := log.last(); !ok || ev.RunBlocked != tt.want {
					t.Errorf("job.event after the change = %v, runBlocked %q; want %q",
						ok, ev.RunBlocked, tt.want)
				}
				got, _ := m.Get(j.ID)
				if got.RunBlocked != tt.want {
					t.Errorf("Get().runBlocked = %q, want %q", got.RunBlocked, tt.want)
				}
				_, err := m.Run(t.Context(), j.ID, 0)
				if tt.want == "" {
					if err != nil {
						t.Errorf("Run(): %v", err)
					}
					<-r.runs
					if err := m.Cancel(j.ID); err != nil {
						t.Fatalf("Cancel(): %v", err)
					}
				} else {
					wantDetail(t, "Run()", err, rpc.KindConflict, tt.want)
				}
				synctest.Wait()
				m.Shutdown()
			})
		})
	}
}

// The plan is also of who the connection logs in as: another user starts in
// another login folder (or in another folder of the same name, or sees other
// files of it), and other credentials may reach another bucket of the same
// name. New secrets of the same user or key do not outdate it.
func TestConnectionAccountChangeOutdatesThePlan(t *testing.T) {
	type settings = map[string]any
	ftp := func(user, root string) settings {
		return settings{"host": "files.example", "user": user, "tls": "none", "root": root}
	}
	sftp := func(user, root string) settings {
		return settings{"host": "files.example", "user": user, "root": root}
	}
	s3 := func(accessKey, region string) settings {
		return settings{"endpoint": "http://127.0.0.1:19000", "accessKeyId": accessKey, "region": region}
	}
	for _, tt := range []struct {
		name       string
		provider   string
		bucket     string
		give       settings
		giveChange settings
		giveSecret map[string]*string
		want       string
	}{
		{name: "ftp user in the login folder", provider: "ftpserver",
			give: ftp("alice", ""), giveChange: ftp("bob", ""), want: DetailDryRunStale},
		{name: "ftp user with a root", provider: "ftpserver",
			give: ftp("alice", "/data"), giveChange: ftp("bob", "/data"), want: DetailDryRunStale},
		{name: "sftp user in the login folder", provider: "sftpserver",
			give: sftp("alice", ""), giveChange: sftp("bob", ""), want: DetailDryRunStale},
		{name: "sftp user with a root", provider: "sftpserver",
			give: sftp("alice", "/data"), giveChange: sftp("bob", "/data"), want: DetailDryRunStale},
		{name: "s3 access key", provider: "minio", bucket: "b",
			give: s3("AK", "us-east-1"), giveChange: s3("OTHER", "us-east-1"), want: DetailDryRunStale},
		{name: "s3 region", provider: "minio", bucket: "b",
			give: s3("AK", "us-east-1"), giveChange: s3("AK", "eu-central-1"), want: DetailDryRunStale},
		{name: "ftp password only", provider: "ftpserver",
			give: ftp("alice", ""), giveChange: ftp("alice", ""),
			giveSecret: map[string]*string{"password": secret("new password")}},
		{name: "s3 secret only", provider: "minio", bucket: "b",
			give: s3("AK", "us-east-1"), giveChange: s3("AK", "us-east-1"),
			giveSecret: map[string]*string{s3kind.SecretAccessKey: secret("new secret")}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				providers := builtin.Registry()
				for _, id := range []source.KindID{ftpkind.KindID, sftpkind.KindID} {
					rt := &loginRuntime{homes: map[string]string{"alice": "home/alice", "bob": "home/bob"}}
					if err := providers.SetRuntime(id, rt); err != nil {
						t.Fatalf("SetRuntime(%s): %v", id, err)
					}
				}
				if err := providers.SetRuntime(s3kind.KindID, fakeRuntime{}); err != nil {
					t.Fatalf("SetRuntime(s3): %v", err)
				}
				m, cm := newManagerWith(t, providers)
				r := newGatedRunner()
				m.findRunner = func(context.Context) (runner, error) { return r, nil }
				raw := func(s settings) json.RawMessage {
					data, _ := json.Marshal(s)
					return data
				}
				secrets := map[string]*string{"password": secret("pw")}
				if tt.bucket != "" {
					secrets = map[string]*string{s3kind.SecretAccessKey: secret("s3cr3t")}
				}
				c, err := cm.Create(t.Context(), conn.Input{
					Name: "c", Provider: tt.provider, Settings: raw(tt.give), Secrets: secrets,
				})
				if err != nil {
					t.Fatalf("conn.Create(): %v", err)
				}
				j := mustCreate(t, m, Input{
					Name: "j", Mode: rclone.ModeSync,
					Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
					Dest:   Endpoint{Type: EndpointConnection, ConnID: c.ID, Bucket: tt.bucket},
				})
				dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
				if _, err := cm.Update(t.Context(), c.ID, conn.Input{
					Name: "c", Provider: tt.provider, Settings: raw(tt.giveChange), Secrets: tt.giveSecret,
				}); err != nil {
					t.Fatalf("conn.Update(): %v", err)
				}
				m.ConnectionChanged(c.ID)
				if got, _ := m.Get(j.ID); got.RunBlocked != tt.want {
					t.Errorf("Get().runBlocked = %q, want %q", got.RunBlocked, tt.want)
				}
				_, err = m.Run(t.Context(), j.ID, 0)
				if tt.want == "" {
					if err != nil {
						t.Errorf("Run(): %v", err)
					}
					<-r.runs
					if err := m.Cancel(j.ID); err != nil {
						t.Fatalf("Cancel(): %v", err)
					}
				} else {
					wantDetail(t, "Run()", err, rpc.KindConflict, tt.want)
				}
				synctest.Wait()
				m.Shutdown()
			})
		})
	}
}

// A connection that changes while a run waits for a slot outdates its plan:
// the run fails before rclone starts.
func TestQueuedRunChecksTheConnectionAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm, r, c, in := gatedSync(t) // concurrency 1
		busy := mustCreate(t, m, Input{
			Name: "busy", Mode: rclone.ModeCopy,
			Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
			Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "other"},
		})
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		if _, err := m.Run(t.Context(), busy.ID, 0); err != nil {
			t.Fatalf("Run(busy): %v", err)
		}
		<-r.runs
		if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
			t.Fatalf("Run(): %v", err)
		}
		synctest.Wait()
		s, _ := json.Marshal(map[string]string{"endpoint": "http://127.0.0.1:19999", "accessKeyId": "AK"})
		if _, err := cm.Update(t.Context(), c, conn.Input{Name: "c", Provider: "minio", Settings: s}); err != nil {
			t.Fatalf("conn.Update(): %v", err)
		}
		if err := m.Cancel(busy.ID); err != nil {
			t.Fatalf("Cancel(busy): %v", err)
		}
		synctest.Wait()
		got, _ := m.Get(j.ID)
		if got.Run.State != StateFailed || got.Run.Detail != DetailDryRunStale {
			t.Errorf("Get().Run = %+v, want failed with detail %s", got.Run, DetailDryRunStale)
		}
		if n := len(r.runs); n != 0 {
			t.Errorf("rclone ran %d more times, want the sync not started", n)
		}
		m.Shutdown()
	})
}

// Plans from the line-delimited parser cannot be reused after an upgrade.
func TestPlanAfterRestart(t *testing.T) {
	for _, tt := range []struct {
		name  string
		old   bool
		basis string
		want  string
	}{
		{name: "saved by this version"},
		{name: "saved without basis", old: true, want: DetailNoDryRun},
		{name: "old comparison report", old: true, basis: strings.Repeat("a", 64), want: DetailNoDryRun},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				m, cm, r, _, in := gatedSync(t)
				j := mustCreate(t, m, in)
				dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
				m.Shutdown()
				if data, _ := os.ReadFile(m.path); !strings.Contains(string(data), `"basis"`) {
					t.Errorf("jobs.json = %s, want the plan's basis saved", data)
				}
				if got, _ := m.Get(j.ID); got.Plan == nil || got.Plan.Basis != "" {
					t.Errorf("Get().Plan = %+v, want a plan without its basis", got.Plan)
				}
				if tt.old {
					replacePlanBasis(t, m.path, tt.basis)
				}
				reopened, err := Open(filepath.Dir(m.path), cm, m.store, m.providers, m.keys, nil)
				if err != nil {
					t.Fatalf("Open(): %v", err)
				}
				got, _ := reopened.Get(j.ID)
				if (got.Plan == nil) != tt.old || got.RunBlocked != tt.want {
					t.Errorf("Get() after the restart = plan %+v, runBlocked %q; want %q",
						got.Plan, got.RunBlocked, tt.want)
				}
				reopened.Shutdown()
			})
		})
	}
}

func TestInterruptedRunConsumesPlan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, cm, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		m.Shutdown()
		setRunState(t, m.path, string(StateRunning))

		reopened, err := Open(filepath.Dir(m.path), cm, m.store, m.providers, m.keys, nil)
		if err != nil {
			t.Fatalf("Open(): %v", err)
		}
		defer reopened.Shutdown()
		got, _ := reopened.Get(j.ID)
		if got.Run.State != StateInterrupted || got.Plan != nil || got.RunBlocked != DetailNoDryRun {
			t.Errorf("Get() after the restart = state %q, plan %+v, runBlocked %q; "+
				"want an interrupted run without a plan, blocked by %q",
				got.Run.State, got.Plan, got.RunBlocked, DetailNoDryRun)
		}
		if data, _ := os.ReadFile(m.path); strings.Contains(string(data), `"plan"`) {
			t.Errorf("jobs.json = %s, want the plan removed", data)
		}
	})
}

func setRunState(t *testing.T, path, state string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	for _, j := range f["jobs"].([]any) {
		j.(map[string]any)["run"].(map[string]any)["state"] = state
	}
	if data, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func replacePlanBasis(t *testing.T, path, basis string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f map[string]any
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatal(err)
	}
	for _, j := range f["jobs"].([]any) {
		if p, ok := j.(map[string]any)["plan"].(map[string]any); ok {
			p["basis"] = basis
		}
	}
	if data, err = json.Marshal(f); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestFailedComparisonBlocksDeletion(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, r, _, in := gatedSync(t)
		j := mustCreate(t, m, in)
		dryRun(t, m, r, j.ID, rclone.Plan{Same: 1, Delete: 1})
		var ran rclone.Spec
		m.findRunner = func(context.Context) (runner, error) {
			return planRunner{planErr: rpc.Errorf(rpc.KindInternal, "incomplete comparison"), ran: &ran}, nil
		}
		if _, err := m.DryRun(t.Context(), j.ID); err == nil {
			t.Fatal("dry run succeeded after incomplete comparison")
		}
		_, err := m.Run(t.Context(), j.ID, 0)
		wantDetail(t, "sync with failed refresh", err, rpc.KindConflict, DetailNoDryRun)

		m.Shutdown()
	})
}

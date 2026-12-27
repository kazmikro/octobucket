package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"testing/synctest"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/keys"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rclone"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

func secret(s string) *string { return &s }

// fakeRuntime describes remotes of its own kind, so the tests see what jobs
// makes of a remote without S3 in between.
type fakeRuntime struct{}

func (fakeRuntime) Test(context.Context, source.Target) (source.TestResult, error) {
	return source.TestResult{}, nil
}

func (fakeRuntime) Remote(
	_ context.Context, t source.Target, loc source.Location,
) (source.Remote, error) {
	token := t.Secrets[s3kind.SecretAccessKey]
	cfg := map[string]string{"TYPE": "fake", "TOKEN": token.Reveal(), "AT": loc.Bucket}
	secrets := []creds.Secret{token}
	if !loc.CustomerKey.IsEmpty() {
		cfg["KEY"] = loc.CustomerKey.Reveal()
		secrets = append(secrets, loc.CustomerKey)
	}
	return source.Remote{
		Config:  cfg,
		Path:    "root/" + loc.Bucket + "/" + loc.Prefix,
		Secrets: secrets,
		CACerts: []string{"PEM of " + t.ConnID},
	}, nil
}

func newManager(t *testing.T) (*Manager, *conn.Manager) {
	t.Helper()
	providers := builtin.Registry()
	if err := providers.SetRuntime(s3kind.KindID, fakeRuntime{}); err != nil {
		t.Fatalf("SetRuntime(s3): %v", err)
	}
	return newManagerWith(t, providers)
}

func newManagerWith(t *testing.T, providers *source.Registry) (*Manager, *conn.Manager) {
	t.Helper()
	dir := t.TempDir()
	cm, err := conn.Open(dir, creds.NewMemory(), providers)
	if err != nil {
		t.Fatalf("conn.Open(): %v", err)
	}
	vault, err := keys.Open(dir, creds.NewMemory())
	if err != nil {
		t.Fatalf("keys.Open(): %v", err)
	}
	m, err := Open(dir, cm, fakeReader{objects: map[string]byte{}}, providers, vault, nil,
		WithConcurrency(1))
	if err != nil {
		t.Fatalf("Open(): %v", err)
	}
	return m, cm
}

func addConn(t *testing.T, cm *conn.Manager, name, endpoint string) string {
	t.Helper()
	settings, _ := json.Marshal(map[string]string{"endpoint": endpoint, "accessKeyId": "AK"})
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

// validationField returns "" for nil, the field of a validation error, or the
// text of any other error.
func validationField(err error) string {
	if err == nil {
		return ""
	}
	var re *rpc.Error
	if errors.As(err, &re) && re.Kind() == rpc.KindValidation {
		return re.Data.Field
	}
	return "not a validation error: " + err.Error()
}

// problem returns "field/code" of a coded validation error, "" for nil.
func problem(err error) string {
	if err == nil {
		return ""
	}
	var re *rpc.Error
	if errors.As(err, &re) && re.Kind() == rpc.KindValidation {
		return re.Data.Field + "/" + re.Data.Detail
	}
	return "not a validation error: " + err.Error()
}

// validateNew is the job.validate of a new job: what stops creating it.
func validateNew(ctx context.Context, m *Manager, in Input) error {
	_, err := m.Validate(ctx, "", in)
	return err
}

// tickingRunner reports one stats tick, then lets the test look at the file.
type tickingRunner struct {
	afterTick func()
}

func (tickingRunner) DryRun(context.Context, rclone.Spec) (rclone.Plan, error) {
	return rclone.Plan{}, nil
}

func (r tickingRunner) Run(
	_ context.Context, _ rclone.Spec, onStats func(rclone.Stats), _ func(int),
) (rclone.Result, error) {
	st := rclone.Stats{Bytes: 4242, TotalTransfers: 1}
	onStats(st)
	r.afterTick()
	return rclone.Result{Stats: st}, nil
}

func TestStatsTicksAreNotSaved(t *testing.T) {
	synctest.Test(t, testStatsTicksAreNotSaved)
}

func testStatsTicksAreNotSaved(t *testing.T) {
	m, cm := newManager(t)
	saved := func() string {
		t.Helper()
		data, err := os.ReadFile(m.path)
		if err != nil {
			t.Fatalf("os.ReadFile(jobs.json): %v", err)
		}
		return string(data)
	}
	var duringRun string
	m.findRunner = func(context.Context) (runner, error) {
		return tickingRunner{afterTick: func() { duringRun = saved() }}, nil
	}
	c := addConn(t, cm, "c", "http://127.0.0.1:19000")
	j, err := m.Create(t.Context(), Input{
		Name: "one", Mode: rclone.ModeCopy,
		Source: Endpoint{Type: EndpointLocal, Path: t.TempDir()},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: c, Bucket: "b"},
	})
	if err != nil {
		t.Fatalf("Create(): %v", err)
	}
	if _, err := m.Run(t.Context(), j.ID, 0); err != nil {
		t.Fatalf("Run(%q): %v", j.ID, err)
	}
	synctest.Wait() // the run has finished
	m.Shutdown()

	const tick = `"bytes": 4242`
	if strings.Contains(duringRun, tick) {
		t.Errorf("jobs.json during the run contains %s, want stats ticks not saved", tick)
	}
	if !strings.Contains(saved(), tick) {
		t.Errorf("jobs.json after the run lacks the final stats %s", tick)
	}
}

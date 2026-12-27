//go:build integration || realprovider

package itest

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	pathpkg "path"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
)

// Helpers shared by the stand tests and the real-provider tests.

const pollInterval = 20 * time.Millisecond

// waitFor polls cond until it holds or timeout passes and reports whether
// it held.
func waitFor(t testing.TB, timeout time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(pollInterval)
	}
}

// parallel runs fn for 0..n-1, 32 at a time, and fails the test with one of
// their errors.
func parallel(t *testing.T, n int, fn func(i int) error) {
	t.Helper()
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	errs := make(chan error, n)
	for i := range n {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			if err := fn(i); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		t.Fatalf("parallel(%d): %v", n, err)
	}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return b
}

func sha(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("MkdirAll(%s): %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%s): %v", path, err)
	}
}

// errKind returns the kind of an RPC error, "" for nil and a "non-rpc: "
// description for any other error, so that it never matches a real kind.
func errKind(err error) string {
	var re *rpc.Error
	if errors.As(err, &re) {
		return re.Kind()
	}
	if err != nil {
		return "non-rpc: " + err.Error()
	}
	return ""
}

// expectDetail checks the kind and the detail code of an error returned by
// call.
func expectDetail(t *testing.T, call string, err error, wantKind, wantDetail string) {
	t.Helper()
	expectKind(t, call, err, wantKind)
	var re *rpc.Error
	var got string
	if errors.As(err, &re) && re.Data != nil {
		got = re.Data.Detail
	}
	if got != wantDetail {
		t.Fatalf("%s: got detail %q, want %q (%v)", call, got, wantDetail, err)
	}
}

func expectKind(t *testing.T, call string, err error, want string) {
	t.Helper()
	if got := errKind(err); got != want {
		t.Fatalf("%s: got kind %q, want %q (%v)", call, got, want, err)
	}
}

func local(path string) map[string]any { return map[string]any{"type": "local", "path": path} }

func bucketEP(conn, bucket, prefix string) map[string]any {
	return map[string]any{"type": "connection", "connectionId": conn, "bucket": bucket, "prefix": prefix}
}

func (b *Backend) CreateConnection(t testing.TB, e Env, u User) string {
	t.Helper()
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", e.ConnInput("conn-"+u.Key, u), &c); err != nil {
		t.Fatalf("connection.create: %v", err)
	}
	return c.ID
}

// importKey imports a customer key into the vault and returns its id.
func (b *Backend) importKey(t *testing.T, name string, raw []byte) string {
	t.Helper()
	text := base64.StdEncoding.EncodeToString(raw)
	b.TrackSecret(text)
	var k struct {
		ID string `json:"id"`
	}
	if err := b.Call(Ctx(t), "key.import", map[string]any{"name": name, "key": text}, &k); err != nil {
		t.Fatalf("key.import(%s): %v", name, err)
	}
	return k.ID
}

func (b *Backend) WaitTransfer(t testing.TB, id string, timeout time.Duration) Transfer {
	t.Helper()
	var done Transfer
	finished := waitFor(t, timeout, func() bool {
		var list transferList
		if err := b.Call(Ctx(t), "transfer.list", nil, &list); err != nil {
			t.Fatalf("transfer.list: %v", err)
		}
		for _, tr := range list.Items {
			if tr.ID == id && (tr.State == "done" || tr.State == "failed" || tr.State == "canceled") {
				done = tr
				return true
			}
		}
		return false
	})
	if !finished {
		t.Fatalf("transfer %s did not finish within %v", id, timeout)
	}
	return done
}

func (b *Backend) waitCopy(t *testing.T, id string, timeout time.Duration) copyView {
	t.Helper()
	var done copyView
	finished := waitFor(t, timeout, func() bool {
		var l struct {
			Items []copyView `json:"items"`
		}
		if err := b.Call(Ctx(t), "copy.list", nil, &l); err != nil {
			t.Fatalf("copy.list: %v", err)
		}
		for _, c := range l.Items {
			if c.ID == id && c.State != "running" {
				done = c
				return true
			}
		}
		return false
	})
	if !finished {
		t.Fatalf("copy %s did not finish within %v", id, timeout)
	}
	return done
}

func (b *Backend) createJob(t *testing.T, name, mode string, src, dst map[string]any, opts map[string]any) job {
	t.Helper()
	params := map[string]any{"name": name, "mode": mode, "source": src, "dest": dst}
	if opts != nil {
		params["options"] = opts
	}
	var j job
	if err := b.Call(Ctx(t), "job.create", params, &j); err != nil {
		t.Fatalf("job.create(%s): %v", name, err)
	}
	return j
}

func (b *Backend) updateJob(
	t *testing.T, id, name, mode string, src, dst map[string]any, opts map[string]any,
) job {
	t.Helper()
	params := map[string]any{"id": id, "name": name, "mode": mode, "source": src, "dest": dst}
	if opts != nil {
		params["options"] = opts
	}
	var j job
	if err := b.Call(Ctx(t), "job.update", params, &j); err != nil {
		t.Fatalf("job.update(%s): %v", id, err)
	}
	return j
}

func (b *Backend) dryRun(t *testing.T, id string) plan {
	t.Helper()
	var p plan
	if err := b.Call(Ctx(t), "job.dryRun", map[string]string{"id": id}, &p); err != nil {
		t.Fatalf("job.dryRun(%s): %v", id, err)
	}
	return p
}

func (b *Backend) getJob(t *testing.T, id string) job {
	t.Helper()
	var j job
	if err := b.Call(Ctx(t), "job.get", map[string]string{"id": id}, &j); err != nil {
		t.Fatalf("job.get(%s): %v", id, err)
	}
	return j
}

// runJob starts a job and waits for a final state. A sync gets a dry run
// first when it has none (job.run requires one).
func (b *Backend) runJob(t *testing.T, id string, timeout time.Duration) job {
	t.Helper()
	if j := b.getJob(t, id); j.Mode == "sync" && j.Plan == nil {
		b.dryRun(t, id)
	}
	if err := b.Call(Ctx(t), "job.run", map[string]string{"id": id}, nil); err != nil {
		t.Fatalf("job.run(%s): %v", id, err)
	}
	return b.waitJob(t, id, timeout)
}

func (b *Backend) waitJob(t *testing.T, id string, timeout time.Duration) job {
	t.Helper()
	var done job
	finished := waitFor(t, timeout, func() bool {
		done = b.getJob(t, id)
		switch done.Run.State {
		case "done", "failed", "canceled", "interrupted":
			return true
		}
		return false
	})
	if !finished {
		t.Fatalf("job %s did not finish within %v", id, timeout)
	}
	return done
}

// uploadAs adds to params of transfer.upload what stores the local file path
// under key: the backend names an object after its file, so a file of
// another name is first copied to one named like the key.
func uploadAs(t *testing.T, key, path string) map[string]any {
	t.Helper()
	prefix, name := pathpkg.Split(key)
	local := path
	if filepath.Base(path) != name {
		local = filepath.Join(t.TempDir(), name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", path, err)
		}
		if err := os.WriteFile(local, data, 0o644); err != nil {
			t.Fatalf("os.WriteFile(%s): %v", local, err)
		}
	}
	return map[string]any{"prefix": prefix, "localPath": local}
}

// downloadInto adds a new empty folder to params of transfer.download.
func downloadInto(t *testing.T, params map[string]any) map[string]any {
	t.Helper()
	params["folder"] = t.TempDir()
	return params
}

// movedTo moves the file a finished download wrote to path, for tests that
// read it there.
func movedTo(t *testing.T, tr Transfer, path string) Transfer {
	t.Helper()
	if tr.State != "done" {
		return tr
	}
	if err := os.Rename(tr.LocalPath, path); err != nil {
		t.Fatalf("os.Rename(%s, %s): %v", tr.LocalPath, path, err)
	}
	tr.LocalPath = path
	return tr
}

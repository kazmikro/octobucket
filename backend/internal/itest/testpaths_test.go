//go:build integration

package itest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// The path scenarios on testpaths (offered with -debug-api only): a folder on
// this computer, addressed by paths as FTP is. They need no stand but the
// sync with S3.

func createTestpathsConnection(t *testing.T, b *Backend, root string) string {
	t.Helper()
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", map[string]any{
		"name": "paths", "provider": "testpaths", "settings": map[string]any{"root": root},
	}, &c); err != nil {
		t.Fatalf("connection.create(testpaths): %v", err)
	}
	return c.ID
}

// testpathsFiles opens root as the kind does, not through the backend.
func testpathsFiles(t *testing.T, root string) source.Files {
	t.Helper()
	raw, err := json.Marshal(testdir.Settings{Root: root})
	if err != nil {
		t.Fatal(err)
	}
	f, err := testdir.Runtime{}.Files(Ctx(t), source.Target{Settings: raw})
	if err != nil {
		t.Fatalf("Files(%s): %v", root, err)
	}
	return f
}

// testpathsSide creates a connection to a folder of its own with a scratch
// folder in it.
func testpathsSide(t *testing.T, b *Backend) pathSide {
	t.Helper()
	return testpathsSideIn(t, b, t.TempDir())
}

func testpathsSideIn(t *testing.T, b *Backend, root string) pathSide {
	t.Helper()
	f := testpathsFiles(t, root)
	return pathSide{conn: createTestpathsConnection(t, b, root), files: f, dir: ftpScratch(t, f)}
}

func TestTestpaths_Browse(t *testing.T) {
	b := StartBackend(t)
	pathBrowse(t, b, testpathsSide(t, b))
}

func TestTestpaths_CancelUpload(t *testing.T) {
	b := StartBackend(t, "OCTOD_DEBUG_TRANSFER_BPS=1048576", "OCTOD_DEBUG_PROGRESS_MS=50")
	pathCancelUpload(t, b, testpathsSide(t, b))
}

func TestTestpaths_SyncBetweenConnections(t *testing.T) {
	b := StartBackend(t)
	pathSyncBetween(t, b, testpathsSide(t, b), testpathsSide(t, b))
}

func TestTestpaths_CopyAndMoveWithLocalFolder(t *testing.T) {
	b := StartBackend(t)
	pathCopyMoveWithLocal(t, b, testpathsSide(t, b), testpathsSide(t, b))
}

func TestTestpaths_QueuedMoveKeepsTargets(t *testing.T) {
	b := StartBackend(t, "OCTOD_DEBUG_COPY_DELAY_MS=750")
	root := t.TempDir()
	conn := createTestpathsConnection(t, b, root)
	start := func(key, policy string) string {
		t.Helper()
		p := copyParams(conn, "", "src/", []string{"src/" + key}, nil, "", "dst/", "move")
		res, err := b.startCopy(t, p, policy)
		if err != nil || res.Copy == nil {
			t.Fatalf("start move: %+v, %v", res, err)
		}
		return res.Copy.ID
	}
	checkFile := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		if err != nil || string(got) != want {
			t.Errorf("%s: got %q, %v; want %q", path, got, err, want)
		}
	}
	writeFile(t, filepath.Join(root, "src", "late"), "source")
	id := start("late", "skip")
	writeFile(t, filepath.Join(root, "dst", "late"), "arrived")
	result := b.waitCopy(t, id, time.Minute)
	if result.Deleted != 0 || result.Copied != 0 || result.Skipped != 1 {
		t.Errorf("move with a late conflict: %+v", result)
	}
	checkFile(filepath.Join(root, "src", "late"), "source")
	checkFile(filepath.Join(root, "dst", "late"), "arrived")

	other := t.TempDir()
	writeFile(t, filepath.Join(root, "src", "same"), "A")
	writeFile(t, filepath.Join(other, "src", "same"), "B")
	id = start("same", "ask")
	err := b.Call(Ctx(t), "connection.update", map[string]any{
		"id": conn, "name": "paths", "provider": "testpaths", "settings": map[string]any{"root": other},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	result = b.waitCopy(t, id, time.Minute)
	if result.Failed != 1 || result.Deleted != 0 || result.Copied != 0 {
		t.Errorf("move after connection edit: %+v", result)
	}
	checkFile(filepath.Join(root, "src", "same"), "A")
	checkFile(filepath.Join(other, "src", "same"), "B")
	for _, dir := range []string{root, other} {
		if _, err := os.Stat(filepath.Join(dir, "dst", "same")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("unexpected destination in %s: %v", dir, err)
		}
	}
}

func TestTestpaths_MoveEmptyTree(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	conn := createTestpathsConnection(t, b, root)
	if err := os.MkdirAll(filepath.Join(root, "src", "tree", "empty"), 0o700); err != nil {
		t.Fatal(err)
	}
	p := copyParams(conn, "", "src/", nil, []string{"src/tree/"}, "", "dst/", "move")
	result := b.copyDone(t, p, "ask")
	if result.State != "done" || result.Failed != 0 {
		t.Fatalf("move empty tree: %+v", result)
	}
	if _, err := os.Stat(filepath.Join(root, "src", "tree")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source tree still exists: %v", err)
	}
	if info, err := os.Stat(filepath.Join(root, "dst", "tree", "empty")); err != nil || !info.IsDir() {
		t.Errorf("missing empty destination directory: %v", err)
	}
}

func TestTestpaths_JobChecks(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	a := testpathsSideIn(t, b, root)
	same := a
	same.conn = createTestpathsConnection(t, b, root)
	pathJobChecks(t, b, a, same)
}

// Needs the S3 stand.
func TestTestpaths_SyncWithS3(t *testing.T) {
	fx := newFixture(t, BucketOptions{})
	pathSyncWithS3(t, fx, testpathsSide(t, fx.b), testpathsSide(t, fx.b))
}

const testpathsKeyBody = "dGVzdHBhdGhzLWtleS1ib2R5LTAwMDE="

// A secret taken from a file: the backend reads it, the keyring holds the
// content (not the path); resolve only checks the file; a file too large is
// a problem of the field.
func TestTestpaths_KeyFromFile(t *testing.T) {
	b := StartBackend(t)
	b.TrackSecret(testpathsKeyBody)
	key := "-----BEGIN PRIVATE KEY-----\n" + testpathsKeyBody + "\n-----END PRIVATE KEY-----\n"
	dir := t.TempDir()
	keyFile, large, notPEM := filepath.Join(dir, "id_test"), filepath.Join(dir, "large"), filepath.Join(dir, "notes")
	writeFile(t, keyFile, key)
	writeFile(t, large, strings.Repeat("x", 64<<10+1))
	writeFile(t, notPEM, "not a key")
	draft := func(files map[string]any) map[string]any {
		return map[string]any{"name": "keyed", "provider": "testpaths",
			"settings": map[string]any{"root": t.TempDir()}, "files": files}
	}

	var resolved struct {
		FieldErrors []struct {
			Field  string         `json:"field"`
			Reason string         `json:"reason"`
			Params map[string]any `json:"params"`
		} `json:"fieldErrors"`
		Testable bool `json:"testable"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft(map[string]any{"key": large})}, &resolved); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if len(resolved.FieldErrors) != 1 || resolved.FieldErrors[0].Field != "key" ||
		resolved.FieldErrors[0].Reason != "fileTooLarge" || resolved.FieldErrors[0].Params["max"] != float64(64<<10) {
		t.Errorf("provider.resolve(large file) = %+v, want fileTooLarge on key with max", resolved)
	}
	// resolve does not read the file: its content is not checked there.
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft(map[string]any{"key": notPEM})}, &resolved); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if len(resolved.FieldErrors) != 0 || !resolved.Testable {
		t.Errorf("provider.resolve(not PEM) = %+v, want no problem", resolved)
	}
	expectDetail(t, "connection.test(not PEM)", b.Call(Ctx(t), "connection.test",
		map[string]any{"draft": draft(map[string]any{"key": notPEM})}, nil), rpc.KindValidation, "testKeyNotPem")
	expectDetail(t, "connection.create(large file)", b.Call(Ctx(t), "connection.create",
		draft(map[string]any{"key": large}), nil), rpc.KindValidation, "fileTooLarge")
	expectKind(t, "connection.create(key sent and from a file)", b.Call(Ctx(t), "connection.create",
		map[string]any{"name": "keyed", "provider": "testpaths", "settings": map[string]any{"root": t.TempDir()},
			"secrets": map[string]any{"key": key}, "files": map[string]any{"key": keyFile}}, nil),
		rpc.KindInvalidParams)

	if err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft(map[string]any{"key": keyFile})}, nil); err != nil {
		t.Fatalf("connection.test(key from a file): %v", err)
	}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft(map[string]any{"key": keyFile}), &c); err != nil {
		t.Fatalf("connection.create(key from a file): %v", err)
	}
	var stored map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &stored); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if stored[c.ID+"/key"] != key || !c.HasSecret("key") {
		t.Errorf("keyring %s/key = %q, secrets %v; want the content of the file", c.ID, stored[c.ID+"/key"], c.Secrets)
	}
	var saved map[string]any
	if err := b.Call(Ctx(t), "connection.get", map[string]any{"id": c.ID}, &saved); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	if raw, _ := json.Marshal(saved); strings.Contains(string(raw), keyFile) || strings.Contains(string(raw), testpathsKeyBody) {
		t.Errorf("connection.get() = %s, want neither the path nor the key", raw)
	}
}

// waits collects, per transfer or copy, whether a notification showed it
// waiting and how the last one left it, until done says all ended.
type waits struct {
	shown map[string]bool
	last  map[string]map[string]any
}

func (b *Backend) watchWaits(t *testing.T, method string, done func(w waits) bool) waits {
	t.Helper()
	w := waits{shown: map[string]bool{}, last: map[string]map[string]any{}}
	deadline := time.After(time.Minute)
	for !done(w) {
		select {
		case m := <-b.Notifications():
			if m.Method != method {
				continue
			}
			var v map[string]any
			if err := json.Unmarshal(m.Params, &v); err != nil {
				t.Fatalf("%s params: %v", method, err)
			}
			id, _ := v["id"].(string)
			if until, ok := v["waitingUntil"].(string); ok {
				if at, err := time.Parse(time.RFC3339Nano, until); err != nil || at.Before(time.Now().Add(-time.Minute)) {
					t.Errorf("%s waitingUntil = %q, want a time of the backend's clock", method, until)
				}
				w.shown[id] = true
			}
			w.last[id] = v
		case <-deadline:
			t.Fatalf("%s: not all ended within a minute: %v", method, w.last)
		}
	}
	return w
}

// A storage asking to wait (testpaths answers every fifth call as a rate
// limit, OCTOD_DEBUG_THROTTLE): transfers and copies show until when they
// wait, then go on and end done.
func TestTestpaths_WaitsWhenAskedTo(t *testing.T) {
	b := StartBackend(t, "OCTOD_DEBUG_THROTTLE=5", "OCTOD_DEBUG_PROGRESS_MS=50")
	id := createTestpathsConnection(t, b, t.TempDir())
	up := filepath.Join(t.TempDir(), "up")
	writeTree(t, up, map[string]string{"a.txt": "alpha", "b.txt": "bravo", "c.txt": "charlie"})
	var res ftpUploadResult
	if err := b.Call(Ctx(t), "transfer.upload", map[string]any{"connectionId": id, "prefix": "", "localPath": up}, &res); err != nil {
		t.Fatalf("transfer.upload: %v", err)
	}
	ended := func(w waits) bool {
		for _, it := range res.Items {
			if v := w.last[it.ID]; v == nil || v["ended"] != true {
				return false
			}
		}
		return true
	}
	w := b.watchWaits(t, "transfer.progress", ended)
	if len(w.shown) == 0 {
		t.Errorf("no transfer.progress showed waitingUntil, want the throttled transfers to")
	}
	for _, it := range res.Items {
		if v := w.last[it.ID]; v["state"] != "done" || v["waitingUntil"] != nil {
			t.Errorf("transfer %s ended as %v, want done and no longer waiting", it.ID, v)
		}
	}

	var started copyStarted
	if err := b.Call(Ctx(t), "copy.start", map[string]any{"connectionId": id, "mode": "copy", "prefix": "up/",
		"keys": []string{"up/a.txt", "up/b.txt", "up/c.txt"}, "destPrefix": "copy/"}, &started); err != nil || started.Copy == nil {
		t.Fatalf("copy.start = %+v, %v; want a copy", started, err)
	}
	w = b.watchWaits(t, "copy", func(w waits) bool {
		v := w.last[started.Copy.ID]
		return v != nil && v["state"] != "running"
	})
	if v := w.last[started.Copy.ID]; !w.shown[started.Copy.ID] || v["state"] != "done" || v["waitingUntil"] != nil {
		t.Errorf("copy = %v (waiting shown: %v), want it shown waiting, then done", v, w.shown[started.Copy.ID])
	}
}

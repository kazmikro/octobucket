package app

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/objcopy"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
)

// newCrossCopyApp has two connections to folders with paths.
func newCrossCopyApp(t *testing.T) (a *App, src, dst string, srcRoot, dstRoot string) {
	t.Helper()
	a = newConnApp(t)
	a.copies = objcopy.NewManager(nil)
	t.Cleanup(func() {
		a.copies.Shutdown()
		if err := a.copyTemp.Close(); err != nil {
			t.Errorf("copyTemp.Close: %v", err)
		}
	})
	create := func(name string) (string, string) {
		root := t.TempDir()
		c, err := a.conns.Create(t.Context(), conn.Input{Name: name, Provider: testdir.PathsID,
			Settings: json.RawMessage(fmt.Sprintf(`{"root":%q}`, root))})
		if err != nil {
			t.Fatalf("Create(%s): %v", name, err)
		}
		return c.ID, root
	}
	src, srcRoot = create("src")
	dst, dstRoot = create("dst")
	return a, src, dst, srcRoot, dstRoot
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, content := range files {
		full := filepath.Join(root, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, root, p string) (string, bool) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(p)))
	if os.IsNotExist(err) {
		return "", false
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b), true
}

func waitCopy(t *testing.T, a *App, id string) objcopy.Copy {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, c := range a.copies.List() {
			if c.ID == id && c.State != objcopy.StateRunning {
				return c
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("copy %s did not finish", id)
	return objcopy.Copy{}
}

func crossParams(src, dst string, mode objcopy.Mode) copyStartParams {
	return copyStartParams{copyParams: copyParams{bucketRef: bucketRef{ConnID: src}, Prefix: "a/",
		Keys: []string{"a/x"}, Prefixes: []string{"a/sub/"}, DestConnID: dst, DestPrefix: "a/",
		Mode: mode}}
}

func TestCopyAcrossConnections(t *testing.T) {
	a, src, dst, srcRoot, dstRoot := newCrossCopyApp(t)
	writeFiles(t, srcRoot, map[string]string{"a/x": "x", "a/sub/y": "yy", "a/other": "o"})
	writeFiles(t, dstRoot, map[string]string{"a/keep": "k"})
	res, err := a.startCopy(t.Context(), crossParams(src, dst, objcopy.ModeCopy))
	if err != nil {
		t.Fatalf("startCopy: %v", err)
	}
	c := waitCopy(t, a, res.Copy.ID)
	if c.State != objcopy.StateDone || c.Copied != 2 || c.Bytes != 3 || c.Failed != 0 || c.DestConnID != dst {
		t.Fatalf("copy = %+v", c)
	}
	for p, want := range map[string]string{"a/x": "x", "a/sub/y": "yy", "a/keep": "k"} {
		if got, _ := readFile(t, dstRoot, p); got != want {
			t.Errorf("destination %s = %q, want %q", p, got, want)
		}
	}
	if _, ok := readFile(t, dstRoot, "a/other"); ok {
		t.Error("an unselected file was copied")
	}
	if got, _ := readFile(t, srcRoot, "a/x"); got != "x" {
		t.Errorf("source a/x = %q after a copy", got)
	}
}

func TestMoveAcrossConnections(t *testing.T) {
	a, src, dst, srcRoot, dstRoot := newCrossCopyApp(t)
	writeFiles(t, srcRoot, map[string]string{"a/x": "x", "a/sub/y": "yy"})
	res, err := a.startCopy(t.Context(), crossParams(src, dst, objcopy.ModeMove))
	if err != nil {
		t.Fatalf("startCopy: %v", err)
	}
	c := waitCopy(t, a, res.Copy.ID)
	if c.State != objcopy.StateDone || c.Copied != 2 || c.Deleted != 2 || c.Failed != 0 {
		t.Fatalf("move = %+v", c)
	}
	for p, want := range map[string]string{"a/x": "x", "a/sub/y": "yy"} {
		if got, _ := readFile(t, dstRoot, p); got != want {
			t.Errorf("destination %s = %q, want %q", p, got, want)
		}
		if _, ok := readFile(t, srcRoot, p); ok {
			t.Errorf("source %s is still there", p)
		}
	}
	if _, err := os.Stat(filepath.Join(srcRoot, "a", "sub")); !os.IsNotExist(err) {
		t.Errorf("the emptied source folder a/sub stays: %v", err)
	}
	entries, err := os.ReadDir(filepath.Join(srcRoot, "a"))
	if err != nil || len(entries) != 0 {
		t.Errorf("source folder a holds %v (%v), want nothing set aside", entries, err)
	}
}

func TestCopyAcrossConflicts(t *testing.T) {
	a, src, dst, srcRoot, dstRoot := newCrossCopyApp(t)
	writeFiles(t, srcRoot, map[string]string{"a/x": "new", "a/sub/y": "y"})
	writeFiles(t, dstRoot, map[string]string{"a/x": "old"})
	res, err := a.startCopy(t.Context(), crossParams(src, dst, objcopy.ModeCopy))
	if err != nil {
		t.Fatalf("startCopy(ask): %v", err)
	}
	if res.Copy != nil || !cmp.Equal(res.Conflicts, []string{"a/x"}) {
		t.Fatalf("startCopy(ask) = %+v, want the conflict a/x", res)
	}
	p := crossParams(src, dst, objcopy.ModeCopy)
	p.OnConflict = "skip"
	if res, err = a.startCopy(t.Context(), p); err != nil {
		t.Fatalf("startCopy(skip): %v", err)
	}
	c := waitCopy(t, a, res.Copy.ID)
	if c.Copied != 1 || c.Skipped != 1 {
		t.Errorf("copy = %+v, want a/sub/y copied and a/x skipped", c)
	}
	if got, _ := readFile(t, dstRoot, "a/x"); got != "old" {
		t.Errorf("destination a/x = %q, want it kept", got)
	}
}

// Both sides must transfer files; the matrix tells it before anything is
// opened.
func TestCheckCopyAcrossConnections(t *testing.T) {
	a, src, dst, _, _ := newCrossCopyApp(t)
	empty, err := a.conns.Create(t.Context(), conn.Input{Name: "empty", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/nonexistent"}`)})
	if err != nil {
		t.Fatalf("Create(testdir): %v", err)
	}
	tests := []struct {
		name string
		give copyParams
		want check
	}{
		{"into paths", crossParams(src, dst, objcopy.ModeMove).copyParams, check{}},
		{"into a connection without transfers", crossParams(src, empty.ID, objcopy.ModeCopy).copyParams,
			check{Field: "destConnectionId", Reason: objcopy.ProblemUnsupported}},
		{"from a connection without transfers", crossParams(empty.ID, dst, objcopy.ModeCopy).copyParams,
			check{Field: "connectionId", Reason: objcopy.ProblemUnsupported}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.checkCopy(t.Context(), tt.give)
			if err != nil {
				t.Fatalf("checkCopy() error = %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("checkCopy() mismatch (-want +got):\n%s", diff)
			}
		})
	}
	_, err = a.startCopy(t.Context(), crossParams(src, empty.ID, objcopy.ModeCopy))
	if e := rpc.AsError(err); e.Kind() != rpc.KindValidation || e.Data.Detail != objcopy.ProblemUnsupported {
		t.Errorf("startCopy(into a connection without transfers) = %v, want %s", err, objcopy.ProblemUnsupported)
	}
}

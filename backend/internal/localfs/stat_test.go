package localfs

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

func TestSummarize(t *testing.T) {
	dir := t.TempDir()
	write := func(p string, n int) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatalf("os.MkdirAll(): %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), make([]byte, n), 0o644); err != nil {
			t.Fatalf("os.WriteFile(%q): %v", p, err)
		}
	}
	write("a.txt", 10)
	write("sub/b.bin", 1000)
	write("sub/deep/c", 5)
	if err := os.Symlink(filepath.Join(dir, "a.txt"), filepath.Join(dir, "link")); err != nil {
		t.Fatalf("os.Symlink(): %v", err)
	}

	st, err := Summarize(t.Context(), dir, DefaultLimits(), nil)
	if err != nil {
		t.Errorf("Summarize(dir): %v", err)
	}
	want := Stat{Exists: true, IsDir: true, Files: 3, Bytes: 1015}
	if diff := cmp.Diff(want, st); diff != "" {
		t.Errorf("Summarize(dir) mismatch (-want +got):\n%s", diff)
	}

	st, _ = Summarize(t.Context(), filepath.Join(dir, "a.txt"), DefaultLimits(), nil)
	want = Stat{Exists: true, Files: 1, Bytes: 10}
	if diff := cmp.Diff(want, st, cmpopts.IgnoreFields(Stat{}, "Truncated")); diff != "" {
		t.Errorf("Summarize(file) mismatch (-want +got):\n%s", diff)
	}

	st, err = Summarize(t.Context(), filepath.Join(dir, "missing"), DefaultLimits(), nil)
	if err != nil {
		t.Errorf("Summarize(missing): %v", err)
	}
	if st.Exists {
		t.Errorf("Summarize(missing) = %+v, want Exists false", st)
	}

	st, _ = Summarize(t.Context(), dir, Limits{MaxEntries: 2, MaxTime: time.Second}, nil)
	if !st.Truncated || st.Files >= 3 {
		t.Errorf("Summarize(dir, 2 entries) = %+v, want Truncated with fewer than 3 files", st)
	}
}

func TestSummarizeMatch(t *testing.T) {
	dir := t.TempDir()
	for p, n := range map[string]int{"a.txt": 10, "sub/b.bin": 1000, "sub/deep/c.txt": 5} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatalf("os.MkdirAll(): %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), make([]byte, n), 0o644); err != nil {
			t.Fatalf("os.WriteFile(%q): %v", p, err)
		}
	}
	var seen []string
	match := func(path string, size int64, _ time.Time) bool {
		seen = append(seen, path)
		return size < 100
	}

	st, err := Summarize(t.Context(), dir, DefaultLimits(), match)
	if err != nil {
		t.Fatalf("Summarize(dir, match): %v", err)
	}
	want := Stat{Exists: true, IsDir: true, Files: 2, Bytes: 15, Filtered: true}
	if diff := cmp.Diff(want, st); diff != "" {
		t.Errorf("Summarize(dir, match) mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"a.txt", "sub/b.bin", "sub/deep/c.txt"}, seen,
		cmpopts.SortSlices(func(a, b string) bool { return a < b })); diff != "" {
		t.Errorf("paths given to match mismatch (-want +got):\n%s", diff)
	}
}

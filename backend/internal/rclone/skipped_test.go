package rclone

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
)

var ignoreSeen = cmpopts.IgnoreUnexported(SkipReport{})

// What rclone leaves out without an error is reported once per entry, however
// often a retried run tells about it; other notices are not skipped entries.
func TestRunLogReportsSkippedEntries(t *testing.T) {
	var rl runLog
	for _, line := range []string{
		`{"level":"notice","msg":"Can't follow symlink without -L/--copy-links","object":"link"}`,
		`{"level":"notice","msg":"Can't transfer non file/directory","object":"pipe"}`,
		`{"level":"notice","msg":"Can't follow symlink without -L/--copy-links","object":"link"}`,
		`{"level":"notice","msg":"Can't follow symlink without -L/--copy-links"}`,
		`{"level":"notice","msg":"Something else","object":"other"}`,
		`{"level":"info","msg":"Can't follow symlink without -L/--copy-links","object":"quiet"}`,
	} {
		rl.line([]byte(line))
	}
	want := SkipReport{
		Paths:  []Skipped{{Path: "link", Reason: SkipSymlink}, {Path: "pipe", Reason: SkipSpecial}},
		Counts: map[string]int{SkipSymlink: 1, SkipSpecial: 1},
	}
	if diff := cmp.Diff(want, rl.res.Skipped, ignoreSeen); diff != "" {
		t.Errorf("skipped mismatch (-want +got):\n%s", diff)
	}
}

func TestSkipReportCapsPathsNotCounts(t *testing.T) {
	var r SkipReport
	for i := range MaxErrors + 5 {
		r.note(logLine{Level: "notice", Msg: symlinkMsg, Object: fmt.Sprintf("link-%d", i)})
	}
	if len(r.Paths) != MaxErrors || !r.Truncated || r.Counts[SkipSymlink] != MaxErrors+5 {
		t.Errorf("report has %d paths, truncated %v, counts %v; want %d paths, truncated, %d counted",
			len(r.Paths), r.Truncated, r.Counts, MaxErrors, MaxErrors+5)
	}
}

// A report nothing was noted in reaches clients with an empty list and
// empty counts.
func TestSkipReportCloneOfNone(t *testing.T) {
	want := SkipReport{Paths: []Skipped{}, Counts: map[string]int{}}
	if diff := cmp.Diff(want, SkipReport{}.Clone(), ignoreSeen); diff != "" {
		t.Errorf("Clone() mismatch (-want +got):\n%s", diff)
	}
}

// The dry run and the run of the installed rclone both tell about the links
// of a local source they do not follow.
func TestRcloneReportsLinksItSkips(t *testing.T) {
	path, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not installed")
	}
	src, dst, outside := t.TempDir(), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(src, "file"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(src, "link")); err != nil {
		t.Skipf("cannot make a symbolic link: %v", err)
	}
	want := SkipReport{
		Paths:  []Skipped{{Path: "link", Reason: SkipSymlink}},
		Counts: map[string]int{SkipSymlink: 1},
	}
	s := Spec{Mode: ModeCopy, Src: src, Dst: dst, SrcIsLocal: true}
	b := Binary{Path: path}
	plan, err := b.DryRun(t.Context(), s)
	if err != nil {
		t.Fatalf("DryRun: %v", err)
	}
	if diff := cmp.Diff(want, plan.Skipped, ignoreSeen); diff != "" {
		t.Errorf("DryRun skipped mismatch (-want +got):\n%s", diff)
	}
	res, err := b.Run(t.Context(), s, nil, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if diff := cmp.Diff(want, res.Skipped, ignoreSeen); diff != "" {
		t.Errorf("Run skipped mismatch (-want +got):\n%s", diff)
	}
}

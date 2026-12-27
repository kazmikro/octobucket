package rclone

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func comparison(p *planLog, msg string) {
	line, _ := json.Marshal(logLine{Level: "debug", Msg: "Sync Logger: " + msg})
	p.line(line)
}

func TestPlanRequiresCompleteReport(t *testing.T) {
	p := newPlanLog(ModeSync)
	comparison(p, "MissingOnSrc: - safe\n- extra\n")
	size := int64(1)
	p.skipped(logLine{Object: "safe\n- extra", Skipped: "delete", Size: &size})
	if _, err := p.finish(int64(len("- safe\n- extra\n- unreported\n"))); err == nil {
		t.Fatal("accepted a comparison report with a missing record")
	}
	if got, err := p.finish(int64(len("- safe\n- extra\n"))); err != nil || got.Delete != 1 || got.Items[0].Path != "safe\n- extra" {
		t.Fatalf("comparison record with embedded newline: got %+v, %v", got, err)
	}
	p = newPlanLog(ModeMove)
	comparison(p, "Error: ! unreadable\n")
	if _, err := p.finish(int64(len("! unreadable\n"))); err == nil {
		t.Fatal("accepted an unreadable object as a skipped source deletion")
	}
	p = newPlanLog(ModeCopy)
	comparison(p, "MissingOnDst: + file\n")
	if _, err := p.finish(int64(len("+ file\n"))); err == nil {
		t.Fatal("accepted a transfer with no size record")
	}
}

func TestLargePlanBoundsItems(t *testing.T) {
	p := newPlanLog(ModeCopy)
	size := int64(5)
	var reportBytes int64
	for i := range MaxPlanItems + 50 {
		path := fmt.Sprintf("f%d", i)
		record := "+ " + path + "\n"
		reportBytes += int64(len(record))
		comparison(p, "MissingOnDst: "+record)
		p.skipped(logLine{Skipped: "copy", Object: path, Size: &size})
	}
	got, err := p.finish(reportBytes)
	if err != nil || got.Add != MaxPlanItems+50 || got.Bytes != int64(got.Add)*size ||
		!got.Truncated || len(got.Items) != MaxPlanItems || len(p.displayed) > MaxPlanItems {
		t.Fatalf("large plan: add %d, bytes %d, items %d, truncated %v, err %v", got.Add, got.Bytes, len(got.Items), got.Truncated, err)
	}
}

func TestPreviewMatchesRcloneMove(t *testing.T) {
	path, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not installed")
	}
	src, dst := t.TempDir(), t.TempDir()
	for _, dir := range []string{src, dst} {
		if err := os.WriteFile(filepath.Join(dir, "same"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(src, "empty"), 0700); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1700000000, 0)
	for dir, content := range map[string]string{src: "AAAA", dst: "BBBB"} {
		path := filepath.Join(dir, "same-size")
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"same-size", "same"} {
			if err := os.Chtimes(filepath.Join(dir, name), stamp, stamp); err != nil {
				t.Fatal(err)
			}
		}
	}
	s := Spec{Mode: ModeMove, Src: src, Dst: dst, SrcIsLocal: true}
	b := Binary{Path: path}
	p, err := b.DryRun(t.Context(), s)
	if err != nil || p.Add != 0 || p.Update != 1 || p.Same != 1 ||
		p.Delete != 0 || p.DeleteSource != 2 || p.DeleteDirs != 1 || p.Bytes != 4 ||
		!slices.Contains(p.Items, PlanItem{Op: "deleteSource", Path: "same", Size: 4}) ||
		!slices.Contains(p.Items, PlanItem{Op: "update", Path: "same-size", Size: 4}) ||
		!slices.Contains(p.Items, PlanItem{Op: "deleteDir", Path: "empty"}) {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	if _, err := b.Run(t.Context(), s, nil, nil); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(src)
	if err != nil || len(entries) != 0 {
		t.Fatalf("source after move: %v, %v", entries, err)
	}
	for name, want := range map[string]string{"same": "keep", "same-size": "AAAA"} {
		buf, err := os.ReadFile(filepath.Join(dst, name))
		if err != nil || string(buf) != want {
			t.Fatalf("%s after move: %q, %v", name, buf, err)
		}
	}
}

func TestPreviewMatchesSFTPNames(t *testing.T) {
	path, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone is not installed")
	}
	servers := []string{"/usr/libexec/openssh/sftp-server", "/usr/lib/openssh/sftp-server"}
	var server string
	for _, candidate := range servers {
		if _, err := os.Stat(candidate); err == nil {
			server = candidate
			break
		}
	}
	if server == "" {
		t.Skip("OpenSSH sftp-server is not installed")
	}
	// rclone appends SSH arguments. The wrapper serves the subsystem over
	// stdio directly, with no credentials, network or SSH daemon.
	wrapper := filepath.Join(t.TempDir(), "subsystem")
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec "+server+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	src, dst := t.TempDir(), t.TempDir()
	newPath := "file\n- phantom"
	oldPath := "old\r"
	if err := os.WriteFile(filepath.Join(src, newPath), []byte("body"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dst, oldPath), []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	b := Binary{Path: path}
	s := Spec{
		Mode: ModeSync, Src: "R:" + src, Dst: "R:" + dst,
		Env: []string{"RCLONE_CONFIG_R_TYPE=sftp", "RCLONE_CONFIG_R_HOST=local",
			"RCLONE_CONFIG_R_SSH=" + wrapper, "RCLONE_CONFIG_R_DISABLE_HASHCHECK=true"},
	}
	p, err := b.DryRun(t.Context(), s)
	if err != nil || p.Add != 1 || p.Delete != 1 || p.Bytes != 4 || len(p.Items) != 2 ||
		!slices.Contains(p.Items, PlanItem{Op: "add", Path: newPath, Size: 4}) ||
		!slices.Contains(p.Items, PlanItem{Op: "delete", Path: oldPath, Size: 3}) {
		t.Fatalf("preview = %+v, %v", p, err)
	}
	s.MaxDelete = &p.Delete
	if _, err := b.Run(t.Context(), s, nil, nil); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{src, dst} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != newPath {
			t.Fatalf("%s after sync: %v, %v", dir, entries, err)
		}
		buf, err := os.ReadFile(filepath.Join(dir, newPath))
		if diff := cmp.Diff("body", string(buf)); err != nil || diff != "" {
			t.Fatalf("%s after sync: %v, %s", dir, err, diff)
		}
	}
	// The remote exposes no common checksum. Equal lengths must not let
	// move delete a source whose contents differ from the destination.
	if err := os.WriteFile(filepath.Join(dst, newPath), []byte("FAKE"), 0600); err != nil {
		t.Fatal(err)
	}
	s.Mode = ModeMove
	s.Options.Checksum = true
	p, err = b.DryRun(t.Context(), s)
	if err != nil || p.Update != 1 || p.Same != 0 || p.DeleteSource != 1 || p.Bytes != 4 {
		t.Fatalf("hashless move preview = %+v, %v", p, err)
	}
	if _, err := b.Run(t.Context(), s, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dst, newPath)); err != nil || string(got) != "body" {
		t.Fatalf("destination after hashless move: %q, %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(src, newPath)); !os.IsNotExist(err) {
		t.Fatalf("source after hashless move: %v", err)
	}

}

package rclone

import (
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestArgsCarryOptionsButNoSecrets(t *testing.T) {
	s := Spec{
		Mode: ModeMove, Src: "/home/u/src", Dst: "DST:bucket/prefix/", SrcIsLocal: true,
		Env:     []string{"RCLONE_CONFIG_DST_SECRET_ACCESS_KEY=top-secret"},
		Flags:   []string{"--ca-cert", "/tmp/ca.pem"},
		Options: Options{Transfers: 8, BwLimitMBps: 2.5, Retries: 2, Checksum: true},
	}
	args, err := s.Args()
	if err != nil {
		t.Fatalf("Args(): %v", err)
	}
	line := strings.Join(args, " ")
	for _, want := range []string{
		"move /home/u/src DST:bucket/prefix/", "--config  --use-json-log", "--transfers 8",
		"--bwlimit 2.5M", "--retries 3", "--checksum", "--delete-empty-src-dirs",
		"--ca-cert /tmp/ca.pem", "--stats 1s",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("Args() = %q, want it to contain %q", line, want)
		}
	}
	if strings.Contains(line, "top-secret") {
		t.Errorf("Args() = %q, want no secret from the environment", line)
	}
	dry, _ := s.args(dryRun)
	if !slices.Contains(dry, "--dry-run") || slices.Contains(dry, "--stats") {
		t.Errorf("args(dryRun) = %q, want --dry-run and no --stats", dry)
	}
	if _, err := (Spec{Mode: "mirror"}).Args(); err == nil {
		t.Error("Args() with mode mirror = nil error, want an error")
	}
	plain, _ := (Spec{Mode: ModeCopy, Src: "a", Dst: "b"}).Args()
	for _, f := range []string{"--bwlimit", "--checksum", "--delete-empty-src-dirs"} {
		if slices.Contains(plain, f) {
			t.Errorf("Args() without options = %q, want no %s", plain, f)
		}
	}
}

func TestEnvironmentDropsUserRcloneSettings(t *testing.T) {
	t.Setenv("RCLONE_CONFIG_DST_ENDPOINT", "https://evil.example")
	t.Setenv("RCLONE_BWLIMIT", "1K")
	const own = "RCLONE_CONFIG_DST_TYPE=s3"
	env := Spec{Env: []string{own}}.environment()
	for _, kv := range env {
		if strings.HasPrefix(kv, "RCLONE_") && kv != own {
			t.Errorf("environment() contains %q, want no user rclone settings", kv)
		}
	}
	if !slices.Contains(env, own) {
		t.Errorf("environment() lacks %q from the spec", own)
	}
}

func TestMaxDeleteOnlyForRealSync(t *testing.T) {
	zero := 0
	tests := []struct {
		name          string
		giveSpec      Spec
		giveKind      runKind
		wantMaxDelete bool
	}{
		{
			name:          "real sync",
			giveSpec:      Spec{Mode: ModeSync, Src: "/a", Dst: "DST:b/", MaxDelete: &zero},
			giveKind:      realRun,
			wantMaxDelete: true,
		},
		{
			name:     "dry run must see every deletion",
			giveSpec: Spec{Mode: ModeSync, Src: "/a", Dst: "DST:b/", MaxDelete: &zero},
			giveKind: dryRun,
		},
		{
			name:     "copy",
			giveSpec: Spec{Mode: ModeCopy, Src: "/a", Dst: "DST:b/", MaxDelete: &zero},
			giveKind: realRun,
		},
		{
			name:     "nil cap",
			giveSpec: Spec{Mode: ModeSync, Src: "/a", Dst: "DST:b/"},
			giveKind: realRun,
		},
		{
			name: "the threshold option is no cap",
			giveSpec: Spec{Mode: ModeSync, Src: "/a", Dst: "DST:b/",
				Options: Options{MaxDelete: 5}},
			giveKind: realRun,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, err := tt.giveSpec.args(tt.giveKind)
			if err != nil {
				t.Fatalf("args(): %v", err)
			}
			i := slices.Index(a, "--max-delete")
			if got := i >= 0; got != tt.wantMaxDelete {
				t.Fatalf("args() = %q has --max-delete: %v, want %v", a, got, tt.wantMaxDelete)
			}
			if i >= 0 && a[i+1] != "0" {
				t.Errorf("args() --max-delete = %s, want 0", a[i+1])
			}
		})
	}
}

func TestScanLinesDrainsAfterOverlongLine(t *testing.T) {
	r := strings.NewReader("a\n" + strings.Repeat("x", 5<<20) + "\nb\n")
	var got []string
	err := scanLines(r, func(line []byte) { got = append(got, string(line)) })
	if err == nil {
		t.Error("scanLines(overlong line) = nil, want an error for a line over the buffer limit")
	}
	if diff := cmp.Diff([]string{"a"}, got); diff != "" {
		t.Errorf("scanLines() lines before the error mismatch (-want +got):\n%s", diff)
	}
	if r.Len() != 0 {
		t.Errorf("scanLines() left %d bytes unread, want 0: rclone would block on a full pipe",
			r.Len())
	}
}

func TestRunLogReportsWrittenFiles(t *testing.T) {
	var written []string
	rl := runLog{spec: Spec{Written: func(p string) { written = append(written, p) }}}
	for _, line := range []string{
		`{"level":"info","msg":"Copied (new)","size":3,"object":"a/one.bin"}`,
		`{"level":"info","msg":"Copied (replaced existing)","object":"two.bin"}`,
		`{"level":"info","msg":"Moved (server-side)","object":"moved.bin"}`,
		`{"level":"info","msg":"Deleted","object":"gone.bin"}`,
		`{"level":"error","msg":"Failed to copy: denied","object":"bad.bin"}`,
		`{"level":"info","msg":"Copied (new)"}`,
		`not json`,
	} {
		rl.line([]byte(line))
	}
	if diff := cmp.Diff([]string{"a/one.bin", "two.bin", "moved.bin"}, written); diff != "" {
		t.Errorf("Spec.Written calls mismatch (-want +got):\n%s", diff)
	}
	if len(rl.res.Errors) != 1 || rl.res.Errors[0].Path != "bad.bin" {
		t.Errorf("runLog errors = %+v, want one for bad.bin", rl.res.Errors)
	}
}

package rclone

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
)

func TestCompileGlob(t *testing.T) {
	tests := []struct {
		givePattern string
		wantMatch   []string
		wantNoMatch []string
	}{
		{
			givePattern: "*.jpg",
			wantMatch:   []string{"a.jpg", "x/y/a.jpg"},
			wantNoMatch: []string{"a.jpeg", "ajpg", "a.jpg/b"},
		},
		{
			givePattern: "/*.jpg",
			wantMatch:   []string{"a.jpg"},
			wantNoMatch: []string{"x/a.jpg"},
		},
		{
			givePattern: "node_modules/**",
			wantMatch:   []string{"node_modules/a", "src/node_modules/b/c"},
			wantNoMatch: []string{"node_modules", "xnode_modules/a"},
		},
		{
			givePattern: "photos/*",
			wantMatch:   []string{"photos/a", "x/photos/a"},
			wantNoMatch: []string{"photos/a/b"},
		},
		{
			givePattern: "file?.{txt,md}",
			wantMatch:   []string{"file1.txt", "d/fileX.md"},
			wantNoMatch: []string{"file12.txt", "file1.doc", "file/.txt"},
		},
		{
			givePattern: "[ab]*.log",
			wantMatch:   []string{"a1.log", "b.log"},
			wantNoMatch: []string{"c.log"},
		},
		{
			givePattern: `\*.txt`,
			wantMatch:   []string{"*.txt"},
			wantNoMatch: []string{"a.txt"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.givePattern, func(t *testing.T) {
			re, err := compileGlob(tt.givePattern)
			if err != nil {
				t.Fatalf("compileGlob(%q): %v", tt.givePattern, err)
			}
			for _, p := range tt.wantMatch {
				if !re.MatchString(p) {
					t.Errorf("%q does not match %q, want a match", tt.givePattern, p)
				}
			}
			for _, p := range tt.wantNoMatch {
				if re.MatchString(p) {
					t.Errorf("%q matches %q, want no match", tt.givePattern, p)
				}
			}
		})
	}
}

func TestFiltersValidate(t *testing.T) {
	many := make([]string, MaxFilterPatterns+1)
	for i := range many {
		many[i] = "*.x"
	}
	tests := []struct {
		name       string
		giveFilter Filters
		wantField  string
		wantReason FilterReason
	}{
		{name: "empty", giveFilter: Filters{}},
		{
			name: "valid",
			giveFilter: Filters{
				Include: []string{"*.jpg", "/a/**"}, Exclude: []string{"{x,y}/**"},
				MinSizeBytes: 1, MaxSizeBytes: 10, MinAgeSeconds: 5, MaxAgeSeconds: 50,
			},
		},
		{
			name: "only minimums", giveFilter: Filters{MinSizeBytes: 100, MinAgeSeconds: 100},
		},
		{
			name: "unbalanced bracket", giveFilter: Filters{Exclude: []string{"[abc"}},
			wantField: "filters.exclude", wantReason: FilterBadPattern,
		},
		{
			name: "unbalanced brace", giveFilter: Filters{Include: []string{"{a,b"}},
			wantField: "filters.include", wantReason: FilterBadPattern,
		},
		{
			name: "three stars", giveFilter: Filters{Include: []string{"a/***"}},
			wantField: "filters.include", wantReason: FilterBadPattern,
		},
		{
			name: "regexp", giveFilter: Filters{Include: []string{"{{.*}}"}},
			wantField: "filters.include", wantReason: FilterBadPattern,
		},
		{
			name: "multi-line", giveFilter: Filters{Exclude: []string{"a\nb"}},
			wantField: "filters.exclude", wantReason: FilterBadPattern,
		},
		{
			name: "folder", giveFilter: Filters{Exclude: []string{"node_modules/"}},
			wantField: "filters.exclude", wantReason: FilterDirPattern,
		},
		{
			name: "too many", giveFilter: Filters{Include: many},
			wantField: "filters.include", wantReason: FilterTooMany,
		},
		{
			name: "min size over max", giveFilter: Filters{MinSizeBytes: 10, MaxSizeBytes: 5},
			wantField: "filters.minSizeBytes", wantReason: FilterSize,
		},
		{
			name: "negative max size", giveFilter: Filters{MaxSizeBytes: -1},
			wantField: "filters.maxSizeBytes", wantReason: FilterSize,
		},
		{
			name: "min age over max", giveFilter: Filters{MinAgeSeconds: 10, MaxAgeSeconds: 5},
			wantField: "filters.minAgeSeconds", wantReason: FilterAge,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.giveFilter.Validate()
			if tt.wantReason == 0 {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}
				return
			}
			var fe *FilterError
			if !errors.As(err, &fe) {
				t.Fatalf("Validate() = %v, want a *FilterError", err)
			}
			if fe.Field != tt.wantField || fe.Reason != tt.wantReason {
				t.Errorf("Validate() = %s/%d, want %s/%d",
					fe.Field, fe.Reason, tt.wantField, tt.wantReason)
			}
		})
	}
}

func TestFiltersNormalize(t *testing.T) {
	f := Filters{Include: []string{" *.jpg ", "", "  "}, Exclude: []string{"\t*.tmp"}}
	f.Normalize()
	want := Filters{Include: []string{"*.jpg"}, Exclude: []string{"*.tmp"}}
	if diff := cmp.Diff(want, f); diff != "" {
		t.Errorf("Normalize() mismatch (-want +got):\n%s", diff)
	}
}

func TestFilterArgs(t *testing.T) {
	f := Filters{
		Include: []string{"*.jpg"}, Exclude: []string{"*.tmp", "cache/**"},
		MinSizeBytes: 1024, MaxSizeBytes: 2048, MinAgeSeconds: 60, MaxAgeSeconds: 3600,
		DeleteExcluded: true,
	}
	want := []string{
		"--filter", "- *.tmp", "--filter", "- cache/**", "--filter", "+ *.jpg",
		"--filter", "- **",
		"--min-size", "1024B", "--max-size", "2048B",
		"--min-age", "60s", "--max-age", "3600s",
		"--delete-excluded",
	}
	if diff := cmp.Diff(want, f.args(ModeSync)); diff != "" {
		t.Errorf("args(sync) mismatch (-want +got):\n%s", diff)
	}
	if slices.Contains(f.args(ModeCopy), "--delete-excluded") {
		t.Error("args(copy) has --delete-excluded, want it only for sync")
	}
	excludeOnly := Filters{Exclude: []string{"*.tmp"}}.args(ModeSync)
	if diff := cmp.Diff([]string{"--filter", "- *.tmp"}, excludeOnly); diff != "" {
		t.Errorf("args() with exclusions only mismatch (-want +got):\n%s", diff)
	}
	if a := (Filters{}).args(ModeSync); len(a) != 0 {
		t.Errorf("args() without filters = %q, want none", a)
	}

	spec := Spec{Mode: ModeSync, Src: "a", Dst: "b", Filters: f}
	for _, kind := range []runKind{realRun, dryRun} {
		a, err := spec.args(kind)
		if err != nil {
			t.Fatalf("args(%d): %v", kind, err)
		}
		if !strings.Contains(strings.Join(a, " "), "--filter + *.jpg --filter - **") {
			t.Errorf("args(%d) = %q, want the filter rules", kind, a)
		}
	}
}

// TestMatcherAgreesWithRclone lists a folder with rclone and with Matcher
// under the same filters.
func TestMatcherAgreesWithRclone(t *testing.T) {
	bin, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone not in PATH")
	}
	root := t.TempDir()
	now := time.Now()
	files := []struct {
		path string
		size int
		age  time.Duration
	}{
		{path: "a.jpg", size: 10, age: time.Hour},
		{path: "b.JPG", size: 10, age: time.Hour},
		{path: "c.tmp", size: 10, age: time.Hour},
		{path: "big.jpg", size: 5000, age: time.Hour},
		{path: "old.jpg", size: 10, age: 30 * 24 * time.Hour},
		{path: "photos/2025/x.jpg", size: 100, age: 48 * time.Hour},
		{path: "photos/2025/x.raw", size: 3000, age: 48 * time.Hour},
		{path: "photos/cache/y.jpg", size: 10, age: time.Hour},
		{path: "node_modules/m/index.js", size: 10, age: time.Hour},
		{path: "src/node_modules/n.js", size: 10, age: time.Hour},
		{path: "src/main.go", size: 10, age: time.Hour},
		{path: "docs/file1.txt", size: 10, age: time.Hour},
		{path: "docs/file12.txt", size: 10, age: time.Hour},
		{path: "top.txt", size: 10, age: time.Hour},
	}
	for _, f := range files {
		p := filepath.Join(root, filepath.FromSlash(f.path))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, f.size), 0o644); err != nil {
			t.Fatal(err)
		}
		mod := now.Add(-f.age)
		if err := os.Chtimes(p, mod, mod); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		name       string
		giveFilter Filters
	}{
		{name: "none"},
		{name: "exclude", giveFilter: Filters{Exclude: []string{"*.tmp", "node_modules/**"}}},
		{name: "include", giveFilter: Filters{Include: []string{"*.jpg", "*.raw"}}},
		{
			name: "exclude wins",
			giveFilter: Filters{
				Include: []string{"photos/**"}, Exclude: []string{"cache/**"},
			},
		},
		{name: "anchored", giveFilter: Filters{Include: []string{"/*.txt", "/src/**"}}},
		{
			name:       "classes and braces",
			giveFilter: Filters{Include: []string{"file?.{txt,md}", "[ab].*"}},
		},
		{name: "size", giveFilter: Filters{MinSizeBytes: 50, MaxSizeBytes: 4000}},
		{
			name:       "age",
			giveFilter: Filters{MinAgeSeconds: 2 * 3600, MaxAgeSeconds: 7 * 24 * 3600},
		},
		{
			name: "everything",
			giveFilter: Filters{
				Include: []string{"*.jpg", "*.raw"}, Exclude: []string{"cache/**"},
				MinSizeBytes: 20, MaxAgeSeconds: 7 * 24 * 3600,
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := append([]string{"lsf", "-R", "--files-only", "--config", ""},
				tt.giveFilter.args(ModeCopy)...)
			cmd := exec.CommandContext(context.Background(), bin, append(args, root)...)
			cmd.Env = Spec{}.environment()
			out, err := cmd.Output()
			if err != nil {
				t.Fatalf("rclone %q: %v", args, err)
			}
			want := strings.Fields(string(out))
			slices.Sort(want)

			match, err := tt.giveFilter.Matcher(now)
			if err != nil {
				t.Fatalf("Matcher(): %v", err)
			}
			var got []string
			err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return err
				}
				info, err := d.Info()
				if err != nil {
					return err
				}
				rel, _ := filepath.Rel(root, p)
				rel = filepath.ToSlash(rel)
				if match(rel, info.Size(), info.ModTime()) {
					got = append(got, rel)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			slices.Sort(got)
			if diff := cmp.Diff(want, got); diff != "" {
				t.Errorf("Matcher disagrees with rclone (-rclone +matcher):\n%s", diff)
			}
		})
	}
}

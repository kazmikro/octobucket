package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/localfs"
	"octobucket/backend/internal/rclone"
)

func TestLocalStatFilters(t *testing.T) {
	dir := t.TempDir()
	for _, p := range []string{"a.txt", "b.log", "tmp/c.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, p)), 0o755); err != nil {
			t.Fatalf("os.MkdirAll(): %v", err)
		}
		if err := os.WriteFile(filepath.Join(dir, p), []byte("data"), 0o644); err != nil {
			t.Fatalf("os.WriteFile(%q): %v", p, err)
		}
	}
	tests := []struct {
		name string
		give rclone.Filters
		want localfs.Stat
	}{
		{
			name: "no filters",
			want: localfs.Stat{Exists: true, IsDir: true, Files: 3, Bytes: 12},
		},
		{
			name: "exclusions and inclusions",
			give: rclone.Filters{Include: []string{"*.txt"}, Exclude: []string{" /tmp/** "}},
			want: localfs.Stat{Exists: true, IsDir: true, Files: 1, Bytes: 4, Filtered: true},
		},
		{
			name: "only deleting excluded files",
			give: rclone.Filters{Include: []string{""}, DeleteExcluded: true},
			want: localfs.Stat{Exists: true, IsDir: true, Files: 3, Bytes: 12},
		},
	}
	var a App
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.localStat(t.Context(), localStatParams{Path: dir, Filters: tt.give})
			if err != nil {
				t.Fatalf("localStat(): %v", err)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("localStat() mismatch (-want +got):\n%s", diff)
			}
		})
	}

	_, err := a.localStat(t.Context(), localStatParams{Path: dir,
		Filters: rclone.Filters{Exclude: []string{"[a"}}})
	if err == nil {
		t.Errorf("localStat(bad pattern) = nil error, want one")
	}
}

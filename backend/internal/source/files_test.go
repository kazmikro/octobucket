package source

import (
	"errors"
	"testing"
)

func TestCleanPath(t *testing.T) {
	tests := []struct {
		give    string
		want    string
		wantErr error
	}{
		{give: "", want: ""},
		{give: "/", want: ""},
		{give: ".", want: ""},
		{give: "a/b/", want: "a/b"},
		{give: "/a//b/./c", want: "a/b/c"},
		{give: `a\b`, want: `a\b`},
		{give: `reports\2026/`, want: `reports\2026`},
		{give: "папка/файл с пробелом", want: "папка/файл с пробелом"},
		{give: "..", wantErr: ErrPathOutside},
		{give: "a/../b", wantErr: ErrPathOutside},
		{give: "/../etc", wantErr: ErrPathOutside},
		{give: `a\..\b`, wantErr: ErrPathOutside},
		{give: `..\etc`, wantErr: ErrPathOutside},
		{give: "a..b/..c", want: "a..b/..c"},
		{give: `a..\b..`, want: `a..\b..`},
	}
	for _, tt := range tests {
		got, err := CleanPath(tt.give)
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("CleanPath(%q) = %q, %v; want %q, %v", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestCleanTypedPath(t *testing.T) {
	tests := []struct {
		give    string
		want    string
		wantErr error
	}{
		{give: `a\b`, want: "a/b"},
		{give: `\a\\b\`, want: "a/b"},
		{give: "/a//b/", want: "a/b"},
		{give: `a\..\..\b`, wantErr: ErrPathOutside},
	}
	for _, tt := range tests {
		got, err := CleanTypedPath(tt.give)
		if !errors.Is(err, tt.wantErr) || got != tt.want {
			t.Errorf("CleanTypedPath(%q) = %q, %v; want %q, %v", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}

func TestParentPath(t *testing.T) {
	tests := []struct{ give, want string }{
		{"a", ""}, {"a/b", "a"}, {"a/b/c", "a/b"}, {"", ""},
	}
	for _, tt := range tests {
		if got := ParentPath(tt.give); got != tt.want {
			t.Errorf("ParentPath(%q) = %q, want %q", tt.give, got, tt.want)
		}
	}
}

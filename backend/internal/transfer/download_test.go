package transfer

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"octobucket/backend/internal/rpc"
)

func TestPlaceNeverReplaces(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		t.Helper()
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatalf("os.WriteFile(%q): %v", name, err)
		}
		return p
	}
	read := func(p string) string {
		b, _ := os.ReadFile(p)
		return string(b)
	}

	dst := filepath.Join(dir, "f.txt")
	part := write(".f.txt.1.octopart", "first")
	if err := place(part, dst); err != nil {
		t.Fatalf("place(part, free path): %v", err)
	}
	if got := read(dst); got != "first" {
		t.Errorf("content after place into a free path = %q, want %q", got, "first")
	}
	if _, err := os.Stat(part); !os.IsNotExist(err) {
		t.Errorf("os.Stat(part) after place = %v, want the temp file gone", err)
	}

	part = write(".f.txt.2.octopart", "second")
	err := place(part, dst)
	if err == nil || rpc.AsError(err).Kind() != rpc.KindConflict {
		t.Errorf("place(part, existing file) = %v, want a conflict", err)
	}
	if got := read(dst); got != "first" {
		t.Errorf("content after a refused place = %q, want %q", got, "first")
	}
	if got := read(part); got != "second" {
		t.Errorf("temp file after a refused place = %q, want it intact (%q)", got, "second")
	}
}

func TestCreatePartIsUnique(t *testing.T) {
	dst := filepath.Join(t.TempDir(), "x.bin")
	a, err := createPart(dst)
	if err != nil {
		t.Fatalf("createPart(): %v", err)
	}
	defer a.Close()
	b, err := createPart(dst)
	if err != nil {
		t.Fatalf("createPart() again: %v", err)
	}
	defer b.Close()
	if a.Name() == b.Name() || filepath.Dir(a.Name()) != filepath.Dir(dst) {
		t.Errorf("createPart() twice = %s, %s, want two names next to %s",
			a.Name(), b.Name(), dst)
	}
}

func TestFreeName(t *testing.T) {
	tests := []struct {
		name      string
		giveName  string
		giveTaken []string
		want      string
	}{
		{"free", "a.txt", nil, "a.txt"},
		{"double suffix", "report.tar.gz", []string{"report.tar.gz"}, "report (1).tar.gz"},
		{"dot file", ".bashrc", []string{".bashrc", ".bashrc (1)"}, ".bashrc (2)"},
		{"no suffix", "a", []string{"a"}, "a (1)"},
		{"gap", "a.txt", []string{"a.txt", "a (2).txt"}, "a (1).txt"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := freeName(tt.giveName, func(n string) bool { return slices.Contains(tt.giveTaken, n) })
			if err != nil || got != tt.want {
				t.Errorf("freeName(%q, %v) = %q, %v, want %q", tt.giveName, tt.giveTaken, got, err, tt.want)
			}
		})
	}
}

func TestDownloadName(t *testing.T) {
	tests := []struct {
		give    string
		want    string
		wantErr bool
	}{
		{"a/b/report.pdf", "report.pdf", false},
		{"report.pdf", "report.pdf", false},
		{"a/b/", "", true},
		{"", "", true},
		{"a/..", "", true},
	}
	for _, tt := range tests {
		got, err := downloadName("linux", tt.give)
		if got != tt.want || (err != nil) != tt.wantErr {
			t.Errorf("downloadName(linux, %q) = %q, %v, want %q (error %v)", tt.give, got, err, tt.want, tt.wantErr)
		}
	}
}

// Two downloads of the same name into one folder, with a file of that name
// on disk already, each get their own free name.
func TestReserveDownloadPicksFreeNames(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "report.pdf"), []byte("mine"), 0o644); err != nil {
		t.Fatalf("os.WriteFile: %v", err)
	}
	m := NewManager(nil)
	var got []string
	for _, key := range []string{"a/report.pdf", "b/report.pdf"} {
		j, err := m.reserveDownload(DownloadRequest{Key: key, Folder: dir}, 1, nil)
		if err != nil {
			t.Fatalf("reserveDownload(%s): %v", key, err)
		}
		got = append(got, j.view().LocalPath)
	}
	want := []string{filepath.Join(dir, "report (1).pdf"), filepath.Join(dir, "report (2).pdf")}
	if !slices.Equal(got, want) {
		t.Errorf("reserveDownload() paths = %v, want %v", got, want)
	}
}

func TestDownloadNameByOS(t *testing.T) {
	tests := []struct {
		goos string
		key  string
		want string
	}{
		{"linux", `a\b.txt`, `a\b.txt`},
		{"linux", `C:evil`, `C:evil`},
		{"linux", `a/..\..\evil.txt`, `..\..\evil.txt`},
		{"linux", "a/CON", "CON"},
		{"linux", "a/trailing.", "trailing."},
		{"linux", "a/nul\x00byte", ""},
		{"darwin", `x\y:z`, `x\y:z`},
		{"windows", "a/report.pdf", "report.pdf"},
		{"windows", "a/.bashrc", ".bashrc"},
		{"windows", "a/CON (1).txt", "CON (1).txt"},
		{"windows", `a/..\..\evil.txt`, ""},
		{"windows", `x\y`, ""},
		{"windows", `C:evil`, ""},
		{"windows", "a/f.txt:stream", ""},
		{"windows", "a/nul\x00byte", ""},
		{"windows", "a/tab\tname", ""},
		{"windows", "a/what?.txt", ""},
		{"windows", `a/q"uote`, ""},
		{"windows", "a/trailing.", ""},
		{"windows", "a/trailing ", ""},
		{"windows", "a/con", ""},
		{"windows", "a/NUL.txt", ""},
		{"windows", "a/nul.tar.gz", ""},
		{"windows", "a/Aux", ""},
		{"windows", "a/PRN.", ""},
		{"windows", "a/COM1", ""},
		{"windows", "a/com9.log", ""},
		{"windows", "a/LPT3.txt", ""},
		{"windows", "a/COM\u00b9", ""},
		{"windows", "a/CONIN$", ""},
		{"windows", "a/CONOUT$.txt", ""},
		{"windows", "a/COM0", "COM0"},
		{"windows", "a/COM10", "COM10"},
		{"windows", "a/CONSOLE.txt", "CONSOLE.txt"},
		{"windows", "a/communist", "communist"},
	}
	for _, tt := range tests {
		got, err := downloadName(tt.goos, tt.key)
		if got != tt.want || (err != nil) != (tt.want == "") {
			t.Errorf("downloadName(%s, %q) = %q, %v, want %q", tt.goos, tt.key, got, err, tt.want)
		}
		if err != nil && rpc.AsError(err).Kind() != rpc.KindInvalidParams {
			t.Errorf("downloadName(%s, %q) error kind = %q, want invalidParams", tt.goos, tt.key, rpc.AsError(err).Kind())
		}
	}
}

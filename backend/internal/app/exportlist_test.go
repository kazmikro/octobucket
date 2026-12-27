package app

import (
	"bytes"
	"context"
	"encoding/csv"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// pagedObjects lists pages one after another; a page token is the index of
// the page. After the last page it fails with err, when set.
type pagedObjects struct {
	source.Objects

	pages [][]source.Object
	err   error
}

func (o pagedObjects) List(_ context.Context, r source.ListRequest) (source.ObjectPage, error) {
	i := 0
	if r.Token != "" {
		i, _ = strconv.Atoi(r.Token)
	}
	if i >= len(o.pages) {
		return source.ObjectPage{}, o.err
	}
	page := source.ObjectPage{Objects: o.pages[i]}
	if i+1 < len(o.pages) || o.err != nil {
		page.NextToken = strconv.Itoa(i + 1)
	}
	return page, nil
}

func TestWriteListCSV(t *testing.T) {
	modified := time.Date(2026, 11, 25, 10, 30, 0, 0, time.FixedZone("CET", 3600))
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	err := writeListCSV(cw, []source.Object{
		{Key: "a/b.txt", Size: 12, LastModified: modified, ETag: `"abc"`, StorageClass: "STANDARD"},
		{Key: "with, comma\nand \"quotes\"", Size: 0},
	})
	if err != nil {
		t.Fatalf("writeListCSV() = %v", err)
	}
	rows, err := csv.NewReader(&buf).ReadAll()
	if err != nil {
		t.Fatalf("read CSV back: %v", err)
	}
	want := [][]string{
		{"a/b.txt", "12", "2026-11-25T09:30:00Z", `"abc"`, "STANDARD"},
		{"with, comma\nand \"quotes\"", "0", "", "", ""},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows = %q, want %q", rows, want)
	}
	for i := range want {
		for j := range want[i] {
			if rows[i][j] != want[i][j] {
				t.Errorf("row %d col %d = %q, want %q", i, j, rows[i][j], want[i][j])
			}
		}
	}
}

func TestCheckExportPath(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name     string
		givePath string
		wantKind string
	}{
		{"new file", filepath.Join(dir, "list.csv"), ""},
		{"relative", "list.csv", rpc.KindInvalidParams},
		{"no folder", filepath.Join(dir, "missing", "list.csv"), rpc.KindNotFound},
		{"a folder", dir, rpc.KindInvalidParams},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := checkExportPath(tt.givePath)
			got := ""
			if err != nil {
				got = rpc.AsError(err).Kind()
			}
			if got != tt.wantKind {
				t.Errorf("checkExportPath(%q) = %v, want kind %q", tt.givePath, err, tt.wantKind)
			}
		})
	}
}

// The listing of every page lands in the file, which replaces one already
// there, and no temporary file stays behind.
func TestExportListWritesAllPages(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "list.csv")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	objs := pagedObjects{pages: [][]source.Object{
		{{Key: "a", Size: 1}, {Key: "b", Size: 2}},
		{{Key: "c", Size: 3}},
	}}
	a := &App{}
	res, err := a.exportList(t.Context(), objs, exportListParams{Path: dst})
	if err != nil {
		t.Fatalf("exportList() = %v", err)
	}
	if res.Objects != 3 || res.Bytes != 6 {
		t.Errorf("exportList() = %+v, want 3 objects, 6 bytes", res)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	want := "key,size,lastModified,etag,storageClass\na,1,,,\nb,2,,,\nc,3,,,\n"
	if string(data) != want {
		t.Errorf("file = %q, want %q", data, want)
	}
	assertOnlyFiles(t, dir, "list.csv")
}

// A listing that fails partway publishes nothing: the file already there
// stays as it was and the temporary file is removed.
func TestExportListFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "list.csv")
	if err := os.WriteFile(dst, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	objs := pagedObjects{
		pages: [][]source.Object{{{Key: "a", Size: 1}}},
		err:   rpc.Errorf(rpc.KindNetwork, "gone"),
	}
	a := &App{}
	_, err := a.exportList(t.Context(), objs, exportListParams{Path: dst})
	if rpc.AsError(err).Kind() != rpc.KindNetwork {
		t.Fatalf("exportList() = %v, want network error", err)
	}
	if data, _ := os.ReadFile(dst); string(data) != "old" {
		t.Errorf("file = %q, want the old one untouched", data)
	}
	assertOnlyFiles(t, dir, "list.csv")

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	objs.err = ctx.Err()
	if _, err := a.exportList(ctx, objs, exportListParams{Path: filepath.Join(dir, "new.csv")}); err == nil {
		t.Fatal("canceled exportList() = nil, want an error")
	}
	assertOnlyFiles(t, dir, "list.csv")
}

func assertOnlyFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	if len(got) != len(want) {
		t.Fatalf("files in %s = %q, want %q", dir, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("files in %s = %q, want %q", dir, got, want)
		}
	}
}

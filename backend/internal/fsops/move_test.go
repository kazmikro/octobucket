package fsops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"testing"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// moveFiles is a storage of files in its root. Its rename replaces an
// existing file only with replaces set, refuses the renames fail tells, and
// calls renamed after each one it did. As a server does, it answers nothing
// once the context has ended.
type moveFiles struct {
	source.Files

	files    map[string]string
	replaces bool
	fail     func(from, to string) bool
	renamed  func(from, to string)
	removed  []string
}

func (f *moveFiles) Stat(ctx context.Context, p string) (source.Entry, error) {
	if err := ctx.Err(); err != nil {
		return source.Entry{}, err
	}
	content, ok := f.files[p]
	if !ok {
		return source.Entry{}, fmt.Errorf("%s: %w", p, source.ErrNotFound)
	}
	return source.Entry{Path: p, Size: int64(len(content))}, nil
}

func (*moveFiles) Mkdir(context.Context, string) error { return nil }

func (f *moveFiles) Rename(ctx context.Context, from, to string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	content, ok := f.files[from]
	switch _, taken := f.files[to]; {
	case !ok:
		return fmt.Errorf("%s: %w", from, source.ErrNotFound)
	case f.fail != nil && f.fail(from, to):
		return fmt.Errorf("rename %s: %w", from, source.ErrPermission)
	case taken && !f.replaces:
		return fmt.Errorf("%s: %w", to, source.ErrExists)
	}
	delete(f.files, from)
	f.files[to] = content
	if f.renamed != nil {
		f.renamed(from, to)
	}
	return nil
}

func (f *moveFiles) Remove(ctx context.Context, p string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, ok := f.files[p]; !ok {
		return fmt.Errorf("%s: %w", p, source.ErrNotFound)
	}
	delete(f.files, p)
	f.removed = append(f.removed, p)
	return nil
}

func (*moveFiles) Close() error { return nil }

// backupOf is the one hidden file of f, "" where it has none.
func backupOf(f *moveFiles) string {
	for name := range f.files {
		if strings.HasPrefix(name, ".") {
			return name
		}
	}
	return ""
}

// A move onto a file never removes that file before the moved one has its
// name: when the move fails, the file is still there, or the error names
// the file that holds its content.
func TestMoveKeepsReplacedFile(t *testing.T) {
	moved := map[string]string{"dst": "moved"}
	kept := map[string]string{"src": "moved", "dst": "old"}
	tests := []struct {
		name     string
		replaces bool
		fail     func(from, to string) bool
		// cancelAside cancels the move while the file stands aside.
		cancelAside bool
		want        map[string]string
		// wantAside: the content of dst is left in a backup instead.
		wantAside bool
		wantKind  string
	}{
		{name: "a rename that replaces", replaces: true, want: moved},
		{name: "a rename that refuses an existing file", want: moved},
		{name: "canceled while the file stands aside", cancelAside: true, want: moved},
		{name: "the moved file cannot take the name",
			fail: func(from, _ string) bool { return from == "src" },
			want: kept, wantKind: rpc.KindAccessDenied},
		{name: "the file cannot stand aside",
			fail: func(from, _ string) bool { return from == "dst" },
			want: kept, wantKind: rpc.KindAccessDenied},
		{name: "the file cannot be put back",
			fail:      func(_, to string) bool { return to == "dst" },
			wantAside: true, wantKind: rpc.KindInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f := &moveFiles{files: map[string]string{"src": "moved", "dst": "old"}, replaces: tt.replaces, fail: tt.fail}
			if tt.cancelAside {
				f.renamed = func(from, _ string) {
					if from == "dst" {
						cancel()
					}
				}
			}
			objs := NewObjects(func(context.Context) (source.Files, error) { return f, nil })
			_, err := objs.(source.Mover).Move(ctx, "src", "dst", false)
			if gotKind := kindOf(err); gotKind != tt.wantKind {
				t.Fatalf("Move(src, dst) = %v, want an error of kind %q", err, tt.wantKind)
			}
			if !tt.wantAside {
				if !maps.Equal(f.files, tt.want) {
					t.Errorf("files after Move(src, dst) = %v, want %v", f.files, tt.want)
				}
				return
			}
			backup := backupOf(f)
			if f.files[backup] != "old" || f.files["src"] != "moved" || len(f.files) != 2 {
				t.Errorf("files after Move(src, dst) = %v, want src and a backup of dst", f.files)
			}
			if !strings.Contains(err.Error(), backup) {
				t.Errorf("Move(src, dst) = %v, want it to name %s", err, backup)
			}
		})
	}
}

func kindOf(err error) string {
	if err == nil {
		return ""
	}
	return rpc.AsError(err).Kind()
}

// displacingFiles cancels the upload and then fails to put back the file
// it was replacing.
type displacingFiles struct {
	source.Files

	cancel context.CancelFunc
}

func (*displacingFiles) Mkdir(context.Context, string) error { return nil }

func (f *displacingFiles) Write(context.Context, string, io.Reader) error {
	f.cancel()
	return &source.DisplacedError{Name: "f", Backup: ".f.1.octobak", Found: true, Cause: context.Canceled}
}

func (*displacingFiles) Close() error { return nil }

// Who cancels an upload is still told that the file it was replacing is
// left under another name.
func TestUploadCanceledTellsDisplacedFile(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	objs := NewObjects(func(context.Context) (source.Files, error) {
		return &displacingFiles{cancel: cancel}, nil
	})
	_, err := objs.Upload(ctx, "d/f", strings.NewReader("new"), 3, nil, source.WriteOptions{})
	if err == nil || errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), ".f.1.octobak") {
		t.Errorf("Upload(d/f) = %v, want an error that names the backup and is not the cancellation", err)
	}
}

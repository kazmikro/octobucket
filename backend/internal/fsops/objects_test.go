package fsops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// treeFiles has the folder "d" with the files "d/a" and "d/locked"; the
// latter cannot be removed.
type treeFiles struct {
	source.Files

	removed []string
}

func (f *treeFiles) List(_ context.Context, dir string) ([]source.Entry, error) {
	if dir != "d" {
		return nil, fmt.Errorf("list %s: %w", dir, source.ErrNotFound)
	}
	return []source.Entry{{Path: "d/a", Size: 1}, {Path: "d/locked", Size: 2}}, nil
}

func (f *treeFiles) Remove(_ context.Context, p string) error {
	switch p {
	case "d/locked":
		return fmt.Errorf("remove %s: %w", p, source.ErrPermission)
	case "d/a":
		f.removed = append(f.removed, p)
		return nil
	}
	return fmt.Errorf("remove %s: %w", p, source.ErrNotFound)
}

func (*treeFiles) Stat(_ context.Context, p string) (source.Entry, error) {
	if p == "d" {
		return source.Entry{Path: p, IsDir: true}, nil
	}
	return source.Entry{}, source.ErrNotFound
}

func (*treeFiles) Close() error { return nil }

func copyView(f source.Files, openErr error) CopyView {
	return NewObjects(func(context.Context) (source.Files, error) {
		if openErr != nil {
			return nil, openErr
		}
		return f, nil
	}).(CopyView)
}

func TestListTree(t *testing.T) {
	notFound := fmt.Errorf("open: %w", source.ErrNotFound)
	tests := []struct {
		name        string
		givePrefix  string
		giveOpenErr error
		want        []string
		wantErr     string
	}{
		{name: "a folder", givePrefix: "d/", want: []string{"d/", "d/a", "d/locked"}},
		{name: "a folder that does not exist holds nothing", givePrefix: "missing/"},
		{name: "a connection that does not open", givePrefix: "missing/", giveOpenErr: notFound,
			wantErr: "notFound: open: not found"},
		{name: "outside the root", givePrefix: "../", wantErr: "invalidParams: path is outside the connection's root"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			pages := 0
			var got []string
			err := copyView(&treeFiles{}, tt.giveOpenErr).ListTree(t.Context(), tt.givePrefix,
				func(p []source.Object) error {
					pages++
					for _, o := range p {
						got = append(got, o.Key)
					}
					return nil
				})
			if gotErr := errorOf(err); gotErr != tt.wantErr {
				t.Fatalf("ListTree(%q) error = %q, want %q", tt.givePrefix, gotErr, tt.wantErr)
			}
			if err == nil && pages != 1 {
				t.Errorf("ListTree(%q) called page %d times, want once", tt.givePrefix, pages)
			}
			if diff := cmp.Diff(tt.want, got); diff != "" {
				t.Errorf("ListTree(%q) mismatch (-want +got):\n%s", tt.givePrefix, diff)
			}
		})
	}
}

// Deleting a batch retains a per-file error while independent entries finish.
func TestDeleteFiles(t *testing.T) {
	f := &treeFiles{}
	objs := NewObjects(func(context.Context) (source.Files, error) { return f, nil })
	res, err := objs.Delete(t.Context(), []string{"d/a", "d/locked", "d/gone"}, nil, nil)
	if err != nil || res.Deleted != 2 || len(res.Errors) != 1 || res.Errors[0].Key != "d/locked" || res.Errors[0].Kind != rpc.KindAccessDenied || !slices.Equal(f.removed, []string{"d/a"}) {
		t.Fatalf("Delete() = %+v, %v; removed=%v", res, err, f.removed)
	}
}

// deniedFiles refuses to remove any file; cancelAfter, when set, cancels the
// context once that many files were asked for.
type deniedFiles struct {
	source.Files

	cancel      context.CancelFunc
	cancelAfter int
	asked       int
}

func (f *deniedFiles) Remove(_ context.Context, p string) error {
	f.asked++
	if f.cancel != nil && f.asked == f.cancelAfter {
		f.cancel()
		return nil
	}
	return fmt.Errorf("remove %s: %w", p, source.ErrPermission)
}

func (*deniedFiles) Close() error { return nil }

func manyKeys(n int) []string {
	keys := make([]string, 0, n)
	for i := range n {
		keys = append(keys, fmt.Sprintf("f%03d", i))
	}
	return keys
}

// Every failure is counted, while only the first ones are listed.
func TestDeleteFilesCountsEveryFailure(t *testing.T) {
	f := &deniedFiles{}
	objs := NewObjects(func(context.Context) (source.Files, error) { return f, nil })
	res, err := objs.Delete(t.Context(), manyKeys(150), nil, nil)
	if err != nil {
		t.Fatalf("Delete() error = %v", err)
	}
	if res.Failed != 150 || len(res.Errors) != source.MaxDeleteErrors || !res.ErrorsTruncated ||
		res.Deleted != 0 {
		t.Errorf("Delete() = {deleted %d, failed %d, %d errors, truncated %v}, "+
			"want {0, 150, %d, true}", res.Deleted, res.Failed, len(res.Errors),
			res.ErrorsTruncated, source.MaxDeleteErrors)
	}
}

// A delete stopped midway returns what it did before together with the error.
func TestDeleteFilesStoppedKeepsWhatWasDone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &deniedFiles{cancel: cancel, cancelAfter: 3}
	objs := NewObjects(func(context.Context) (source.Files, error) { return f, nil })
	res, err := objs.Delete(ctx, manyKeys(10), nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Delete() error = %v, want %v", err, context.Canceled)
	}
	if res.Deleted != 1 || res.Failed != 2 || len(res.Errors) != 2 {
		t.Errorf("Delete() = {deleted %d, failed %d, %d errors}, want {1, 2, 2}",
			res.Deleted, res.Failed, len(res.Errors))
	}
}

// canceledFiles has the file "d/f"; the upload is canceled as Write starts,
// before it has written anything.
type canceledFiles struct {
	source.Files

	cancel  context.CancelFunc
	removed []string
}

func (*canceledFiles) Mkdir(context.Context, string) error { return nil }

func (f *canceledFiles) Write(ctx context.Context, _ string, _ io.Reader) error {
	f.cancel()
	return ctx.Err()
}

func (f *canceledFiles) Remove(_ context.Context, p string) error {
	f.removed = append(f.removed, p)
	return nil
}

func (*canceledFiles) Close() error { return nil }

// A canceled upload leaves the file at its key to Write: what was there
// before is not removed.
func TestUploadCanceledKeepsFile(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := &canceledFiles{cancel: cancel}
	objs := NewObjects(func(context.Context) (source.Files, error) { return f, nil })
	_, err := objs.Upload(ctx, "d/f", strings.NewReader("new"), 3, nil, source.WriteOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Upload(d/f) = %v, want %v", err, context.Canceled)
	}
	if len(f.removed) != 0 {
		t.Errorf("canceled Upload(d/f) removed %q, want nothing", f.removed)
	}
}

func errorOf(err error) string {
	if err == nil {
		return ""
	}
	e := rpc.AsError(err)
	return e.Kind() + ": " + e.Message
}

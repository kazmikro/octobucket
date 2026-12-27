package app

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
	"octobucket/backend/internal/storage"
)

type exportListParams struct {
	bucketRef

	Prefix string `json:"prefix"`
	// Path is the file to write, absolute; one already there is replaced
	// (the save dialog of the client has asked).
	Path string `json:"path"`
	OpID string `json:"opId,omitempty"`
}

type exportListResult struct {
	Objects int   `json:"objects"`
	Bytes   int64 `json:"bytes"`
}

func (p exportListParams) Validate() error {
	return firstErr(required("connectionId", p.ConnID), required("path", p.Path))
}

var _ rpc.Validator = (*exportListParams)(nil)

var listCSVHeader = []string{"key", "size", "lastModified", "etag", "storageClass"}

// exportList writes every object under the prefix to a CSV file. The file
// appears only whole: it is written next to its place under a temporary name
// and renamed at the end, and a listing that fails or is canceled leaves
// nothing behind.
func (a *App) exportList(
	ctx context.Context, objs source.Objects, p exportListParams,
) (exportListResult, error) {
	dst, err := checkExportPath(p.Path)
	if err != nil {
		return exportListResult{}, err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".*.octopart")
	if err != nil {
		return exportListResult{}, localWriteError("create file in "+filepath.Dir(dst), err)
	}
	published := false
	defer func() {
		if !published {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()

	res, err := writeListing(ctx, tmp, objs, p.Prefix, a.progressNotifier(p.OpID))
	if err != nil {
		return exportListResult{}, err
	}
	if err := tmp.Sync(); err != nil {
		return exportListResult{}, localWriteError("write "+dst, err)
	}
	if err := tmp.Close(); err != nil {
		return exportListResult{}, localWriteError("write "+dst, err)
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return exportListResult{}, localWriteError("write "+dst, err)
	}
	published = true
	return res, nil
}

// writeListing lists the objects under prefix into w as CSV, page by page.
func writeListing(
	ctx context.Context, w io.Writer, objs source.Objects, prefix string, progress func(done, total int),
) (exportListResult, error) {
	var res exportListResult
	bw := bufio.NewWriter(w)
	cw := csv.NewWriter(bw)
	if err := cw.Write(listCSVHeader); err != nil {
		return res, localWriteError("write", err)
	}
	err := storage.ListAll(ctx, objs, prefix, func(page []source.Object) error {
		if err := writeListCSV(cw, page); err != nil {
			return localWriteError("write", err)
		}
		for _, o := range page {
			res.Objects++
			res.Bytes += o.Size
		}
		if progress != nil {
			progress(res.Objects, -1)
		}
		return nil
	})
	if err != nil {
		return exportListResult{}, err
	}
	if err := bw.Flush(); err != nil {
		return exportListResult{}, localWriteError("write", err)
	}
	return res, nil
}

// writeListCSV writes one row per object; what the storage does not tell
// (no ETag or storage class on a path storage, no time) stays empty.
func writeListCSV(cw *csv.Writer, objs []source.Object) error {
	for _, o := range objs {
		modified := ""
		if !o.LastModified.IsZero() {
			modified = o.LastModified.UTC().Format(time.RFC3339)
		}
		row := []string{o.Key, strconv.FormatInt(o.Size, 10), modified, o.ETag, o.StorageClass}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// checkExportPath returns the cleaned path of the file to write: absolute,
// in a folder that exists, and not a folder itself.
func checkExportPath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", rpc.InvalidParamsf("path must be absolute")
	}
	p = filepath.Clean(p)
	if st, err := os.Stat(filepath.Dir(p)); err != nil || !st.IsDir() {
		return "", rpc.Errorf(rpc.KindNotFound, "folder %s does not exist", filepath.Dir(p))
	}
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return "", rpc.InvalidParamsf("%s is a folder", p)
	}
	return p, nil
}

func localWriteError(what string, err error) error {
	if errors.Is(err, fs.ErrPermission) {
		return rpc.Errorf(rpc.KindAccessDenied, "%s: %v", what, err)
	}
	return rpc.Errorf(rpc.KindInternal, "%s: %v", what, err)
}

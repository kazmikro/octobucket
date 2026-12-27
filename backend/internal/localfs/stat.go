// Package localfs inspects local folders for the UI (sync job sources).
package localfs

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Stat is a folder summary. Truncated means the walk stopped at a limit, so
// the numbers are lower bounds. Filtered means only the files a filter
// selected are counted.
type Stat struct {
	Exists    bool  `json:"exists"`
	IsDir     bool  `json:"isDir"`
	Files     int64 `json:"files"`
	Bytes     int64 `json:"bytes"`
	Truncated bool  `json:"truncated"`
	Filtered  bool  `json:"filtered,omitempty"`
}

// Match selects a file by its path relative to the folder ("/"-separated).
type Match func(path string, size int64, modTime time.Time) bool

// Limits bound the work of one Summarize call.
type Limits struct {
	MaxEntries int
	MaxTime    time.Duration
}

// DefaultLimits returns limits that keep the dialog responsive on huge folders.
func DefaultLimits() Limits { return Limits{MaxEntries: 200_000, MaxTime: 2 * time.Second} }

var errStop = errors.New("stop")

// Summarize counts regular files and their size under path (symlinks are not
// followed, like rclone's default). A nil match counts every file.
func Summarize(ctx context.Context, path string, lim Limits, match Match) (Stat, error) {
	st := Stat{Filtered: match != nil}
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	st.Exists = true
	st.IsDir = info.IsDir()
	if !st.IsDir {
		if match == nil || match(info.Name(), info.Size(), info.ModTime()) {
			st.Files, st.Bytes = 1, info.Size()
		}
		return st, nil
	}
	deadline := time.Now().Add(lim.MaxTime)
	var entries int
	err = filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable subfolders are skipped
		}
		entries++
		if entries > lim.MaxEntries || time.Now().After(deadline) || ctx.Err() != nil {
			st.Truncated = true
			return errStop
		}
		if !d.Type().IsRegular() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		if match != nil {
			rel, err := filepath.Rel(path, p)
			if err != nil || !match(filepath.ToSlash(rel), fi.Size(), fi.ModTime()) {
				return nil
			}
		}
		st.Files++
		st.Bytes += fi.Size()
		return nil
	})
	if err != nil && !errors.Is(err, errStop) {
		return st, err
	}
	if ctx.Err() != nil {
		return st, ctx.Err()
	}
	return st, nil
}

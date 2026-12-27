package rclone

import (
	"maps"
	"slices"
	"strings"
)

// Why rclone left an entry of the source out without an error
// (Skipped.Reason); the codes are those of an upload.
const (
	// SkipSymlink is a symbolic link: the runs do not follow links, which
	// could lead out of the folder the user chose.
	SkipSymlink = "symlink"
	// SkipSpecial is a socket, pipe, device or other entry that is not a
	// regular file.
	SkipSpecial = "special"
)

func SkipReasons() []string { return []string{SkipSymlink, SkipSpecial} }

// rclone tells what it leaves out in a notice about the entry, in a dry run
// as in a real one.
const (
	symlinkMsg = "Can't follow symlink"
	specialMsg = "Can't transfer non file/directory"
)

type Skipped struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// SkipReport is what a run left out: Paths capped at MaxErrors, Counts (by
// reason) of them all.
type SkipReport struct {
	Paths     []Skipped      `json:"paths"`
	Counts    map[string]int `json:"counts"`
	Truncated bool           `json:"truncated,omitempty"`
	// rclone tells about an entry again in every retry of the run.
	seen map[string]struct{}
}

// Clone is a copy as clients get it: with an empty list and empty counts in
// place of none.
func (r SkipReport) Clone() SkipReport {
	c := SkipReport{Paths: slices.Clone(r.Paths), Counts: maps.Clone(r.Counts), Truncated: r.Truncated}
	if c.Paths == nil {
		c.Paths = []Skipped{}
	}
	if c.Counts == nil {
		c.Counts = map[string]int{}
	}
	return c
}

func (r *SkipReport) note(l logLine) {
	if l.Level != "notice" || l.Object == "" {
		return
	}
	var reason string
	switch {
	case strings.HasPrefix(l.Msg, symlinkMsg):
		reason = SkipSymlink
	case strings.HasPrefix(l.Msg, specialMsg):
		reason = SkipSpecial
	default:
		return
	}
	if _, again := r.seen[l.Object]; again {
		return
	}
	if r.seen == nil {
		r.seen = make(map[string]struct{})
		r.Counts = make(map[string]int, len(SkipReasons()))
	}
	r.seen[l.Object] = struct{}{}
	r.Counts[reason]++
	if len(r.Paths) == MaxErrors {
		r.Truncated = true
		return
	}
	r.Paths = append(r.Paths, Skipped{Path: l.Object, Reason: reason})
}

package rclone

import (
	"os"
	"strconv"
	"strings"

	"octobucket/backend/internal/rpc"
)

type Options struct {
	Transfers   int     `json:"transfers"`   // parallel file transfers
	BwLimitMBps float64 `json:"bwLimitMBps"` // 0 = unlimited
	Retries     int     `json:"retries"`     // whole-run retries
	Checksum    bool    `json:"checksum"`    // compare by checksum instead of mod-time
	// MaxDelete is the number of deletions above which a sync needs a
	// confirmation (0 = no threshold). Not an rclone flag: Spec.MaxDelete caps a run.
	MaxDelete int `json:"maxDelete"`
}

type Mode string

const (
	ModeSync Mode = "sync"
	ModeCopy Mode = "copy"
	ModeMove Mode = "move"
)

type Spec struct {
	Mode Mode
	Src  string // "SRC:bucket/prefix" or a local path
	Dst  string
	// Env holds RCLONE_* variables with credentials (never logged).
	Env []string
	// Flags are global extra flags (e.g. --ca-cert FILE); they apply to both remotes.
	Flags   []string
	Options Options
	Filters Filters
	// SrcIsLocal enables --delete-empty-src-dirs for move.
	SrcIsLocal bool
	// MaxDelete caps the deletions of a real sync run (--max-delete; nil =
	// no cap). rclone stops deleting at the cap and fails the run; the
	// deletions up to the cap are done. Not used for dry runs.
	MaxDelete *int
	// Written is called with each file a real run has written, by its path
	// under Dst (nil = not wanted).
	Written            func(path string)
	forceMoveTransfers bool
}

type runKind int

const (
	realRun runKind = iota + 1
	dryRun
)

func (s Spec) args(kind runKind) ([]string, error) {
	switch s.Mode {
	case ModeSync, ModeCopy, ModeMove:
	default:
		return nil, rpc.InvalidParamsf("unknown mode %q", s.Mode)
	}
	logLevel := "INFO"
	retries := max(1, s.Options.Retries+1)
	if kind == dryRun {
		logLevel = "DEBUG"
		// A high-level retry repeats comparison records from the failed pass.
		retries = 1
	}
	a := []string{string(s.Mode), s.Src, s.Dst,
		"--config", "",
		"--use-json-log", "--log-level", logLevel,
		"--low-level-retries", "3",
	}
	a = append(a, s.Flags...)
	if s.Options.Transfers > 0 {
		a = append(a, "--transfers", strconv.Itoa(s.Options.Transfers))
	}
	a = append(a, "--retries", strconv.Itoa(retries))
	if s.Options.BwLimitMBps > 0 {
		a = append(a, "--bwlimit", strconv.FormatFloat(s.Options.BwLimitMBps, 'f', -1, 64)+"M")
	}
	if s.Options.Checksum {
		a = append(a, "--checksum")
	}
	a = append(a, s.Filters.args(s.Mode)...)
	if s.Mode == ModeSync && s.MaxDelete != nil && kind == realRun {
		a = append(a, "--max-delete", strconv.Itoa(*s.MaxDelete))
	}
	if s.Mode == ModeMove {
		// A whole-directory rename produces no per-file comparison records.
		// Use the same file-by-file behavior in both runs.
		a = append(a, "--disable", "DirMove")
		if s.forceMoveTransfers {
			a = append(a, "--ignore-times")
		}
		if s.SrcIsLocal {
			a = append(a, "--delete-empty-src-dirs")
		}
	}
	if kind == dryRun {
		a = append(a, "--dry-run", "--combined", "-")
	} else {
		a = append(a, "--stats", "1s", "--stats-log-level", "NOTICE")
	}
	return a, nil
}

// Args returns the command line of a real run (for tests: it must never
// contain secrets).
func (s Spec) Args() ([]string, error) { return s.args(realRun) }

// environment returns the parent environment without RCLONE_* variables
// (a user's rclone settings must not leak into our runs) plus spec.Env.
func (s Spec) environment() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "RCLONE_") {
			env = append(env, kv)
		}
	}
	return append(env, s.Env...)
}

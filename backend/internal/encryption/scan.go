package encryption

import (
	"context"
	"errors"
	"maps"
	"math/rand/v2"
	"sync"
	"time"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/task"
)

const (
	// KindFull examines every object under the prefix.
	KindFull = "full"
	// KindSample lists the prefix and examines a random selection of it.
	KindSample = "sample"
)

// States of a scan.
const (
	StateRunning  = "running"
	StateDone     = "done"
	StateFailed   = "failed"
	StateCanceled = "canceled"
)

// DefaultSampleSize is how many objects a sample examines unless told otherwise.
const DefaultSampleSize = 500

const (
	// scanParallel is how many HEAD requests a scan runs at once.
	scanParallel = 16
	// scanBatch is how many objects are examined between progress reports.
	scanBatch = 100
)

// Scan is the progress and outcome of examining a prefix
// (the "encryption.scan" notification).
type Scan struct {
	ID     string `json:"id"`
	ConnID string `json:"connectionId"`
	Bucket string `json:"bucket"`
	Prefix string `json:"prefix"`
	Kind   string `json:"kind"`
	State  string `json:"state"`
	// Listed counts the objects the listing has shown so far.
	Listed int `json:"listed"`
	// Selected counts the objects to examine (a sample: its size; else Listed).
	Selected int `json:"selected"`
	// Checked counts the objects with an answer; Cached of them came without a
	// request.
	Checked int `json:"checked"`
	Cached  int `json:"cached"`
	// Failed counts the objects that could not be examined.
	Failed   int `json:"failed"`
	Requests int `json:"requests"`
	// Counts are the answers by encryption mode.
	Counts  map[string]int `json:"counts"`
	Message string         `json:"message,omitempty"`
}

// Request is what Start scans and how.
type Request struct {
	ConnID     string
	Bucket     string
	Prefix     string
	Kind       string
	SampleSize int
}

// ListFunc lists every object under a prefix, page by page, in key order.
type ListFunc func(
	ctx context.Context, connID, bucket, prefix string, page func([]Object) error,
) error

// Scanner runs scans in the background, one at a time.
type Scanner struct {
	checker *Checker
	list    ListFunc
	notify  func(method string, params any)
	runner  *task.Runner

	mu    sync.Mutex
	scans map[string]*Scan
}

func NewScanner(ch *Checker, list ListFunc, notify func(string, any)) *Scanner {
	return &Scanner{
		checker: ch, list: list, notify: notify,
		runner: task.NewRunner(1), scans: make(map[string]*Scan),
	}
}

// Start begins a scan of a prefix; a prefix has one scan at a time.
func (s *Scanner) Start(r Request) (Scan, error) {
	switch r.Kind {
	case KindFull:
	case KindSample:
		if r.SampleSize <= 0 {
			r.SampleSize = DefaultSampleSize
		}
	default:
		return Scan{}, rpc.InvalidParamsf("kind must be %s or %s", KindFull, KindSample)
	}
	id := r.ConnID + "/" + r.Bucket + "/" + r.Prefix
	h, err := s.runner.Reserve(id)
	switch {
	case errors.Is(err, task.ErrBusy):
		return Scan{}, rpc.Errorf(rpc.KindConflict, "this prefix is already being checked")
	case err != nil:
		return Scan{}, rpc.Errorf(rpc.KindConflict, "the backend is shutting down")
	}
	sc := &Scan{
		ID: id, ConnID: r.ConnID, Bucket: r.Bucket, Prefix: r.Prefix, Kind: r.Kind,
		State: StateRunning, Counts: make(map[string]int),
	}
	s.mu.Lock()
	s.scans[id] = sc
	s.mu.Unlock()
	first := s.emit(id)
	h.Start(func(ctx context.Context) error {
		if r.Kind == KindSample {
			return s.sample(ctx, sc, r.SampleSize)
		}
		return s.full(ctx, sc)
	}, func(err error) {
		s.update(id, func(sc *Scan) {
			switch {
			case err == nil:
				sc.State = StateDone
			case errors.Is(err, context.Canceled):
				sc.State = StateCanceled
			default:
				sc.State, sc.Message = StateFailed, rpc.AsError(err).Message
			}
		})
		s.emit(id)
	})
	return first, nil
}

// Cancel stops a running scan. What it has found so far stays remembered,
// so starting it again continues where it stopped.
func (s *Scanner) Cancel(id string) error {
	// The runner keeps the id active a moment after the scan has ended: what
	// List shows decides, so a scan seen as ended is not "canceled" again.
	s.mu.Lock()
	sc, ok := s.scans[id]
	running := ok && sc.State == StateRunning
	s.mu.Unlock()
	if !running || !s.runner.Cancel(id) {
		return rpc.Errorf(rpc.KindConflict, "no check is running for this prefix")
	}
	return nil
}

// List returns the running scans and the last outcome of finished ones.
func (s *Scanner) List() []Scan {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Scan, 0, len(s.scans))
	for _, sc := range s.scans {
		out = append(out, snapshot(sc))
	}
	return out
}

func (s *Scanner) Shutdown() { s.runner.Shutdown() }

func (s *Scanner) full(ctx context.Context, sc *Scan) error {
	var after string
	err := s.list(ctx, sc.ConnID, sc.Bucket, sc.Prefix, func(page []Object) error {
		if len(page) == 0 {
			return nil
		}
		s.update(sc.ID, func(sc *Scan) {
			sc.Listed += len(page)
			sc.Selected = sc.Listed
		})
		if err := s.examine(ctx, sc, page); err != nil {
			return err
		}
		keep := make(map[string]bool, len(page))
		for _, o := range page {
			keep[o.Key] = true
		}
		last := page[len(page)-1].Key
		err := s.checker.catalog.Prune(ctx, sc.ConnID, sc.Bucket, sc.Prefix, after, last, keep)
		after = last
		return err
	})
	if err != nil {
		return err
	}
	// Whatever was remembered beyond the last listed key is gone as well.
	return s.checker.catalog.Prune(ctx, sc.ConnID, sc.Bucket, sc.Prefix, after, "", nil)
}

func (s *Scanner) sample(ctx context.Context, sc *Scan, size int) error {
	// Reservoir sampling: every listed object has the same chance.
	chosen := make([]Object, 0, size)
	var seen int
	last := time.Now()
	err := s.list(ctx, sc.ConnID, sc.Bucket, sc.Prefix, func(page []Object) error {
		for _, o := range page {
			seen++
			if len(chosen) < size {
				chosen = append(chosen, o)
			} else if i := rand.IntN(seen); i < size {
				chosen[i] = o
			}
		}
		s.update(sc.ID, func(sc *Scan) {
			sc.Listed = seen
			sc.Selected = len(chosen)
		})
		if time.Since(last) > 250*time.Millisecond {
			last = time.Now()
			s.emit(sc.ID)
		}
		return nil
	})
	if err != nil {
		return err
	}
	return s.examine(ctx, sc, chosen)
}

// examine checks objs in batches, reporting progress after each.
func (s *Scanner) examine(ctx context.Context, sc *Scan, objs []Object) error {
	for len(objs) > 0 {
		n := min(len(objs), scanBatch)
		res, requests, err := s.checker.Check(ctx, sc.ConnID, sc.Bucket, objs[:n], false, scanParallel)
		if err != nil {
			return err
		}
		s.update(sc.ID, func(sc *Scan) {
			sc.Requests += requests
			for _, r := range res {
				if r.Encryption == nil {
					sc.Failed++
					continue
				}
				sc.Checked++
				sc.Counts[r.Encryption.Mode]++
				if r.Cached {
					sc.Cached++
				}
			}
		})
		s.emit(sc.ID)
		objs = objs[n:]
	}
	return nil
}

func (s *Scanner) update(id string, fn func(sc *Scan)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sc := s.scans[id]; sc != nil {
		fn(sc)
	}
}

func (s *Scanner) emit(id string) Scan {
	s.mu.Lock()
	out := snapshot(s.scans[id])
	s.mu.Unlock()
	if s.notify != nil {
		s.notify("encryption.scan", out)
	}
	return out
}

func snapshot(sc *Scan) Scan {
	out := *sc
	out.Counts = maps.Clone(sc.Counts)
	return out
}

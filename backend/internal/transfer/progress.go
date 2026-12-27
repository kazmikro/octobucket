package transfer

import (
	"context"
	"io"
	"sync"
	"time"
)

// intervalCounter counts distinct byte ranges, so re-reads (payload signing,
// retries) don't inflate progress.
type intervalCounter struct {
	mu  sync.Mutex
	ivs [][2]int64 // sorted, non-overlapping [start, end)
}

func (c *intervalCounter) add(off, n int64) {
	if n <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	s, e := off, off+n
	out := c.ivs[:0:0]
	var inserted bool
	for _, iv := range c.ivs {
		switch {
		case iv[1] < s:
			out = append(out, iv)
		case iv[0] > e:
			if !inserted {
				out = append(out, [2]int64{s, e})
				inserted = true
			}
			out = append(out, iv)
		default: // overlap or adjacent: merge
			s, e = min(s, iv[0]), max(e, iv[1])
		}
	}
	if !inserted {
		out = append(out, [2]int64{s, e})
	}
	c.ivs = out
}

// complete requires every byte in the expected range, including for ranged downloads.
func (c *intervalCounter) complete(size int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return size == 0 && len(c.ivs) == 0 || len(c.ivs) == 1 && c.ivs[0] == [2]int64{0, size}
}

func (c *intervalCounter) total() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	var t int64
	for _, iv := range c.ivs {
		t += iv[1] - iv[0]
	}
	return t
}

type countingWriterAt struct {
	ctx context.Context
	w   io.WriterAt
	c   *intervalCounter
	lim *limiter
}

func (w *countingWriterAt) WriteAt(p []byte, off int64) (int, error) {
	n, err := w.w.WriteAt(p, off)
	w.c.add(off, int64(n))
	if werr := w.lim.wait(w.ctx, n); werr != nil {
		return n, werr
	}
	return n, err
}

// limiter paces a transfer to rate bytes/second (nil or rate<=0: unlimited).
type limiter struct {
	rate  int64
	mu    sync.Mutex
	start time.Time
	n     int64
}

func (l *limiter) wait(ctx context.Context, n int) error {
	if l == nil || l.rate <= 0 || n <= 0 {
		return nil
	}
	l.mu.Lock()
	if l.start.IsZero() {
		l.start = time.Now()
	}
	l.n += int64(n)
	due := l.start.Add(time.Duration(float64(l.n) / float64(l.rate) * float64(time.Second)))
	l.mu.Unlock()
	d := time.Until(due)
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

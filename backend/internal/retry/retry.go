// Package retry tries a call of a storage again where the storage asks for
// it: after the time of its Retry-After, or after a back-off that grows
// exponentially with jitter. A wait the storage asked for is reported to
// whoever runs the context (source.ReportWait). It knows no kind: the kind
// says which of its errors are worth another try.
package retry

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"strconv"
	"strings"
	"time"

	"octobucket/backend/internal/source"
)

// Policy bounds the tries of one call; zero fields take the defaults.
type Policy struct {
	// Attempts counts the tries, the first included (default 5).
	Attempts int
	// Base is the first back-off (default half a second).
	Base time.Duration
	// Max is the longest wait, of a back-off or a Retry-After (default a
	// minute): a storage asking for longer gets an error instead.
	Max time.Duration
}

const (
	defaultAttempts = 5
	defaultBase     = 500 * time.Millisecond
	defaultMax      = time.Minute
)

// Error is an error worth another try; After is how long the storage asked
// to wait, zero for a back-off of our own.
type Error struct {
	Err   error
	After time.Duration
}

func (e *Error) Error() string { return e.Err.Error() }

func (e *Error) Unwrap() error { return e.Err }

// Later is err to try again after d, the storage's Retry-After.
func Later(err error, d time.Duration) error { return &Error{Err: err, After: d} }

// Again is err to try again after a back-off.
func Again(err error) error { return &Error{Err: err} }

// After is the wait a response of status 429 or 503 asks for: its
// Retry-After header, false for another status or a header that does not
// parse.
func After(resp *http.Response, now time.Time) (time.Duration, bool) {
	if resp.StatusCode != http.StatusTooManyRequests && resp.StatusCode != http.StatusServiceUnavailable {
		return 0, false
	}
	return ParseAfter(resp.Header.Get("Retry-After"), now)
}

// ParseAfter reads a Retry-After value: seconds, or an HTTP date taken
// relative to now (a date past is no wait).
func ParseAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if s, err := strconv.Atoi(v); err == nil {
		if s < 0 {
			return 0, false
		}
		return time.Duration(s) * time.Second, true
	}
	at, err := http.ParseTime(v)
	if err != nil {
		return 0, false
	}
	return max(0, at.Sub(now)), true
}

// Do calls op until it returns nil or an error that is no *Error, the
// tries run out (the last error, unwrapped, is returned) or ctx ends. A
// storage asking for a wait longer than Max ends it too.
func Do(ctx context.Context, p Policy, op func(ctx context.Context) error) error {
	p = p.withDefaults()
	for attempt := 1; ; attempt++ {
		err := op(ctx)
		var re *Error
		if !errors.As(err, &re) {
			return err
		}
		if attempt >= p.Attempts || re.After > p.Max {
			return re.Err
		}
		if err := wait(ctx, p, attempt, re.After); err != nil {
			return err
		}
	}
}

func (p Policy) withDefaults() Policy {
	if p.Attempts <= 0 {
		p.Attempts = defaultAttempts
	}
	if p.Base <= 0 {
		p.Base = defaultBase
	}
	if p.Max <= 0 {
		p.Max = defaultMax
	}
	return p
}

// wait waits what the storage asked for, reported, or a back-off: Base
// doubled for every try before, at most Max, with jitter in its upper half.
func wait(ctx context.Context, p Policy, attempt int, asked time.Duration) error {
	d := asked
	if d == 0 {
		d = min(p.Max, p.Base<<min(attempt-1, 30))
		d = d/2 + rand.N(d/2+1)
	} else {
		source.ReportWait(ctx, time.Now().Add(d))
		defer source.ReportWait(ctx, time.Time{})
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

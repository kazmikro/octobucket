package retry

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"octobucket/backend/internal/source"
)

func TestParseAfter(t *testing.T) {
	now := time.Date(2026, 11, 22, 14, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		give   string
		want   time.Duration
		wantOK bool
	}{
		{name: "seconds", give: "120", want: 2 * time.Minute, wantOK: true},
		{name: "zero", give: " 0 ", want: 0, wantOK: true},
		{name: "date", give: "Sun, 22 Nov 2026 14:00:30 GMT", want: 30 * time.Second, wantOK: true},
		{name: "date past", give: "Sun, 22 Nov 2026 13:00:00 GMT", want: 0, wantOK: true},
		{name: "empty", give: ""},
		{name: "negative", give: "-1"},
		{name: "garbage", give: "soon"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := ParseAfter(tt.give, now)
			if got != tt.want || ok != tt.wantOK {
				t.Errorf("ParseAfter(%q) = %v, %v; want %v, %v", tt.give, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestAfterReadsOnlyLimits(t *testing.T) {
	now := time.Now()
	h := http.Header{"Retry-After": {"3"}}
	tests := []struct {
		give   int
		wantOK bool
	}{
		{give: http.StatusTooManyRequests, wantOK: true},
		{give: http.StatusServiceUnavailable, wantOK: true},
		{give: http.StatusInternalServerError},
	}
	for _, tt := range tests {
		if _, ok := After(&http.Response{StatusCode: tt.give, Header: h}, now); ok != tt.wantOK {
			t.Errorf("After(%d) ok = %v, want %v", tt.give, ok, tt.wantOK)
		}
	}
}

func TestDoWaitsWhatTheStorageAsksAndReportsIt(t *testing.T) {
	var reported []time.Time
	ctx := source.WithWaitReporter(t.Context(), func(until time.Time) { reported = append(reported, until) })
	calls := 0
	start := time.Now()
	err := Do(ctx, Policy{}, func(context.Context) error {
		calls++
		if calls == 1 {
			return Later(errors.New("429"), 50*time.Millisecond)
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("Do() = %v after %d calls, want nil after 2", err, calls)
	}
	if took := time.Since(start); took < 50*time.Millisecond {
		t.Errorf("Do() took %v, want the 50ms asked for", took)
	}
	if len(reported) != 2 || reported[0].Before(start.Add(50*time.Millisecond)) || !reported[1].IsZero() {
		t.Errorf("reported %v, want the end of the wait, then the zero time", reported)
	}
}

func TestDoGivesUp(t *testing.T) {
	final := errors.New("still busy")
	tests := []struct {
		name      string
		givePol   Policy
		giveErr   func(call int) error
		wantErr   error
		wantCalls int
	}{
		{name: "attempts run out", givePol: Policy{Attempts: 3, Base: time.Millisecond},
			giveErr: func(int) error { return Again(final) }, wantErr: final, wantCalls: 3},
		{name: "a wait longer than Max", givePol: Policy{Max: time.Second},
			giveErr: func(int) error { return Later(final, time.Hour) }, wantErr: final, wantCalls: 1},
		{name: "an error not to retry", giveErr: func(int) error { return final }, wantErr: final, wantCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			err := Do(t.Context(), tt.givePol, func(context.Context) error {
				calls++
				return tt.giveErr(calls)
			})
			if !errors.Is(err, tt.wantErr) || calls != tt.wantCalls {
				t.Errorf("Do() = %v after %d calls, want %v after %d", err, calls, tt.wantErr, tt.wantCalls)
			}
			var re *Error
			if errors.As(err, &re) {
				t.Errorf("Do() = %v, want the error without its retry mark", err)
			}
		})
	}
}

func TestDoStopsWithTheContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	err := Do(ctx, Policy{}, func(context.Context) error {
		cancel()
		return Later(errors.New("429"), time.Minute)
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Do() = %v, want context.Canceled", err)
	}
}

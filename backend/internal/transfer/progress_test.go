package transfer

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

func TestIntervalCounter(t *testing.T) {
	var c intervalCounter
	// The steps share c: each one starts from the ranges the previous left.
	tests := []struct {
		name      string
		giveOff   int64
		giveN     int64
		wantTotal int64
		wantSpans int
	}{
		{name: "first range", giveOff: 0, giveN: 10, wantTotal: 10, wantSpans: 1},
		{name: "re-read", giveOff: 0, giveN: 10, wantTotal: 10, wantSpans: 1},
		{name: "gap", giveOff: 20, giveN: 10, wantTotal: 20, wantSpans: 2},
		{name: "fill the gap", giveOff: 10, giveN: 10, wantTotal: 30, wantSpans: 1},
		{name: "overlap the tail", giveOff: 25, giveN: 20, wantTotal: 45, wantSpans: 1},
		{name: "far range", giveOff: 100, giveN: 5, wantTotal: 50, wantSpans: 2},
		{name: "middle range", giveOff: 50, giveN: 5, wantTotal: 55, wantSpans: 3},
		{name: "adjacent, swallows all", giveOff: 45, giveN: 61, wantTotal: 106, wantSpans: 1},
		{name: "zero length", giveOff: 0, giveN: 0, wantTotal: 106, wantSpans: 1},
	}
	for _, tt := range tests {
		ok := t.Run(tt.name, func(t *testing.T) {
			c.add(tt.giveOff, tt.giveN)
			if got := c.total(); got != tt.wantTotal {
				t.Errorf("total() after add(%d, %d) = %d, want %d",
					tt.giveOff, tt.giveN, got, tt.wantTotal)
			}
			if len(c.ivs) != tt.wantSpans {
				t.Errorf("ranges after add(%d, %d) = %v, want %d of them",
					tt.giveOff, tt.giveN, c.ivs, tt.wantSpans)
			}
		})
		if !ok {
			break
		}
	}
}

func TestLimiterWait(t *testing.T) {
	tests := []struct {
		name        string
		giveRate    int64
		giveWrites  []int
		wantElapsed time.Duration
	}{
		{name: "unlimited", giveRate: 0, giveWrites: []int{1 << 20}},
		{name: "negative rate is unlimited", giveRate: -1, giveWrites: []int{1 << 20}},
		{
			name:        "one write",
			giveRate:    100,
			giveWrites:  []int{50},
			wantElapsed: 500 * time.Millisecond,
		},
		{
			name:        "paced across writes",
			giveRate:    100,
			giveWrites:  []int{50, 150, 0},
			wantElapsed: 2 * time.Second,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				l := &limiter{rate: tt.giveRate}
				start := time.Now()
				for _, n := range tt.giveWrites {
					if err := l.wait(t.Context(), n); err != nil {
						t.Fatalf("wait(%d): %v", n, err)
					}
				}
				if got := time.Since(start); got != tt.wantElapsed {
					t.Errorf("wait(%v) at rate %d took %v, want %v",
						tt.giveWrites, tt.giveRate, got, tt.wantElapsed)
				}
			})
		})
	}
}

func TestLimiterWaitDoesNotMakeUpIdleTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &limiter{rate: 100}
		start := time.Now()
		if err := l.wait(t.Context(), 100); err != nil {
			t.Fatalf("wait(100): %v", err)
		}
		time.Sleep(5 * time.Second)
		if err := l.wait(t.Context(), 100); err != nil {
			t.Fatalf("wait(100) after idling: %v", err)
		}
		if got, want := time.Since(start), 6*time.Second; got != want {
			t.Errorf("two wait(100) around 5s idle took %v, want %v", got, want)
		}
	})
}

func TestLimiterWaitStopsOnCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := &limiter{rate: 100}
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(time.Second, cancel)
		start := time.Now()
		if err := l.wait(ctx, 1000); !errors.Is(err, context.Canceled) {
			t.Errorf("wait(1000) = %v, want %v", err, context.Canceled)
		}
		if got := time.Since(start); got != time.Second {
			t.Errorf("wait(1000) canceled after 1s took %v, want 1s", got)
		}
	})
}

func TestNilLimiterIsUnlimited(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l *limiter
		start := time.Now()
		if err := l.wait(t.Context(), 1<<20); err != nil {
			t.Fatalf("wait(1<<20) on a nil limiter: %v", err)
		}
		if got := time.Since(start); got != 0 {
			t.Errorf("wait(1<<20) on a nil limiter took %v, want 0", got)
		}
	})
}

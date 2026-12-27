package task

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

// recorder collects what happened to tasks, in order.
type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) add(e string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

func (r *recorder) has(e string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Contains(r.events, e)
}

// start runs a task that blocks until canceled.
func start(t *testing.T, r *Runner, rec *recorder, id string) {
	t.Helper()
	h, err := r.Reserve(id)
	if err != nil {
		t.Fatalf("Reserve(%q): %v", id, err)
	}
	h.Start(func(ctx context.Context) error {
		rec.add(id + " running")
		<-ctx.Done()
		return ctx.Err()
	}, func(err error) {
		if errors.Is(err, context.Canceled) {
			rec.add(id + " canceled")
		}
	})
}

func TestRunnerLimitsConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRunner(1)
		var rec recorder
		start(t, r, &rec, "a")
		synctest.Wait() // a holds the only slot
		start(t, r, &rec, "b")
		synctest.Wait()
		if !rec.has("a running") || rec.has("b running") {
			t.Fatalf("events = %v, want a running and b waiting", rec.events)
		}

		if !r.Cancel("a") {
			t.Fatal("Cancel(a) of an active task = false, want true")
		}
		synctest.Wait()
		if !rec.has("a canceled") || !rec.has("b running") {
			t.Fatalf("events = %v, want b to take the freed slot", rec.events)
		}
		if r.Active("a") || !r.Active("b") {
			t.Errorf("Active(a), Active(b) = %v, %v, want false, true", r.Active("a"), r.Active("b"))
		}
		r.Shutdown()
	})
}

func TestRunnerCancelsAQueuedTaskWithoutRunningIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRunner(1)
		var rec recorder
		start(t, r, &rec, "a")
		synctest.Wait()
		start(t, r, &rec, "b")
		r.Cancel("b")
		synctest.Wait()
		if rec.has("b running") || !rec.has("b canceled") {
			t.Errorf("events = %v, want b canceled while waiting", rec.events)
		}
		r.Shutdown()
	})
}

func TestRunnerRefusesDuplicatesAndWorkAfterShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := NewRunner(2)
		var rec recorder
		start(t, r, &rec, "a")
		if _, err := r.Reserve("a"); !errors.Is(err, ErrBusy) {
			t.Errorf("Reserve(a) of an active id = %v, want %v", err, ErrBusy)
		}
		if r.Cancel("nope") {
			t.Error("Cancel(nope) of an unknown id = true, want false")
		}

		r.Shutdown() // returns only after a ended
		if !rec.has("a canceled") {
			t.Errorf("events after Shutdown = %v, want a canceled before it returns", rec.events)
		}
		if _, err := r.Reserve("c"); !errors.Is(err, ErrClosed) {
			t.Errorf("Reserve(c) after Shutdown = %v, want %v", err, ErrClosed)
		}
		// Done has returned, so the id is free again.
		if r.Active("a") {
			t.Error("Active(a) after Shutdown = true, want false")
		}
	})
}

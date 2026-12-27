package transfer

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// events records the states of each transfer's notifications in order.
type events struct {
	mu     sync.Mutex
	states map[string][]State
}

func (e *events) notify(_ string, params any) {
	v, ok := params.(View)
	if !ok {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.states[v.ID] = append(e.states[v.ID], v.State)
}

func (e *events) of(id string) []State {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.states[id])
}

func blockUntilCanceled(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func stateOf(t *testing.T, m *Manager, id string) State {
	t.Helper()
	for _, v := range m.List() {
		if v.ID == id {
			return v.State
		}
	}
	t.Fatalf("List() lacks transfer %s", id)
	return ""
}

func TestQueueCancelAndShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ev := &events{states: make(map[string][]State)}
		m := NewManager(ev.notify, WithConcurrency(1))
		first := m.add(View{Kind: KindUpload, Total: 10}, nil)
		second := m.add(View{Kind: KindUpload, Total: 10}, nil)
		m.start(first, blockUntilCanceled)
		synctest.Wait() // both goroutines race for the one slot; let first take it
		m.start(second, blockUntilCanceled)
		synctest.Wait()
		if got := stateOf(t, m, first.v.ID); got != StateRunning {
			t.Errorf("state of the first transfer = %s, want %s", got, StateRunning)
		}
		if got := stateOf(t, m, second.v.ID); got != StateQueued {
			t.Errorf("state of the second transfer = %s, want %s (one slot)", got, StateQueued)
		}

		time.Sleep(time.Second) // let progress ticks fire while first runs
		if err := m.Cancel(second.v.ID); err != nil {
			t.Fatalf("Cancel(%s): %v", second.v.ID, err)
		}
		synctest.Wait()
		if got := stateOf(t, m, second.v.ID); got != StateCanceled {
			t.Errorf("state of the second transfer after Cancel = %s, want %s",
				got, StateCanceled)
		}
		if got := stateOf(t, m, first.v.ID); got != StateRunning {
			t.Errorf("state of the first transfer after canceling the second = %s, want %s",
				got, StateRunning)
		}
		err := m.Cancel("t999")
		if err == nil || rpc.AsError(err).Kind() != rpc.KindNotFound {
			t.Errorf("Cancel(t999) = %v, want not found", err)
		}

		m.Shutdown() // returns only after both goroutines ended
		if got := stateOf(t, m, first.v.ID); got != StateCanceled {
			t.Errorf("state of the first transfer after Shutdown = %s, want %s",
				got, StateCanceled)
		}
		got := ev.of(first.v.ID)
		if len(got) < 3 || got[0] != StateQueued || got[len(got)-1] != StateCanceled {
			t.Fatalf("events of the first transfer = %v, want queued, running..., canceled", got)
		}
		for _, st := range got[1 : len(got)-1] {
			if st != StateRunning {
				t.Errorf("events of the first transfer = %v, want only running between "+
					"queued and the final event, not %s", got, st)
			}
		}
		want := []State{StateQueued, StateCanceled}
		if diff := cmp.Diff(want, ev.of(second.v.ID)); diff != "" {
			t.Errorf("events of the second transfer mismatch (-want +got):\n%s", diff)
		}

		late := m.add(View{Kind: KindUpload}, nil)
		m.start(late, func(context.Context) error {
			t.Error("a transfer ran after shutdown")
			return nil
		})
		if got := stateOf(t, m, late.v.ID); got != StateCanceled {
			t.Errorf("state of a transfer started after Shutdown = %s, want %s",
				got, StateCanceled)
		}
	})
}

func TestFinishedTransferIsComplete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(nil)
		j := m.add(View{Kind: KindUpload, Total: 10}, nil)
		m.start(j, func(context.Context) error { return nil })
		synctest.Wait()
		v := j.view()
		if v.State != StateDone || v.Bytes != v.Total || v.Finished == nil {
			t.Errorf("view() of a finished transfer = %+v, want state %s, all bytes, a finish time",
				v, StateDone)
		}
	})
}

func TestUploadKey(t *testing.T) {
	dir := t.TempDir()
	tests := []struct {
		name       string
		givePrefix string
		givePath   string
		want       string
	}{
		{"top", "", filepath.Join(dir, "a.txt"), "a.txt"},
		{"folder", "docs/", filepath.Join(dir, "a.txt"), "docs/a.txt"},
		{"folder without slash", "docs", filepath.Join(dir, "photos"), "docs/photos"},
		{"literal key prefix", `reports\2026/`, filepath.Join(dir, "a.txt"), `reports\2026/a.txt`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := uploadKey(tt.givePrefix, tt.givePath); got != tt.want {
				t.Errorf("uploadKey(%q, %q) = %q, want %q", tt.givePrefix, tt.givePath, got, tt.want)
			}
		})
	}
}

// A folder keeps its name and tree under the prefix.
func TestCollectUploadsOfAFolder(t *testing.T) {
	root := filepath.Join(t.TempDir(), "photos")
	for _, p := range []string{"a.jpg", filepath.Join("2026", "b.jpg")} {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("os.MkdirAll: %v", err)
		}
		if err := os.WriteFile(full, []byte("x"), 0o644); err != nil {
			t.Fatalf("os.WriteFile: %v", err)
		}
	}
	st, err := os.Stat(root)
	if err != nil {
		t.Fatalf("os.Stat: %v", err)
	}
	items, skipped, err := collectUploads(t.Context(), UploadRequest{Prefix: "up/", LocalPath: root}, st, nil)
	if err != nil || len(skipped) != 0 {
		t.Fatalf("collectUploads() skipped %v, %v; want nothing skipped", skipped, err)
	}
	var keys []string
	for _, it := range items {
		keys = append(keys, it.key)
	}
	if diff := cmp.Diff([]string{"up/photos/2026/b.jpg", "up/photos/a.jpg"}, keys); diff != "" {
		t.Errorf("collectUploads() keys mismatch (-want +got):\n%s", diff)
	}
}

func TestLocalNameRefusesARoot(t *testing.T) {
	root := filepath.VolumeName(os.TempDir()) + string(filepath.Separator)
	if _, err := localName(filepath.Clean(root)); err == nil {
		t.Errorf("localName(%q) = nil, want an error", root)
	}
}

package objcopy

import (
	"context"
	"sync"
	"testing"
	"time"

	"octobucket/backend/internal/source"
)

// waitingStorage asks every copy to wait until a time, as a storage with a
// rate limit does through its kind.
type waitingStorage struct {
	bareStorage

	until time.Time
}

func (w waitingStorage) Copy(ctx context.Context, src, dst source.BucketObject, opts CopyOptions) (source.Copied, error) {
	source.ReportWait(ctx, w.until)
	source.ReportWait(ctx, time.Time{})
	return w.bareStorage.Copy(ctx, src, dst, opts)
}

func TestCopyShowsAWaitOfTheStorage(t *testing.T) {
	until := time.Date(2026, 11, 22, 14, 5, 0, 0, time.UTC)
	var (
		mu      sync.Mutex
		waiting []*time.Time
	)
	m := NewManager(func(_ string, params any) {
		c := params.(Copy)
		mu.Lock()
		defer mu.Unlock()
		waiting = append(waiting, c.WaitingUntil)
	})
	defer m.Shutdown()
	st := waitingStorage{bareStorage: bareStorage{f: newFakeStorage(map[string][]string{"b": {"dir/a.txt"}})}, until: until}
	res, err := m.Start(t.Context(), st, request(ModeCopy, []string{"dir/a.txt"}, nil, "out"))
	if err != nil {
		t.Fatalf("Start(): %v", err)
	}
	if c := wait(t, m, res.Copy.ID); c.State != StateDone || c.WaitingUntil != nil {
		t.Fatalf("copy = %+v, want done and no longer waiting", c)
	}
	mu.Lock()
	defer mu.Unlock()
	shown := -1
	for i, w := range waiting {
		if w != nil && w.Equal(until) {
			shown = i
		}
	}
	if shown < 0 || shown == len(waiting)-1 || waiting[shown+1] != nil {
		t.Errorf("waitingUntil in the notifications = %v, want it shown, then gone", waiting)
	}
}

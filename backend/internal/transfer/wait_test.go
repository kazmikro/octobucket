package transfer

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"octobucket/backend/internal/source"
)

// waitingObjects asks every upload to wait until a time, as a storage with
// a rate limit does through its kind.
type waitingObjects struct {
	*memObjects

	until time.Time
}

func (o waitingObjects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, m source.Meter, wo source.WriteOptions,
) (source.Written, error) {
	source.ReportWait(ctx, o.until)
	source.ReportWait(ctx, time.Time{})
	return o.memObjects.Upload(ctx, key, src, size, m, wo)
}

func TestTransferShowsAWaitOfTheStorage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := filepath.Join(t.TempDir(), "a.txt")
		writeLocal(t, local, "hello")
		until := time.Date(2026, 11, 22, 14, 5, 0, 0, time.FixedZone("CET", 3600))
		var (
			mu      sync.Mutex
			waiting []*time.Time
		)
		m := NewManager(func(_ string, params any) {
			v := params.(View)
			mu.Lock()
			defer mu.Unlock()
			waiting = append(waiting, v.WaitingUntil)
		})
		_, err := m.Upload(t.Context(), UploadRequest{
			ConnID: "c", Bucket: "b", LocalPath: local, Addressing: source.AddressingBuckets,
			Open: opener(waitingObjects{memObjects: newMemObjects(), until: until}),
		})
		if err != nil {
			t.Fatalf("Upload(): %v", err)
		}
		synctest.Wait()
		if v := m.List()[0]; v.State != StateDone || v.WaitingUntil != nil {
			t.Fatalf("transfer = %+v, want done and no longer waiting", v)
		}
		mu.Lock()
		defer mu.Unlock()
		shown := -1
		for i, w := range waiting {
			if w != nil {
				if !w.Equal(until) || w.Location() != time.UTC {
					t.Errorf("waitingUntil = %v, want %v in UTC", w, until)
				}
				shown = i
			}
		}
		if shown < 0 || shown == len(waiting)-1 || waiting[shown+1] != nil {
			t.Errorf("waitingUntil in the notifications = %v, want it shown, then gone", waiting)
		}
	})
}

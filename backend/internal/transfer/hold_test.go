package transfer

import (
	"context"
	"io"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"

	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

// holds counts what the transfers of a request hold.
type holds struct {
	mu            sync.Mutex
	taken, active int
}

func (h *holds) hold() func() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.taken++
	h.active++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.active--
	}
}

func (h *holds) counts() (taken, active int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.taken, h.active
}

// gatedObjects blocks each upload until the gate opens, then fails it with
// err (nil: stores it).
type gatedObjects struct {
	*memObjects

	gate chan struct{}
	err  error
}

func (o *gatedObjects) Upload(
	ctx context.Context, key string, src io.ReaderAt, size int64, m source.Meter, wo source.WriteOptions,
) (source.Written, error) {
	select {
	case <-o.gate:
	case <-ctx.Done():
		return source.Written{}, ctx.Err()
	}
	if o.err != nil {
		return source.Written{}, o.err
	}
	return o.memObjects.Upload(ctx, key, src, size, m, wo)
}

// Every queued upload holds what the request holds until it has ended:
// done, failed, canceled while queued or running, or canceled by a shutdown.
func TestUploadHoldsUntilEachTransferEnds(t *testing.T) {
	tests := []struct {
		name    string
		giveErr error
		end     func(m *Manager, gate chan struct{})
		want    State
	}{
		{"done", nil, func(_ *Manager, gate chan struct{}) { close(gate) }, StateDone},
		{"failed", rpc.Errorf(rpc.KindAccessDenied, "denied"),
			func(_ *Manager, gate chan struct{}) { close(gate) }, StateFailed},
		{"canceled", nil, func(m *Manager, _ chan struct{}) {
			for _, v := range m.List() {
				_ = m.Cancel(v.ID)
			}
		}, StateCanceled},
		{"shutdown", nil, func(m *Manager, _ chan struct{}) { m.Shutdown() }, StateCanceled},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				dir := t.TempDir()
				for _, name := range []string{"a", "b", "c"} {
					writeLocal(t, filepath.Join(dir, name), name)
				}
				objs := &gatedObjects{memObjects: newMemObjects(), gate: make(chan struct{}), err: tt.giveErr}
				var h holds
				m := NewManager(nil, WithConcurrency(1))
				defer m.Shutdown()
				_, err := m.Upload(t.Context(), UploadRequest{
					ConnID: "c", Bucket: "b", LocalPath: dir, Open: opener(objs),
					Addressing: source.AddressingBuckets, Hold: h.hold,
				})
				if err != nil {
					t.Fatalf("Upload(): %v", err)
				}
				synctest.Wait()
				if taken, active := h.counts(); taken != 3 || active != 3 {
					t.Fatalf("holds while one runs and two wait = %d taken, %d active; want 3, 3",
						taken, active)
				}
				tt.end(m, objs.gate)
				synctest.Wait()
				if _, active := h.counts(); active != 0 {
					t.Errorf("holds after the transfers ended = %d, want 0", active)
				}
				for _, v := range m.List() {
					if v.State != tt.want {
						t.Errorf("transfer %s is %s, want %s", v.Key, v.State, tt.want)
					}
				}
			})
		})
	}
}

// An upload that queues nothing holds nothing.
func TestUploadRefusedHoldsNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		local := filepath.Join(t.TempDir(), "a.txt")
		writeLocal(t, local, "a")
		var h holds
		m := NewManager(nil)
		defer m.Shutdown()
		r := UploadRequest{ConnID: "c", Bucket: "b", LocalPath: local,
			Open: opener(newMemObjects("a.txt")), Addressing: source.AddressingBuckets, Hold: h.hold}
		if res, err := m.Upload(t.Context(), r); err != nil || len(res.Items) != 0 {
			t.Fatalf("Upload(existing, ask) = %+v, %v; want a conflict and no transfer", res, err)
		}
		missing := filepath.Join(t.TempDir(), "missing")
		r.LocalPath = missing
		if _, err := m.Upload(t.Context(), r); err == nil {
			t.Fatalf("Upload(missing file) = nil, want an error")
		}
		if _, err := m.UploadBatch(t.Context(), r, []string{local, missing}); err != nil {
			t.Fatalf("UploadBatch(): %v", err)
		}
		synctest.Wait()
		if taken, _ := h.counts(); taken != 0 {
			t.Errorf("holds taken = %d, want 0", taken)
		}
	})
}

// A download holds until it has ended, and not at all when it is refused.
func TestDownloadHoldsUntilItEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		folder := t.TempDir()
		objs := newMemObjects()
		objs.data["a.txt"] = []byte("a")
		var h holds
		m := NewManager(nil)
		defer m.Shutdown()
		r := DownloadRequest{ConnID: "c", Bucket: "b", Key: "a.txt", Folder: folder,
			Open: opener(objs), Hold: h.hold}
		if _, err := m.Download(t.Context(), r); err != nil {
			t.Fatalf("Download(): %v", err)
		}
		synctest.Wait()
		if taken, active := h.counts(); taken != 1 || active != 0 {
			t.Errorf("holds after the download = %d taken, %d active; want 1, 0", taken, active)
		}
		r.Key = "missing"
		if _, err := m.Download(t.Context(), r); err == nil {
			t.Fatalf("Download(missing) = nil, want an error")
		}
		r.Key = "dir/"
		if _, err := m.Download(t.Context(), r); err == nil {
			t.Fatalf("Download(no file name) = nil, want an error")
		}
		if taken, active := h.counts(); taken != 1 || active != 0 {
			t.Errorf("holds after refused downloads = %d taken, %d active; want 1, 0", taken, active)
		}
	})
}

package app

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"
)

var someOps = []activeOp{
	{kind: opUpload, connID: "c", bucket: "b"},
	{kind: opUpload, connID: "c", bucket: "b", queued: true},
	{kind: opUpload, connID: "c", bucket: "other"},
	{kind: opDownload, connID: "c"},
	{kind: opCopy, connID: "c", bucket: "b"},
	{kind: opMove, connID: "c", bucket: "b"},
	{kind: opScan, connID: "c"},
	{kind: opJob, name: "nightly", connID: "c", bucket: "b"},
	{kind: opJob, name: "backup", queued: true},
	{kind: opDelete},
	{kind: opDelete},
	{kind: opRestore},
}

// app.activity counts every kind of operation, reads too: quitting cancels
// them all.
func TestSummarizeActivity(t *testing.T) {
	want := activity{Active: true, Uploads: 3, Downloads: 1, Queued: 1, Copies: 1, Moves: 1, Scans: 1,
		Deletions: 2, Restores: 1,
		Jobs: []activeJob{{Name: "backup", Queued: true}, {Name: "nightly"}}}
	if diff := cmp.Diff(want, summarize(someOps)); diff != "" {
		t.Errorf("summarize() mismatch (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff(activity{Jobs: []activeJob{}}, summarize(nil)); diff != "" {
		t.Errorf("summarize(nil) mismatch (-want +got):\n%s", diff)
	}
}

// What writes into a bucket is the part of the same operations that has the
// bucket as its destination.
func TestWritesInto(t *testing.T) {
	want := bucketWrites{uploads: 2, copies: 2, jobs: []string{"nightly"}}
	if diff := cmp.Diff(want, writesInto(someOps, "c", "b"), cmp.AllowUnexported(bucketWrites{})); diff != "" {
		t.Errorf("writesInto(c, b) mismatch (-want +got):\n%s", diff)
	}
	if got := writesInto(someOps, "c", ""); got.refusal() != nil {
		t.Errorf("writesInto(c, \"\") = %+v, want nothing: reads write no bucket", got)
	}
}

// A deletion is active from the start of its call to its answer, and only
// then.
func TestCountedCallIsActiveWhileItRuns(t *testing.T) {
	var a App
	var during activity
	h := a.counted(opDelete, func(context.Context, json.RawMessage) (any, error) {
		during = summarize(a.activeOps())
		return nil, nil
	})
	if _, err := h(t.Context(), nil); err != nil {
		t.Fatalf("handler: %v", err)
	}
	if !during.Active || during.Deletions != 1 {
		t.Errorf("activity during the call = %+v, want one deletion", during)
	}
	if after := summarize(a.activeOps()); after.Active {
		t.Errorf("activity after the call = %+v, want nothing active", after)
	}
}

type slowCleanup struct {
	d    time.Duration
	done bool
}

func (s *slowCleanup) Shutdown() {
	time.Sleep(s.d)
	s.done = true
}

// Transfers, jobs, scans and copies are cancelled at once: the slowest
// cleanup bounds the shutdown, not their sum.
func TestShutdownAllIsConcurrent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		parts := []*slowCleanup{{d: 30 * time.Second}, {d: 30 * time.Second}, {d: 10 * time.Second},
			{d: 30 * time.Second}}
		list := make([]shutdowner, 0, len(parts))
		for _, p := range parts {
			list = append(list, p)
		}
		start := time.Now()
		shutdownAll(list)
		if got := time.Since(start); got != 30*time.Second {
			t.Errorf("shutdownAll() took %v, want 30s: the longest cleanup", got)
		}
		for i, p := range parts {
			if !p.done {
				t.Errorf("part %d not shut down when shutdownAll returned", i)
			}
		}
	})
}

package s3x

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

func TestAbortPlan(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	day := 24 * time.Hour
	all := []Upload{
		{Key: "a", UploadID: "1", Initiated: now.Add(-10 * day), Parts: 3, Size: 300},
		{Key: "b", UploadID: "2", Initiated: now.Add(-3 * day), Parts: -1},
		{Key: "c", UploadID: "3", Initiated: now.Add(-time.Hour), Parts: 1, Size: 5},
	}
	old := selectUploads(all, nil, now.Add(-day))
	got := planOf(old)
	oldest, newest := now.Add(-10*day), now.Add(-3*day)
	want := AbortPlan{Count: 2, Oldest: &oldest, Newest: &newest, Parts: 3, Size: 300, Uncounted: 1,
		Plan: got.Plan}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("planOf(older than a day) mismatch (-want +got):\n%s", diff)
	}

	picked := selectUploads(all, []UploadRef{{Key: "c", UploadID: "3"}, {Key: "gone", UploadID: "9"}}, time.Time{})
	if len(picked) != 1 || picked[0].Key != "c" {
		t.Errorf("selectUploads(c, gone) = %+v, want only c: gone is not listed", picked)
	}

	tests := []struct {
		name    string
		giveSel []Upload
		wantErr bool
	}{
		{"the planned set", old, false},
		{"the same set in another order", []Upload{old[1], old[0]}, false},
		{"one more upload crossed the age", all, true},
		{"one finished meanwhile", old[:1], true},
		{"another upload under the same key", []Upload{old[0], {Key: "b", UploadID: "4"}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkAbortPlan(tt.giveSel, got.Plan)
			if (err != nil) != tt.wantErr {
				t.Fatalf("checkAbortPlan() = %v, want error %v", err, tt.wantErr)
			}
			if err == nil {
				return
			}
			re := rpc.AsError(err)
			if re.Kind() != rpc.KindConflict || re.Data.Detail != AbortPlanChanged ||
				re.Data.Params["count"] != len(tt.giveSel) {
				t.Errorf("checkAbortPlan() = %v %+v, want %s with the new count", err, re.Data, AbortPlanChanged)
			}
		})
	}
	if err := checkAbortPlan(old, ""); err == nil {
		t.Error("checkAbortPlan(no plan) = nil, want a refusal")
	}
}

// An upload that is gone by the time it is aborted is reported as such,
// not as aborted; a refused plan aborts nothing.
func TestAbortUploadsAlreadyGone(t *testing.T) {
	var aborts []string
	c := fakeServerClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		q := r.URL.Query()
		switch {
		case r.Method == http.MethodGet && q.Has("uploads"):
			w.Write([]byte(`<ListMultipartUploadsResult><Bucket>b</Bucket>` +
				`<Upload><Key>a</Key><UploadId>1</UploadId><Initiated>2026-01-01T00:00:00Z</Initiated></Upload>` +
				`<Upload><Key>b</Key><UploadId>2</UploadId><Initiated>2026-01-01T00:00:00Z</Initiated></Upload>` +
				`</ListMultipartUploadsResult>`))
		case r.Method == http.MethodDelete && q.Has("uploadId"):
			aborts = append(aborts, q.Get("uploadId"))
			if q.Get("uploadId") == "2" {
				w.WriteHeader(http.StatusNotFound)
				w.Write([]byte(`<Error><Code>NoSuchUpload</Code><Message>gone</Message></Error>`))
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})
	before := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	sel := []Upload{{Key: "a", UploadID: "1"}, {Key: "b", UploadID: "2"}}
	if _, err := AbortUploads(t.Context(), c, "b", nil, before, abortPlanID(sel[:1])); rpc.AsError(err).Data.Detail != AbortPlanChanged {
		t.Fatalf("AbortUploads(plan of one) = %v, want %s", err, AbortPlanChanged)
	}
	if len(aborts) != 0 {
		t.Fatalf("aborts after a refused plan = %v, want none", aborts)
	}
	res, err := AbortUploads(t.Context(), c, "b", nil, before, abortPlanID(sel))
	if err != nil {
		t.Fatalf("AbortUploads(): %v", err)
	}
	if res.Aborted != 1 || res.AlreadyGone != 1 || len(res.Errors) != 0 {
		t.Errorf("AbortUploads() = %+v, want 1 aborted and 1 already gone", res)
	}
}

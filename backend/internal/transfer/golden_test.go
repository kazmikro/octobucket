package transfer

import (
	"encoding/json"
	"testing"
	"time"

	"octobucket/backend/internal/rpc"
)

// The View JSON is the wire format of transfer.list and transfer.progress
// (docs/rpc.md): refactorings of the Go types must keep it byte for byte.
func TestViewJSONStable(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	v := View{
		ID:        "t1",
		Kind:      KindDownload,
		ConnID:    "c1",
		Bucket:    "b",
		Key:       "k",
		LocalPath: "/tmp/k",
		State:     StateFailed,
		Bytes:     1,
		Total:     2,
		Error:     rpc.Errorf(rpc.KindNotFound, "gone"),
		Started:   at,
		Finished:  &at,
	}
	const want = `{"id":"t1","kind":"download","connectionId":"c1","bucket":"b","key":"k",` +
		`"localPath":"/tmp/k","state":"failed","bytes":1,"total":2,` +
		`"error":{"code":-32000,"message":"gone","data":{"kind":"notFound"}},` +
		`"started":"2026-01-02T03:04:05Z","finished":"2026-01-02T03:04:05Z","active":false,"ended":true}`
	got, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal(View): %v", err)
	}
	if string(got) != want {
		t.Errorf("json.Marshal(View) =\n%s\nwant\n%s", got, want)
	}
	var back View
	if err := json.Unmarshal([]byte(want), &back); err != nil {
		t.Fatalf("json.Unmarshal(want): %v", err)
	}
	again, err := json.Marshal(back)
	if err != nil {
		t.Fatalf("json.Marshal(unmarshaled View): %v", err)
	}
	if string(again) != want {
		t.Errorf("json.Marshal(unmarshaled View) =\n%s\nwant\n%s", again, want)
	}
}

package objcopy

import (
	"encoding/json"
	"testing"
	"time"
)

// The Copy JSON is the wire format of copy.list and the copy notification
// (docs/rpc.md): refactorings of the Go types must keep it byte for byte.
func TestCopyJSONStable(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	c := Copy{
		ID:         "c1",
		ConnID:     "conn",
		Bucket:     "b",
		Prefix:     "p/",
		DestBucket: "d",
		DestPrefix: "q/",
		Mode:       ModeMove,
		State:      StateFailed,
		Total:      1,
		Copied:     2,
		Bytes:      3,
		Skipped:    4,
		Deleted:    5,
		Kept:       7,
		Failed:     6,
		Errors: []Failure{
			{Key: "p/x", Kind: "accessDenied", Detail: "d", Message: "m"},
		},
		ErrorsTruncated: true,
		Message:         "msg",
		Started:         at,
		Finished:        &at,
	}
	const want = `{"id":"c1","connectionId":"conn","bucket":"b","prefix":"p/",` +
		`"destBucket":"d","destPrefix":"q/","mode":"move","state":"failed",` +
		`"total":1,"copied":2,"bytes":3,"skipped":4,"deleted":5,"kept":7,"failed":6,` +
		`"errors":[{"key":"p/x","kind":"accessDenied","detail":"d","message":"m"}],` +
		`"errorsTruncated":true,"message":"msg",` +
		`"started":"2026-01-02T03:04:05Z","finished":"2026-01-02T03:04:05Z"}`
	got, err := json.Marshal(c)
	if err != nil {
		t.Fatalf("json.Marshal(Copy): %v", err)
	}
	if string(got) != want {
		t.Errorf("json.Marshal(Copy) =\n%s\nwant\n%s", got, want)
	}
	var back Copy
	if err := json.Unmarshal([]byte(want), &back); err != nil {
		t.Fatalf("json.Unmarshal(want): %v", err)
	}
	again, err := json.Marshal(back)
	if err != nil {
		t.Fatalf("json.Marshal(unmarshaled Copy): %v", err)
	}
	if string(again) != want {
		t.Errorf("json.Marshal(unmarshaled Copy) =\n%s\nwant\n%s", again, want)
	}
}

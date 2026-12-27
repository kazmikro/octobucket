package jobs

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"octobucket/backend/internal/rclone"
)

// The Job JSON is both the wire format (docs/rpc.md) and the jobs.json file
// format: refactorings of the Go types must keep it byte for byte.
func TestJobJSONStable(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	eta := 7.5
	j := Job{
		ID:     "abc",
		Name:   "n",
		Mode:   rclone.ModeSync,
		Source: Endpoint{Type: EndpointLocal, Path: "/src"},
		Dest:   Endpoint{Type: EndpointConnection, ConnID: "c1", Bucket: "b", Prefix: "p/", KeyID: "k1"},
		Options: rclone.Options{
			Transfers: 4, Retries: 3, BwLimitMBps: 1.5, Checksum: true, MaxDelete: 2,
		},
		Filters: rclone.Filters{
			Include: []string{"*.jpg"}, Exclude: []string{"tmp/**"},
			MinSizeBytes: 1, MaxSizeBytes: 2, MinAgeSeconds: 3, MaxAgeSeconds: 4,
			DeleteExcluded: true,
		},
		Run: Run{
			State:    StateDone,
			Started:  &at,
			Finished: &at,
			Stats: rclone.Stats{
				Bytes: 1, TotalBytes: 2, Transfers: 3, TotalTransfers: 4, Checks: 5,
				TotalChecks: 6, Deletes: 7, Errors: 8, SpeedBps: 9.5, ETASeconds: &eta,
				ElapsedSeconds: 10.5,
			},
			Errors: []rclone.FileError{{Path: "x", Message: "m"}},
			Skipped: rclone.SkipReport{
				Paths:  []rclone.Skipped{{Path: "l", Reason: rclone.SkipSymlink}},
				Counts: map[string]int{rclone.SkipSymlink: 2}, Truncated: true,
			},
			Message: "msg",
			Detail:  DetailMaxDeleteReached,
			Verify: &Verify{
				KeyID: "k1", Written: 5, Checked: 4, Failed: []string{"f"}, FailedCount: 1,
			},
		},
		Plan: &PlanSummary{
			At:  at,
			Add: 1, Update: 2, Delete: 3, Same: 4, Bytes: 5,
			Items:              []rclone.PlanItem{{Op: "add", Path: "a", Size: 1}},
			Truncated:          true,
			Errors:             []rclone.FileError{{Message: "e"}},
			Skipped:            rclone.SkipReport{Paths: []rclone.Skipped{}, Counts: map[string]int{}},
			DeletesRecoverable: true,
			SourceEmpty:        true,
			OverThreshold:      true,
			ConfirmReason:      DetailSourceEmpty,
			ExpiresAt:          at.Add(MaxPlanAge),
			KeyChecks: []KeyCheck{
				{Side: SideSource, Checked: 3, NeedKey: 1, Examples: []string{"s"}},
				{Side: SideDest, KeyID: "k1", Checked: 2, OtherKey: 1, Examples: []string{}},
			},
		},
	}
	const want = `{"id":"abc","name":"n","mode":"sync",` +
		`"source":{"type":"local","path":"/src"},` +
		`"dest":{"type":"connection","connectionId":"c1","bucket":"b","prefix":"p/","keyId":"k1"},` +
		`"options":{"transfers":4,"bwLimitMBps":1.5,"retries":3,"checksum":true,"maxDelete":2},` +
		`"filters":{"include":["*.jpg"],"exclude":["tmp/**"],"minSizeBytes":1,"maxSizeBytes":2,` +
		`"minAgeSeconds":3,"maxAgeSeconds":4,"deleteExcluded":true},` +
		`"run":{"state":"done","started":"2026-01-02T03:04:05Z",` +
		`"finished":"2026-01-02T03:04:05Z",` +
		`"stats":{"bytes":1,"totalBytes":2,"transfers":3,"totalTransfers":4,"checks":5,` +
		`"totalChecks":6,"deletes":7,"errors":8,"speed":9.5,"eta":7.5,"elapsedTime":10.5},` +
		`"errors":[{"path":"x","message":"m"}],` +
		`"skipped":{"paths":[{"path":"l","reason":"symlink"}],"counts":{"symlink":2},"truncated":true},` +
		`"message":"msg","detail":"jobMaxDeleteReached",` +
		`"verify":{"keyId":"k1","written":5,"checked":4,"failed":["f"],"failedCount":1}},` +
		`"plan":{"at":"2026-01-02T03:04:05Z","add":1,"update":2,"delete":3,"same":4,"bytes":5,` +
		`"items":[{"op":"add","path":"a","size":1}],"truncated":true,"errors":[{"message":"e"}],` +
		`"skipped":{"paths":[],"counts":{}},"deletesRecoverable":true,"sourceEmpty":true,"overThreshold":true,"confirmReason":"jobSourceEmpty",` +
		`"expiresAt":"2026-01-02T03:34:05Z",` +
		`"keyChecks":[{"side":"source","checked":3,"needKey":1,"otherKey":0,"examples":["s"]},` +
		`{"side":"dest","keyId":"k1","checked":2,"needKey":0,"otherKey":1,"examples":[]}]}}`
	got, err := json.Marshal(j)
	if err != nil {
		t.Fatalf("json.Marshal(Job): %v", err)
	}
	if string(got) != want {
		t.Errorf("json.Marshal(Job) =\n%s\nwant\n%s", got, want)
	}
	var back Job
	if err := json.Unmarshal([]byte(want), &back); err != nil {
		t.Fatalf("json.Unmarshal(want): %v", err)
	}
	again, err := json.Marshal(back)
	if err != nil {
		t.Fatalf("json.Marshal(unmarshaled Job): %v", err)
	}
	if string(again) != want {
		t.Errorf("json.Marshal(unmarshaled Job) =\n%s\nwant\n%s", again, want)
	}
}

// Jobs saved before filters existed must keep their JSON.
func TestJobJSONOmitsNoFilters(t *testing.T) {
	got, err := json.Marshal(Job{ID: "abc", Run: Run{State: StateIdle}})
	if err != nil {
		t.Fatalf("json.Marshal(Job): %v", err)
	}
	if strings.Contains(string(got), "filters") {
		t.Errorf("json.Marshal(Job without filters) = %s, want no filters", got)
	}
}

package app

import (
	"context"
	"encoding/json"
	"testing"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/provider/minio"
	"octobucket/backend/internal/provider/testdir"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/s3kind"
	"octobucket/backend/internal/source"
)

// The name of a new folder is judged by the kind of the connection: an S3 key
// keeps "\" and ".x" literally, a path refuses what it would clean away.
func TestCheckFolderName(t *testing.T) {
	a := newConnApp(t)
	secret := "secret"
	s3c, err := a.conns.Create(t.Context(), conn.Input{Name: "s3", Provider: minio.ID,
		Settings: json.RawMessage(`{"endpoint":"http://127.0.0.1:1","accessKeyId":"AK"}`),
		Secrets:  map[string]*string{s3kind.SecretAccessKey: &secret}})
	if err != nil {
		t.Fatalf("Create(s3): %v", err)
	}
	dir, err := a.conns.Create(t.Context(), conn.Input{Name: "dir", Provider: testdir.ID,
		Settings: json.RawMessage(`{"root":"/tmp"}`)})
	if err != nil {
		t.Fatalf("Create(testdir): %v", err)
	}
	tests := []struct {
		name     string
		giveConn string
		giveName string
		want     check
	}{
		{"s3 name", s3c.ID, "reports 2026", check{}},
		{"s3 trimmed", s3c.ID, "  reports  ", check{}},
		{"s3 backslash is literal", s3c.ID, `a\b`, check{}},
		{"s3 empty", s3c.ID, "   ", check{Field: "name", Reason: source.ProblemFolderNameEmpty}},
		{"s3 slash", s3c.ID, "a/b", check{Field: "name", Reason: source.ProblemFolderNameSlash}},
		{"s3 leading slash", s3c.ID, "/a", check{Field: "name", Reason: source.ProblemFolderNameSlash}},
		{"s3 dot dot", s3c.ID, "..", check{Field: "name", Reason: source.ProblemFolderNameUnsupported}},
		{"s3 control character", s3c.ID, "a\tb", check{Field: "name", Reason: source.ProblemFolderNameUnsupported}},
		{"path name", dir.ID, "reports", check{}},
		{"path dot", dir.ID, ".", check{Field: "name", Reason: source.ProblemFolderNameUnsupported}},
		{"path dot dot", dir.ID, "..", check{Field: "name", Reason: source.ProblemFolderNameUnsupported}},
		{"path backslash", dir.ID, `a\b`, check{Field: "name", Reason: source.ProblemFolderNameUnsupported}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := a.checkFolderName(t.Context(), folderParams{
				bucketRef: bucketRef{ConnID: tt.giveConn}, Prefix: "parent/", Name: tt.giveName,
			})
			if err != nil {
				t.Fatalf("checkFolderName(%q): %v", tt.giveName, err)
			}
			if got.Field != tt.want.Field || got.Reason != tt.want.Reason {
				t.Errorf("checkFolderName(%q) = %+v, want %+v", tt.giveName, got, tt.want)
			}
		})
	}
}

func TestFolderIn(t *testing.T) {
	tests := []struct {
		giveParent string
		want       string
	}{
		{"", "new/"},
		{"a/", "a/new/"},
		{"a", "a/new/"},
	}
	for _, tt := range tests {
		if got := folderIn(tt.giveParent, "new"); got != tt.want {
			t.Errorf("folderIn(%q, new) = %q, want %q", tt.giveParent, got, tt.want)
		}
	}
}

// stoppedDelete deletes deleted keys, refuses failed ones and then fails
// with err.
type stoppedDelete struct {
	source.Objects

	deleted, failed int
	err             error
}

func (o stoppedDelete) Delete(
	context.Context, []string, []string, func(int, int),
) (source.DeleteResult, error) {
	res := source.DeleteResult{Deleted: o.deleted}
	for range o.failed {
		res.Fail(source.DeleteFailure{Key: "b", Code: "AccessDenied"})
	}
	return res, o.err
}

// A delete that stops partway reports what it did before with its error; one
// that did nothing has no partial result.
func TestDeleteObjectsReportsPartialResult(t *testing.T) {
	a := &App{}
	stop := rpc.Errorf(rpc.KindNetwork, "gone")
	_, err := a.deleteObjects(t.Context(), stoppedDelete{deleted: 1, failed: 1, err: stop},
		deleteParams{Keys: []string{"a", "b", "c"}})
	e := rpc.AsError(err)
	partial, ok := e.Data.Partial.(source.DeleteResult)
	if e.Kind() != rpc.KindNetwork || !ok || partial.Deleted != 1 || partial.Failed != 1 {
		t.Errorf("deleteObjects() error = %v, partial %+v; want network with 1 deleted, 1 failed",
			err, e.Data.Partial)
	}
	if stop.Data.Partial != nil {
		t.Errorf("deleteObjects() changed the error of the storage: partial %v", stop.Data.Partial)
	}

	_, err = a.deleteObjects(t.Context(), stoppedDelete{err: stop}, deleteParams{Keys: []string{"a"}})
	if p := rpc.AsError(err).Data.Partial; p != nil {
		t.Errorf("deleteObjects() that did nothing: partial = %v, want none", p)
	}
}

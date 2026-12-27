//go:build integration

package itest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"octobucket/backend/internal/config"
)

type mcpOperation struct {
	ID        string `json:"id"`
	Key       string `json:"key"`
	LocalPath string `json:"localPath"`
	State     string `json:"state"`
}

type mcpOperations struct {
	Transfers []mcpOperation `json:"transfers"`
	Copies    []mcpOperation `json:"copies"`
	Earlier   struct {
		Transfers []mcpOperation `json:"transfers"`
		Copies    []mcpOperation `json:"copies"`
	} `json:"earlier"`
}

// settle waits until no operation runs.
func (a *agent) settle(t *testing.T) mcpOperations {
	t.Helper()
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(50 * time.Millisecond) {
		var ops mcpOperations
		a.mustTool(t, "list_operations", nil, &ops)
		if !slices.ContainsFunc(slices.Concat(ops.Transfers, ops.Copies), func(o mcpOperation) bool {
			return o.State == "queued" || o.State == "running"
		}) {
			return ops
		}
		if time.Now().After(deadline) {
			t.Fatalf("operations still run: %+v", ops)
		}
	}
}

func (a *agent) keysIn(t *testing.T, place map[string]any) []string {
	t.Helper()
	args := map[string]any{"recursive": true}
	for k, v := range place {
		args[k] = v
	}
	var page struct {
		Objects []struct {
			Key string `json:"key"`
		} `json:"objects"`
	}
	a.mustTool(t, "list_objects", args, &page)
	var keys []string
	for _, o := range page.Objects {
		if !strings.HasSuffix(o.Key, "/") { // not the markers of empty folders
			keys = append(keys, o.Key)
		}
	}
	return keys
}

// lastQuestion is the text of the only question asked since the last call.
func (a *agent) lastQuestion(t *testing.T) string {
	t.Helper()
	if len(a.questions) != 1 {
		t.Fatalf("questions = %q, want one", a.questions)
	}
	q := a.questions[0]
	a.questions = nil
	return q
}

func (a *agent) notAsked(t *testing.T, after string) {
	t.Helper()
	if len(a.questions) != 0 {
		t.Fatalf("%s asked: %q", after, a.questions)
	}
}

func wantIn(t *testing.T, what, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s = %q, want %q in it", what, got, w)
		}
	}
}

func merged(a, b map[string]any) map[string]any {
	out := make(map[string]any, len(a)+len(b))
	for _, m := range []map[string]any{a, b} {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
}

// Every tool that works on the S3 stand does its job, asks when it has to and
// changes nothing when refused.
func TestMCP_EveryToolOnS3(t *testing.T) {
	e := LoadEnv(t)
	cfg := shortConfigDir(t)
	gui := StartBackendWithAgents(t, cfg)
	conn := gui.CreateConnection(t, e, e.Root)
	root := e.Client(e.Root)
	a := startAgent(t, cfg)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"up/a.txt": "one", "up/sub/б в.txt": "два", "single.txt": "s"})

	bucket := BucketName(t)
	t.Cleanup(func() { _ = RemoveBucket(context.Background(), root, bucket) })
	a.mustTool(t, "create_bucket", map[string]any{"connectionId": conn, "name": bucket}, nil)
	a.notAsked(t, "create_bucket")
	place := map[string]any{"connectionId": conn, "bucket": bucket}
	in := func(more map[string]any) map[string]any { return merged(place, more) }

	var raw json.RawMessage
	a.mustTool(t, "list_connections", nil, &raw)
	wantIn(t, "list_connections", string(raw), conn)
	for _, secret := range []string{e.Root.Secret, "secretKey"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("list_connections shows %q", secret)
		}
	}
	a.mustTool(t, "list_buckets", map[string]any{"connectionId": conn}, &raw)
	wantIn(t, "list_buckets", string(raw), bucket)
	a.mustTool(t, "get_capabilities", place, &raw)
	wantIn(t, "get_capabilities", string(raw), "keyGrants", "policies")
	a.mustTool(t, "list_bucket_access", place, &raw)
	wantIn(t, "list_bucket_access", string(raw), "grantsUnavailable")
	failure := a.tool(t, "grant_bucket_access",
		in(map[string]any{"values": map[string]string{"accessKey": "x"}, "level": "read"}), nil)
	wantIn(t, "a grant without the feature", failure, "cannot give")
	a.notAsked(t, "a grant without the feature")

	a.refuse = true
	versioning := in(map[string]any{"enabled": true})
	wantIn(t, "refused set_versioning", a.tool(t, "set_versioning", versioning, nil), "did not confirm")
	a.mustTool(t, "bucket_info", place, &raw)
	if strings.Contains(string(raw), `"Enabled"`) {
		t.Fatalf("versioning was enabled in spite of the refusal: %s", raw)
	}
	a.questions, a.refuse = nil, false

	// Upload, conflicts, replacing.
	up := in(map[string]any{"localPaths": []string{filepath.Join(dir, "up"), filepath.Join(dir, "single.txt")}})
	a.mustTool(t, "upload", up, nil)
	a.settle(t)
	want := []string{"single.txt", "up/a.txt", "up/sub/б в.txt"}
	if got := a.keysIn(t, place); !slices.Equal(got, want) {
		t.Fatalf("keys after the upload = %q, want %q", got, want)
	}
	writeTree(t, dir, map[string]string{"single.txt": "changed"})
	single := in(map[string]any{"localPaths": []string{filepath.Join(dir, "single.txt")}})
	a.mustTool(t, "upload", single, &raw)
	wantIn(t, "upload onto an object", string(raw), `"conflicts":["single.txt"]`)
	a.settle(t)
	if got := getBody(t, root, bucket, "single.txt"); got != "s" {
		t.Fatalf("an upload without replace wrote %q", got)
	}
	a.notAsked(t, "upload")
	single["onConflict"] = "replace"
	a.mustTool(t, "upload", single, nil)
	wantIn(t, "question", a.lastQuestion(t), "replaced", "single.txt", bucket)
	a.settle(t)
	if got := getBody(t, root, bucket, "single.txt"); got != "changed" {
		t.Fatalf("after replace the object is %q", got)
	}

	// Reading.
	a.mustTool(t, "object_info", in(map[string]any{"key": "single.txt"}), &raw)
	wantIn(t, "object_info", string(raw), `"size":7`)
	var n struct {
		Objects, Bytes int64
	}
	a.mustTool(t, "count_objects", in(map[string]any{"prefix": "up/"}), &n)
	if n.Objects != 2 || n.Bytes != 9 {
		t.Errorf("count_objects = %+v, want 2 objects, 9 bytes", n)
	}
	a.mustTool(t, "create_folder", in(map[string]any{"prefix": "up/", "name": "new"}), nil)
	var page struct {
		Prefixes []any `json:"prefixes"`
	}
	a.mustTool(t, "list_objects", in(map[string]any{"prefix": "up/"}), &page)
	if len(page.Prefixes) != 2 {
		t.Errorf("folders of up/ = %v, want new/ and sub/", page.Prefixes)
	}

	down := t.TempDir()
	a.mustTool(t, "download", in(map[string]any{"key": "single.txt", "folder": down}), nil)
	a.mustTool(t, "download", in(map[string]any{"prefix": "up/", "folder": down}), nil)
	a.settle(t)
	a.mustTool(t, "download", in(map[string]any{"key": "single.txt", "folder": down}), nil)
	a.settle(t)
	for name, body := range map[string]string{"single.txt": "changed", "up/a.txt": "one", "up/sub/б в.txt": "два"} {
		if got, err := os.ReadFile(filepath.Join(down, name)); err != nil || string(got) != body {
			t.Errorf("downloaded %s = %q, %v, want %q", name, got, err, body)
		}
	}
	if files, _ := filepath.Glob(filepath.Join(down, "single*")); len(files) != 2 {
		t.Errorf("a second download gave %q, want a file next to the first", files)
	}

	// Copying and moving.
	a.mustTool(t, "copy_objects", in(map[string]any{
		"prefixes": []string{"up/"}, "destBucket": bucket, "destPrefix": "copy/"}), nil)
	a.notAsked(t, "copy_objects")
	a.settle(t)
	move := in(map[string]any{"prefix": "copy/up/", "keys": []string{"copy/up/a.txt"},
		"destBucket": bucket, "destPrefix": "moved/", "mode": "move"})
	a.refuse = true
	wantIn(t, "refused move", a.tool(t, "copy_objects", move, nil), "did not confirm")
	a.refuse, a.questions = false, nil
	if got := a.keysIn(t, place); !slices.Contains(got, "copy/up/a.txt") || slices.Contains(got, "moved/a.txt") {
		t.Fatalf("keys after a refused move = %q", got)
	}
	a.mustTool(t, "copy_objects", move, nil)
	wantIn(t, "question", a.lastQuestion(t), "Move 1 objects", "the sources are removed", "moved/")
	a.settle(t)
	if got := a.keysIn(t, place); slices.Contains(got, "copy/up/a.txt") || !slices.Contains(got, "moved/a.txt") {
		t.Fatalf("keys after the move = %q", got)
	}

	// Versions.
	a.mustTool(t, "set_versioning", versioning, nil)
	wantIn(t, "question", a.lastQuestion(t), "Enable versioning", bucket)
	single["onConflict"] = "replace"
	writeTree(t, dir, map[string]string{"single.txt": "third"})
	a.mustTool(t, "upload", single, nil)
	a.settle(t)
	a.questions = nil
	del := in(map[string]any{"keys": []string{"single.txt"}, "prefixes": []string{"copy/"}})
	a.mustTool(t, "delete_objects", del, nil)
	wantIn(t, "question", a.lastQuestion(t), "1 objects and 1 folders", "can be restored", "single.txt", "copy/")
	if got := a.keysIn(t, place); slices.Contains(got, "single.txt") || slices.ContainsFunc(got,
		func(k string) bool { return strings.HasPrefix(k, "copy/") }) {
		t.Fatalf("keys after the deletion = %q", got)
	}
	a.mustTool(t, "list_deleted", place, &raw)
	wantIn(t, "list_deleted", string(raw), "single.txt", "copy/up/sub/")
	a.mustTool(t, "restore_objects", in(map[string]any{"keys": []string{"single.txt"}}), &raw)
	wantIn(t, "restore_objects", string(raw), `"restored":1`)
	a.notAsked(t, "restore_objects")
	if got := getBody(t, root, bucket, "single.txt"); got != "third" {
		t.Fatalf("restored body = %q, want third", got)
	}
	var versions struct {
		Versions []struct {
			VersionID string `json:"versionId"`
			IsLatest  bool   `json:"isLatest"`
		} `json:"versions"`
	}
	history := in(map[string]any{"key": "single.txt"})
	a.mustTool(t, "list_versions", history, &versions)
	if len(versions.Versions) != 2 {
		t.Fatalf("versions = %+v, want two", versions)
	}
	old := versions.Versions[1].VersionID
	a.mustTool(t, "delete_version", in(map[string]any{"key": "single.txt", "versionId": old}), nil)
	wantIn(t, "question", a.lastQuestion(t), "Delete a version", "cannot be restored", old)
	a.mustTool(t, "list_versions", history, &versions)
	if len(versions.Versions) != 1 || versions.Versions[0].VersionID == old {
		t.Fatalf("versions after deleting %s = %+v", old, versions)
	}

	// Lifecycle rules.
	rule := map[string]any{"id": "tmp", "enabled": true, "prefix": "tmp/", "expirationDays": 3}
	a.mustTool(t, "set_lifecycle", in(map[string]any{"rules": []any{rule}}), nil)
	wantIn(t, "question", a.lastQuestion(t), "removes 0, adds 1", "tmp/")
	var info struct {
		Lifecycle struct {
			Rules []map[string]any `json:"rules"`
		} `json:"lifecycle"`
	}
	a.mustTool(t, "bucket_info", place, &info)
	if len(info.Lifecycle.Rules) != 1 {
		t.Fatalf("stored rules = %v", info.Lifecycle.Rules)
	}
	// What bucket_info shows goes back unchanged: nothing to ask or do.
	a.mustTool(t, "set_lifecycle", in(map[string]any{"rules": info.Lifecycle.Rules}), &raw)
	wantIn(t, "set_lifecycle of the same rules", string(raw), `"changed":false`)
	a.notAsked(t, "set_lifecycle of the same rules")
	bad := map[string]any{"id": "bad", "enabled": true, "expirationDays": -1}
	if a.tool(t, "set_lifecycle", in(map[string]any{"rules": []any{bad}}), nil) == "" {
		t.Error("a rule of -1 days was accepted")
	}
	a.notAsked(t, "set_lifecycle of a bad rule")
	a.mustTool(t, "set_lifecycle", in(map[string]any{"rules": []any{}}), nil)
	wantIn(t, "question", a.lastQuestion(t), "removes 1, adds 0")

	a.mustTool(t, "set_bucket_policy", in(map[string]any{"policy": fmt.Sprintf(
		`{"Version":"2012-10-17","Statement":[{"Sid":"P","Effect":"Allow","Principal":{"AWS":["*"]},`+
			`"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::%s/*"]}]}`, bucket)}), nil)
	a.mustTool(t, "get_bucket_policy", place, &raw)
	a.mustTool(t, "list_bucket_access", place, &raw)
	wantIn(t, "list_bucket_access", string(raw), "policyPublic")
	a.questions = nil

	a.runJobs(t, conn, bucket, dir)

	// Deleting the bucket: not empty, wrong name, right name.
	wantIn(t, "delete_bucket of a full bucket", a.tool(t, "delete_bucket", place, nil), "ucketNotEmpty")
	a.typed = "wrong"
	wantIn(t, "delete_bucket with another name",
		a.tool(t, "delete_bucket", in(map[string]any{"force": true}), nil), "another name")
	if len(a.keysIn(t, place)) == 0 {
		t.Fatal("the bucket was emptied in spite of the wrong name")
	}
	a.typed = bucket
	a.mustTool(t, "delete_bucket", in(map[string]any{"force": true}), nil)
	a.mustTool(t, "list_buckets", map[string]any{"connectionId": conn}, &raw)
	if strings.Contains(string(raw), bucket) {
		t.Error("the bucket is still listed")
	}

	list, err := a.ListTools(Ctx(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Hetzner only; cancel_operation has a test of its own.
	skip := []string{"grant_bucket_access", "revoke_bucket_access", "cancel_operation"}
	for _, tool := range list.Tools {
		if !a.worked[tool.Name] && !slices.Contains(skip, tool.Name) {
			t.Errorf("%s was not tried here", tool.Name)
		}
	}
}

func (a *agent) runJobs(t *testing.T, conn, bucket, dir string) {
	t.Helper()
	src := filepath.Join(dir, "jobsrc")
	writeTree(t, src, map[string]string{"keep.txt": "k", "new.txt": "n"})
	var j struct {
		ID string `json:"id"`
	}
	a.mustTool(t, "create_job", map[string]any{"name": "nightly", "mode": "sync",
		"source": local(src), "dest": bucketEP(conn, bucket, "up/")}, &j)
	a.notAsked(t, "create_job")
	run := map[string]any{"id": j.ID}
	wantIn(t, "run_job without a preview", a.tool(t, "run_job", run, nil), "preview_job")
	a.notAsked(t, "run_job without a preview")
	var plan struct{ Add, Update, Delete int }
	a.mustTool(t, "preview_job", run, &plan)
	if plan.Add != 2 || plan.Delete < 2 {
		t.Fatalf("plan = %+v, want 2 added and the old files deleted", plan)
	}
	place := map[string]any{"connectionId": conn, "bucket": bucket, "prefix": "up/"}
	before := a.keysIn(t, place)
	a.refuse = true
	wantIn(t, "refused run_job", a.tool(t, "run_job", run, nil), "did not confirm")
	a.refuse, a.questions = false, nil
	if got := a.keysIn(t, place); !slices.Equal(got, before) {
		t.Fatalf("a refused job changed %q to %q", before, got)
	}
	a.mustTool(t, "run_job", run, nil)
	wantIn(t, "question", a.lastQuestion(t),
		fmt.Sprintf("Add 2, update 0, delete %d files", plan.Delete), "nightly", src)
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(100 * time.Millisecond) {
		var list json.RawMessage
		a.mustTool(t, "list_jobs", nil, &list)
		if got := a.keysIn(t, place); slices.Equal(got, []string{"up/keep.txt", "up/new.txt"}) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the sync did not finish: %s", list)
		}
	}
	// The plan of a run is spent.
	wantIn(t, "run_job again", a.tool(t, "run_job", run, nil), "preview_job")
	a.notAsked(t, "run_job again")
}

// The kinds without buckets, over their stands.
func TestMCP_OnFTPAndSFTP(t *testing.T) {
	fe, se := LoadFTPEnv(t), LoadSFTPEnv(t)
	cfg := shortConfigDir(t)
	gui := StartBackendWithAgents(t, cfg)
	ftp, sftp := ftpSide(t, gui, fe, fe.A, "explicit"), sftpSide(t, gui, se, se.A)
	a := startAgent(t, cfg)
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"tree/a.txt": "one", "tree/sub/b.txt": "two"})
	for _, s := range []pathSide{ftp, sftp} {
		in := func(more map[string]any) map[string]any {
			return merged(map[string]any{"connectionId": s.conn, "prefix": s.dir + "/"}, more)
		}
		a.mustTool(t, "get_capabilities", map[string]any{"connectionId": s.conn}, nil)
		a.mustTool(t, "upload", in(map[string]any{
			"localPaths": []string{filepath.Join(dir, "tree")}, "onConflict": "replace"}), nil)
		a.settle(t)
		want := []string{s.dir + "/tree/a.txt", s.dir + "/tree/sub/b.txt"}
		if got := a.keysIn(t, in(nil)); !slices.Equal(got, want) {
			t.Fatalf("files = %q, want %q", got, want)
		}
		a.mustTool(t, "create_folder", in(map[string]any{"name": "empty"}), nil)
		down := t.TempDir()
		a.mustTool(t, "download", map[string]any{"connectionId": s.conn, "prefix": s.dir + "/tree/", "folder": down}, nil)
		a.settle(t)
		if got, err := os.ReadFile(filepath.Join(down, "tree/sub/b.txt")); err != nil || string(got) != "two" {
			t.Errorf("downloaded = %q, %v", got, err)
		}
		a.questions = nil
		a.mustTool(t, "delete_objects", map[string]any{
			"connectionId": s.conn, "keys": []string{s.dir + "/tree/a.txt"}}, nil)
		wantIn(t, "question", a.lastQuestion(t), "cannot be restored", "tree/a.txt")
		if got := a.keysIn(t, in(nil)); !slices.Equal(got, want[1:]) {
			t.Errorf("files after the deletion = %q", got)
		}
		for _, name := range []string{"list_buckets", "bucket_info", "get_bucket_policy", "list_versions"} {
			args := map[string]any{"connectionId": s.conn}
			if name != "list_buckets" {
				args["bucket"] = "b"
			}
			if a.tool(t, name, args, nil) == "" {
				t.Errorf("%s worked on a connection without buckets", name)
			}
		}
	}
	// From one kind of storage to the other.
	a.mustTool(t, "copy_objects", map[string]any{"connectionId": sftp.conn, "prefix": sftp.dir + "/",
		"prefixes": []string{sftp.dir + "/tree/"}, "destConnectionId": ftp.conn,
		"destPrefix": ftp.dir + "/fromsftp/", "onConflict": "replace"}, nil)
	a.settle(t)
	got := a.keysIn(t, map[string]any{"connectionId": ftp.conn, "prefix": ftp.dir + "/fromsftp/"})
	if !slices.Equal(got, []string{ftp.dir + "/fromsftp/tree/sub/b.txt"}) {
		t.Errorf("copied files = %q", got)
	}
}

// What a model may get wrong or try on purpose: nothing changes, and it is
// told why.
func TestMCP_BadArguments(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg)
	conn := createTestpathsConnection(t, gui, root)
	writeTree(t, root, map[string]string{"d/a.txt": "old", "b.txt": "b"})
	up := filepath.Join(t.TempDir(), "b.txt")
	if err := os.WriteFile(up, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	a := startAgent(t, cfg)
	tests := []struct {
		name, tool string
		args       map[string]any
		// asks: the backend refuses it only after the question.
		asks bool
	}{
		{"nothing to delete", "delete_objects", map[string]any{}, false},
		{"empty prefix", "delete_objects", map[string]any{"prefixes": []string{""}}, false},
		{"root as a prefix", "delete_objects", map[string]any{"prefixes": []string{"/"}}, false},
		{"prefix without a slash", "delete_objects", map[string]any{"prefixes": []string{"d"}}, false},
		{"parent folder", "delete_objects", map[string]any{"prefixes": []string{"../"}}, false},
		{"key outside", "delete_objects", map[string]any{"keys": []string{"../x"}}, true},
		{"empty key", "delete_objects", map[string]any{"keys": []string{""}}, true},
		{"confirm parameter", "delete_objects", map[string]any{"keys": []string{"b.txt"}, "confirm": true}, false},
		{"other case of replace", "upload", map[string]any{"localPaths": []string{up}, "onConflict": "REPLACE"}, false},
		{"overwrite", "upload", map[string]any{"localPaths": []string{up}, "onConflict": "overwrite"}, false},
		{"relative path", "upload", map[string]any{"localPaths": []string{"b.txt"}}, false},
		{"no such file", "upload", map[string]any{"localPaths": []string{up + ".no"}}, false},
		{"other case of move", "copy_objects",
			map[string]any{"keys": []string{"b.txt"}, "destPrefix": "d/", "mode": "MOVE"}, false},
		{"copy conflict value", "copy_objects",
			map[string]any{"keys": []string{"b.txt"}, "destPrefix": "d/", "onConflict": "Replace"}, false},
		{"copy onto itself", "copy_objects", map[string]any{"keys": []string{"b.txt"}, "destPrefix": ""}, false},
		{"no such object", "download", map[string]any{"key": "no.txt", "folder": root + "/none"}, false},
		{"key and prefix", "download", map[string]any{"key": "b.txt", "prefix": "d/", "folder": root}, false},
		{"other connection", "list_objects", map[string]any{"connectionId": "no-such"}, false},
		{"wrong type", "list_objects", map[string]any{"limit": "many"}, false},
		{"cancel of nothing", "cancel_operation", map[string]any{"type": "transfer", "id": "1", "connectionId": nil}, false},
		{"cancel type", "cancel_operation", map[string]any{"type": "connection", "id": "1", "connectionId": nil}, false},
		{"job of nothing", "run_job", map[string]any{"id": "no-such", "connectionId": nil}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			args := merged(map[string]any{"connectionId": conn}, tt.args)
			if args["connectionId"] == nil {
				delete(args, "connectionId")
			}
			res, err := a.CallTool(Ctx(t), &mcp.CallToolParams{Name: tt.tool, Arguments: args})
			switch {
			case err != nil:
				t.Logf("refused: %v", err)
			case !res.IsError:
				b, _ := json.Marshal(res.StructuredContent)
				if !strings.Contains(string(b), `"error`) {
					t.Errorf("%s(%v) worked: %s", tt.tool, tt.args, b)
				}
			default:
				t.Logf("refused: %s", res.Content[0].(*mcp.TextContent).Text)
			}
			if len(a.questions) > 0 && !tt.asks {
				t.Errorf("asked the user: %q", a.questions)
			}
			a.questions = nil
		})
	}
	a.settle(t)
	for name, want := range map[string]string{"d/a.txt": "old", "b.txt": "b"} {
		if got, err := os.ReadFile(filepath.Join(root, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
}

func TestMCP_PagesAndParallelCalls(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg)
	conn := createTestpathsConnection(t, gui, root)
	tree := make(map[string]string)
	for i := range 250 {
		tree[fmt.Sprintf("many/%03d.txt", i)] = "x"
	}
	writeTree(t, root, tree)
	a := startAgent(t, cfg)

	seen, token, pages := make(map[string]bool), "", 0
	for {
		var page struct {
			Objects []struct {
				Key string `json:"key"`
			} `json:"objects"`
			NextToken string `json:"nextToken"`
		}
		a.mustTool(t, "list_objects", map[string]any{
			"connectionId": conn, "prefix": "many/", "pageToken": token}, &page)
		if len(page.Objects) > 100 {
			t.Fatalf("a page has %d objects, want at most 100", len(page.Objects))
		}
		for _, o := range page.Objects {
			seen[o.Key] = true
		}
		pages++
		if token = page.NextToken; token == "" || pages > 10 {
			break
		}
	}
	if len(seen) != 250 {
		t.Errorf("pages listed %d objects, want 250", len(seen))
	}

	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			key := fmt.Sprintf("many/%03d.txt", i)
			res, err := a.CallTool(Ctx(t), &mcp.CallToolParams{Name: "object_info",
				Arguments: map[string]any{"connectionId": conn, "key": key}})
			if err != nil || res.IsError {
				t.Errorf("object_info(%s): %v %+v", key, err, res)
				return
			}
			if text := res.Content[0].(*mcp.TextContent).Text; !strings.Contains(text, key) {
				t.Errorf("object_info(%s) answered for another object: %s", key, text)
			}
		})
	}
	wg.Wait()
}

func TestMCP_CancelOperation(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg, "OCTOD_DEBUG_TRANSFER_BPS=262144")
	conn := createTestpathsConnection(t, gui, root)
	path, _ := randomFile(t, t.TempDir(), "big.bin", 8<<20)
	a := startAgent(t, cfg)
	a.mustTool(t, "upload", map[string]any{"connectionId": conn, "localPaths": []string{path}}, nil)
	var ops mcpOperations
	a.mustTool(t, "list_operations", nil, &ops)
	if len(ops.Transfers) != 1 {
		t.Fatalf("operations = %+v, want the upload", ops)
	}
	a.mustTool(t, "cancel_operation", map[string]any{"type": "transfer", "id": ops.Transfers[0].ID}, nil)
	if ops = a.settle(t); ops.Transfers[0].State != "canceled" {
		t.Errorf("state = %q, want canceled", ops.Transfers[0].State)
	}
	if got := a.keysIn(t, map[string]any{"connectionId": conn}); len(got) != 0 {
		t.Errorf("a canceled upload left %q", got)
	}
}

func TestMCP_ManyTransfers(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg)
	conn := createTestpathsConnection(t, gui, root)
	src, tree := t.TempDir(), make(map[string]string)
	for i := range 300 {
		tree[fmt.Sprintf("many/%03d.txt", i)] = "x"
	}
	writeTree(t, src, tree)
	a := startAgent(t, cfg)
	var started struct {
		Items []mcpOperation `json:"items"`
		Total int            `json:"itemsTotal"`
	}
	a.mustTool(t, "upload", map[string]any{
		"connectionId": conn, "localPaths": []string{filepath.Join(src, "many")}}, &started)
	if len(started.Items) != 50 || started.Total != 300 {
		t.Errorf("upload named %d transfers of %d, want 50 of 300", len(started.Items), started.Total)
	}
	a.settle(t)
	var ops struct {
		Transfers []mcpOperation `json:"transfers"`
		ByState   map[string]int `json:"transfersByState"`
	}
	a.mustTool(t, "list_operations", nil, &ops)
	if len(ops.Transfers) != 50 || ops.ByState["done"] != 300 {
		t.Errorf("list_operations: %d transfers, by state %v, want 50 and 300 done", len(ops.Transfers), ops.ByState)
	}
}

// The application takes the config directory over from an agent that has
// nothing to do, and the agent goes on through it.
func TestMCP_ApplicationTakesOverFromAnIdleAgent(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	setup := StartBackendIn(t, cfg)
	conn := createTestpathsConnection(t, setup, root)
	setup.Close()
	writeTree(t, root, map[string]string{"a.txt": "a"})
	first, second := startAgent(t, cfg), startAgent(t, cfg)
	first.keys(t, conn)
	second.keys(t, conn)

	start := time.Now()
	gui := StartBackendWithAgents(t, cfg)
	t.Logf("took over in %v", time.Since(start).Round(time.Millisecond))
	for _, a := range []*agent{first, second} {
		if got := a.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
			t.Errorf("keys through the application = %q", got)
		}
	}
	if err := gui.Call(Ctx(t), "ping", nil, nil); err != nil {
		t.Error(err)
	}
	if err := gui.Call(Ctx(t), "app.makeWay", nil, nil); err == nil {
		t.Error("the backend of an application makes way too")
	}
}

func TestMCP_BusyAgentKeepsTheDirectory(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	setup := StartBackendIn(t, cfg)
	conn := createTestpathsConnection(t, setup, root)
	setup.Close()
	path, _ := randomFile(t, t.TempDir(), "big.bin", 1<<20)
	a := startAgent(t, cfg, "OCTOD_DEBUG_TRANSFER_BPS=262144")
	a.mustTool(t, "upload", map[string]any{"connectionId": conn, "localPaths": []string{path}}, nil)

	cmd := exec.Command(OctodBinary(t), "-agent-socket")
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+cfg, "OCTOD_KEYRING=memory", "OCTOD_DEBUG_API=1")
	out, err := cmd.Output()
	if err == nil || !strings.Contains(string(out), `"code":"agentBusy"`) {
		t.Errorf("the application started over a working agent: %v, %s", err, out)
	}
	ops := a.settle(t)
	if len(ops.Transfers) != 1 || ops.Transfers[0].State != "done" {
		t.Errorf("the agent's upload = %+v, want it done", ops.Transfers)
	}
}

func TestMCP_ApplicationLearnsOfBuckets(t *testing.T) {
	e := LoadEnv(t)
	cfg := shortConfigDir(t)
	gui := StartBackendWithAgents(t, cfg)
	conn := gui.CreateConnection(t, e, e.Root)
	a := startAgent(t, cfg)
	bucket := BucketName(t)
	t.Cleanup(func() { _ = RemoveBucket(context.Background(), e.Client(e.Root), bucket) })
	changed := func(want bool, after string) {
		t.Helper()
		// Notifications are written before the reply to a later request.
		if err := gui.Call(Ctx(t), "ping", nil, nil); err != nil {
			t.Fatal(err)
		}
		got := false
		for len(gui.Notifications()) > 0 {
			n := <-gui.Notifications()
			got = got || n.Method == "buckets.changed" && strings.Contains(string(n.Params), conn)
		}
		if got != want {
			t.Errorf("buckets.changed after %s: %t, want %t", after, got, want)
		}
	}
	args := map[string]any{"connectionId": conn, "name": bucket}
	a.mustTool(t, "create_bucket", args, nil)
	changed(true, "the agent's create_bucket")
	a.mustTool(t, "delete_bucket", map[string]any{"connectionId": conn, "bucket": bucket}, nil)
	changed(true, "the agent's delete_bucket")
	if err := gui.Call(Ctx(t), "bucket.create", args, nil); err != nil {
		t.Fatal(err)
	}
	changed(false, "the application's own bucket.create")
}

// Two sessions of an agent with the application closed.
func TestMCP_TwoAgentsWithoutTheApplication(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	setup := StartBackendIn(t, cfg)
	conn := createTestpathsConnection(t, setup, root)
	setup.Close()
	writeTree(t, root, map[string]string{"a.txt": "a"})

	first, second := startAgent(t, cfg), startAgent(t, cfg)
	for i, a := range []*agent{first, second, first} {
		if got := a.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
			t.Fatalf("call %d: keys = %q", i, got)
		}
	}
	if err := first.Close(); err != nil {
		t.Errorf("the first agent ended with %v", err)
	}
	if got := second.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("keys after the first agent left = %q", got)
	}
}

// Whoever dies, the others go on and nothing holds the config directory.
func TestMCP_Crashes(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg)
	conn := createTestpathsConnection(t, gui, root)
	writeTree(t, root, map[string]string{"a.txt": "a"})
	a := startAgent(t, cfg)
	a.keys(t, conn)

	gui.Kill() // leaves agent.sock behind
	if _, err := os.Stat(filepath.Join(cfg, "agent.sock")); err != nil {
		t.Fatalf("the test wants a stale socket: %v", err)
	}
	if got := a.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("keys after the application crashed = %q", got)
	}

	// An agent killed while its own backend works.
	cmd := exec.Command(OctodBinary(t), "mcp")
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+shortConfigDir(t), "OCTOD_KEYRING=memory", "OCTOD_DEBUG_API=1")
	dir := strings.TrimPrefix(cmd.Env[len(cmd.Env)-3], "OCTOD_CONFIG_DIR=")
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "itest", Version: "0"}, nil).
		Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cs.CallTool(Ctx(t), &mcp.CallToolParams{Name: "list_connections"}); err != nil {
		t.Fatal(err)
	}
	if _, err := config.LockDir(dir); err == nil {
		t.Fatal("the agent's backend does not hold its directory")
	}
	_ = cmd.Process.Kill()
	_ = cs.Close()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		l, err := config.LockDir(dir)
		if err == nil {
			_ = l.Release()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the backend of a killed agent lives on")
		}
	}
}

// The application starts while the backend of an idle agent holds the
// directory: it gets it once the agent has been idle for a while.
func TestMCP_IdleAgentMakesWay(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	setup := StartBackendIn(t, cfg)
	conn := createTestpathsConnection(t, setup, root)
	setup.Close()
	a := startAgent(t, cfg)
	a.keys(t, conn)
	start := time.Now()
	for {
		l, err := config.LockDir(cfg)
		if err == nil {
			_ = l.Release()
			break
		}
		if time.Since(start) > 30*time.Second {
			t.Fatal("an idle agent keeps the config directory")
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Logf("left after %v", time.Since(start).Round(time.Second))
	StartBackendWithAgents(t, cfg)
	a.keys(t, conn)
}

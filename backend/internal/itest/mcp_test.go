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
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"octobucket/backend/internal/config"
)

// The TestMCP_ tests drive "octod mcp" as an agent's client does. The folder
// connection of testpaths needs no stand.

// agent is a client of "octod mcp" whose user answers every question as told.
type agent struct {
	*mcp.ClientSession

	questions []string
	typed     string
	refuse    bool
	// worked are the tools that did what they were asked.
	worked map[string]bool
}

// shortConfigDir: the path of the agent socket has room for about 100 bytes.
func shortConfigDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "octo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func startAgent(t *testing.T, cfgDir string, extraEnv ...string) *agent {
	t.Helper()
	a := &agent{worked: make(map[string]bool)}
	c := mcp.NewClient(&mcp.Implementation{Name: "itest", Version: "0"}, &mcp.ClientOptions{
		ElicitationHandler: func(_ context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			a.questions = append(a.questions, r.Params.Message)
			if a.refuse {
				return &mcp.ElicitResult{Action: "decline"}, nil
			}
			return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"name": a.typed}}, nil
		},
	})
	cmd := exec.Command(OctodBinary(t), "mcp")
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+cfgDir, "OCTOD_KEYRING=memory", "OCTOD_DEBUG_API=1")
	cmd.Env = append(cmd.Env, extraEnv...)
	stderr := &lockedBuffer{}
	cmd.Stderr = stderr
	cs, err := c.Connect(context.Background(), &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatalf("connect to octod mcp: %v\n%s", err, stderr)
	}
	a.ClientSession = cs
	t.Cleanup(func() { _ = cs.Close() })
	return a
}

// tool calls a tool and decodes its result; the text of a failed one.
func (a *agent) tool(t *testing.T, name string, args map[string]any, out any) (failure string) {
	t.Helper()
	res, err := a.CallTool(Ctx(t), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if c, ok := c.(*mcp.TextContent); ok {
			text.WriteString(c.Text)
		}
	}
	if res.IsError {
		return text.String()
	}
	a.worked[name] = true
	if out != nil {
		if err := json.Unmarshal([]byte(text.String()), out); err != nil {
			t.Fatalf("%s: %v in %s", name, err, text.String())
		}
	}
	return ""
}

func (a *agent) mustTool(t *testing.T, name string, args map[string]any, out any) {
	t.Helper()
	if failure := a.tool(t, name, args, out); failure != "" {
		t.Fatalf("%s failed: %s", name, failure)
	}
}

func (a *agent) keys(t *testing.T, connID string) []string {
	t.Helper()
	var page struct {
		Objects []struct {
			Key string `json:"key"`
		} `json:"objects"`
	}
	a.mustTool(t, "list_objects", map[string]any{"connectionId": connID}, &page)
	var keys []string
	for _, o := range page.Objects {
		keys = append(keys, o.Key)
	}
	return keys
}

func TestMCP_NextToTheApplicationAndWithoutIt(t *testing.T) {
	cfg, root := shortConfigDir(t), t.TempDir()
	gui := StartBackendWithAgents(t, cfg)
	conn := createTestpathsConnection(t, gui, root)
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	up := filepath.Join(t.TempDir(), "up.txt")
	if err := os.WriteFile(up, []byte("up"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := startAgent(t, cfg)
	if got := a.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("keys through the application = %v, want a.txt", got)
	}

	// The application sees what the agent does.
	a.mustTool(t, "upload", map[string]any{"connectionId": conn, "localPaths": []string{up}}, nil)
	deadline := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case n := <-gui.Notifications():
			done = n.Method == "transfer.progress" && strings.Contains(string(n.Params), `"state":"done"`)
		case <-deadline:
			t.Fatal("the application was not told of the agent's upload")
		}
	}

	a.refuse = true
	del := map[string]any{"connectionId": conn, "keys": []string{"up.txt"}}
	if failure := a.tool(t, "delete_objects", del, nil); !strings.Contains(failure, "did not confirm") {
		t.Fatalf("refused deletion = %q", failure)
	}
	if got := a.keys(t, conn); !slices.Contains(got, "up.txt") {
		t.Fatalf("a refused deletion removed the file: %v", got)
	}
	a.refuse = false
	a.mustTool(t, "delete_objects", del, nil)
	if got := a.keys(t, conn); slices.Contains(got, "up.txt") {
		t.Fatalf("the file is still there: %v", got)
	}

	// The application quits: the same session goes on with a backend of its own.
	gui.Close()
	if got := a.keys(t, conn); !slices.Equal(got, []string{"a.txt"}) {
		t.Fatalf("keys without the application = %v, want a.txt", got)
	}
	if _, err := config.LockDir(cfg); err == nil {
		t.Fatal("nobody holds the config directory while the agent works")
	}
	if err := a.Close(); err != nil {
		t.Errorf("octod mcp ended with %v", err)
	}
	l, err := config.LockDir(cfg)
	if err != nil {
		t.Fatalf("the config directory is still held after the agent left: %v", err)
	}
	_ = l.Release()
}

func TestMCP_ApplicationWithoutTheSocket(t *testing.T) {
	cfg := shortConfigDir(t)
	StartBackendIn(t, cfg)
	a := startAgent(t, cfg)
	if failure := a.tool(t, "list_connections", nil, nil); !strings.Contains(failure, "restart") {
		t.Errorf("failure = %q, want what to do", failure)
	}
}

func TestMCP_LockedApplication(t *testing.T) {
	cfg := shortConfigDir(t)
	gui := StartBackendWithAgents(t, cfg)
	a := startAgent(t, cfg)
	a.mustTool(t, "list_connections", nil, nil)
	settings := map[string]any{"enabled": true, "onScreenLock": false, "idleMinutes": 0, "onMinimize": false}
	if err := gui.Call(Ctx(t), "lock.setSettings", map[string]any{"settings": settings}, nil); err != nil {
		t.Fatal(err)
	}
	if err := gui.Call(Ctx(t), "lock.lock", nil, nil); err != nil {
		t.Fatal(err)
	}
	if failure := a.tool(t, "list_connections", nil, nil); !strings.Contains(failure, "unlock") {
		t.Errorf("failure while locked = %q", failure)
	}
}

func TestMCP_BucketPolicyOnS3(t *testing.T) {
	e := LoadEnv(t)
	cfg := shortConfigDir(t)
	gui := StartBackendWithAgents(t, cfg)
	conn := gui.CreateConnection(t, e, e.Root)
	bucket := NewBucket(t, e.Client(e.Root), BucketOptions{})
	a := startAgent(t, cfg)
	place := func(more map[string]any) map[string]any {
		m := map[string]any{"connectionId": conn, "bucket": bucket}
		for k, v := range more {
			m[k] = v
		}
		return m
	}

	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[{"Sid":"Public","Effect":"Allow",`+
		`"Principal":{"AWS":["*"]},"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::%s/*"]}]}`, bucket)
	a.mustTool(t, "set_bucket_policy", place(map[string]any{"policy": policy}), nil)
	if len(a.questions) != 1 || !strings.Contains(a.questions[0], "everyone on the internet") {
		t.Errorf("questions = %q, want the risk of public access", a.questions)
	}
	var stored struct {
		Policy string `json:"policy"`
	}
	a.mustTool(t, "get_bucket_policy", place(nil), &stored)
	if !strings.Contains(stored.Policy, "s3:GetObject") {
		t.Errorf("stored policy = %q", stored.Policy)
	}
	a.mustTool(t, "set_bucket_policy", place(map[string]any{"policy": ""}), nil)
	a.mustTool(t, "get_bucket_policy", place(nil), &stored)
	if stored.Policy != "" {
		t.Errorf("policy after its removal = %q", stored.Policy)
	}

	a.typed = bucket
	a.mustTool(t, "delete_bucket", place(map[string]any{"force": true}), nil)
	if failure := a.tool(t, "list_objects", place(nil), nil); !strings.Contains(failure, "bucketNotFound") {
		t.Errorf("listing a deleted bucket = %q", failure)
	}
}

package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"octobucket/backend/internal/rpc"
)

// fakeBackend answers methods with canned JSON and records the calls.
type fakeBackend struct {
	mu      sync.Mutex
	replies map[string]string
	errs    map[string]error
	calls   []recorded
}

type recorded struct {
	method string
	params string
}

const (
	grantStatement = `{"Sid":"KeyGrantread","Effect":"Allow","Principal":{"AWS":"p1"},"Action":["s3:GetObject"]}`
	onePolicy      = `{"Version":"2012-10-17","Statement":[{"Sid":"Keep","Effect":"Deny"}]}`
	grantedPolicy  = `{"Version":"2012-10-17","Statement":[{"Sid":"Keep","Effect":"Deny"},` + grantStatement + `]}`
	jobReply       = `{"name":"Backup","mode":"sync","source":{"type":"local","path":"/data"},` +
		`"dest":{"type":"connection","connectionId":"c1","bucket":"b1"},"plan":{"at":"2026-01-01T00:00:00Z",` +
		`"add":1,"update":2,"delete":%d,"bytes":2048,"confirmReason":"jobMostDeleted","expiresAt":"2999-01-01T00:00:00Z"}}`
)

func newFake() *fakeBackend {
	return &fakeBackend{errs: map[string]error{}, replies: map[string]string{
		"connection.list": `{"items":[{"id":"c1","name":"Main","kind":"k","provider":"p","summary":"host"}]}`,
		"connection.profile": `{"addressing":"buckets","features":[{"id":"policies","status":"supported"},{"id":"keyGrants","status":"supported",` +
			`"params":{"fields":[{"id":"accessKeyId"}],"levels":["read","readWrite"]}}]}`,
		"object.count":              `{"objects":3,"bytes":2048}`,
		"bucket.info":               `{"versioning":"","unreadable":[]}`,
		"bucket.getPolicy":          `{"policy":` + quote(onePolicy) + `,"revision":"r1"}`,
		"bucket.keyGrants":          `{"items":[{"principal":"p1","values":{"accessKeyId":"K"},"level":"read"}]}`,
		"bucket.addKeyGrant":        `{"policy":` + quote(grantedPolicy) + `}`,
		"bucket.removeKeyGrant":     `{"policy":""}`,
		"bucket.checkPolicy":        `{}`,
		"bucket.getLifecycle":       `{"rules":[{"id":"old","enabled":true,"prefix":""}],"revision":"l1"}`,
		"bucket.checkLifecycleRule": `{}`,
		"copy.check":                `{}`,
		"job.get":                   fmt.Sprintf(jobReply, 7),
	}}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func (f *fakeBackend) Earlier() earlierOperations { return earlierOperations{} }

func (f *fakeBackend) Call(_ context.Context, method string, p, out any) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, recorded{method: method, params: string(b)})
	if err := f.errs[method]; err != nil {
		return err
	}
	reply, ok := f.replies[method]
	if !ok {
		reply = `{}`
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal([]byte(reply), out)
}

func (f *fakeBackend) set(method, reply string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[method] = reply
}

// readOnly are the methods that change nothing; every other one counts as a
// change, so a new method is one until it is listed here.
var readOnly = []string{
	"connection.list", "connection.profile", "bucket.list", "bucket.info", "bucket.getLifecycle",
	"bucket.checkLifecycleRule", "bucket.getPolicy", "bucket.checkPolicy", "bucket.keyGrants",
	"bucket.addKeyGrant", "bucket.removeKeyGrant", // these two edit a text only
	"object.list", "object.head", "object.count", "object.listVersions", "object.listDeleted",
	"copy.check", "copy.list", "transfer.list", "job.list", "job.get", "job.dryRun",
}

func (f *fakeBackend) changes() []recorded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []recorded
	for _, c := range f.calls {
		if !slices.Contains(readOnly, c.method) {
			out = append(out, c)
		}
	}
	return out
}

type elicit = func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)

// connect is a client of a server over f; a nil answer: it cannot ask.
func connect(t *testing.T, f *fakeBackend, answer elicit) *mcp.ClientSession {
	t.Helper()
	return connectAs(t, f, answer, "")
}

func connectAs(t *testing.T, f *fakeBackend, answer elicit, version string) *mcp.ClientSession {
	t.Helper()
	s := New(f, "test", slog.New(slog.DiscardHandler))
	ct, st := mcp.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = s.Run(ctx, st)
	}()
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"},
		&mcp.ClientOptions{ElicitationHandler: answer})
	cs, err := c.Connect(ctx, ct, &mcp.ClientSessionOptions{ProtocolVersion: version})
	if err != nil {
		t.Fatalf("Connect: %v", err)
	}
	t.Cleanup(func() {
		_ = cs.Close()
		cancel()
		<-served
	})
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name, args string) (text string, failed bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(),
		&mcp.CallToolParams{Name: name, Arguments: json.RawMessage(args)})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	for _, c := range res.Content {
		if c, ok := c.(*mcp.TextContent); ok {
			text += c.Text
		}
	}
	return text, res.IsError
}

func accept(_ context.Context, _ *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
	return &mcp.ElicitResult{Action: "accept", Content: map[string]any{}}, nil
}

func acceptTyping(name string) elicit {
	return func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"name": name}}, nil
	}
}

type askingCase struct {
	tool   string
	args   string
	typed  string // what the user has to type
	method string // the change that follows
	// staleMethod answers with stale once the user looks at the question.
	staleMethod, stale string
}

const b1 = `"connectionId":"c1","bucket":"b1"`

var askingCases = []askingCase{
	{tool: "delete_objects", args: `{` + b1 + `,"keys":["a"],"prefixes":["p/"]}`, method: "object.delete",
		staleMethod: "object.count", stale: `{"objects":3000,"bytes":1}`},
	{tool: "delete_version", args: `{` + b1 + `,"key":"a","versionId":"v"}`, method: "object.deleteVersion"},
	{tool: "grant_bucket_access", args: `{` + b1 + `,"values":{"accessKeyId":"K"},"level":"read"}`,
		method: "bucket.putPolicy", staleMethod: "bucket.getPolicy", stale: `{"policy":"","revision":"r2"}`},
	{tool: "revoke_bucket_access", args: `{` + b1 + `,"principal":"p1"}`, method: "bucket.deletePolicy",
		staleMethod: "bucket.getPolicy", stale: `{"policy":` + quote(grantedPolicy) + `,"revision":"r2"}`},
	{tool: "set_bucket_policy", args: `{` + b1 + `,"policy":` + quote(grantedPolicy) + `}`,
		method: "bucket.putPolicy", staleMethod: "bucket.checkPolicy",
		stale: `{"risks":[{"code":"policyPublic","statement":"#1","principal":"everyone","actions":[]}],"confirmation":"x"}`},
	{tool: "delete_bucket", args: `{` + b1 + `}`, method: "bucket.delete"},
	{tool: "delete_bucket", args: `{` + b1 + `,"force":true}`, typed: "b1", method: "bucket.delete",
		staleMethod: "object.count", stale: `{"objects":4,"bytes":2048}`},
	{tool: "set_versioning", args: `{` + b1 + `,"enabled":false}`, method: "bucket.setVersioning"},
	{tool: "set_lifecycle", args: `{` + b1 + `,"rules":[]}`, method: "bucket.putLifecycle",
		staleMethod: "bucket.getLifecycle", stale: `{"rules":[{"id":"old","enabled":true,"prefix":""}],"revision":"l2"}`},
	{tool: "upload", args: `{` + b1 + `,"localPaths":["/x"],"onConflict":"replace"}`, method: "transfer.upload"},
	{tool: "copy_objects", args: `{` + b1 + `,"prefixes":["p/"],"destBucket":"b2","mode":"move"}`, method: "copy.start",
		staleMethod: "object.count", stale: `{"objects":4,"bytes":2048}`},
	{tool: "copy_objects", args: `{` + b1 + `,"keys":["a"],"destBucket":"b2","onConflict":"replace"}`, method: "copy.start"},
	{tool: "run_job", args: `{"id":"j1"}`, method: "job.run",
		staleMethod: "job.get", stale: fmt.Sprintf(jobReply, 800)},
}

func TestEveryAskingToolIsCovered(t *testing.T) {
	for _, tl := range tools() {
		covered := slices.ContainsFunc(askingCases, func(c askingCase) bool { return c.tool == tl.name })
		if asks := tl.asks != neverAsks; asks != covered {
			t.Errorf("%s: asks = %v, in askingCases = %v", tl.name, asks, covered)
		}
		if tl.effect == 0 || tl.asks == 0 {
			t.Errorf("%s does not say what it does", tl.name)
		}
		for _, m := range tl.methods {
			if tl.effect == reads && !slices.Contains(readOnly, m) {
				t.Errorf("%s only reads, but may call %s", tl.name, m)
			}
		}
	}
}

func TestNothingChangesWithoutTheUser(t *testing.T) {
	refusals := map[string]elicit{
		"client cannot ask": nil,
		"declined": func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "decline"}, nil
		},
		"dismissed": func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
			return &mcp.ElicitResult{Action: "cancel"}, nil
		},
	}
	for _, tt := range askingCases {
		for name, answer := range refusals {
			t.Run(tt.tool+"/"+name, func(t *testing.T) {
				f := newFake()
				text, failed := callTool(t, connect(t, f, answer), tt.tool, tt.args)
				if !failed || !strings.Contains(text, "Nothing was changed") {
					t.Errorf("result = %q (error %v), want a refusal", text, failed)
				}
				if got := f.changes(); len(got) > 0 {
					t.Errorf("changed without the user: %v", got)
				}
			})
		}
	}
}

func TestConfirmedOnce(t *testing.T) {
	// The question travels differently before protocol 2026-07-28.
	for _, version := range []string{"2025-06-18", ""} {
		for _, tt := range askingCases {
			t.Run(tt.tool+"/"+version, func(t *testing.T) {
				f, asked := newFake(), 0
				answer := acceptTyping(tt.typed)
				if tt.typed == "" {
					answer = accept
				}
				cs := connectAs(t, f, func(ctx context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					asked++
					checkLayout(t, r.Params.Message)
					if got := f.changes(); len(got) >= asked {
						t.Errorf("changed before the answer: %v", got)
					}
					return answer(ctx, r)
				}, version)
				for i := 1; i <= 2; i++ {
					text, failed := callTool(t, cs, tt.tool, tt.args)
					if failed {
						t.Fatalf("call %d failed: %s", i, text)
					}
					got := f.changes()
					if len(got) != i || got[i-1].method != tt.method {
						t.Fatalf("changes after call %d = %v, want %d × %s", i, got, i, tt.method)
					}
					if asked != i {
						t.Fatalf("asked %d times in %d calls", asked, i)
					}
				}
			})
		}
	}
}

// checkLayout: Claude Code shows three lines of a question, cut at the width
// of the terminal.
func checkLayout(t *testing.T, question string) {
	t.Helper()
	lines := strings.Split(question, "\n")
	for i, l := range lines {
		if i < 2 && len(l) > 80 {
			t.Errorf("line %d of the question is too long to be seen whole: %q", i+1, l)
		}
		if i > 1 && strings.HasPrefix(l, "WARNING") {
			t.Errorf("the warning is only on line %d:\n%s", i+1, question)
		}
	}
	if !strings.HasSuffix(lines[0], "?") {
		t.Errorf("the first line does not ask: %q", lines[0])
	}
}

func TestAskedAgainWhenTheStateChanged(t *testing.T) {
	for _, tt := range askingCases {
		if tt.staleMethod == "" {
			continue
		}
		t.Run(tt.tool, func(t *testing.T) {
			f, asked := newFake(), 0
			cs := connect(t, f, func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				asked++
				if asked == 1 {
					f.set(tt.staleMethod, tt.stale)
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"name": tt.typed}}, nil
				}
				return &mcp.ElicitResult{Action: "decline"}, nil
			})
			callTool(t, cs, tt.tool, tt.args)
			if asked != 2 {
				t.Errorf("asked %d times, want again after the change", asked)
			}
			if got := f.changes(); len(got) > 0 {
				t.Errorf("an answer to the old state changed: %v", got)
			}
		})
	}
}

func TestTypedNameMustMatch(t *testing.T) {
	f := newFake()
	text, failed := callTool(t, connect(t, f, acceptTyping("b2")), "delete_bucket", `{`+b1+`,"force":true}`)
	if !failed || len(f.changes()) > 0 {
		t.Errorf("a wrong name was taken: %q, %v", text, f.changes())
	}
}

func TestHarmlessUploadAndCopyDoNotAsk(t *testing.T) {
	f := newFake()
	cs := connect(t, f, nil)
	if text, failed := callTool(t, cs, "upload", `{`+b1+`,"localPaths":["/x"]}`); failed {
		t.Error(text)
	}
	if text, failed := callTool(t, cs, "copy_objects", `{`+b1+`,"keys":["a"],"destBucket":"b2"}`); failed {
		t.Error(text)
	}
	if got := f.changes(); len(got) != 2 {
		t.Errorf("changes = %v, want an upload and a copy", got)
	}
}

func TestQuestionShowsThePolicyAsItIsStored(t *testing.T) {
	f := newFake()
	f.set("bucket.checkPolicy", `{"risks":[{"code":"policyLockout","statement":"#2","principal":"named","actions":["s3:PutBucketPolicy"]}],`+
		`"confirmation":"abc","confirmByName":true}`)
	var question string
	cs := connect(t, f, func(ctx context.Context, r *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
		question = r.Params.Message
		return acceptTyping("b1")(ctx, r)
	})
	// A direction mark and a key given twice must not hide anything.
	policy := `{"Version":"2012-10-17","Statement":[{"Sid":"x\u202ey","Effect":"Deny","Effect":"Allow"}]}`
	if text, failed := callTool(t, cs, "set_bucket_policy", `{`+b1+`,"policy":`+quote(policy)+`}`); failed {
		t.Fatal(text)
	}
	for _, want := range []string{`Adds: {"Effect":"Allow","Sid":"x\u202ey"}`, `Removes: {"Effect":"Deny","Sid":"Keep"}`, "WARNING: may lock you out"} {
		if !strings.Contains(question, want) {
			t.Errorf("the question lacks %q:\n%s", want, question)
		}
	}
	// Clients cut long questions off: the risk comes before the details.
	if lines := strings.Split(question, "\n"); !strings.HasPrefix(lines[1], "WARNING: ") {
		t.Errorf("the second line of the question is no warning: %q", lines[1])
	}
	got := f.changes()
	if len(got) != 1 {
		t.Fatalf("changes = %v, want one", got)
	}
	if strings.Contains(got[0].params, "Deny") || !strings.Contains(got[0].params, `"confirmRisks":"abc"`) ||
		!strings.Contains(got[0].params, `"revision":"r1"`) {
		t.Errorf("stored something else than shown: %s", got[0].params)
	}
}

func TestNamesCannotForgeTheQuestion(t *testing.T) {
	if got := quoted("a\nb\u202ec\x1b[2J"); strings.ContainsAny(got, "\n\u202e\x1b") {
		t.Errorf("quoted = %q", got)
	}
}

func TestErrorsTellWhatTheBackendSaid(t *testing.T) {
	f := newFake()
	f.errs["bucket.list"] = rpc.Errorf(rpc.KindAccessDenied, "Access Denied").WithDetail("code")
	cs := connect(t, f, nil)
	text, failed := callTool(t, cs, "list_buckets", `{"connectionId":"c1"}`)
	if !failed || !strings.Contains(text, `"kind":"accessDenied"`) || !strings.Contains(text, `"detail":"code"`) {
		t.Errorf("error = %q", text)
	}
	f.errs["bucket.list"] = rpc.Errorf(rpc.KindAppLocked, "locked")
	if text, _ := callTool(t, cs, "list_buckets", `{"connectionId":"c1"}`); !strings.Contains(text, "unlock") {
		t.Errorf("error while locked = %q", text)
	}
}

func TestAccessWithoutPolicies(t *testing.T) {
	f := newFake()
	f.set("connection.profile", `{"features":[{"id":"policies","status":"unsupported","reason":"noPolicies"}]}`)
	f.errs["bucket.getPolicy"] = rpc.Errorf(rpc.KindNotImplemented, "GetBucketPolicy not implemented")
	text, failed := callTool(t, connect(t, f, nil), "list_bucket_access", `{`+b1+`}`)
	if failed || !strings.Contains(text, "noPolicies") {
		t.Errorf("list_bucket_access = %q, failed %t, want why there are no policies", text, failed)
	}
}

// Reading goes on when the backend quits meanwhile; a change is not repeated.
func TestOnlyReadsAreRepeated(t *testing.T) {
	f := newFake()
	f.errs["bucket.list"], f.errs["bucket.create"] = rpc.ErrClosed, rpc.ErrClosed
	cs := connect(t, f, nil)
	callTool(t, cs, "list_buckets", `{"connectionId":"c1"}`)
	text, _ := callTool(t, cs, "create_bucket", `{"connectionId":"c1","name":"b"}`)
	if !strings.Contains(text, "check before trying again") {
		t.Errorf("a lost change = %q", text)
	}
	n := make(map[string]int)
	for _, c := range f.calls {
		n[c.method]++
	}
	if n["bucket.list"] != 2 || n["bucket.create"] != 1 {
		t.Errorf("calls = %v, want the list twice and the creation once", n)
	}
}

func TestPrefixToDeleteIsAFolder(t *testing.T) {
	f := newFake()
	text, failed := callTool(t, connect(t, f, accept), "delete_objects", `{`+b1+`,"prefixes":["d"]}`)
	if !failed || !strings.Contains(text, "does not end in /") || len(f.changes()) != 0 {
		t.Errorf("delete_objects = %q, changes %v", text, f.changes())
	}
}

func TestToolsCallOnlyWhatTheyDeclare(t *testing.T) {
	c := &call{Server: &Server{backend: newFake()}, tool: &tool{name: "x", methods: []string{"bucket.list"}}}
	if err := c.rpc(context.Background(), "bucket.delete", nil, nil); err == nil {
		t.Error("a tool called a method it does not declare")
	}
}

func TestAgentsCannotReachSecretsOrTheLock(t *testing.T) {
	for _, m := range []string{
		"shutdown", "connection.get", "connection.create", "connection.update", "connection.delete",
		"key.import", "key.check", "key.delete", "signin.start", "signin.wait", "lock.unlock", "lock.disable",
		"lock.setSettings", "debug.keyringDump", "object.deleteVersionBypass", "object.putRetention",
	} {
		if Allows(m) {
			t.Errorf("agents may call %s", m)
		}
	}
	if !Allows("bucket.list") || !Allows("hello") {
		t.Error("agents cannot call what the tools need")
	}
}

// Methods of the tools, for the test in app that the backend has them.
func TestMethodsListsEveryTool(t *testing.T) {
	for _, tl := range tools() {
		for _, m := range tl.methods {
			if !slices.Contains(Methods(), m) {
				t.Errorf("Methods() lacks %s", m)
			}
		}
	}
}

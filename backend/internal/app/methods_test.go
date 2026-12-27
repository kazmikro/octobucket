package app

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/conn"
	"octobucket/backend/internal/creds"
	"octobucket/backend/internal/mcp"
	"octobucket/backend/internal/provider/builtin"
	"octobucket/backend/internal/rpc"
	"octobucket/backend/internal/source"
)

var (
	frontendDir = filepath.Join("..", "..", "..", "frontend")
	// The macOS client (Swift package): its sources, and Api.swift, the one
	// file of it that names methods besides the lifecycle of BackendProcess.
	swiftSources = filepath.Join("..", "..", "..", "macos", "Sources")
	swiftApi     = filepath.Join(swiftSources, "OctoKit", "Api.swift")
	// Swift: backend.call("bucket.list", …), client.call("shutdown", …),
	// call(client, "hello", …).
	swiftMethodRe = regexp.MustCompile(`\bcall\(\s*(?:client,\s*)?"([a-z][^"]*)"`)
	// Api.qml: function bucketList(params, done) { return Backend.call("bucket.list", … }
	qmlMethodRe = regexp.MustCompile(`Backend\.call\("([^"]+)"`)
	// C++: b->call(u"job.list"_s, …), and the method() of the paged models.
	cppMethodRe = regexp.MustCompile(`u"([a-z]+\.[A-Za-z]+)"_s`)
)

// registeredMethods are the methods of a release backend (no -debug-api).
func registeredMethods(t *testing.T) []string { return methodsOf(t, false) }

// methodsOf are the methods of a backend with or without -debug-api (and
// then with the in-memory keyring of the tests), the methods of the kinds
// included.
func methodsOf(t *testing.T, debug bool) []string {
	t.Helper()
	srv := rpc.NewServer(io.Discard)
	RegisterSystem(srv, Options{Debug: debug})
	reg := builtin.Registry()
	if debug {
		reg = builtin.DebugRegistry()
	}
	m, err := conn.Open(t.TempDir(), creds.NewMemory(), reg)
	if err != nil {
		t.Fatalf("conn.Open: %v", err)
	}
	if err := reg.Start(source.Env{Conns: m}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	a := &App{srv: srv, providers: reg, conns: m}
	if debug {
		a.memory = creds.NewMemory()
	}
	if err := a.register(debug); err != nil {
		t.Fatalf("register: %v", err)
	}
	return srv.Methods()
}

// releaseMethods is every method a release backend answers: moving a handler
// to another package must neither lose nor rename one (docs/rpc.md, Api.qml).
// Removing or renaming a method after a release also needs a new
// rpc.ProtocolVersion (docs/rpc.md, "When the version changes").
var releaseMethods = []string{
	"app.activity",
	"bucket.abortUploads", "bucket.addKeyGrant", "bucket.cancelEmpty", "bucket.checkKeyGrant",
	"bucket.checkLifecycleRule", "bucket.checkName",
	"bucket.checkObjectLockDefault", "bucket.checkPolicy", "bucket.create", "bucket.delete", "bucket.deleteLifecycle",
	"bucket.deletePolicy", "bucket.emptyState", "bucket.getLifecycle", "bucket.getObjectLock",
	"bucket.getPolicy", "bucket.info", "bucket.keyGrants", "bucket.list", "bucket.listUploads",
	"bucket.planAbortUploads", "bucket.policyTemplates", "bucket.putLifecycle", "bucket.putPolicy",
	"bucket.removeKeyGrant", "bucket.scheduleEmpty",
	"bucket.setObjectLockDefault", "bucket.setVersioning",
	"connection.create", "connection.delete", "connection.get", "connection.keyedObjects",
	"connection.list", "connection.profile", "connection.test", "connection.update",
	"copy.cancel", "copy.check", "copy.list", "copy.start",
	"encryption.check", "encryption.find", "encryption.scan.cancel", "encryption.scan.list",
	"encryption.scan.start", "encryption.summary", "encryption.verify",
	"hello",
	"job.cancel", "job.create", "job.defaults", "job.delete", "job.dryRun", "job.get", "job.list",
	"job.run", "job.update", "job.validate",
	"key.check", "key.clearDefault", "key.defaults", "key.delete", "key.import", "key.list",
	"key.rename", "key.setDefault",
	"local.stat",
	"lock.disable", "lock.lock", "lock.profile", "lock.setSettings", "lock.state", "lock.trigger",
	"lock.unlock",
	"object.checkFolderName", "object.checkList", "object.checkRetention", "object.count",
	"object.createFolder", "object.delete",
	"object.deleteVersion", "object.deleteVersionBypass", "object.exportList", "object.getRetention",
	"object.head",
	"object.list", "object.listDeleted", "object.listVersions", "object.promoteVersion",
	"object.putRetention", "object.restore", "object.setLegalHold",
	"ping",
	"provider.list", "provider.profile", "provider.resolve",
	"rclone.info",
	"shutdown",
	"signin.cancel", "signin.complete", "signin.start", "signin.wait",
	"transfer.cancel", "transfer.clearFinished", "transfer.download", "transfer.downloadFolder",
	"transfer.list", "transfer.upload",
}

var debugOnlyMethods = []string{
	"debug.jobPid", "debug.keyringDump", "debug.panic", "debug.revokeSignIns", "debug.setUnlockResult",
	"debug.signInRefreshes", "debug.sleep",
}

func TestRegisteredMethodsSnapshot(t *testing.T) {
	debug := slices.Sorted(slices.Values(append(slices.Clone(releaseMethods), debugOnlyMethods...)))
	tests := []struct {
		name      string
		giveDebug bool
		want      []string
	}{
		{"release", false, releaseMethods},
		{"debug", true, debug},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, methodsOf(t, tt.giveDebug)); diff != "" {
				t.Errorf("registered methods mismatch (-want +got):\n%s\n"+
					"a removed or renamed method after a release needs a new rpc.ProtocolVersion, "+
					"in Go, in backendprocess.h, in BackendProcess.swift and in docs/rpc.md", diff)
			}
		})
	}
}

var (
	cppProtocolRe   = regexp.MustCompile(`ProtocolVersion = (\d+);`)
	swiftProtocolRe = regexp.MustCompile(`static let protocolVersion = (\d+)`)
	docProtocolRe   = regexp.MustCompile(`Protocol version: \*\*(\d+)\*\*`)
)

func TestProtocolVersionsAgree(t *testing.T) {
	tests := []struct {
		giveFile string
		giveRe   *regexp.Regexp
	}{
		{filepath.Join(frontendDir, "src", "backendprocess.h"), cppProtocolRe},
		{filepath.Join(swiftSources, "OctoRPC", "BackendProcess.swift"), swiftProtocolRe},
		{filepath.Join("..", "..", "..", "docs", "rpc.md"), docProtocolRe},
	}
	want := strconv.Itoa(rpc.ProtocolVersion)
	for _, tt := range tests {
		t.Run(filepath.Base(tt.giveFile), func(t *testing.T) {
			b, err := os.ReadFile(tt.giveFile)
			if err != nil {
				t.Fatalf("os.ReadFile(%s): %v", tt.giveFile, err)
			}
			m := tt.giveRe.FindSubmatch(b)
			if m == nil {
				t.Fatalf("%s: no protocol version found by %s", tt.giveFile, tt.giveRe)
			}
			if got := string(m[1]); got != want {
				t.Errorf("%s protocol version = %s, want %s (rpc.ProtocolVersion)", tt.giveFile, got, want)
			}
		})
	}
}

func methodsIn(t *testing.T, re *regexp.Regexp, files ...string) map[string]string {
	t.Helper()
	found := make(map[string]string)
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", f, err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			found[m[1]] = filepath.Base(f)
		}
	}
	return found
}

func TestFrontendCallsRegisteredMethods(t *testing.T) {
	registered := registeredMethods(t)
	qml := methodsIn(t, qmlMethodRe, filepath.Join(frontendDir, "qml", "Api.qml"))
	if len(qml) == 0 {
		t.Fatalf("no methods found in Api.qml")
	}
	cppFiles, err := filepath.Glob(filepath.Join(frontendDir, "src", "*.cpp"))
	if err != nil || len(cppFiles) == 0 {
		t.Fatalf("filepath.Glob(src/*.cpp) = %v, %v; want files", cppFiles, err)
	}
	cpp := methodsIn(t, cppMethodRe, cppFiles...)
	swift := methodsIn(t, swiftMethodRe, swiftFiles(t)...)
	if _, ok := swift["object.list"]; !ok {
		t.Fatalf("object.list not found in the Swift sources: is %s still right?", swiftMethodRe)
	}
	for _, found := range []map[string]string{qml, cpp, swift} {
		for m, file := range found {
			if !slices.Contains(registered, m) {
				t.Errorf("%s calls %q, which the backend does not register", file, m)
			}
		}
	}
}

func TestAgentToolsCallRegisteredMethods(t *testing.T) {
	registered := registeredMethods(t)
	for _, m := range mcp.Methods() {
		if !slices.Contains(registered, m) {
			t.Errorf("the MCP tools call %q, which the backend does not register", m)
		}
	}
}

// QML calls the backend only through Api.qml, so the test above sees every
// method it uses.
func TestQMLCallsThroughApi(t *testing.T) {
	files, err := filepath.Glob(filepath.Join(frontendDir, "qml", "*.qml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("filepath.Glob(qml/*.qml) = %v, %v; want files", files, err)
	}
	js, _ := filepath.Glob(filepath.Join(frontendDir, "qml", "*.js"))
	for _, f := range append(files, js...) {
		if filepath.Base(f) == "Api.qml" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", f, err)
		}
		if strings.Contains(string(b), "Backend.call(") {
			t.Errorf("%s calls Backend.call directly; add the method to Api.qml", filepath.Base(f))
		}
	}
}

// The macOS client calls the backend only through Api.swift (and the
// lifecycle in OctoRPC), so the test above sees every method it uses.
func TestSwiftCallsThroughApi(t *testing.T) {
	for _, f := range swiftFiles(t) {
		if f == swiftApi || filepath.Base(filepath.Dir(f)) == "OctoRPC" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("os.ReadFile(%s): %v", f, err)
		}
		if swiftMethodRe.Match(b) {
			t.Errorf("%s calls the backend directly; add the method to Api.swift", f)
		}
	}
}

func swiftFiles(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(swiftSources, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(p, ".swift") {
			files = append(files, p)
		}
		return err
	})
	if err != nil || len(files) == 0 {
		t.Fatalf("Swift sources in %s: %v, %v; want files", swiftSources, files, err)
	}
	return files
}

//go:build integration

package itest

import (
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// What only SFTP has, through the backend: trust in the server's host key
// on first use, logins with a password or keys, and the files rclone needs
// for a run.

func TestSFTP_ConnectionLifecycle(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	id := b.CreateSFTPConnection(t, e, e.A)
	var c Connection
	if err := b.Call(Ctx(t), "connection.get", map[string]any{"id": id}, &c); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	host, port := splitAddr(t, e.A)
	if c.Kind != "sftp" || c.Summary != e.User+"@"+e.A || !cmp.Equal(c.Secrets, []string{"password"}) {
		t.Errorf("connection.get() = %+v, want kind sftp, summary %s@%s and the password stored", c, e.User, e.A)
	}
	hostKey, _ := c.Settings["hostKey"].(map[string]any)
	if c.Settings["host"] != host || c.Settings["port"] != float64(port) ||
		hostKey["fingerprint"] != e.Fingerprint(t, "host_a_ed25519") {
		t.Errorf("connection.get() settings = %v, want the host, port and the fingerprint of the pinned key", c.Settings)
	}
	var p profile
	if err := b.Call(Ctx(t), "connection.profile", map[string]any{"connectionId": id}, &p); err != nil {
		t.Fatalf("connection.profile: %v", err)
	}
	if p.Addressing != "paths" {
		t.Errorf("connection.profile().addressing = %q, want paths", p.Addressing)
	}
	var tested struct {
		BucketCount *int `json:"bucketCount"`
		Profile     struct {
			Kind string `json:"kind"`
		} `json:"profile"`
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": id}, &tested); err != nil {
		t.Fatalf("connection.test: %v", err)
	}
	if tested.BucketCount != nil || tested.Profile.Kind != "sftp" {
		t.Errorf("connection.test() = %+v, want no bucket count and kind sftp", tested)
	}

	bad := e.ConnInput(t, "bad", e.A)
	Settings(bad)["host"], Settings(bad)["port"] = "sftp://x/y", 70000
	delete(Settings(bad), "user")
	delete(bad, "secrets")
	var resolved struct {
		FieldErrors []fieldErrorView `json:"fieldErrors"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": bad}, &resolved); err != nil {
		t.Fatalf("provider.resolve(bad): %v", err)
	}
	want := []fieldErrorView{{"host", "hostInvalid"}, {"port", "portInvalid"}, {"user", "userRequired"},
		{"password", "passwordOrKeyRequired"}}
	if diff := cmp.Diff(want, resolved.FieldErrors); diff != "" {
		t.Errorf("provider.resolve(bad) mismatch (-want +got):\n%s", diff)
	}
	if err := b.Call(Ctx(t), "connection.delete", map[string]any{"id": id}, nil); err != nil {
		t.Fatalf("connection.delete: %v", err)
	}
}

// The first test is refused before the login with the host key to trust;
// accepted, the connection works. The fingerprint is the backend's, not the
// one a client sends.
func TestSFTP_TrustOnFirstUse(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	b.TrackSecret(e.Pass)
	draft := e.ConnInput(t, "first", e.A)
	delete(Settings(draft), "hostKey")

	code, params := untrusted(t, "connection.test(no pin)",
		b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft}, nil))
	presented := pinOf(t, params)
	if code != "identityUnknown" || presented.Fingerprint != e.Fingerprint(t, "host_a_ed25519") {
		t.Fatalf("connection.test(no pin) = %s %+v, want identityUnknown with the Ed25519 key of sftp-a", code, presented)
	}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft, &c); err != nil {
		t.Fatalf("connection.create(no pin): %v", err)
	}
	if code, _ := untrusted(t, "object.list(no pin)", b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": c.ID, "prefix": ""}, nil)); code != "identityUnknown" {
		t.Errorf("object.list(no pin) = %s, want identityUnknown", code)
	}

	forged := presented
	forged.Fingerprint = "SHA256:forged"
	Settings(draft)["hostKey"] = forged
	var resolved struct {
		Settings struct {
			HostKey pin `json:"hostKey"`
		} `json:"settings"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft}, &resolved); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if resolved.Settings.HostKey != presented {
		t.Errorf("provider.resolve() hostKey = %+v, want %+v", resolved.Settings.HostKey, presented)
	}
	update := map[string]any{"id": c.ID, "name": "first", "provider": "sftpserver", "settings": Settings(draft)}
	if err := b.Call(Ctx(t), "connection.update", update, nil); err != nil {
		t.Fatalf("connection.update(pin): %v", err)
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil); err != nil {
		t.Fatalf("connection.test(pinned): %v", err)
	}
	if err := b.Call(Ctx(t), "object.list", map[string]any{"connectionId": c.ID, "prefix": ""}, nil); err != nil {
		t.Errorf("object.list(pinned) = %v", err)
	}
}

// A server presenting another key than the pinned one is refused by every
// method that reaches it, with both fingerprints: another Ed25519 key, or
// no key of the pinned type at all (the RSA key of sftp-a at sftp-b). A job
// run in the background keeps the code as its detail.
func TestSFTP_IdentityChanged(t *testing.T) {
	e := LoadSFTPEnv(t)
	for _, pinned := range []string{"host_a_ed25519", "host_a_rsa"} {
		t.Run(pinned, func(t *testing.T) {
			b := StartBackend(t)
			b.TrackSecret(e.Pass)
			in := e.ConnInput(t, "changed", e.B)
			Settings(in)["hostKey"] = e.HostKey(t, pinned)
			var c Connection
			if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
				t.Fatalf("connection.create: %v", err)
			}
			code, params := untrusted(t, "connection.test(changed)",
				b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil))
			if code != "identityChanged" || params["pinned"] != e.Fingerprint(t, pinned) ||
				params["presented"] != e.Fingerprint(t, "host_b_ed25519") || params["pin"] != nil {
				t.Errorf("connection.test(changed) = %s %v, want identityChanged from %s to the Ed25519 key of sftp-b",
					code, params, pinned)
			}
			copyJob := b.createJob(t, "to changed", "copy", local(t.TempDir()), ftpEP(c.ID, "in"), nil)
			small := filepath.Join(t.TempDir(), "a.txt")
			writeFile(t, small, "a")
			for _, call := range []struct {
				method string
				params map[string]any
			}{
				{"object.list", map[string]any{"connectionId": c.ID, "prefix": ""}},
				{"transfer.download", map[string]any{"connectionId": c.ID, "key": "a.txt", "folder": t.TempDir()}},
				{"transfer.upload", map[string]any{"connectionId": c.ID, "prefix": "", "localPath": small}},
				{"job.dryRun", map[string]any{"id": copyJob.ID}},
			} {
				if code, _ := untrusted(t, call.method+"(changed)", b.Call(Ctx(t), call.method, call.params, nil)); code != "identityChanged" {
					t.Errorf("%s(changed) = %s, want identityChanged", call.method, code)
				}
			}
			if got := b.runJob(t, copyJob.ID, time.Minute); got.Run.State != "failed" || got.Run.Detail != "identityChanged" {
				t.Errorf("job.run(changed) = %+v, want failed with detail identityChanged", got.Run)
			}
		})
	}
}

// A password, keys in the formats OpenSSH writes, with and without a
// passphrase, typed in or taken from a file; what is wrong is named on its
// field, a refused login is an auth error.
func TestSFTP_Logins(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	b.TrackSecret(e.Pass)
	b.TrackSecret(e.KeyPass)
	keyText := func(name string) string {
		data, err := os.ReadFile(e.ClientKey(name))
		if err != nil {
			t.Fatal(err)
		}
		b.TrackSecret(strings.TrimSpace(string(data)))
		return string(data)
	}
	draft := func(secrets map[string]any, files map[string]any) map[string]any {
		in := e.ConnInput(t, "login", e.A)
		in["secrets"] = secrets
		if files != nil {
			in["files"] = files
		}
		return in
	}
	tests := []struct {
		name       string
		give       map[string]any
		wantKind   string
		wantDetail string
	}{
		{name: "password", give: draft(map[string]any{"password": e.Pass}, nil)},
		{name: "key", give: draft(map[string]any{"privateKey": keyText("client_ed25519")}, nil)},
		{name: "key with passphrase", give: draft(map[string]any{"privateKey": keyText("client_ed25519_pass"),
			"passphrase": e.KeyPass}, nil)},
		{name: "pem key from a file", give: draft(map[string]any{}, map[string]any{"privateKey": e.ClientKey("client_rsa_pem")})},
		{name: "encrypted pem key from a file", give: draft(map[string]any{"passphrase": e.KeyPass},
			map[string]any{"privateKey": e.ClientKey("client_ecdsa_pem_pass")})},
		{name: "passphrase missing", give: draft(map[string]any{"privateKey": keyText("client_ed25519_pass")}, nil),
			wantKind: rpc.KindValidation, wantDetail: "passphraseRequired"},
		{name: "passphrase wrong", give: draft(map[string]any{"privateKey": keyText("client_ed25519_pass"),
			"passphrase": "wrong"}, nil), wantKind: rpc.KindValidation, wantDetail: "passphraseWrong"},
		{name: "not a key", give: draft(map[string]any{}, map[string]any{"privateKey": e.ClientKey("client_ed25519.pub")}),
			wantKind: rpc.KindValidation, wantDetail: "privateKeyInvalid"},
		{name: "wrong password", give: draft(map[string]any{"password": "wrong"}, nil), wantKind: rpc.KindAuth},
		{name: "nothing to log in with", give: draft(map[string]any{}, nil),
			wantKind: rpc.KindValidation, wantDetail: "passwordOrKeyRequired"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": tt.give}, nil)
			if tt.wantKind == "" {
				if err != nil {
					t.Fatalf("connection.test() = %v", err)
				}
				return
			}
			expectDetail(t, "connection.test()", err, tt.wantKind, tt.wantDetail)
		})
	}

	// Taken from a file, the key is stored as its content; the saved
	// connection logs in with it.
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft(map[string]any{"passphrase": e.KeyPass},
		map[string]any{"privateKey": e.ClientKey("client_ed25519_pass")}), &c); err != nil {
		t.Fatalf("connection.create(key from a file): %v", err)
	}
	var dump map[string]string
	if err := b.Call(Ctx(t), "debug.keyringDump", nil, &dump); err != nil {
		t.Fatalf("debug.keyringDump: %v", err)
	}
	if dump[c.ID+"/privateKey"] != keyText("client_ed25519_pass") || dump[c.ID+"/passphrase"] != e.KeyPass {
		t.Errorf("keyring of the connection = %d bytes of key, want the content of the file and the passphrase",
			len(dump[c.ID+"/privateKey"]))
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil); err != nil {
		t.Fatalf("connection.test(saved key): %v", err)
	}
	// An update with a wrong passphrase alone cannot be checked against the
	// stored key before the test, which names it.
	update := draft(map[string]any{"passphrase": "wrong"}, nil)
	update["id"] = c.ID
	delete(Secrets(update), "password")
	if err := b.Call(Ctx(t), "connection.update", update, nil); err != nil {
		t.Fatalf("connection.update(passphrase): %v", err)
	}
	expectDetail(t, "connection.test(stored key, wrong passphrase)",
		b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil), rpc.KindValidation, "passphraseWrong")
}

// The root folder of a connection is where its paths start.
func TestSFTP_RootFolder(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	f := e.sftpFiles(t, e.A)
	dir := ftpScratch(t, f)
	ftpPut(t, f, dir+"/inside/a.txt", "a")
	home := e.Home
	in := e.ConnInput(t, "rooted", e.A)
	Settings(in)["root"] = home + "/" + dir + "/"
	b.TrackSecret(e.Pass)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create(root): %v", err)
	}
	if c.Settings["root"] != home+"/"+dir || c.Summary != e.User+"@"+e.A+home+"/"+dir {
		t.Errorf("connection.create(root) = %v %q, want the root without a trailing slash", c.Settings, c.Summary)
	}
	if prefixes, _ := b.ftpList(t, c.ID, ""); !cmp.Equal(prefixes, []string{"inside/"}) {
		t.Errorf("object.list(root) = %v, want inside/", prefixes)
	}
	Settings(in)["root"] = home + "/" + dir + "/missing"
	expectDetail(t, "connection.test(missing root)",
		b.Call(Ctx(t), "connection.test", map[string]any{"draft": in}, nil), rpc.KindNotFound, "rootNotFound")
	Settings(in)["root"] = home + "/" + dir + "/inside/../inside"
	expectDetail(t, "connection.create(root with ..)", b.Call(Ctx(t), "connection.create", in, nil),
		rpc.KindValidation, "rootParentFolder")
}

// A job's remote gets the known hosts and the key as files of the run,
// written only the user can read and gone after the run: a connection that
// logs in with a key alone syncs, so rclone had the key.
func TestSFTP_JobGetsItsFilesForTheRun(t *testing.T) {
	e := LoadSFTPEnv(t)
	tmp := t.TempDir()
	b := StartBackend(t, "TMPDIR="+tmp)
	key, err := os.ReadFile(e.ClientKey("client_ed25519_pass"))
	if err != nil {
		t.Fatal(err)
	}
	b.TrackSecret(strings.TrimSpace(string(key)))
	b.TrackSecret(e.KeyPass)
	f := e.sftpFiles(t, e.A)
	dir := ftpScratch(t, f)
	in := e.ConnInput(t, "keyed", e.A)
	in["secrets"] = map[string]any{"privateKey": string(key), "passphrase": e.KeyPass}
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", in, &c); err != nil {
		t.Fatalf("connection.create(key): %v", err)
	}
	src := t.TempDir()
	writeFile(t, filepath.Join(src, "big.bin"), strings.Repeat("x", 3<<20))
	j := b.createJob(t, "keyed", "copy", local(src), ftpEP(c.ID, dir), map[string]any{"bwLimitMBps": 1})
	if err := b.Call(Ctx(t), "job.run", map[string]string{"id": j.ID}, nil); err != nil {
		t.Fatalf("job.run: %v", err)
	}
	var seen map[string]string
	waitFor(t, 30*time.Second, func() bool {
		dirs, _ := filepath.Glob(filepath.Join(tmp, "octobucket-run-*"))
		if len(dirs) != 1 {
			return false
		}
		seen = make(map[string]string)
		_ = filepath.WalkDir(dirs[0], func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			seen[d.Name()] = string(data)
			if fi, err := d.Info(); err == nil && runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
				t.Errorf("mode of %s = %v, want 0600", d.Name(), fi.Mode().Perm())
			}
			return nil
		})
		return len(seen) == 2
	})
	host, port := splitAddr(t, e.A)
	pinned := strings.Fields(e.HostKey(t, "host_a_ed25519")["value"].(string))
	wantHosts := "[" + host + "]:" + strconv.Itoa(port) + " " + pinned[0] + " " + pinned[1] + "\n"
	if seen["DST_KNOWN_HOSTS_FILE"] != wantHosts || seen["DST_KEY_FILE"] != string(key) {
		t.Errorf("files of the run = %d entries (known hosts %q), want the pinned key of %s and the client key",
			len(seen), seen["DST_KNOWN_HOSTS_FILE"], e.A)
	}
	if got := b.waitJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run() = %+v, want done", got.Run)
	}
	if left, _ := filepath.Glob(filepath.Join(tmp, "octobucket-run-*")); len(left) != 0 {
		t.Errorf("folders of runs after the run = %v, want none", left)
	}
	if got := ftpGet(t, f, dir+"/big.bin"); len(got) != 3<<20 {
		t.Errorf("big.bin on the server = %d bytes, want %d", len(got), 3<<20)
	}
}

// A changed password drops what the backend keeps of the connection: the
// sessions logged in with the old one are not used again.
func TestSFTP_UpdateDropsSessions(t *testing.T) {
	e := LoadSFTPEnv(t)
	b := StartBackend(t)
	id := b.CreateSFTPConnection(t, e, e.A)
	list := func() error {
		return b.Call(Ctx(t), "object.list", map[string]any{"connectionId": id, "prefix": ""}, nil)
	}
	if err := list(); err != nil {
		t.Fatalf("object.list: %v", err)
	}
	update := e.ConnInput(t, "sftp-"+e.A, e.A)
	update["id"] = id
	Secrets(update)["password"] = "not-the-password"
	if err := b.Call(Ctx(t), "connection.update", update, nil); err != nil {
		t.Fatalf("connection.update(password): %v", err)
	}
	expectKind(t, "object.list(changed password)", list(), rpc.KindAuth)
	Secrets(update)["password"] = e.Pass
	if err := b.Call(Ctx(t), "connection.update", update, nil); err != nil {
		t.Fatalf("connection.update(password back): %v", err)
	}
	if err := list(); err != nil {
		t.Errorf("object.list(password back) = %v", err)
	}
}

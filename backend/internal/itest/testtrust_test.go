//go:build integration

package itest

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"octobucket/backend/internal/rpc"
)

// Trust on first use on testtrust (offered with -debug-api only): the
// identity of the folder is a file in it, made on the first check. Nothing
// reaches a connection until its pin matches; no stand needed.

type pin struct {
	Value       string `json:"value"`
	Fingerprint string `json:"fingerprint"`
}

// untrusted returns the code and params of an untrusted error, failing on
// any other error.
func untrusted(t *testing.T, call string, err error) (string, map[string]any) {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) || re.Kind() != rpc.KindUntrusted {
		t.Fatalf("%s = %v, want an untrusted error", call, err)
	}
	if re.Data.Field != "hostKey" {
		t.Errorf("%s field = %q, want hostKey", call, re.Data.Field)
	}
	return re.Data.Detail, re.Data.Params
}

// pinOf reads params.pin of an untrusted error.
func pinOf(t *testing.T, params map[string]any) pin {
	t.Helper()
	m, ok := params["pin"].(map[string]any)
	if !ok {
		t.Fatalf("params = %v, want a pin", params)
	}
	p := pin{Value: m["value"].(string), Fingerprint: m["fingerprint"].(string)}
	if p.Value == "" || !strings.HasPrefix(p.Fingerprint, "SHA256:") {
		t.Fatalf("pin = %+v, want a value and a SHA256 fingerprint", p)
	}
	return p
}

func TestTesttrust_PinOnFirstUse(t *testing.T) {
	b := StartBackend(t)
	root := t.TempDir()
	settings := func(p *pin) map[string]any {
		s := map[string]any{"root": root}
		if p != nil {
			s["hostKey"] = *p
		}
		return s
	}
	draft := func(p *pin) map[string]any {
		return map[string]any{"name": "trusted", "provider": "testtrust", "settings": settings(p)}
	}

	// Unknown: the test refuses and offers the pin; so does every data method.
	code, params := untrusted(t, "connection.test(no pin)",
		b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft(nil)}, nil))
	if code != "identityUnknown" {
		t.Fatalf("connection.test(no pin) = %s, want identityUnknown", code)
	}
	presented := pinOf(t, params)
	var c Connection
	if err := b.Call(Ctx(t), "connection.create", draft(nil), &c); err != nil {
		t.Fatalf("connection.create(no pin): %v", err)
	}
	if code, _ := untrusted(t, "object.list(no pin)", b.Call(Ctx(t), "object.list",
		map[string]any{"connectionId": c.ID, "prefix": ""}, nil)); code != "identityUnknown" {
		t.Errorf("object.list(no pin) = %s, want identityUnknown", code)
	}

	// Accepted with a fingerprint of the client's own: the backend computes it.
	forged := presented
	forged.Fingerprint = "SHA256:forged"
	var resolved struct {
		Settings struct {
			HostKey pin `json:"hostKey"`
		} `json:"settings"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft(&forged)}, &resolved); err != nil {
		t.Fatalf("provider.resolve: %v", err)
	}
	if resolved.Settings.HostKey != presented {
		t.Errorf("provider.resolve() hostKey = %+v, want %+v", resolved.Settings.HostKey, presented)
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": draft(&forged)}, nil); err != nil {
		t.Fatalf("connection.test(pinned): %v", err)
	}
	update := draft(&forged)
	update["id"] = c.ID
	if err := b.Call(Ctx(t), "connection.update", update, nil); err != nil {
		t.Fatalf("connection.update(pin): %v", err)
	}
	var saved struct {
		Settings struct {
			HostKey pin `json:"hostKey"`
		} `json:"settings"`
	}
	if err := b.Call(Ctx(t), "connection.get", map[string]any{"id": c.ID}, &saved); err != nil {
		t.Fatalf("connection.get: %v", err)
	}
	if saved.Settings.HostKey != presented {
		t.Errorf("connection.get() hostKey = %+v, want the recomputed %+v", saved.Settings.HostKey, presented)
	}

	// Trusted: the test, the browser, transfers and jobs (with the pin
	// handed to rclone as a temporary file) work.
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil); err != nil {
		t.Fatalf("connection.test(saved, pinned): %v", err)
	}
	up := filepath.Join(t.TempDir(), "up")
	writeTree(t, up, map[string]string{"a.txt": "alpha"})
	b.ftpUpload(t, c.ID, "in", up, "")
	if _, keys := b.ftpList(t, c.ID, "in/up/"); !cmp.Equal(keys, []string{"a.txt"}) {
		t.Errorf("object.list(in/up/) = %v, want a.txt", keys)
	}
	down := t.TempDir()
	j := b.createJob(t, "down", "copy", ftpEP(c.ID, "in"), local(down), nil)
	if got := b.runJob(t, j.ID, time.Minute); got.Run.State != "done" {
		t.Fatalf("job.run(copy from the pinned folder) = %+v", got.Run)
	}
	if diff := cmp.Diff(map[string]string{"up/a.txt": "alpha"}, localTree(t, down)); diff != "" {
		t.Errorf("local folder after the copy mismatch (-want +got):\n%s", diff)
	}

	// Changed: a hard refusal with both fingerprints and nothing to trust,
	// from the test and from the data methods alike.
	writeFile(t, filepath.Join(root, ".octo-identity"),
		"testtrust-ed25519 "+strings.Repeat("A", 43)+"=\n")
	code, params = untrusted(t, "connection.test(changed)",
		b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil))
	if code != "identityChanged" || params["pinned"] != presented.Fingerprint ||
		params["presented"] == presented.Fingerprint || params["pin"] != nil {
		t.Errorf("connection.test(changed) = %s %v, want identityChanged with both fingerprints, no pin", code, params)
	}
	for _, call := range []struct {
		method string
		params map[string]any
	}{
		{"object.list", map[string]any{"connectionId": c.ID, "prefix": ""}},
		{"transfer.download", map[string]any{"connectionId": c.ID, "key": "in/up/a.txt", "folder": t.TempDir()}},
		{"job.dryRun", map[string]any{"id": j.ID}},
	} {
		if code, _ := untrusted(t, call.method+"(changed)", b.Call(Ctx(t), call.method, call.params, nil)); code != "identityChanged" {
			t.Errorf("%s(changed) = %s, want identityChanged", call.method, code)
		}
	}

	// Replacing a pin takes two steps: forget it, then test and accept.
	forget := draft(nil)
	forget["id"] = c.ID
	if err := b.Call(Ctx(t), "connection.update", forget, nil); err != nil {
		t.Fatalf("connection.update(forget): %v", err)
	}
	code, params = untrusted(t, "connection.test(forgotten)",
		b.Call(Ctx(t), "connection.test", map[string]any{"id": c.ID}, nil))
	if again := pinOf(t, params); code != "identityUnknown" || again == presented {
		t.Errorf("connection.test(forgotten) = %s %+v, want identityUnknown with the new identity", code, again)
	}

	// A pin the kind cannot read is a problem of the field.
	bad := &pin{Value: "not an identity", Fingerprint: presented.Fingerprint}
	var withProblem struct {
		FieldErrors []fieldErrorView `json:"fieldErrors"`
	}
	if err := b.Call(Ctx(t), "provider.resolve", map[string]any{"draft": draft(bad)}, &withProblem); err != nil {
		t.Fatalf("provider.resolve(bad pin): %v", err)
	}
	if !cmp.Equal(withProblem.FieldErrors, []fieldErrorView{{Field: "hostKey", Reason: "pinInvalid"}}) {
		t.Errorf("provider.resolve(bad pin) = %+v, want pinInvalid on hostKey", withProblem.FieldErrors)
	}
	expectDetail(t, "connection.create(bad pin)", b.Call(Ctx(t), "connection.create", draft(bad), nil),
		rpc.KindValidation, "pinInvalid")
}

type fieldErrorView struct {
	Field  string `json:"field"`
	Reason string `json:"reason"`
}

//go:build integration

package itest

import (
	"testing"

	"octobucket/backend/internal/rpc"
)

// The TestFTP_ tests run the ftp kind through the backend process against the
// FTP test environment (deploy/ftp, make ftp-up).

// An FTP connection names places by paths from its root: the browser
// methods take no bucket.
func TestFTP_ProfileAddressing(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	id := b.CreateFTPConnection(t, e, e.A, "none")
	var p profile
	if err := b.Call(Ctx(t), "connection.profile", map[string]any{"connectionId": id}, &p); err != nil {
		t.Fatalf("connection.profile(ftp): %v", err)
	}
	if p.Addressing != "paths" {
		t.Errorf("connection.profile(ftp).addressing = %q, want paths", p.Addressing)
	}
}

func TestFTP_ConnectionLifecycle(t *testing.T) {
	e := LoadFTPEnv(t)
	b := StartBackend(t)
	b.TrackSecret(e.Pass)

	bad := e.ConnInput(t, "bad", e.A, "explicit")
	Settings(bad)["host"], Settings(bad)["port"] = "ftp://x/y", 0
	expectDetail(t, "connection.create(bad host)", b.Call(Ctx(t), "connection.create", bad, nil),
		rpc.KindValidation, "hostInvalid")
	dots := e.ConnInput(t, "dots", e.A, "explicit")
	Settings(dots)["root"] = "/data/other/../src"
	expectDetail(t, "connection.create(root with ..)", b.Call(Ctx(t), "connection.create", dots, nil),
		rpc.KindValidation, "rootParentFolder")

	for _, tt := range []struct {
		srv FTPServer
		tls string
	}{{e.A, "none"}, {e.A, "explicit"}, {e.A, "implicit"}, {e.B, "none"}} {
		id := b.CreateFTPConnection(t, e, tt.srv, tt.tls)
		var tested struct {
			BucketCount *int     `json:"bucketCount"`
			Warnings    []string `json:"warnings"`
			Profile     struct {
				Kind     string `json:"kind"`
				Features []struct {
					ID     string `json:"id"`
					Status string `json:"status"`
				} `json:"features"`
			} `json:"profile"`
		}
		if err := b.Call(Ctx(t), "connection.test", map[string]any{"id": id}, &tested); err != nil {
			t.Fatalf("connection.test(%s %s): %v", tt.srv.Addr, tt.tls, err)
		}
		if tested.BucketCount != nil || tested.Profile.Kind != "ftp" {
			t.Errorf("connection.test(%s %s) = %+v, want no bucket count and kind ftp", tt.srv.Addr, tt.tls, tested)
		}
	}

	wrong := e.ConnInput(t, "wrong", e.A, "explicit")
	Secrets(wrong)["password"] = "not-the-password"
	expectKind(t, "connection.test(wrong password)",
		b.Call(Ctx(t), "connection.test", map[string]any{"draft": wrong}, nil), rpc.KindAuth)

	noCA := e.ConnInput(t, "noca", e.A, "explicit")
	delete(Settings(noCA), "caCert")
	expectKind(t, "connection.test(unknown CA)",
		b.Call(Ctx(t), "connection.test", map[string]any{"draft": noCA}, nil), rpc.KindTLS)

	insecure := e.ConnInput(t, "insecure", e.A, "implicit")
	delete(Settings(insecure), "caCert")
	Settings(insecure)["insecureTls"] = true
	var res struct {
		Warnings []string `json:"warnings"`
	}
	if err := b.Call(Ctx(t), "connection.test", map[string]any{"draft": insecure}, &res); err != nil {
		t.Fatalf("connection.test(insecure): %v", err)
	}
	if len(res.Warnings) != 1 || res.Warnings[0] != "insecureTls" {
		t.Errorf("connection.test(insecure) warnings = %q, want insecureTls", res.Warnings)
	}
}

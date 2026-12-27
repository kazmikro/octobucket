package sftpx

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"

	"octobucket/backend/internal/fsops"
	"octobucket/backend/internal/source"
)

func protocolFiles(t *testing.T) *files {
	t.Helper()
	p := newPool(endpoint{})
	p.dial = func(context.Context, endpoint) (*session, error) {
		local, peer := net.Pipe()
		s, err := sftp.NewServer(peer)
		if err != nil {
			return nil, err
		}
		go func() { defer peer.Close(); _ = s.Serve() }()
		c, err := sftp.NewClientPipe(local, local)
		if err != nil {
			local.Close()
			return nil, err
		}
		return &session{tcp: local, sftp: c, usedAt: time.Now()}, nil
	}
	t.Cleanup(p.close)
	// The in-process server's RealPath does not follow links, so a base under
	// a linked directory (/var → /private/var on macOS) looks unresolvable.
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &files{pool: p, base: base}
}

func TestDeleteChangedDirectoryKeepsOutsideTree(t *testing.T) {
	f := protocolFiles(t)
	if err := f.Mkdir(t.Context(), "selected/child"); err != nil {
		t.Fatal(err)
	}
	before, err := f.List(t.Context(), "")
	if err != nil || len(before) != 1 || !before[0].IsDir {
		t.Fatal(before, err)
	}
	outside := t.TempDir()
	control := filepath.Join(outside, "control")
	if err := os.WriteFile(control, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.base, "selected")
	if err := os.Rename(dir, dir+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, dir); err != nil {
		t.Fatal(err)
	}
	if err := f.Mkdir(t.Context(), "selected"); !errors.Is(err, source.ErrExists) {
		t.Fatalf("mkdir at changed directory = %v", err)
	}
	if err := fsops.RemoveAll(t.Context(), f, before[0].Path, nil); !errors.Is(err, source.ErrExists) {
		t.Fatalf("delete changed directory = %v", err)
	}
	if err := f.Remove(t.Context(), "selected/control"); !errors.Is(err, source.ErrExists) {
		t.Fatalf("delete via changed parent = %v", err)
	}
	if data, err := os.ReadFile(control); err != nil || string(data) != "outside" {
		t.Fatal(string(data), err)
	}
	if err := fsops.RemoveAll(t.Context(), f, "selected-original", nil); !errors.Is(err, source.ErrNotEmpty) {
		t.Fatalf("nonempty directory = %v", err)
	}
	if err := f.RemoveEmptyDir(t.Context(), "selected-original/child"); err != nil {
		t.Fatal(err)
	}
	if err := fsops.RemoveAll(t.Context(), f, "selected-original", nil); err != nil {
		t.Fatal(err)
	}
}

func TestPrivateReplacementPreservesMode(t *testing.T) {
	f := protocolFiles(t)
	p := filepath.Join(f.base, "private")
	if err := os.WriteFile(p, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := f.Write(t.Context(), "private", strings.NewReader("new")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(p)
	if err != nil || st.Mode().Perm() != 0600 {
		t.Fatal(st, err)
	}
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "new" {
		t.Fatal(string(got), err)
	}
	es, err := os.ReadDir(f.base)
	if err != nil || len(es) != 1 {
		t.Fatal(es, err)
	}
}

func TestResolveDirectoryViaOpenSSH(t *testing.T) {
	var server string
	for _, name := range []string{"sftp-server", "/usr/libexec/openssh/sftp-server", "/usr/lib/openssh/sftp-server"} {
		found, err := exec.LookPath(name)
		if err == nil {
			server = found
			break
		}
	}
	if server == "" {
		t.Skip("OpenSSH sftp-server is unavailable")
	}
	cmd := exec.CommandContext(t.Context(), server)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = cmd.Wait() }()
	c, err := sftp.NewClientPipe(out, in)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	base := t.TempDir()
	if err := os.MkdirAll(filepath.Join(base, "source", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("source", filepath.Join(base, "alias")); err != nil {
		t.Fatal(err)
	}
	for _, tail := range []string{"sub", "sub/new/deep"} {
		address := filepath.Join(base, "alias", tail)
		got, err := resolveDirectory(c, address)
		if err != nil || got != filepath.Join(base, "source", tail) {
			t.Errorf("resolve(%s) = %q, %v", address, got, err)
		}
	}
}

func TestSetModTimeKeepsOutsideTimestamp(t *testing.T) {
	f := protocolFiles(t)
	outside := t.TempDir()
	control := filepath.Join(outside, "control")
	if err := os.WriteFile(control, []byte("untouched"), 0600); err != nil {
		t.Fatal(err)
	}
	before, after := time.Unix(1200000000, 0), time.Unix(1700000000, 0)
	if err := os.Chtimes(control, before, before); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"link": control, "parent": outside} {
		if err := os.Symlink(target, filepath.Join(f.base, name)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"link", "parent/control"} {
		if err := f.SetModTime(t.Context(), p, after); err == nil {
			t.Fatalf("%s accepted", p)
		}
		fi, err := os.Stat(control)
		if err != nil || !fi.ModTime().Equal(before) {
			t.Fatalf("%s changed outside file: %v %v", p, fi, err)
		}
	}
}

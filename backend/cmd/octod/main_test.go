package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

var octodBin string

func TestMain(m *testing.M) {
	os.Exit(runTests(m))
}

func runTests(m *testing.M) int {
	dir, err := os.MkdirTemp("", "octod-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "temp dir:", err)
		return 1
	}
	defer os.RemoveAll(dir)
	octodBin = filepath.Join(dir, "octod")
	build := exec.Command("go", "build", "-o", octodBin, ".")
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "building octod:", err)
		return 1
	}
	return m.Run()
}

type proc struct {
	t      *testing.T
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	lines  chan []byte // stdout lines; closed at EOF
	stderr *lockedBuffer
	exited chan error
}

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func start(t *testing.T, args ...string) *proc {
	t.Helper()
	return startIn(t, t.TempDir(), args...)
}

func startIn(t *testing.T, cfgDir string, args ...string) *proc {
	t.Helper()
	cmd := exec.Command(octodBin, args...)
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+cfgDir)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("StdinPipe: %v", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("StdoutPipe: %v", err)
	}
	var stderr lockedBuffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting octod: %v", err)
	}
	p := &proc{
		t:      t,
		cmd:    cmd,
		stdin:  stdin,
		lines:  make(chan []byte),
		stderr: &stderr,
		exited: make(chan error, 1),
	}
	stopRead := make(chan struct{})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		defer close(p.lines)
		sc := bufio.NewScanner(stdout)
		for sc.Scan() {
			select {
			case p.lines <- append([]byte(nil), sc.Bytes()...):
			case <-stopRead:
				return
			}
		}
	}()
	go func() { p.exited <- cmd.Wait() }()
	t.Cleanup(func() {
		close(stopRead)
		<-readDone
	})
	// Kill unconditionally: ProcessState belongs to the Wait above, and Kill
	// of a process that has exited only fails.
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return p
}

func (p *proc) call(id int, method string, params any) map[string]json.RawMessage {
	p.t.Helper()
	req := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		req["params"] = params
	}
	b, _ := json.Marshal(req)
	if _, err := p.stdin.Write(append(b, '\n')); err != nil {
		p.t.Fatalf("write: %v", err)
	}
	select {
	case l, ok := <-p.lines:
		if !ok {
			p.t.Fatalf("stdout closed; stderr:\n%s", p.stderr)
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(l, &m); err != nil {
			p.t.Fatalf("stdout line is not JSON (%v): %q", err, l)
		}
		return m
	case <-time.After(5 * time.Second):
		p.t.Fatalf("%s: no response within 5s", method)
	}
	return nil
}

func (p *proc) waitExit(timeout time.Duration) int {
	p.t.Helper()
	select {
	case err := <-p.exited:
		if err == nil {
			return 0
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return ee.ExitCode()
		}
		p.t.Fatalf("wait: %v", err)
	case <-time.After(timeout):
		p.t.Fatalf("octod did not exit within %v", timeout)
	}
	return -1
}

func TestHelloAndPing(t *testing.T) {
	p := start(t)
	m := p.call(1, "hello", map[string]any{"client": "test", "protocolVersion": 1})
	if m["error"] != nil {
		t.Fatalf("hello error = %s, want nil", m["error"])
	}
	var hello struct {
		Name            string `json:"name"`
		Version         string `json:"version"`
		ProtocolVersion int    `json:"protocolVersion"`
		PID             int    `json:"pid"`
	}
	if err := json.Unmarshal(m["result"], &hello); err != nil {
		t.Fatalf("json.Unmarshal(%s): %v", m["result"], err)
	}
	if hello.Name != "octod" || hello.ProtocolVersion != 1 || hello.PID != p.cmd.Process.Pid {
		t.Errorf("hello = %+v, want name octod, protocol 1, pid %d", hello, p.cmd.Process.Pid)
	}
	if m := p.call(2, "ping", nil); !strings.Contains(string(m["result"]), `"pong":true`) {
		t.Errorf("ping = %s (error %s), want pong", m["result"], m["error"])
	}
}

// A second octod on the same config directory says so and exits without
// serving; the first one keeps running, and once it is gone a new one starts.
func TestSecondBackendOnTheSameConfigDirRefusesToStart(t *testing.T) {
	dir := t.TempDir()
	first := startIn(t, dir)
	first.call(1, "ping", nil)

	second := startIn(t, dir)
	select {
	case l, ok := <-second.lines:
		if !ok {
			t.Fatalf("stdout closed without a notification; stderr:\n%s", second.stderr)
		}
		var n struct {
			ID     any    `json:"id"`
			Method string `json:"method"`
			Params struct {
				Code string `json:"code"`
			} `json:"params"`
		}
		if err := json.Unmarshal(l, &n); err != nil {
			t.Fatalf("stdout line is not JSON (%v): %q", err, l)
		}
		if n.ID != nil || n.Method != "startupFailed" || n.Params.Code != "alreadyRunning" {
			t.Fatalf("first message = %s, want the startupFailed notification", l)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no startupFailed notification within 5s")
	}
	if code := second.waitExit(3 * time.Second); code != exitAlreadyRunning {
		t.Fatalf("exit code = %d, want %d; stderr:\n%s", code, exitAlreadyRunning, second.stderr)
	}
	if m := first.call(2, "ping", nil); m["error"] != nil {
		t.Fatalf("first backend after the refusal: %s", m["error"])
	}

	first.stdin.Close()
	if code := first.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("first backend exit code = %d", code)
	}
	third := startIn(t, dir)
	if m := third.call(1, "ping", nil); m["error"] != nil {
		t.Fatalf("backend after the first one exited: %s", m["error"])
	}
}

func TestHelloProtocolMismatch(t *testing.T) {
	p := start(t)
	m := p.call(1, "hello", map[string]any{"client": "test", "protocolVersion": 99})
	if !strings.Contains(string(m["error"]), `"kind":"protocol"`) {
		t.Errorf("hello(protocolVersion 99) error = %s, want kind protocol", m["error"])
	}
	m = p.call(2, "hello", map[string]any{"client": "test"})
	if !strings.Contains(string(m["error"]), `"kind":"invalidParams"`) {
		t.Errorf("hello(no protocolVersion) error = %s, want kind invalidParams", m["error"])
	}
}

func TestDebugMethodsHiddenByDefault(t *testing.T) {
	p := start(t)
	m := p.call(1, "debug.sleep", map[string]int{"ms": 1})
	if !strings.Contains(string(m["error"]), "methodNotFound") {
		t.Errorf("debug.sleep without -debug-api: error = %s, want methodNotFound", m["error"])
	}
	p2 := start(t, "-debug-api")
	if m := p2.call(1, "debug.sleep", map[string]int{"ms": 1}); m["error"] != nil {
		t.Errorf("debug.sleep with -debug-api: error = %s, want nil", m["error"])
	}
}

func TestShutdownRequest(t *testing.T) {
	p := start(t)
	m := p.call(1, "shutdown", nil)
	if m["error"] != nil {
		t.Fatalf("shutdown error = %s, want nil", m["error"])
	}
	if m["result"] == nil {
		t.Fatalf("shutdown response = %v, want a result", m)
	}
	if code := p.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code after shutdown = %d, want 0", code)
	}
}

// The frontend closing stdin is a normal shutdown, not a failure.
func TestExitOnStdinEOF(t *testing.T) {
	p := start(t, "-debug-api")
	p.call(1, "ping", nil)
	p.stdin.Close()
	if code := p.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code after stdin EOF = %d, want 0; stderr:\n%s", code, p.stderr)
	}
}

// A frontend that dies takes its ends of the pipes with it: octod still exits
// normally (and stops rclone) instead of dying of SIGPIPE on its next log line.
func TestExitNormallyWhenFrontendPipesClose(t *testing.T) {
	cmd := exec.Command(octodBin)
	cmd.Env = append(os.Environ(), "OCTOD_CONFIG_DIR="+t.TempDir())
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	if _, err := bufio.NewReader(stderr).ReadString('\n'); err != nil {
		t.Fatalf("no startup log: %v", err)
	}
	stderr.Close()
	stdin.Close()
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("octod did not exit after stdin EOF")
	}
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Fatalf("octod ended with %s, want exit code 0", cmd.ProcessState)
	}
}

func TestExitOnSIGTERM(t *testing.T) {
	p := start(t)
	p.call(1, "ping", nil)
	_ = p.cmd.Process.Signal(syscall.SIGTERM)
	if code := p.waitExit(3 * time.Second); code != 0 {
		t.Fatalf("exit code after SIGTERM = %d, want 0", code)
	}
}

func TestLogsGoToStderrOnly(t *testing.T) {
	p := start(t, "-log-level", "debug")
	p.call(1, "ping", nil) // call() fails the test if stdout carries a non-JSON-RPC line
	p.stdin.Close()
	p.waitExit(3 * time.Second)
	if !strings.Contains(p.stderr.String(), "octod started") {
		t.Fatalf("stderr = %q, want the startup log", p.stderr)
	}
}

func TestVersionFlag(t *testing.T) {
	out, err := exec.Command(octodBin, "-version").Output()
	if err != nil {
		t.Fatalf("octod -version: %v", err)
	}
	if !strings.HasPrefix(string(out), "octod ") {
		t.Errorf("octod -version = %q, want prefix %q", out, "octod ")
	}
}

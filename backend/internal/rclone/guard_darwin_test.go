package rclone

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// guardBackendEnv makes the test binary act as a backend that starts one
// guarded child and prints its pid.
const guardBackendEnv = "OCTOD_TEST_GUARD_BACKEND"

// The test binary stands in for octod: it is the guard and the watcher.
func TestMain(m *testing.M) {
	if code, ok := Helper(os.Args[1:]); ok {
		os.Exit(code)
	}
	if os.Getenv(guardBackendEnv) == "1" {
		os.Exit(guardBackend())
	}
	os.Exit(m.Run())
}

func guardBackend() int {
	self, err := os.Executable()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cmd := exec.Command("/bin/sleep", "60")
	if err := startChild(cmd, self); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(cmd.Process.Pid)
	_ = cmd.Wait()
	return 0
}

func TestGuardKeepsOutputAndExitStatus(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "/bin/sh", "-c", `echo "$GUARD_VAR"; echo err >&2; exit 7`)
	cmd.Env = []string{"GUARD_VAR=out"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := startChild(cmd, self); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != 7 {
		t.Fatalf("wait = %v, want exit status 7", err)
	}
	if stdout.String() != "out\n" || stderr.String() != "err\n" {
		t.Fatalf("stdout %q, stderr %q", stdout.String(), stderr.String())
	}
}

func TestGuardStopsChildOfKilledBackend(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	backend := exec.CommandContext(t.Context(), self)
	backend.Env = append(os.Environ(), guardBackendEnv+"=1")
	out, err := backend.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	backend.Stderr = os.Stderr
	if err := backend.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Kill(child, unix.SIGKILL) })
	if err := unix.Kill(child, 0); err != nil {
		t.Fatalf("guarded child is not running: %v", err)
	}

	if err := backend.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = backend.Wait()
	deadline := time.Now().Add(10 * time.Second)
	for unix.Kill(child, 0) == nil {
		if time.Now().After(deadline) {
			t.Fatal("the child outlived the killed backend")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

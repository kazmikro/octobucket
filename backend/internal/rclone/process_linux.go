package rclone

import (
	"os/exec"
	"syscall"
)

// configureChild makes rclone die with the backend (Pdeathsig) and turns
// cancellation into SIGINT.
func configureChild(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGINT) }
}

func startChild(cmd *exec.Cmd, _ string) error { return cmd.Start() }

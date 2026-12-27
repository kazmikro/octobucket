//go:build !linux && !darwin && !windows

package rclone

import "os/exec"

func configureChild(cmd *exec.Cmd) {}

func startChild(cmd *exec.Cmd, _ string) error { return cmd.Start() }

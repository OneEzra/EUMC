//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// startDetached starts a process that keeps running after this one exits.
func startDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd.Start()
}

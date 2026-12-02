package main

import (
	"os/exec"
	"syscall"
)

// startDetached starts the new version in its own console window, so it keeps running
// after this process exits.
func startDetached(exe string, args []string) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000010} // CREATE_NEW_CONSOLE
	return cmd.Start()
}

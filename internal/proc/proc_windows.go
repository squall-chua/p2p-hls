// Package proc adjusts how child processes start.
package proc

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

// Quiet stops cmd from flashing up a console window when we have none ourselves.
func Quiet(cmd *exec.Cmd) *exec.Cmd {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	return cmd
}

//go:build !windows

// Package proc adjusts how child processes start.
package proc

import "os/exec"

// Quiet stops cmd from flashing up a console window; only Windows does that.
func Quiet(cmd *exec.Cmd) *exec.Cmd { return cmd }

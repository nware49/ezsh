//go:build windows

package safety

import (
	"os/exec"
	"syscall"
)

// hideConsole keeps the syntax-checker PowerShell from flashing a window.
func hideConsole(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

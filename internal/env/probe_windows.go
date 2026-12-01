//go:build windows

package env

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func isElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

func windowsVersion() (int, int, int) {
	v := windows.RtlGetVersion()
	return int(v.MajorVersion), int(v.MinorVersion), int(v.BuildNumber)
}

// hideWindow prevents helper processes (version probes) from flashing a
// console window when ezsh itself has none.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

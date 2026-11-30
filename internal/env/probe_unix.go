//go:build !windows

package env

import (
	"os"
	"os/exec"
)

func isElevated() bool { return os.Geteuid() == 0 }

func windowsVersion() (int, int, int) { return 0, 0, 0 }

func hideWindow(*exec.Cmd) {}

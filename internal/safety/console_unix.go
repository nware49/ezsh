//go:build !windows

package safety

import "os/exec"

func hideConsole(*exec.Cmd) {}

//go:build windows

package execute

import (
	"os/exec"
	"syscall"
)

// setCmdLine passes an exact command line to cmd.exe. cmd.exe does not parse
// arguments with the usual CommandLineToArgvW rules, so Go's default argument
// escaping would corrupt quotes; /S makes cmd strip exactly the outer quotes.
func setCmdLine(cmd *exec.Cmd, path, command string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: `"` + path + `" /d /s /c "` + command + `"`,
	}
}

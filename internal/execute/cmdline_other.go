//go:build !windows

package execute

import "os/exec"

func setCmdLine(cmd *exec.Cmd, path, command string) {
	cmd.Args = []string{path, "/d", "/s", "/c", command}
}

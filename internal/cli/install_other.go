//go:build !windows

package cli

import (
	"fmt"
	"os"
)

func cmdInstall(bin string, uninstall bool) int {
	fmt.Fprintln(os.Stderr, "ezsh: `ezsh init cmd --install` is only available on Windows")
	return 2
}

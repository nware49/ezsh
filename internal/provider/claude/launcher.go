package claude

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// isBatch reports whether path is a Windows batch file (.cmd or .bat).
func isBatch(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	return ext == ".cmd" || ext == ".bat"
}

// resolveLauncher returns the program to run for path.
//
// Windows runs a batch file through cmd.exe, which parses the command line
// again: a multi-line argument ends at its first newline, and &, <, > and % in
// a quoted JSON schema can be treated as operators. npm installs `claude` as
// such a launcher (claude.cmd) that only starts a claude.exe in its own
// folder, so that exe is run directly instead. batch reports whether path
// still has to go through cmd.exe.
func resolveLauncher(path string) (exe string, batch bool) {
	if !isBatch(path) {
		return path, false
	}
	if b, err := os.ReadFile(path); err == nil {
		if target := batchTarget(path, string(b)); target != "" {
			return target, false
		}
	}
	return path, true
}

// batchExe matches a quoted .exe path relative to the launcher's own folder,
// as npm's launchers write it: "%dp0%\node_modules\...\claude.exe" or
// "%~dp0\...\claude.exe".
var batchExe = regexp.MustCompile(`(?i)"%~?dp0%?[\\/]?([^"%*]+?\.exe)"`)

// batchTarget returns the existing .exe that the launcher at shim runs, or "".
func batchTarget(shim, content string) string {
	m := batchExe.FindStringSubmatch(content)
	if m == nil {
		return ""
	}
	rel := filepath.FromSlash(strings.ReplaceAll(m[1], `\`, "/"))
	exe := filepath.Join(filepath.Dir(shim), rel)
	if fi, err := os.Stat(exe); err == nil && fi.Mode().IsRegular() {
		return exe
	}
	return ""
}

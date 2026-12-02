package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/shellinit"
)

// cmdMacroFile is the doskey macro file `ezsh init cmd --install` writes to
// the state directory.
const cmdMacroFile = "ezsh.doskey"

// refreshSavedScripts rewrites the integration scripts that `ezsh init
// <shell> --save` or `--install` saved, when they no longer match this
// build: after an update, or when ezsh has moved. Shell profiles load those
// files without starting ezsh, so nothing else would update them, and a
// package manager can't. Each script keeps the key binding it was saved
// with. It returns the files it rewrote.
func refreshSavedScripts(bin string) (refreshed []string, err error) {
	if !stableExecutable(bin) {
		return nil, nil
	}
	dir := config.StateDir()
	windows := runtime.GOOS == "windows"
	for _, shell := range []string{"bash", "zsh", "fish", "powershell"} {
		name, _ := shellinit.SavedName(shell)
		path := filepath.Join(dir, name)
		old, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		key, ok := shellinit.KeyFromScript(string(old))
		if !ok {
			continue
		}
		script, gerr := shellinit.Generate(shell, shellinit.Options{Bin: bin, Key: key, Windows: windows})
		if gerr != nil {
			continue
		}
		data := savedScript(shell, script)
		if bytes.Equal(old, data) {
			continue
		}
		if werr := writeFileAtomic(path, data); werr != nil {
			err = werr
			continue
		}
		refreshed = append(refreshed, path)
	}
	if windows {
		// The Command Prompt macro file that `ezsh init cmd --install` wrote.
		path := filepath.Join(dir, cmdMacroFile)
		if old, rerr := os.ReadFile(path); rerr == nil {
			data := []byte(shellinit.CmdMacro(bin) + "\r\n")
			if !bytes.Equal(old, data) {
				if werr := writeFileAtomic(path, data); werr != nil {
					err = werr
				} else {
					refreshed = append(refreshed, path)
				}
			}
		}
	}
	return refreshed, err
}

// stableExecutable reports whether bin is a lasting install that saved
// scripts may point at, rather than a `go run` build or a test binary.
func stableExecutable(bin string) bool {
	if !filepath.IsAbs(bin) || strings.Contains(bin, "go-build") {
		return false
	}
	base := strings.TrimSuffix(strings.ToLower(filepath.Base(bin)), ".exe")
	return !strings.HasSuffix(base, ".test")
}

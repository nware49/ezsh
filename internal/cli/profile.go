package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/shellinit"
)

// homeDir prefers $HOME (set by Git Bash, MSYS2 and every Unix shell) over
// the OS default, so profiles land where the shell will read them.
func homeDir() string {
	if h := os.Getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

func xdgConfigHome() string {
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return d
	}
	return filepath.Join(homeDir(), ".config")
}

// profilePaths lists the profile files `ezsh init <shell> --install` edits.
func profilePaths(shell string) ([]string, error) {
	sh, _ := env.ParseShell(shell)
	home := homeDir()
	switch sh {
	case env.Bash:
		paths := []string{filepath.Join(home, ".bashrc")}
		// macOS Terminal starts login shells, which read ~/.bash_profile and
		// not ~/.bashrc unless the profile sources it.
		if runtime.GOOS == "darwin" {
			bp := filepath.Join(home, ".bash_profile")
			if b, err := os.ReadFile(bp); err == nil && !bytes.Contains(b, []byte("bashrc")) {
				paths = append(paths, bp)
			}
		}
		return paths, nil
	case env.Zsh:
		dir := os.Getenv("ZDOTDIR")
		if dir == "" {
			dir = home
		}
		return []string{filepath.Join(dir, ".zshrc")}, nil
	case env.Fish:
		return []string{filepath.Join(xdgConfigHome(), "fish", "config.fish")}, nil
	case env.Pwsh, env.PowerShell:
		const name = "Microsoft.PowerShell_profile.ps1"
		if runtime.GOOS != "windows" {
			return []string{filepath.Join(xdgConfigHome(), "powershell", name)}, nil
		}
		docs := documentsDir()
		if docs == "" {
			return nil, errors.New("cannot find your Documents folder, where PowerShell keeps its profile")
		}
		// Windows PowerShell 5.1 is always present; PowerShell 7 only if
		// installed (or already has a profile folder).
		paths := []string{filepath.Join(docs, "WindowsPowerShell", name)}
		ps7 := filepath.Join(docs, "PowerShell")
		if _, err := exec.LookPath("pwsh"); err == nil || dirExists(ps7) {
			paths = append(paths, filepath.Join(ps7, name))
		}
		return paths, nil
	}
	return nil, fmt.Errorf("--install supports bash, zsh, fish and powershell (for cmd it sets up AutoRun); got %q", shell)
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

// installProfiles saves the integration script and adds (or, with
// uninstall, removes) the managed block that loads it in each profile.
func installProfiles(shell, script string, uninstall bool) int {
	profiles, err := profilePaths(shell)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	name, err := shellinit.SavedName(shell)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	saved := filepath.Join(config.StateDir(), name)
	status := 0

	if uninstall {
		for _, p := range profiles {
			b, err := os.ReadFile(p)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				fmt.Fprintln(os.Stderr, "ezsh:", err)
				status = 1
				continue
			}
			out, found := shellinit.RemoveBlock(string(b))
			if !found {
				continue
			}
			if err := writeProfile(p, []byte(out)); err != nil {
				fmt.Fprintln(os.Stderr, "ezsh:", err)
				status = 1
				continue
			}
			fmt.Println("Removed ezsh integration from", p)
		}
		if err := os.Remove(saved); err == nil {
			fmt.Println("Deleted", saved)
		}
		return status
	}

	if err := writeFileAtomic(saved, savedScript(shell, script)); err != nil {
		fmt.Fprintln(os.Stderr, "ezsh: saving the integration script:", err)
		return 1
	}
	fmt.Println("Saved", saved)
	line, err := shellinit.GuardedSourceLine(shell, saved)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	block := shellinit.Block(line)
	for _, p := range profiles {
		b, err := os.ReadFile(p)
		isNew := errors.Is(err, fs.ErrNotExist)
		if err != nil && !isNew {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			status = 1
			continue
		}
		out, disabled := shellinit.InstallBlock(string(b), shell, block)
		if out == string(b) {
			fmt.Println("Already set up:", p)
			continue
		}
		data := []byte(out)
		if isNew && strings.HasSuffix(p, ".ps1") {
			// Windows PowerShell 5.1 reads a file without a BOM in the ANSI
			// code page, which garbles a non-ASCII path.
			data = append([]byte{0xEF, 0xBB, 0xBF}, data...)
		}
		if err := writeProfile(p, data); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			status = 1
			continue
		}
		fmt.Println("Updated", p)
		for _, d := range disabled {
			fmt.Println("  commented out an older ezsh line:", d)
		}
	}
	if sh, _ := env.ParseShell(shell); sh == env.Bash && runtime.GOOS == "windows" && status == 0 {
		ensureGitBashLoginProfile()
	}
	if status == 0 {
		fmt.Println("Open a new terminal to start using it.")
	}
	return status
}

// ensureGitBashLoginProfile creates ~/.bash_profile when Git Bash has no
// login profile. Git Bash starts login shells, which don't read ~/.bashrc;
// without this file Git for Windows creates the same thing itself, but only
// after printing a red warning in the first window.
func ensureGitBashLoginProfile() {
	home := homeDir()
	for _, n := range []string{".bash_profile", ".bash_login", ".profile"} {
		if _, err := os.Stat(filepath.Join(home, n)); err == nil {
			return
		}
	}
	p := filepath.Join(home, ".bash_profile")
	content := "# Created by the ezsh installer: Git Bash starts login shells, which read\n" +
		"# this file and not ~/.bashrc.\n" +
		"test -f ~/.bashrc && . ~/.bashrc\n"
	if err := os.WriteFile(p, []byte(content), 0o644); err == nil {
		fmt.Println("Created", p, "so Git Bash loads ~/.bashrc")
	}
}

// writeProfile rewrites a profile in place: through a symlink (dotfile
// managers) and keeping its permissions.
func writeProfile(path string, data []byte) error {
	mode := fs.FileMode(0o644)
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
		if st, err := os.Stat(path); err == nil {
			mode = st.Mode().Perm()
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, data, mode)
}

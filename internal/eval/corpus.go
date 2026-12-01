// Package eval loads the request/command corpus used to test ezsh offline
// (every expected command must pass ezsh's own validator) and to evaluate
// real models (go test -tags live ./internal/eval).
package eval

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"

	"github.com/nware49/ezsh/internal/env"
)

// Case is one natural-language request.
type Case struct {
	ID       string              `json:"id"`
	Request  string              `json:"request"`
	Risk     string              `json:"risk"`
	Commands map[string]*string  `json:"commands"`
	Contains map[string][]string `json:"contains"`
}

// Corpus is the full test corpus.
type Corpus struct {
	Cases []Case `json:"cases"`
}

// Shells evaluated by the corpus, with the environment each is checked in.
var Shells = []env.Shell{env.Pwsh, env.PowerShell, env.Cmd, env.Bash, env.Zsh, env.Fish}

// Load reads testdata/corpus/corpus.json from the repository.
func Load() (*Corpus, error) {
	_, file, _, _ := runtime.Caller(0)
	p := filepath.Join(filepath.Dir(file), "..", "..", "testdata", "corpus", "corpus.json")
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var c Corpus
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("corpus.json: %w", err)
	}
	return &c, nil
}

// Command returns the expected command for a shell, applying fallbacks
// (powershell -> pwsh, zsh/fish -> bash). ok is false when not applicable.
func (c Case) Command(sh env.Shell) (string, bool) {
	keys := []string{string(sh)}
	switch sh {
	case env.PowerShell:
		keys = append(keys, "pwsh")
	case env.Zsh, env.Fish:
		keys = append(keys, "bash")
	}
	for _, k := range keys {
		if v, present := c.Commands[k]; present {
			if v == nil {
				return "", false
			}
			return *v, true
		}
	}
	return "", false
}

// MustContain returns the tokens a generated command should include.
func (c Case) MustContain(sh env.Shell) []string {
	for _, k := range []string{string(sh), map[env.Family]string{env.FamilyPowerShell: "pwsh", env.FamilyCmd: "cmd"}[sh.Family()], "bash"} {
		if v, ok := c.Contains[k]; ok {
			if sh.Family() == env.FamilyPOSIX || sh.Family() == env.FamilyFish || k != "bash" {
				return v
			}
		}
	}
	return nil
}

// Environment returns the environment a shell's commands are checked in.
func Environment(sh env.Shell) *env.Environment {
	e := &env.Environment{Shell: env.ShellInfo{Name: sh, Family: sh.Family()}, CWD: "/home/dev/project", Home: "/home/dev"}
	switch sh {
	case env.Pwsh:
		e.OS = env.OSInfo{Family: "windows", Name: "Windows 11", Version: "10.0.26100", Arch: "amd64"}
		e.Shell.Version = "7.4.6"
	case env.PowerShell:
		e.OS = env.OSInfo{Family: "windows", Name: "Windows 11", Version: "10.0.26100", Arch: "amd64"}
		e.Shell.Version = "5.1.26100"
	case env.Cmd:
		e.OS = env.OSInfo{Family: "windows", Name: "Windows 11", Version: "10.0.26100", Arch: "amd64"}
	case env.Bash:
		e.OS = env.OSInfo{Family: "linux", Name: "Ubuntu 24.04", Arch: "amd64", DistroID: "ubuntu"}
		e.Shell.Version = "5.2.21"
	case env.Zsh:
		e.OS = env.OSInfo{Family: "darwin", Name: "macOS 15.1", Arch: "arm64"}
		e.Shell.Version = "5.9"
		e.Home, e.CWD = "/Users/dev", "/Users/dev/project"
	case env.Fish:
		e.OS = env.OSInfo{Family: "linux", Name: "Arch Linux", Arch: "amd64"}
		e.Shell.Version = "3.7.1"
	}
	if e.OS.Family == "windows" {
		e.CWD, e.Home, e.Userland, e.PathStyle = `C:\Users\dev\project`, `C:\Users\dev`, "windows", "windows"
	} else if e.OS.Family == "darwin" {
		e.Userland, e.PathStyle = "bsd", "posix"
	} else {
		e.Userland, e.PathStyle = "gnu", "posix"
	}
	e.Capabilities = env.Capabilities(sh, e.Shell.Version, e.OS.Family)
	e.Utilities = []string{"git", "docker", "python", "python3", "node", "curl"}
	sort.Strings(e.Utilities)
	return e
}

package env

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/nware49/ezsh/internal/proc"
)

// FakeProbe is an in-memory Probe for tests. It is exported so other
// packages can build environments for any platform.
type FakeProbe struct {
	OS       string            `json:"os"`
	Arch     string            `json:"arch"`
	Env      map[string]string `json:"env"`
	Files    map[string]string `json:"files"`
	Procs    []proc.Info       `json:"procs"`
	Parent   int               `json:"parent"`
	Cwd      string            `json:"cwd"`
	Home     string            `json:"home"`
	Elevated bool              `json:"elevated"`
	WinVer   [3]int            `json:"win_version"`
	// Path lists PATH directories with the file names they contain.
	Path []PathDir `json:"path"`
	// Symlinks maps a path to its resolved target.
	Symlinks map[string]string `json:"symlinks"`
	// Commands maps "program arg1 arg2" (program by base name) to output.
	// A value starting with "!error" makes Run fail.
	Commands map[string]string `json:"commands"`
	// Ran records the commands that were executed.
	Ran []string `json:"-"`
}

// PathDir is one PATH entry for FakeProbe.
type PathDir struct {
	Dir   string   `json:"dir"`
	Files []string `json:"files"`
}

// GOOS implements Probe.
func (f *FakeProbe) GOOS() string {
	if f.OS == "" {
		return "linux"
	}
	return f.OS
}

// GOARCH implements Probe.
func (f *FakeProbe) GOARCH() string {
	if f.Arch == "" {
		return "amd64"
	}
	return f.Arch
}

// Getenv implements Probe. Windows variable names are case-insensitive.
func (f *FakeProbe) Getenv(k string) string {
	if v, ok := f.Env[k]; ok {
		return v
	}
	if f.GOOS() == "windows" {
		for name, v := range f.Env {
			if strings.EqualFold(name, k) {
				return v
			}
		}
	}
	return ""
}

// ReadFile implements Probe.
func (f *FakeProbe) ReadFile(p string) ([]byte, error) {
	if v, ok := f.Files[p]; ok {
		return []byte(v), nil
	}
	return nil, fs.ErrNotExist
}

// Getwd implements Probe.
func (f *FakeProbe) Getwd() (string, error) { return f.Cwd, nil }

// HomeDir implements Probe.
func (f *FakeProbe) HomeDir() string { return f.Home }

// Getppid implements Probe.
func (f *FakeProbe) Getppid() int { return f.Parent }

// Process implements Probe.
func (f *FakeProbe) Process(pid int) (proc.Info, error) {
	for _, p := range f.Procs {
		if p.PID == pid {
			return p, nil
		}
	}
	return proc.Info{}, proc.ErrNotFound
}

// PathDirs implements Probe.
func (f *FakeProbe) PathDirs() []string {
	out := make([]string, 0, len(f.Path))
	for _, d := range f.Path {
		out = append(out, d.Dir)
	}
	return out
}

// ReadDirNames implements Probe.
func (f *FakeProbe) ReadDirNames(dir string) ([]string, error) {
	for _, d := range f.Path {
		if d.Dir == dir {
			return d.Files, nil
		}
	}
	return nil, fs.ErrNotExist
}

func (f *FakeProbe) join(dir, file string) string {
	if f.GOOS() == "windows" {
		return strings.TrimRight(dir, `\`) + `\` + file
	}
	return path.Join(dir, file)
}

// LookPath implements Probe with PATHEXT-style matching on Windows.
func (f *FakeProbe) LookPath(name string) (string, error) {
	for _, d := range f.Path {
		for _, file := range d.Files {
			if file == name {
				return f.join(d.Dir, file), nil
			}
			if f.GOOS() == "windows" {
				lf := strings.ToLower(file)
				ln := strings.ToLower(name)
				for _, ext := range windowsExecExts {
					if lf == ln+ext || lf == ln {
						return f.join(d.Dir, file), nil
					}
				}
			}
		}
	}
	return "", errors.New("executable file not found in $PATH")
}

// EvalSymlinks implements Probe.
func (f *FakeProbe) EvalSymlinks(p string) (string, error) {
	if t, ok := f.Symlinks[p]; ok {
		return t, nil
	}
	return p, nil
}

// Stat implements Probe.
func (f *FakeProbe) Stat(p string) (int64, int64, error) { return 1000, 1, nil }

// Run implements Probe.
func (f *FakeProbe) Run(_ context.Context, name string, args ...string) (string, error) {
	key := strings.TrimSpace(proc.NormalizeName(name) + " " + strings.Join(args, " "))
	f.Ran = append(f.Ran, key)
	out, ok := f.Commands[key]
	if !ok {
		return "", fmt.Errorf("fake: no output for %q", key)
	}
	if strings.HasPrefix(out, "!error") {
		return "", errors.New(strings.TrimSpace(strings.TrimPrefix(out, "!error")))
	}
	return out, nil
}

// IsElevated implements Probe.
func (f *FakeProbe) IsElevated() bool { return f.Elevated }

// WindowsVersion implements Probe.
func (f *FakeProbe) WindowsVersion() (int, int, int) { return f.WinVer[0], f.WinVer[1], f.WinVer[2] }

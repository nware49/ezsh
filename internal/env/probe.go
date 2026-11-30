package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nware49/ezsh/internal/proc"
)

// Probe abstracts every system call detection needs.
type Probe interface {
	GOOS() string
	GOARCH() string
	Getenv(key string) string
	ReadFile(path string) ([]byte, error)
	Getwd() (string, error)
	HomeDir() string
	Getppid() int
	Process(pid int) (proc.Info, error)
	// PathDirs returns the directories listed in PATH, in order.
	PathDirs() []string
	// ReadDirNames returns the file names in a directory.
	ReadDirNames(dir string) ([]string, error)
	LookPath(name string) (string, error)
	EvalSymlinks(path string) (string, error)
	// Stat returns size and modification time (unix seconds).
	Stat(path string) (size int64, mtime int64, err error)
	// Run executes a program and returns its combined, trimmed output.
	Run(ctx context.Context, name string, args ...string) (string, error)
	IsElevated() bool
	// WindowsVersion returns major, minor, build (zeros elsewhere).
	WindowsVersion() (int, int, int)
}

// SystemProbe is the real Probe backed by the OS.
type SystemProbe struct{}

// GOOS implements Probe.
func (SystemProbe) GOOS() string { return runtime.GOOS }

// GOARCH implements Probe.
func (SystemProbe) GOARCH() string { return runtime.GOARCH }

// Getenv implements Probe.
func (SystemProbe) Getenv(k string) string { return os.Getenv(k) }

// ReadFile implements Probe.
func (SystemProbe) ReadFile(p string) ([]byte, error) { return os.ReadFile(p) }

// Getwd implements Probe.
func (SystemProbe) Getwd() (string, error) { return os.Getwd() }

// HomeDir implements Probe.
func (SystemProbe) HomeDir() string {
	h, _ := os.UserHomeDir()
	return h
}

// Getppid implements Probe.
func (SystemProbe) Getppid() int { return os.Getppid() }

// Process implements Probe.
func (SystemProbe) Process(pid int) (proc.Info, error) { return proc.Get(pid) }

// PathDirs implements Probe.
func (SystemProbe) PathDirs() []string {
	return filepath.SplitList(os.Getenv("PATH"))
}

// ReadDirNames implements Probe.
func (SystemProbe) ReadDirNames(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		names = append(names, e.Name())
	}
	return names, nil
}

// LookPath implements Probe.
func (SystemProbe) LookPath(name string) (string, error) { return exec.LookPath(name) }

// EvalSymlinks implements Probe.
func (SystemProbe) EvalSymlinks(p string) (string, error) { return filepath.EvalSymlinks(p) }

// Stat implements Probe.
func (SystemProbe) Stat(p string) (int64, int64, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return 0, 0, err
	}
	return fi.Size(), fi.ModTime().Unix(), nil
}

// Run implements Probe.
func (SystemProbe) Run(ctx context.Context, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = nil
	hideWindow(cmd)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// IsElevated implements Probe.
func (SystemProbe) IsElevated() bool { return isElevated() }

// WindowsVersion implements Probe.
func (SystemProbe) WindowsVersion() (int, int, int) { return windowsVersion() }

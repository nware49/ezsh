// Package proc provides minimal, dependency-free process inspection used for
// shell detection (walking the parent-process chain) and for terminating a
// command's whole process tree on timeout.
package proc

import (
	"errors"
	"path/filepath"
	"strings"
)

// Info describes one process.
type Info struct {
	PID  int
	PPID int
	// Name is the short executable name as reported by the OS (e.g. "bash",
	// "pwsh.exe"). It may be truncated on some platforms (macOS: 16 chars).
	Name string
	// Exe is the full executable path when it could be determined.
	Exe string
}

// ErrNotFound is returned when a process does not exist (or is not visible).
var ErrNotFound = errors.New("process not found")

// BaseName returns the lower-cased executable name without directory and
// without a Windows ".exe" suffix, preferring Exe over Name.
func (i Info) BaseName() string {
	n := i.Name
	if i.Exe != "" {
		n = i.Exe
	}
	return NormalizeName(n)
}

// NormalizeName lower-cases an executable path or name, strips directories
// (both / and \ separators), a leading "-" (login shells) and a trailing
// ".exe".
func NormalizeName(n string) string {
	n = strings.TrimSpace(n)
	if i := strings.LastIndexAny(n, `/\`); i >= 0 {
		n = n[i+1:]
	}
	n = filepath.Base(n)
	n = strings.TrimPrefix(n, "-")
	n = strings.ToLower(n)
	n = strings.TrimSuffix(n, ".exe")
	return n
}

// Descendants returns the PIDs of all descendants of pid (children first,
// deepest last is not guaranteed). It never includes pid itself.
func Descendants(pid int) ([]int, error) {
	all, err := List()
	if err != nil {
		return nil, err
	}
	children := map[int][]int{}
	for _, p := range all {
		if p.PID == p.PPID {
			continue
		}
		children[p.PPID] = append(children[p.PPID], p.PID)
	}
	var out []int
	seen := map[int]bool{pid: true}
	queue := []int{pid}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, c := range children[cur] {
			if seen[c] {
				continue
			}
			seen[c] = true
			out = append(out, c)
			queue = append(queue, c)
		}
	}
	return out, nil
}

// KillTree forcibly terminates pid and all of its descendants. Descendants
// are killed first so they cannot be re-parented and escape.
func KillTree(pid int) error {
	desc, _ := Descendants(pid)
	for i := len(desc) - 1; i >= 0; i-- {
		_ = Kill(desc[i])
	}
	return Kill(pid)
}

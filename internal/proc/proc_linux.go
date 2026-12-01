//go:build linux

package proc

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// Get returns information about a single process using /proc.
func Get(pid int) (Info, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return Info{}, ErrNotFound
	}
	info, err := parseStat(string(stat))
	if err != nil {
		return Info{}, err
	}
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid)); err == nil {
		info.Exe = strings.TrimSuffix(exe, " (deleted)")
	}
	return info, nil
}

// parseStat parses /proc/<pid>/stat. The comm field is in parentheses and may
// itself contain spaces and parentheses, so we split on the last ')'.
func parseStat(s string) (Info, error) {
	open := strings.IndexByte(s, '(')
	closeIdx := strings.LastIndexByte(s, ')')
	if open < 0 || closeIdx < open {
		return Info{}, fmt.Errorf("malformed stat")
	}
	pid, err := strconv.Atoi(strings.TrimSpace(s[:open]))
	if err != nil {
		return Info{}, fmt.Errorf("malformed stat pid: %w", err)
	}
	name := s[open+1 : closeIdx]
	rest := strings.Fields(s[closeIdx+1:])
	if len(rest) < 2 {
		return Info{}, fmt.Errorf("malformed stat fields")
	}
	ppid, err := strconv.Atoi(rest[1])
	if err != nil {
		return Info{}, fmt.Errorf("malformed stat ppid: %w", err)
	}
	return Info{PID: pid, PPID: ppid, Name: name}, nil
}

// List returns all visible processes.
func List() ([]Info, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(entries))
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err := os.ReadFile("/proc/" + e.Name() + "/stat")
		if err != nil {
			continue
		}
		info, err := parseStat(string(stat))
		if err != nil {
			continue
		}
		info.PID = pid
		out = append(out, info)
	}
	return out, nil
}

// Terminate asks a process to stop (SIGTERM).
func Terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// Kill forcibly stops a process (SIGKILL).
func Kill(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }

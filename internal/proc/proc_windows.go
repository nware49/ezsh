//go:build windows

package proc

import (
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A process walk calls Get once per ancestor; reuse one snapshot briefly
// instead of enumerating every process each time.
var (
	snapMu   sync.Mutex
	snapAt   time.Time
	snapLast []Info
)

func cachedSnapshot() ([]Info, error) {
	snapMu.Lock()
	defer snapMu.Unlock()
	if snapLast != nil && time.Since(snapAt) < time.Second {
		return snapLast, nil
	}
	all, err := snapshot()
	if err != nil {
		return nil, err
	}
	snapLast, snapAt = all, time.Now()
	return all, nil
}

func snapshot() ([]Info, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var e windows.ProcessEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	if err := windows.Process32First(snap, &e); err != nil {
		return nil, err
	}
	var out []Info
	for {
		out = append(out, Info{
			PID:  int(e.ProcessID),
			PPID: int(e.ParentProcessID),
			Name: windows.UTF16ToString(e.ExeFile[:]),
		})
		if err := windows.Process32Next(snap, &e); err != nil {
			break
		}
	}
	return out, nil
}

func imagePath(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &n); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:n])
}

// creationTime returns the process creation time in 100ns ticks, or 0.
func creationTime(pid int) int64 {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)
	var c, e, k, u windows.Filetime
	if err := windows.GetProcessTimes(h, &c, &e, &k, &u); err != nil {
		return 0
	}
	return c.Nanoseconds()
}

// Get returns information about a single process.
//
// Windows reuses PIDs and does not reparent orphans, so a recorded parent PID
// may now belong to an unrelated, newer process. We detect that by comparing
// creation times and report PPID 0 when the parent is younger than the child.
func Get(pid int) (Info, error) {
	all, err := cachedSnapshot()
	if err != nil {
		return Info{}, err
	}
	for _, p := range all {
		if p.PID != pid {
			continue
		}
		p.Exe = imagePath(pid)
		if p.PPID != 0 {
			ct, pt := creationTime(pid), creationTime(p.PPID)
			if ct != 0 && pt != 0 && pt > ct {
				p.PPID = 0
			}
		}
		return p, nil
	}
	return Info{}, ErrNotFound
}

// List returns all visible processes.
func List() ([]Info, error) { return snapshot() }

// Terminate stops a process. Windows has no SIGTERM for console programs we
// don't own, so this is the same as Kill.
func Terminate(pid int) error { return Kill(pid) }

// Kill forcibly terminates a process.
func Kill(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.TerminateProcess(h, 1)
}

//go:build darwin

package proc

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func fromKinfo(k *unix.KinfoProc) Info {
	name := unix.ByteSliceToString(k.Proc.P_comm[:])
	return Info{PID: int(k.Proc.P_pid), PPID: int(k.Eproc.Ppid), Name: name}
}

// Get returns information about a single process via sysctl kern.proc.pid.
// The name is the (possibly truncated) command name; macOS does not expose the
// executable path through sysctl without cgo, which is fine for shell names.
func Get(pid int) (Info, error) {
	k, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil || k == nil || k.Proc.P_pid == 0 && pid != 0 {
		return Info{}, ErrNotFound
	}
	return fromKinfo(k), nil
}

// List returns all visible processes.
func List() ([]Info, error) {
	ks, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	out := make([]Info, 0, len(ks))
	for i := range ks {
		out = append(out, fromKinfo(&ks[i]))
	}
	return out, nil
}

// Terminate asks a process to stop (SIGTERM).
func Terminate(pid int) error { return syscall.Kill(pid, syscall.SIGTERM) }

// Kill forcibly stops a process (SIGKILL).
func Kill(pid int) error { return syscall.Kill(pid, syscall.SIGKILL) }

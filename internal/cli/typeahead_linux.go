//go:build linux

package cli

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardTypeahead drops unread terminal input (TCIFLUSH).
func discardTypeahead(f *os.File) {
	_ = unix.IoctlSetInt(int(f.Fd()), unix.TCFLSH, unix.TCIFLUSH)
}

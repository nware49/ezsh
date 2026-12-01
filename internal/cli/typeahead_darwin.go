//go:build darwin

package cli

import (
	"os"

	"golang.org/x/sys/unix"
)

// discardTypeahead drops unread terminal input (TIOCFLUSH with FREAD).
func discardTypeahead(f *os.File) {
	const fread = 1
	_ = unix.IoctlSetPointerInt(int(f.Fd()), unix.TIOCFLUSH, fread)
}

//go:build !linux && !darwin && !windows

package proc

import "errors"

var errUnsupported = errors.New("process inspection is not supported on this platform")

// Get is unsupported on this platform.
func Get(pid int) (Info, error) { return Info{}, errUnsupported }

// List is unsupported on this platform.
func List() ([]Info, error) { return nil, errUnsupported }

// Terminate is unsupported on this platform.
func Terminate(pid int) error { return errUnsupported }

// Kill is unsupported on this platform.
func Kill(pid int) error { return errUnsupported }

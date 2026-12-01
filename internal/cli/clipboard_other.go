//go:build !windows

package cli

import "errors"

func winClipboard(string) error { return errors.New("not windows") }

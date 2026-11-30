//go:build !windows

package cli

func enableVT() bool { return true }

func isWindows() bool { return false }

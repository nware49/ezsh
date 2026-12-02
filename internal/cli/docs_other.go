//go:build !windows

package cli

// documentsDir is only used for PowerShell profiles on Windows.
func documentsDir() string { return "" }

//go:build windows

package cli

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// documentsDir is the user's Documents folder, where PowerShell keeps its
// profiles. It follows OneDrive and other folder redirection.
func documentsDir() string {
	if p, err := windows.KnownFolderPath(windows.FOLDERID_Documents, 0); err == nil && p != "" {
		return p
	}
	if h := os.Getenv("USERPROFILE"); h != "" {
		return filepath.Join(h, "Documents")
	}
	return ""
}

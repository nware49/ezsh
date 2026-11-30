//go:build windows

package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/shellinit"
)

const autoRunKey = `Software\Microsoft\Command Processor`

// cmdInstall makes every new cmd.exe window load the ezsh doskey macro by
// adding `doskey /macrofile=...` to the current user's AutoRun value. It
// asks first and preserves any existing AutoRun commands.
func cmdInstall(bin string, uninstall bool) int {
	macroFile := filepath.Join(config.StateDir(), "ezsh.doskey")
	loader := `doskey /macrofile="` + macroFile + `"`
	k, _, err := registry.CreateKey(registry.CURRENT_USER, autoRunKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh: cannot open the registry:", err)
		return 1
	}
	defer k.Close()
	current, _, _ := k.GetStringValue("AutoRun")
	parts := []string{}
	for _, p := range strings.Split(current, "&") {
		p = strings.TrimSpace(p)
		if p != "" && !strings.Contains(strings.ToLower(p), "ezsh.doskey") {
			parts = append(parts, p)
		}
	}
	if uninstall {
		if err := writeAutoRun(k, parts); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 1
		}
		_ = os.Remove(macroFile)
		fmt.Println("Removed the ezsh macro from cmd.exe AutoRun.")
		return 0
	}
	fmt.Println("This will:")
	fmt.Println("  1. write the ezsh doskey macro to", macroFile)
	fmt.Printf("  2. add `%s` to HKCU\\%s\\AutoRun\n", loader, autoRunKey)
	if current != "" {
		fmt.Printf("     (existing AutoRun is kept: %s)\n", current)
	}
	fmt.Print("Continue? [y/N] ")
	var answer string
	fmt.Scanln(&answer)
	if !strings.EqualFold(strings.TrimSpace(answer), "y") {
		fmt.Println("Nothing changed.")
		return 0
	}
	if err := os.MkdirAll(filepath.Dir(macroFile), 0o700); err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 1
	}
	if err := os.WriteFile(macroFile, []byte(shellinit.CmdMacro(bin)+"\r\n"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 1
	}
	if err := writeAutoRun(k, append(parts, loader)); err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 1
	}
	fmt.Println("Done. Open a new Command Prompt window and type: ezsh")
	return 0
}

func writeAutoRun(k registry.Key, parts []string) error {
	if len(parts) == 0 {
		err := k.DeleteValue("AutoRun")
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	return k.SetStringValue("AutoRun", strings.Join(parts, " & "))
}

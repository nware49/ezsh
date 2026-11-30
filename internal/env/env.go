// Package env detects the operating system, shell, terminal and tooling that
// ezsh is running in. All system access goes through the Probe interface so
// detection can be tested for any platform from fixtures.
package env

import (
	"fmt"
	"strconv"
	"strings"
)

// Shell identifies a supported shell dialect.
type Shell string

// Supported shells.
const (
	Unknown    Shell = ""
	Bash       Shell = "bash"
	Zsh        Shell = "zsh"
	Fish       Shell = "fish"
	Sh         Shell = "sh" // POSIX sh and compatibles: dash, ash, ksh, mksh
	Pwsh       Shell = "pwsh"
	PowerShell Shell = "powershell" // Windows PowerShell 5.x
	Cmd        Shell = "cmd"
)

// AllShells lists the supported shells in display order.
var AllShells = []Shell{Pwsh, PowerShell, Cmd, Bash, Zsh, Fish, Sh}

// Family groups shells that share syntax.
type Family string

// Shell families.
const (
	FamilyPOSIX      Family = "posix"
	FamilyFish       Family = "fish"
	FamilyPowerShell Family = "powershell"
	FamilyCmd        Family = "cmd"
)

// Family returns the syntax family of the shell.
func (s Shell) Family() Family {
	switch s {
	case Pwsh, PowerShell:
		return FamilyPowerShell
	case Cmd:
		return FamilyCmd
	case Fish:
		return FamilyFish
	default:
		return FamilyPOSIX
	}
}

// DisplayName is a human-friendly name.
func (s Shell) DisplayName() string {
	switch s {
	case Bash:
		return "Bash"
	case Zsh:
		return "Zsh"
	case Fish:
		return "fish"
	case Sh:
		return "POSIX sh"
	case Pwsh:
		return "PowerShell"
	case PowerShell:
		return "Windows PowerShell"
	case Cmd:
		return "Command Prompt (cmd.exe)"
	}
	return "unknown shell"
}

// ParseShell maps a user-supplied or executable name to a Shell. The second
// result is the variant (e.g. "dash", "ksh") when it differs from the Shell.
func ParseShell(name string) (Shell, string) {
	n := strings.ToLower(strings.TrimSpace(name))
	n = strings.TrimSuffix(n, ".exe")
	switch n {
	case "bash", "git-bash":
		return Bash, ""
	case "zsh":
		return Zsh, ""
	case "fish":
		return Fish, ""
	case "sh", "posix":
		return Sh, ""
	case "dash", "ash", "ksh", "ksh93", "mksh", "pdksh", "oksh", "yash", "busybox":
		return Sh, n
	case "pwsh", "pwsh-preview", "powershell7", "ps7":
		return Pwsh, ""
	case "powershell", "powershell_ise", "windowspowershell", "ps5", "ps":
		return PowerShell, ""
	case "cmd", "cmd.exe", "command-prompt":
		return Cmd, ""
	}
	return Unknown, n
}

// knownUnsupportedShells are real shells ezsh recognises but cannot target.
var knownUnsupportedShells = map[string]bool{
	"nu": true, "nushell": true, "tcsh": true, "csh": true, "xonsh": true,
	"elvish": true, "ion": true, "rc": true, "es": true, "murex": true, "oil": true, "osh": true, "ysh": true,
}

// Environment is everything ezsh knows about where it runs.
type Environment struct {
	OS           OSInfo          `json:"os"`
	Shell        ShellInfo       `json:"shell"`
	Capabilities map[string]bool `json:"shell_capabilities,omitempty"`
	Terminal     TerminalInfo    `json:"terminal"`
	WSL          *WSLInfo        `json:"wsl,omitempty"`
	Userland     string          `json:"userland"`
	CWD          string          `json:"cwd"`
	Home         string          `json:"home,omitempty"`
	PathStyle    string          `json:"path_style"`
	Elevated     bool            `json:"is_elevated"`
	Utilities    []string        `json:"utilities"`

	// Integration is the shell name passed by an `ezsh init` wrapper, or "".
	Integration string `json:"-"`
	// Notes records how detection reached its conclusions (for `ezsh env`).
	Notes []string `json:"-"`
}

// OSInfo describes the operating system.
type OSInfo struct {
	Family     string `json:"family"` // windows | linux | darwin | freebsd ...
	Name       string `json:"name"`
	Version    string `json:"version,omitempty"`
	Arch       string `json:"arch"`
	Kernel     string `json:"kernel,omitempty"`
	DistroID   string `json:"distro_id,omitempty"`
	DistroLike string `json:"distro_like,omitempty"`
}

// ShellInfo describes the shell commands are generated for.
type ShellInfo struct {
	Name       Shell  `json:"name"`
	Variant    string `json:"variant,omitempty"` // dash, ksh, msys (Git Bash) ...
	Family     Family `json:"family"`
	Version    string `json:"version,omitempty"`
	Path       string `json:"path,omitempty"`
	DetectedBy string `json:"detected_by"`
	PID        int    `json:"-"`
}

// TerminalInfo describes the terminal emulator (which is not the shell).
type TerminalInfo struct {
	Name        string `json:"name,omitempty"`
	Multiplexer string `json:"multiplexer,omitempty"`
	SSH         bool   `json:"ssh,omitempty"`
}

// WSLInfo is set when running inside the Windows Subsystem for Linux.
type WSLInfo struct {
	Version int    `json:"version"`
	Distro  string `json:"distro,omitempty"`
	Interop bool   `json:"windows_interop"`
}

// IsWindows reports whether the OS is Windows (not WSL).
func (e *Environment) IsWindows() bool { return e.OS.Family == "windows" }

// HasUtility reports whether a utility was found on PATH during detection.
func (e *Environment) HasUtility(name string) bool {
	for _, u := range e.Utilities {
		if u == name {
			return true
		}
	}
	return false
}

// ShellLabel returns e.g. "pwsh 7.5" or "bash 5.2".
func (e *Environment) ShellLabel() string {
	name := string(e.Shell.Name)
	if e.Shell.Variant != "" && e.Shell.Variant != "msys" {
		name = e.Shell.Variant
	}
	if e.Shell.Variant == "msys" {
		name = "git-bash"
	}
	if v := shortVersion(e.Shell.Version); v != "" {
		return name + " " + v
	}
	return name
}

// OSLabel returns e.g. "Windows 11", "Ubuntu 24.04 (WSL2)", "macOS 15.1".
func (e *Environment) OSLabel() string {
	label := e.OS.Name
	if label == "" {
		label = e.OS.Family
	}
	if e.WSL != nil {
		label += fmt.Sprintf(" (WSL%d)", e.WSL.Version)
	}
	return label
}

// Summary is a one-line description used in the REPL banner.
func (e *Environment) Summary() string {
	parts := []string{e.ShellLabel(), e.OSLabel()}
	if e.Terminal.Name != "" {
		parts = append(parts, e.Terminal.Name)
	}
	return strings.Join(parts, " · ")
}

// shortVersion keeps major.minor.
func shortVersion(v string) string {
	parts := strings.SplitN(v, ".", 3)
	if len(parts) >= 2 {
		return parts[0] + "." + parts[1]
	}
	return v
}

// VersionAtLeast compares a dotted version string against major.minor.
// Unknown/unparseable versions return the provided default.
func VersionAtLeast(v string, major, minor int, unknown bool) bool {
	parts := strings.Split(v, ".")
	if len(parts) == 0 || parts[0] == "" {
		return unknown
	}
	ma, err := strconv.Atoi(digitsPrefix(parts[0]))
	if err != nil {
		return unknown
	}
	mi := 0
	if len(parts) > 1 {
		if n, err := strconv.Atoi(digitsPrefix(parts[1])); err == nil {
			mi = n
		}
	}
	if ma != major {
		return ma > major
	}
	return mi >= minor
}

func digitsPrefix(s string) string {
	for i, r := range s {
		if r < '0' || r > '9' {
			return s[:i]
		}
	}
	return s
}

package env

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/nware49/ezsh/internal/proc"
)

// Options control detection.
type Options struct {
	// ShellOverride forces a shell ("--shell" flag or config shell.override).
	ShellOverride string
	// OverrideSource labels where ShellOverride came from ("flag", "config").
	OverrideSource string
	// Integration is the shell name passed by an `ezsh init` wrapper.
	Integration string
	// IntegrationVersion is the version string passed by the wrapper.
	IntegrationVersion string
	// IntegrationPID is the PID of the interactive shell (wrapper-supplied).
	IntegrationPID int
	// Cache stores shell versions between runs; may be nil.
	Cache *VersionCache
	// NoVersionProbe disables running the shell to learn its version.
	NoVersionProbe bool
}

// Detect inspects the system through p and returns the environment.
func Detect(ctx context.Context, p Probe, opts Options) *Environment {
	e := &Environment{}
	detectOS(p, e)
	detectShell(ctx, p, opts, e)
	e.Capabilities = Capabilities(e.Shell.Name, e.Shell.Version, e.OS.Family)
	e.Terminal = detectTerminal(p)
	e.Userland = detectUserland(p, e)
	if wd, err := p.Getwd(); err == nil {
		e.CWD = wd
	}
	e.Home = p.HomeDir()
	e.Elevated = p.IsElevated()
	e.PathStyle = pathStyle(e)
	e.Utilities = DetectUtilities(p, e.WSL != nil)
	return e
}

func pathStyle(e *Environment) string {
	if e.OS.Family == "windows" {
		if e.Shell.Name.Family() == FamilyPOSIX || e.Shell.Name == Fish {
			return "msys"
		}
		return "windows"
	}
	return "posix"
}

// --- shell ---------------------------------------------------------------

// wrapperProcs are skipped when walking up from ezsh to find the shell.
var wrapperProcs = map[string]bool{
	"sudo": true, "doas": true, "env": true, "nice": true, "nohup": true, "timeout": true,
	"time": true, "strace": true, "ltrace": true, "script": true, "winpty": true,
	"npx": true, "npm": true, "node": true, "uv": true, "uvx": true, "go": true,
	"ezsh": true, "python": true, "python3": true, "py": true, "stdbuf": true, "caffeinate": true,
	"rlwrap": true, "unbuffer": true, "watch": true, "entr": true, "make": true, "just": true,
}

// stopProcs end the walk: these are terminals, session roots or GUI hosts.
var stopProcs = map[string]bool{
	"explorer": true, "windowsterminal": true, "openconsole": true, "conhost": true,
	"code": true, "code - insiders": true, "cursor": true, "sshd": true, "login": true,
	"init": true, "systemd": true, "launchd": true, "tmux": true, "tmux: server": true,
	"screen": true, "services": true, "wininit": true, "svchost": true, "kernel_task": true,
	"gnome-terminal-server": true, "konsole": true, "iterm2": true, "terminal": true,
	"alacritty": true, "kitty": true, "wezterm-gui": true, "ghostty": true, "mintty": true,
	"conemu64": true, "conemuc64": true, "wslhost": true, "wsl": true, "relay": true,
	"xterm": true, "foot": true, "tilix": true, "hyper": true, "warp": true, "tabby": true,
}

func detectShell(ctx context.Context, p Probe, opts Options, e *Environment) {
	var si ShellInfo

	switch {
	case opts.ShellOverride != "":
		sh, variant := ParseShell(opts.ShellOverride)
		if sh == Unknown {
			e.Notes = append(e.Notes, fmt.Sprintf("ignoring unknown shell override %q", opts.ShellOverride))
			break
		}
		src := opts.OverrideSource
		if src == "" {
			src = "flag"
		}
		si = ShellInfo{Name: sh, Variant: variant, DetectedBy: src}
		e.Notes = append(e.Notes, fmt.Sprintf("shell forced to %s by %s", sh, src))
	case opts.Integration != "":
		sh, variant := ParseShell(opts.Integration)
		if sh != Unknown {
			si = ShellInfo{Name: sh, Variant: variant, Version: cleanVersion(opts.IntegrationVersion),
				DetectedBy: "integration", PID: opts.IntegrationPID}
			e.Integration = string(sh)
			e.Notes = append(e.Notes, fmt.Sprintf("shell reported by %s integration wrapper", sh))
		}
	}

	if si.Name == Unknown {
		if found, ok := walkProcessTree(p, e); ok {
			si = found
		}
	}
	if si.Name == Unknown {
		si = shellFromEnvironment(p, e)
	}

	// Locate the executable when we don't have one yet.
	if si.Path == "" {
		si.Path = shellExecutable(p, si)
	}
	// Git Bash / MSYS2 on Windows.
	if e.OS.Family == "windows" && si.Name.Family() == FamilyPOSIX && p.Getenv("MSYSTEM") != "" {
		si.Variant = "msys"
	}
	si.Family = si.Name.Family()
	if si.Version == "" {
		si.Version = shellVersion(ctx, p, si, e, opts)
	}
	e.Shell = si
}

// walkProcessTree climbs from ezsh's parent until it finds a shell.
func walkProcessTree(p Probe, e *Environment) (ShellInfo, bool) {
	pid := p.Getppid()
	seen := map[int]bool{}
	child := "" // the process below this one in the walk
	for depth := 0; depth < 12 && pid > 0 && !seen[pid]; depth++ {
		seen[pid] = true
		info, err := p.Process(pid)
		if err != nil {
			e.Notes = append(e.Notes, fmt.Sprintf("process walk stopped at pid %d: %v", pid, err))
			return ShellInfo{}, false
		}
		name := info.BaseName()
		if sh, variant := ParseShell(name); sh != Unknown && name != "ps" {
			// npm's launcher for Git Bash is a #!/bin/sh script, and MSYS can't
			// replace itself with a Windows program, so its sh stays in the
			// chain: bash -> sh (npm's shim) -> node -> ezsh. Report the shell
			// that ran the shim instead. (Elsewhere the shim execs node and is
			// gone.)
			if sh == Sh && child == "node" && e.OS.Family == "windows" {
				if found, ok := shellAboveNpmShim(p, e, info); ok {
					return found, true
				}
			}
			if name == "busybox" {
				variant = "ash"
			}
			e.Notes = append(e.Notes, fmt.Sprintf("found shell %q (pid %d) in process tree", name, pid))
			return ShellInfo{Name: sh, Variant: variant, Path: info.Exe, DetectedBy: "process", PID: pid}, true
		}
		if knownUnsupportedShells[name] {
			e.Notes = append(e.Notes, fmt.Sprintf("parent shell %q is not supported; falling back", name))
			return ShellInfo{}, false
		}
		if stopProcs[name] {
			e.Notes = append(e.Notes, fmt.Sprintf("process walk reached %q without finding a shell", name))
			return ShellInfo{}, false
		}
		if !wrapperProcs[name] {
			e.Notes = append(e.Notes, fmt.Sprintf("skipping non-shell parent %q", name))
		}
		child = name
		pid = info.PPID
	}
	return ShellInfo{}, false
}

// shellAboveNpmShim finds the shell that ran npm's sh launcher (shim) on
// Windows. Its parent is usually gone already: MSYS starts a program by
// forking and then exec'ing, and the fork's Windows process exits. Then it
// is the MSYS shell named by $SHELL, or else bash, Git Bash's shell, found
// next to the shim's sh.exe.
func shellAboveNpmShim(p Probe, e *Environment, shim proc.Info) (ShellInfo, bool) {
	pid, ppid := shim.PID, shim.PPID
	parent, err := p.Process(ppid)
	if err == nil {
		psh, variant := ParseShell(parent.BaseName())
		if psh == Unknown || psh == Sh {
			e.Notes = append(e.Notes, fmt.Sprintf("sh (pid %d) above node was started by %q (pid %d)", pid, parent.BaseName(), ppid))
			return ShellInfo{}, false
		}
		e.Notes = append(e.Notes, fmt.Sprintf("found %q (pid %d) above npm's sh launcher (pid %d)", parent.BaseName(), ppid, pid))
		return ShellInfo{Name: psh, Variant: variant, Path: parent.Exe, DetectedBy: "process", PID: ppid}, true
	}
	if p.Getenv("MSYSTEM") == "" {
		e.Notes = append(e.Notes, fmt.Sprintf("sh (pid %d) above node: cannot read its parent %d: %v", pid, ppid, err))
		return ShellInfo{}, false
	}
	name := Bash
	if s, _ := ParseShell(baseName(p.Getenv("SHELL"))); s == Bash || s == Zsh || s == Fish {
		name = s
	}
	e.Notes = append(e.Notes, fmt.Sprintf("sh (pid %d) above node is npm's launcher; the shell that ran it has no visible process, so assuming %s", pid, name))
	si := ShellInfo{Name: name, DetectedBy: "process"}
	if i := strings.LastIndexAny(shim.Exe, `/\`); i >= 0 {
		candidate := shim.Exe[:i+1] + string(name) + ".exe"
		if _, _, err := p.Stat(candidate); err == nil {
			si.Path = candidate
		}
	}
	// No PID: the shell's own process is unknown, so the conversation isn't
	// kept between invocations (shell integration keeps it).
	return si, true
}

// shellFromEnvironment is the last-resort heuristic.
func shellFromEnvironment(p Probe, e *Environment) ShellInfo {
	if e.OS.Family == "windows" {
		// PowerShell prepends the user's Documents module directory to
		// PSModulePath; a plain cmd.exe only has the system entries.
		mp := strings.ToLower(p.Getenv("PSModulePath"))
		first := strings.SplitN(mp, ";", 2)[0]
		switch {
		case strings.Contains(first, `documents\powershell`) || strings.Contains(first, `powershell\7`):
			e.Notes = append(e.Notes, "guessed pwsh from PSModulePath")
			return ShellInfo{Name: Pwsh, DetectedBy: "environment"}
		case strings.Contains(first, `documents\windowspowershell`):
			e.Notes = append(e.Notes, "guessed Windows PowerShell from PSModulePath")
			return ShellInfo{Name: PowerShell, DetectedBy: "environment"}
		case p.Getenv("PROMPT") != "":
			e.Notes = append(e.Notes, "guessed cmd from PROMPT variable")
			return ShellInfo{Name: Cmd, DetectedBy: "environment"}
		}
		e.Notes = append(e.Notes, "defaulting to Windows PowerShell")
		return ShellInfo{Name: PowerShell, DetectedBy: "default"}
	}
	if sh := p.Getenv("SHELL"); sh != "" {
		if s, variant := ParseShell(baseName(sh)); s != Unknown {
			e.Notes = append(e.Notes, "guessed shell from $SHELL (login shell)")
			return ShellInfo{Name: s, Variant: variant, Path: sh, DetectedBy: "environment"}
		}
	}
	if _, err := p.LookPath("bash"); err == nil {
		e.Notes = append(e.Notes, "defaulting to bash")
		return ShellInfo{Name: Bash, DetectedBy: "default"}
	}
	e.Notes = append(e.Notes, "defaulting to POSIX sh")
	return ShellInfo{Name: Sh, DetectedBy: "default"}
}

func baseName(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return path
}

// shellExecutable finds the binary for a shell via PATH.
func shellExecutable(p Probe, si ShellInfo) string {
	var candidates []string
	switch si.Name {
	case Pwsh:
		candidates = []string{"pwsh", "pwsh-preview"}
	case PowerShell:
		candidates = []string{"powershell"}
	case Cmd:
		if cs := p.Getenv("ComSpec"); cs != "" {
			return cs
		}
		candidates = []string{"cmd"}
	case Sh:
		if si.Variant != "" && si.Variant != "busybox" {
			candidates = append(candidates, si.Variant)
		}
		candidates = append(candidates, "sh")
	default:
		candidates = []string{string(si.Name)}
	}
	for _, c := range candidates {
		if path, err := p.LookPath(c); err == nil {
			return path
		}
	}
	return ""
}

var versionRe = regexp.MustCompile(`(\d+\.\d+(?:\.\d+)*)`)

// cleanVersion extracts the dotted version from strings like
// "5.2.21(1)-release" or "PowerShell 7.4.6".
func cleanVersion(s string) string {
	return versionRe.FindString(s)
}

func shellVersion(ctx context.Context, p Probe, si ShellInfo, e *Environment, opts Options) string {
	if si.Name == Cmd {
		if e.OS.Family == "windows" {
			return e.OS.Version
		}
		return ""
	}
	if si.Path == "" || opts.NoVersionProbe {
		return defaultVersion(si.Name)
	}
	var key string
	if opts.Cache != nil {
		if size, mtime, err := p.Stat(si.Path); err == nil {
			key = fmt.Sprintf("%s|%d|%d", si.Path, size, mtime)
			if v, ok := opts.Cache.Get(key); ok {
				return v
			}
		}
	}
	var args []string
	switch si.Name {
	case Bash, Zsh, Fish:
		args = []string{"--version"}
	case Pwsh:
		args = []string{"--version"}
	case PowerShell:
		args = []string{"-NoLogo", "-NoProfile", "-NonInteractive", "-Command", "$PSVersionTable.PSVersion.ToString()"}
	default:
		return defaultVersion(si.Name)
	}
	out, err := p.Run(ctx, si.Path, args...)
	v := ""
	if err == nil {
		v = cleanVersion(out)
	}
	if v == "" {
		e.Notes = append(e.Notes, fmt.Sprintf("could not determine %s version", si.Name))
		return defaultVersion(si.Name)
	}
	if opts.Cache != nil && key != "" {
		opts.Cache.Put(key, v)
	}
	return v
}

func defaultVersion(s Shell) string {
	if s == PowerShell {
		return "5.1"
	}
	return ""
}

// Capabilities derives shell feature flags that matter for generation.
func Capabilities(s Shell, version, osFamily string) map[string]bool {
	c := map[string]bool{}
	switch s {
	case Pwsh, PowerShell:
		v7 := s == Pwsh && VersionAtLeast(version, 7, 0, true)
		c["pipeline_chain_operators"] = v7
		c["ternary_operator"] = v7
		c["null_coalescing"] = v7
		c["foreach_object_parallel"] = v7
		c["utf8_default_encoding"] = s == Pwsh
		if s == PowerShell {
			c["curl_is_alias_for_invoke_webrequest"] = true
		}
	case Cmd:
		c["pipeline_chain_operators"] = true
		c["delayed_expansion_enabled"] = false
	case Bash:
		v4 := VersionAtLeast(version, 4, 0, true)
		c["associative_arrays"] = v4
		c["globstar"] = v4
		c["mapfile"] = v4
		c["case_modification_expansion"] = v4
		c["process_substitution"] = true
	case Zsh:
		c["process_substitution"] = true
		c["recursive_glob"] = true
	case Fish:
		c["pipeline_chain_operators"] = VersionAtLeast(version, 3, 0, true)
		c["dollar_paren_substitution"] = VersionAtLeast(version, 3, 4, true)
		c["prefix_var_assignment"] = VersionAtLeast(version, 3, 1, true)
	case Sh:
		c["posix_only"] = true
	}
	return c
}

// --- OS ------------------------------------------------------------------

func detectOS(p Probe, e *Environment) {
	e.OS.Family = p.GOOS()
	e.OS.Arch = p.GOARCH()
	switch e.OS.Family {
	case "windows":
		major, minor, build := p.WindowsVersion()
		if major > 0 {
			e.OS.Version = fmt.Sprintf("%d.%d.%d", major, minor, build)
			if major == 10 && build >= 22000 {
				e.OS.Name = "Windows 11"
			} else if major == 10 {
				e.OS.Name = "Windows 10"
			} else {
				e.OS.Name = "Windows"
			}
		} else {
			e.OS.Name = "Windows"
		}
	case "darwin":
		e.OS.Name = "macOS"
		if out, err := p.Run(context.Background(), "sw_vers", "-productVersion"); err == nil && out != "" {
			e.OS.Version = strings.TrimSpace(out)
			e.OS.Name = "macOS " + e.OS.Version
		}
	case "linux":
		e.OS.Name = "Linux"
		if b, err := p.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
			e.OS.Kernel = strings.TrimSpace(string(b))
		}
		osr := readOSRelease(p)
		if osr["PRETTY_NAME"] != "" {
			e.OS.Name = osr["PRETTY_NAME"]
		} else if osr["NAME"] != "" {
			e.OS.Name = strings.TrimSpace(osr["NAME"] + " " + osr["VERSION_ID"])
		}
		e.OS.Version = osr["VERSION_ID"]
		e.OS.DistroID = osr["ID"]
		e.OS.DistroLike = osr["ID_LIKE"]
		e.WSL = detectWSL(p, e.OS.Kernel)
	default:
		e.OS.Name = e.OS.Family
	}
}

func readOSRelease(p Probe) map[string]string {
	for _, path := range []string{"/etc/os-release", "/usr/lib/os-release"} {
		b, err := p.ReadFile(path)
		if err != nil {
			continue
		}
		return ParseOSRelease(string(b))
	}
	return map[string]string{}
}

// ParseOSRelease parses the KEY=value format of /etc/os-release.
func ParseOSRelease(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

// detectWSL identifies WSL1 vs WSL2 from the kernel release and environment.
//
// WSL1 kernels report e.g. "4.4.0-19041-Microsoft"; WSL2 kernels report
// e.g. "5.15.167.4-microsoft-standard-WSL2".
func detectWSL(p Probe, kernel string) *WSLInfo {
	lk := strings.ToLower(kernel)
	distro := p.Getenv("WSL_DISTRO_NAME")
	if !strings.Contains(lk, "microsoft") && distro == "" {
		return nil
	}
	w := &WSLInfo{Distro: distro}
	switch {
	case strings.Contains(lk, "wsl2") || strings.Contains(lk, "microsoft-standard"):
		w.Version = 2
	case strings.Contains(kernel, "Microsoft"):
		w.Version = 1
	case p.Getenv("WSL_INTEROP") != "":
		w.Version = 2
	default:
		w.Version = 2
	}
	if _, err := p.LookPath("cmd.exe"); err == nil {
		w.Interop = true
	} else if _, err := p.LookPath("powershell.exe"); err == nil {
		w.Interop = true
	}
	return w
}

// --- terminal --------------------------------------------------------------

func detectTerminal(p Probe) TerminalInfo {
	t := TerminalInfo{}
	tp := p.Getenv("TERM_PROGRAM")
	switch {
	case p.Getenv("WT_SESSION") != "":
		t.Name = "windows_terminal"
	case tp == "vscode":
		t.Name = "vscode"
	case tp == "iTerm.app":
		t.Name = "iterm2"
	case tp == "Apple_Terminal":
		t.Name = "apple_terminal"
	case tp == "WezTerm" || p.Getenv("WEZTERM_EXECUTABLE") != "":
		t.Name = "wezterm"
	case tp == "ghostty" || p.Getenv("GHOSTTY_RESOURCES_DIR") != "":
		t.Name = "ghostty"
	case p.Getenv("KITTY_WINDOW_ID") != "":
		t.Name = "kitty"
	case p.Getenv("ALACRITTY_WINDOW_ID") != "" || p.Getenv("ALACRITTY_SOCKET") != "":
		t.Name = "alacritty"
	case p.Getenv("ConEmuPID") != "":
		t.Name = "conemu"
	case p.Getenv("TERMINAL_EMULATOR") == "JetBrains-JediTerm":
		t.Name = "jetbrains"
	case p.Getenv("KONSOLE_VERSION") != "":
		t.Name = "konsole"
	case p.Getenv("VTE_VERSION") != "":
		t.Name = "vte"
	case tp != "" && tp != "tmux":
		t.Name = strings.ToLower(tp)
	case p.GOOS() == "windows":
		t.Name = "conhost"
	}
	switch {
	case p.Getenv("TMUX") != "":
		t.Multiplexer = "tmux"
	case p.Getenv("STY") != "":
		t.Multiplexer = "screen"
	case p.Getenv("ZELLIJ") != "":
		t.Multiplexer = "zellij"
	}
	t.SSH = p.Getenv("SSH_CONNECTION") != "" || p.Getenv("SSH_TTY") != ""
	return t
}

// --- userland ----------------------------------------------------------------

func detectUserland(p Probe, e *Environment) string {
	switch e.OS.Family {
	case "windows":
		if e.Shell.Variant == "msys" {
			return "gnu"
		}
		return "windows"
	case "darwin", "freebsd", "openbsd", "netbsd", "dragonfly":
		return "bsd"
	}
	if lsPath, err := p.LookPath("ls"); err == nil {
		if real, err := p.EvalSymlinks(lsPath); err == nil && strings.EqualFold(baseName(real), "busybox") {
			return "busybox"
		}
	}
	if e.OS.DistroID == "alpine" {
		return "busybox"
	}
	return "gnu"
}

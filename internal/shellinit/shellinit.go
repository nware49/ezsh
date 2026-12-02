// Package shellinit generates the `ezsh init <shell>` integration scripts.
//
// The scripts define an `ezsh` shell function that runs the ezsh binary with
// --handoff <file>. When the user approves a command, the binary writes it to
// the file and exits; the function then runs it in the user's own shell
// session (eval / Invoke-Expression / CALL), so cd, variables, aliases and
// history behave exactly as if the user had typed it. An optional key binding
// replaces the current prompt line with the generated command instead.
package shellinit

import (
	"embed"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

//go:embed scripts/*
var scripts embed.FS

// Options for script generation.
type Options struct {
	// Bin is the absolute path of the ezsh executable.
	Bin string
	// Key is the key binding, e.g. "ctrl-g", "alt-e"; "" or "none" disables it.
	Key string
	// Windows is set when ezsh is a Windows program, so a Bash, zsh or fish
	// running the script is Git Bash, MSYS2 or Cygwin. The script then uses
	// that shell's own /usr/bin/mktemp and /usr/bin/rm: tools from another
	// MSYS2 or Cygwin install earlier on PATH (C:\msys64\usr\bin in Git
	// Bash, say) map /tmp to a different folder, so they would create and
	// delete different files than the shell and ezsh.exe see.
	Windows bool
}

// Shells supported by Generate.
var Shells = []string{"bash", "zsh", "fish", "powershell", "pwsh", "cmd"}

// Generate returns the integration script for a shell.
func Generate(shell string, o Options) (string, error) {
	sh, _ := env.ParseShell(shell)
	var file string
	switch sh {
	case env.Bash:
		file = "bash.sh"
	case env.Zsh:
		file = "zsh.zsh"
	case env.Fish:
		file = "fish.fish"
	case env.Pwsh, env.PowerShell:
		file = "powershell.ps1"
	case env.Cmd:
		return CmdMacros(o.Bin), nil
	default:
		return "", fmt.Errorf("unsupported shell %q (supported: %s)", shell, strings.Join(Shells, ", "))
	}
	b, err := scripts.ReadFile("scripts/" + file)
	if err != nil {
		return "", err
	}
	// Normalise line endings: a Windows checkout may have converted the
	// templates to CRLF, which would break Bash/zsh/fish.
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	key, err := ParseKey(o.Key)
	if err != nil {
		return "", err
	}
	if key == nil {
		s = removeBlock(s)
	} else {
		s = strings.NewReplacer("@@IF_KEY@@\n", "", "@@END_KEY@@\n", "",
			"@@KEYNAME@@", key.Name, "@@BASHKEY@@", key.Bash(), "@@ZSHKEY@@", key.Zsh(),
			"@@FISHKEY@@", key.Fish(), "@@PSKEY@@", key.PowerShell()).Replace(s)
	}
	mktemp, rm := "command mktemp", "command rm"
	if o.Windows {
		mktemp, rm = "/usr/bin/mktemp", "/usr/bin/rm"
	}
	s = strings.NewReplacer("@@MKTEMP@@", mktemp, "@@RM@@", rm).Replace(s)
	var quoted string
	switch sh {
	case env.Fish:
		quoted = quoteFish(o.Bin)
	case env.Pwsh, env.PowerShell:
		quoted = quotePowerShell(o.Bin)
	default:
		quoted = quotePOSIX(o.Bin)
	}
	return strings.ReplaceAll(s, "@@BIN@@", quoted), nil
}

// SavedName is the file name that `ezsh init <shell> --save` writes, e.g.
// "init.ps1". Both PowerShell editions share one file.
func SavedName(shell string) (string, error) {
	sh, _ := env.ParseShell(shell)
	switch sh {
	case env.Bash, env.Zsh, env.Fish:
		return "init." + string(sh), nil
	case env.Pwsh, env.PowerShell:
		return "init.ps1", nil
	case env.Cmd:
		return "", fmt.Errorf("cmd needs no saved script: `ezsh init cmd --install` already loads a saved macro file")
	}
	return "", fmt.Errorf("unsupported shell %q (supported: %s)", shell, strings.Join(Shells, ", "))
}

// keyLineRe finds the comment that each template puts above its key binding.
var keyLineRe = regexp.MustCompile(`(?m)^# ((?:ctrl|alt|meta)[-+][a-z]): turn the text on the prompt into a command`)

// KeyFromScript returns the key binding a generated script installs ("none"
// if it has none). ok is false if script is not an ezsh integration script.
func KeyFromScript(script string) (key string, ok bool) {
	script = strings.TrimPrefix(script, "\ufeff")
	if !strings.Contains(script, "ezsh shell integration for") {
		return "", false
	}
	if m := keyLineRe.FindStringSubmatch(script); m != nil {
		return m[1], true
	}
	return "none", true
}

// SourceLine returns the profile file to edit and the line that loads a
// saved script from path.
func SourceLine(shell, path string) (profile, line string) {
	sh, _ := env.ParseShell(shell)
	switch sh {
	case env.Pwsh, env.PowerShell:
		return "$PROFILE", ". " + quotePowerShell(path)
	case env.Fish:
		return "~/.config/fish/config.fish", "source " + quoteFish(filepath.ToSlash(path))
	case env.Zsh:
		return "~/.zshrc", "source " + quotePOSIX(filepath.ToSlash(path))
	}
	// Git Bash also accepts C:/... paths, and they need no backslash escapes.
	return "~/.bashrc", "source " + quotePOSIX(filepath.ToSlash(path))
}

func removeBlock(s string) string {
	start := strings.Index(s, "@@IF_KEY@@")
	end := strings.Index(s, "@@END_KEY@@")
	if start < 0 || end < 0 {
		return s
	}
	return s[:start] + strings.TrimPrefix(s[end+len("@@END_KEY@@"):], "\n")
}

func quotePOSIX(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func quoteFish(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func quotePowerShell(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// Key is a parsed key binding.
type Key struct {
	Name   string // as given, e.g. "ctrl-g"
	Ctrl   bool
	Alt    bool
	Letter byte
}

var keyRe = regexp.MustCompile(`^(ctrl|alt|meta)[-+]([a-z])$`)

// ParseKey parses "ctrl-g" / "alt-e" style bindings. "" and "none" disable.
func ParseKey(s string) (*Key, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || s == "none" || s == "off" || s == "false" {
		return nil, nil
	}
	m := keyRe.FindStringSubmatch(s)
	if m == nil {
		return nil, fmt.Errorf("unsupported key binding %q (use e.g. ctrl-g, alt-e, or none)", s)
	}
	return &Key{Name: s, Ctrl: m[1] == "ctrl", Alt: m[1] != "ctrl", Letter: m[2][0]}, nil
}

// Bash returns the readline key sequence ("\C-g", "\eg").
func (k *Key) Bash() string {
	if k.Ctrl {
		return `\C-` + string(k.Letter)
	}
	return `\e` + string(k.Letter)
}

// Zsh returns the bindkey sequence ("^G", "^[g").
func (k *Key) Zsh() string {
	if k.Ctrl {
		return "^" + strings.ToUpper(string(k.Letter))
	}
	return "^[" + string(k.Letter)
}

// Fish returns the bind sequence (\cg, \eg).
func (k *Key) Fish() string {
	if k.Ctrl {
		return `\c` + string(k.Letter)
	}
	return `\e` + string(k.Letter)
}

// PowerShell returns the PSReadLine chord ("Ctrl+g", "Alt+e").
func (k *Key) PowerShell() string {
	if k.Ctrl {
		return "Ctrl+" + string(k.Letter)
	}
	return "Alt+" + string(k.Letter)
}

// --- Command Prompt ------------------------------------------------------------------

// CmdHandoffPath is the handoff batch file used by the CMD macro.
const CmdHandoffPath = `%TEMP%\ezsh-handoff.cmd`

// CmdMacro returns the doskey macro definition line (macrofile format).
// doskey codes: $* = arguments, $T = command separator, $G = '>'.
func CmdMacro(bin string) string {
	h := `"` + CmdHandoffPath + `"`
	return `ezsh="` + bin + `" --integration cmd --handoff ` + h + ` $* $T if exist ` + h + ` call ` + h + ` $T del ` + h + ` 2$Gnul`
}

// CmdMacros returns instructions plus the macro file for Command Prompt.
func CmdMacros(bin string) string {
	return `;= ezsh integration for Command Prompt. Generated by "ezsh init cmd".
;= Install it for every new cmd.exe window with:   ezsh init cmd --install
;= or load it into the current window with:        doskey /macrofile=<this file>
;= Approved commands run in this cmd.exe session (cd and set persist).
` + CmdMacro(bin) + "\n"
}

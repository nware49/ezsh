package shellinit

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// Markers delimit the block `ezsh init <shell> --install` manages in a shell
// profile. Everything between them is replaced on every install.
const (
	BlockStart = "# >>> ezsh shell integration >>>"
	BlockEnd   = "# <<< ezsh shell integration <<<"
)

// bom is the UTF-8 byte order mark that PowerShell profiles often start with.
const bom = "\xef\xbb\xbf"

// disabledPrefix marks an older ezsh line that an install commented out.
const disabledPrefix = "# (disabled by `ezsh init --install`; loaded in the ezsh block) "

// GuardedSourceLine returns the profile line that loads a saved script from
// path, skipped quietly if the file is gone (for example after ezsh was
// uninstalled), so a new shell never starts with an error.
func GuardedSourceLine(shell, path string) (string, error) {
	sh, _ := env.ParseShell(shell)
	switch sh {
	case env.Pwsh, env.PowerShell:
		q := quotePowerShell(path)
		return "if (Test-Path -LiteralPath " + q + ") { . " + q + " }", nil
	case env.Fish:
		q := quoteFish(filepath.ToSlash(path))
		return "test -f " + q + "; and source " + q, nil
	case env.Bash, env.Zsh:
		q := quotePOSIX(filepath.ToSlash(path))
		return "[ -f " + q + " ] && . " + q, nil
	}
	return "", fmt.Errorf("unsupported shell %q for --install (supported: bash, zsh, fish, powershell)", shell)
}

// Block returns the managed profile block (with a trailing newline) for line.
func Block(line string) string {
	return BlockStart + "\n" +
		"# Added by the ezsh installer. Remove with `ezsh init <shell> --uninstall`.\n" +
		line + "\n" +
		BlockEnd + "\n"
}

// oldInitRe finds a profile line that runs `ezsh init <shell>` (the manual
// setup from earlier versions) or sources a saved script outside the block.
func oldInitRe(shell string) *regexp.Regexp {
	sh, _ := env.ParseShell(shell)
	names := string(sh)
	if sh.Family() == env.FamilyPowerShell {
		names = "powershell|pwsh"
	}
	saved, _ := SavedName(shell)
	return regexp.MustCompile(`^[^#]*(\bezsh(\.exe)?['"]?\s+init\s+(` + names + `)\b|[\\/]ezsh[\\/]` + regexp.QuoteMeta(saved) + `\b)`)
}

// InstallBlock returns content with the managed block set to block: it
// replaces an existing block in place, or appends one. Lines outside the
// block that already load ezsh integration for this shell are commented out,
// so the integration isn't loaded twice; they are returned in disabled.
func InstallBlock(content, shell, block string) (out string, disabled []string) {
	// A UTF-8 byte order mark must stay the first thing in the file.
	if rest, ok := strings.CutPrefix(content, bom); ok {
		out, disabled = InstallBlock(rest, shell, block)
		return bom + out, disabled
	}
	nl := "\n"
	if strings.Contains(content, "\r\n") {
		nl = "\r\n"
		block = strings.ReplaceAll(block, "\n", "\r\n")
	}
	before, after, found := cutBlock(content)
	re := oldInitRe(shell)
	disable := func(s string) string {
		lines := strings.SplitAfter(s, "\n")
		for i, l := range lines {
			if re.MatchString(strings.TrimRight(l, "\r\n")) {
				disabled = append(disabled, strings.TrimSpace(l))
				lines[i] = disabledPrefix + l
			}
		}
		return strings.Join(lines, "")
	}
	before, after = disable(before), disable(after)
	if found {
		return before + block + after, disabled
	}
	if before != "" && !strings.HasSuffix(before, "\n") {
		before += nl
	}
	if before != "" {
		before += nl
	}
	return before + block, disabled
}

// RemoveBlock returns content without the managed block.
func RemoveBlock(content string) (string, bool) {
	before, after, found := cutBlock(content)
	if !found {
		return content, false
	}
	// drop the blank line InstallBlock put in front of the block
	if strings.HasSuffix(before, "\r\n\r\n") {
		before = strings.TrimSuffix(before, "\r\n")
	} else if strings.HasSuffix(before, "\n\n") {
		before = strings.TrimSuffix(before, "\n")
	}
	return before + after, true
}

// cutBlock splits content around the managed block, which runs from the
// start marker's line through the end marker's line break.
func cutBlock(content string) (before, after string, found bool) {
	start := strings.Index(content, BlockStart)
	if start < 0 {
		return content, "", false
	}
	// start of the marker's line
	if i := strings.LastIndex(content[:start], "\n"); i >= 0 {
		start = i + 1
	} else {
		start = 0
	}
	rel := strings.Index(content[start:], BlockEnd)
	if rel < 0 {
		return content, "", false
	}
	end := start + rel + len(BlockEnd)
	if strings.HasPrefix(content[end:], "\r\n") {
		end += 2
	} else if strings.HasPrefix(content[end:], "\n") {
		end++
	}
	return content[:start], content[end:], true
}

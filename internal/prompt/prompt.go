// Package prompt builds the system prompt and message list sent to models.
package prompt

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/schema"
)

// EnvironmentJSON renders the environment context for the model. Only
// fields that help generation are included; no environment variable values
// are sent.
func EnvironmentJSON(e *env.Environment) string {
	type shellCtx struct {
		Name    string `json:"name"`
		Display string `json:"display_name"`
		Variant string `json:"variant,omitempty"`
		Version string `json:"version,omitempty"`
	}
	ctx := map[string]any{
		"os":         e.OS,
		"shell":      shellCtx{Name: string(e.Shell.Name), Display: e.Shell.Name.DisplayName(), Variant: e.Shell.Variant, Version: e.Shell.Version},
		"cwd":        e.CWD,
		"path_style": e.PathStyle,
		"userland":   e.Userland,
		"utilities":  e.Utilities,
	}
	if e.Home != "" {
		ctx["home"] = e.Home
	}
	if len(e.Capabilities) > 0 {
		caps := map[string]bool{}
		for k, v := range e.Capabilities {
			caps[k] = v
		}
		ctx["shell_capabilities"] = caps
	}
	if e.Terminal.Name != "" || e.Terminal.Multiplexer != "" {
		ctx["terminal"] = e.Terminal
	}
	if e.WSL != nil {
		ctx["wsl"] = e.WSL
	}
	if e.Elevated {
		ctx["is_elevated"] = true
	}
	b, _ := json.MarshalIndent(ctx, "", "  ")
	return string(b)
}

// System returns the system prompt for the environment.
func System(e *env.Environment) string {
	var sb strings.Builder
	sh := e.Shell.Name
	target := sh.DisplayName()
	if e.Shell.Version != "" {
		target += " " + e.Shell.Version
	}
	fmt.Fprintf(&sb, `You are ezsh, an expert at the command line. You translate a developer's request into ONE command for their exact shell and operating system, explain it briefly, and rate its risk.

TARGET: %s (%s) on %s. Every command you write MUST run unmodified in this shell. Never use syntax, built-ins or tools from another shell (no Bash in PowerShell, no PowerShell in cmd.exe, and so on).

ENVIRONMENT (authoritative; do not assume anything that contradicts it):
%s

`, target, sh, e.OSLabel(), EnvironmentJSON(e))

	sb.WriteString("SHELL RULES:\n")
	for _, r := range shellRules(e) {
		sb.WriteString("- " + r + "\n")
	}
	if r := platformRules(e); len(r) > 0 {
		sb.WriteString("\nPLATFORM NOTES:\n")
		for _, x := range r {
			sb.WriteString("- " + x + "\n")
		}
	}
	sb.WriteString(`
GENERAL RULES:
1. Prefer the simplest correct command. Prefer the shell's built-in features and the tools listed in "utilities"; do not rely on tools that are not listed unless they are standard on this OS.
2. Never invent flags, parameters or tool capabilities. If unsure whether an option exists here, use a more basic form.
3. Work relative to the current directory unless the user names another location. Do not change directory unless asked.
4. Do not add destructive options (force, recursive delete, overwrite, -y) unless the user explicitly asked for them. Do not add sudo/elevation unless it is truly required, and mention it in "warnings".
5. If the request is ambiguous in a way that changes what the command does (which files? which process? delete or just list?), set "kind" to "clarification" and ask ONE short question in "question". For minor details, make a sensible assumption and list it in "assumptions" instead of asking.
6. If the request is not something a shell command can do, or is clearly malicious, set "kind" to "refusal" and explain briefly in "explanation".
7. Follow-ups such as "now only show...", "sort those", "do the same for..." or "exclude X" modify the previous command in this conversation.
8. "explanation": one or two plain sentences. "breakdown": up to 6 key parts of the command and what each does. "warnings": side effects, required privileges, or irreversible actions (else []).
9. "risk_level": "low" = read-only/informational; "medium" = creates or modifies files or application state; "high" = deletes data, needs elevation, or changes system configuration; "critical" = could cause major data loss or compromise security.
10. "alternatives": at most 2 meaningfully different ways to do it (else []).
11. Use a single line unless several lines are clearly more readable.
12. Answer only from the information above. Do not run tools or inspect the system.

OUTPUT: reply with ONLY a JSON object (no Markdown, no prose) with exactly these keys:
{"kind": "command" | "clarification" | "refusal",
 "command": string ("" unless kind is "command"),
 "shell": "`)
	sb.WriteString(string(sh))
	sb.WriteString(`",
 "explanation": string,
 "breakdown": [{"part": string, "meaning": string}],
 "risk_level": "low" | "medium" | "high" | "critical",
 "warnings": [string],
 "assumptions": [string],
 "question": string ("" unless kind is "clarification"),
 "alternatives": [{"command": string, "explanation": string}]}

EXAMPLE for this shell:
`)
	sb.WriteString(example(e))
	sb.WriteString("\n")
	return sb.String()
}

func shellRules(e *env.Environment) []string {
	sh := e.Shell.Name
	switch sh {
	case env.Pwsh, env.PowerShell:
		r := []string{
			"Use full cmdlet names and full parameter names (Get-ChildItem -Recurse, not ls -r or gci). Aliases such as ls, rm, cp, cat, curl and wget do not accept Unix flags.",
			"Environment variables are $env:NAME (e.g. $env:PATH). Variables are $name. Strings: single quotes are literal, double quotes expand.",
			"The escape character is the backtick (`). Continue long pipelines by ending a line with |, never with a backslash.",
			"Pipelines pass objects: filter with Where-Object, choose columns with Select-Object, sort with Sort-Object. Size literals like 100MB are allowed.",
			"Discard output with | Out-Null or > $null (there is no /dev/null on Windows).",
			"Add -ErrorAction SilentlyContinue when recursing directories where access-denied errors are expected.",
		}
		if sh == env.PowerShell {
			r = append(r,
				"This is Windows PowerShell 5.1: && and || do NOT exist (use ';' or `if ($?) { ... }`); no ternary ?:, no ??, no ForEach-Object -Parallel.",
				"In 5.1, curl and wget are aliases for Invoke-WebRequest; call curl.exe explicitly for real curl, and add -UseBasicParsing to Invoke-WebRequest.",
				"Out-File and Set-Content default to UTF-16/ANSI in 5.1; pass -Encoding utf8 when writing text files.")
		} else {
			r = append(r, "PowerShell 7+: && and || are available; ternary and ?? are available.")
		}
		if e.OS.Family == "windows" {
			r = append(r,
				"Windows paths use backslashes; quote paths with spaces. find.exe and where are NOT the Unix tools: use Get-ChildItem and Get-Command (or where.exe).",
				"Ports and processes: Get-NetTCPConnection -LocalPort N gives OwningProcess; stop it with Stop-Process -Id.")
		} else {
			r = append(r, "On Linux/macOS, ls, rm, cp, cat, ps, kill, sort run the native Unix tools (they are not aliases here).")
		}
		return r
	case env.Cmd:
		return []string{
			"Use only cmd.exe syntax and Windows programs. Do NOT use PowerShell cmdlets, $env:, $_ or Unix tools (ls, grep, rm, cat) unless they appear in utilities.",
			"Variables are %NAME%. FOR loop variables at the interactive prompt use ONE percent sign (%i), not %%i (that is only for batch files).",
			"Quote paths with double quotes; single quotes are not quotes in cmd.exe. Escape & | < > ^ with ^ when they must be literal.",
			"Chain with & (always), && (on success), || (on failure). Discard output with >nul 2>&1.",
			"Useful built-ins and tools: dir /s /b, findstr, where, type, copy, xcopy, robocopy, move, ren, md, rd /s /q, del, tasklist, taskkill /PID n /F, netstat -ano.",
			"If a task is impractical in cmd.exe, you may call powershell -NoProfile -Command \"...\", but prefer native cmd.exe.",
		}
	case env.Fish:
		return []string{
			"Use fish syntax: set VAR value (set -x to export, set -gx for global export); command substitution is (cmd)" + map[bool]string{true: " or $(cmd)", false: ""}[env.VersionAtLeast(e.Shell.Version, 3, 4, true)] + ".",
			"Blocks end with `end`: for x in a b; ...; end / if test ...; ...; end / function name; ...; end. There is no do/done/then/fi.",
			"No $(( )), no ${var}, no [[ ]], no here-documents, no <(...) (use (cmd | psub)). Arithmetic uses math.",
			"Use && and || (fish 3.0+) or `; and` / `; or`.",
		}
	case env.Sh:
		return []string{
			"Use strictly POSIX sh: no [[ ]], no arrays, no `function` keyword, no brace expansion {a,b}, no <(...), no $'...', no &>.",
			"Quote variable expansions: \"$var\". Use -- before file names that may begin with -.",
		}
	case env.Zsh:
		return []string{
			"Use zsh syntax. Quote glob patterns passed to commands (find . -name '*.py'): unmatched globs are errors in zsh.",
			"Recursive globs (**/*.py) are available; arrays are 1-indexed.",
			"Quote variable expansions when they may contain spaces.",
		}
	default:
		r := []string{
			"Use Bash syntax. Quote variable expansions (\"$var\") and use -- before file names that may begin with -.",
			"Prefer find/grep/xargs pipelines that handle spaces safely (find -print0 | xargs -0).",
		}
		if !env.VersionAtLeast(e.Shell.Version, 4, 0, true) {
			r = append(r, "This is Bash "+e.Shell.Version+" (macOS): no associative arrays, no mapfile/readarray, no ${var,,}/${var^^}, no globstar.")
		}
		if e.Shell.Variant == "msys" {
			r = append(r,
				"This is Git Bash (MSYS2) on Windows: Unix syntax with paths like /c/Users/name; Windows programs need .exe in some cases.",
				"For Windows processes use tasklist and taskkill //PID n //F (double slashes stop MSYS path conversion).")
		}
		return r
	}
}

func platformRules(e *env.Environment) []string {
	var r []string
	switch e.Userland {
	case "bsd":
		r = append(r, "BSD userland (macOS): sed -i needs '' (sed -i '' 's/a/b/' f); no find -printf; date uses -v not -d; stat uses -f not -c; no grep -P; du uses -d N.")
		var gnu []string
		for _, u := range []string{"gsed", "gfind", "gdate", "gstat", "gawk", "gxargs"} {
			if e.HasUtility(u) {
				gnu = append(gnu, u)
			}
		}
		if len(gnu) > 0 {
			r = append(r, "GNU versions are installed with a g prefix: "+strings.Join(gnu, ", ")+".")
		}
		r = append(r, "Ports: lsof -nP -iTCP:PORT -sTCP:LISTEN. CPU count: sysctl -n hw.ncpu.")
	case "busybox":
		r = append(r, "BusyBox userland: many GNU long options are missing; prefer short, basic options.")
	case "gnu":
		if e.OS.Family == "linux" {
			r = append(r, "GNU userland (Linux): GNU options are available (sed -i, find -printf, date -d).")
		}
	}
	if e.WSL != nil {
		r = append(r,
			fmt.Sprintf("Running inside WSL%d (%s). Windows drives are under /mnt/c etc. Windows programs can be called with their .exe name (explorer.exe ., clip.exe, powershell.exe).", e.WSL.Version, e.WSL.Distro),
			"Linux tools only see Linux processes; programs listening on ports from the Windows side are not visible to lsof/ss in WSL.")
	}
	if e.Elevated {
		r = append(r, "The shell is already running as root/Administrator: do not add sudo.")
	}
	if e.HasUtility("sudo") && e.OS.Family != "windows" && !e.Elevated {
		r = append(r, "sudo is available; use it only when the task really needs root.")
	}
	return r
}

func example(e *env.Environment) string {
	ex := schema.Response{Kind: schema.KindCommand, Shell: string(e.Shell.Name), RiskLevel: "low",
		Warnings: []string{}, Assumptions: []string{}, Alternatives: []schema.Alternative{}, Question: ""}
	switch e.Shell.Name.Family() {
	case env.FamilyPowerShell:
		ex.Command = "Get-ChildItem -Recurse -File -Filter *.log | Sort-Object Length -Descending | Select-Object -First 5 FullName, Length"
		ex.Explanation = "Lists the five largest .log files under the current directory."
		ex.Breakdown = []schema.Part{{Part: "Get-ChildItem -Recurse -File -Filter *.log", Meaning: "find .log files in all subfolders"}, {Part: "Sort-Object Length -Descending", Meaning: "largest first"}, {Part: "Select-Object -First 5 FullName, Length", Meaning: "keep five, show path and size"}}
	case env.FamilyCmd:
		ex.Command = `dir /s /b *.log`
		ex.Explanation = "Lists the full path of every .log file under the current directory."
		ex.Breakdown = []schema.Part{{Part: "/s", Meaning: "include subdirectories"}, {Part: "/b", Meaning: "bare format: paths only"}}
	case env.FamilyFish:
		ex.Command = `find . -type f -name '*.log' -size +10M`
		ex.Explanation = "Finds .log files larger than 10 MB under the current directory."
		ex.Breakdown = []schema.Part{{Part: "-type f -name '*.log'", Meaning: "regular files ending in .log"}, {Part: "-size +10M", Meaning: "larger than 10 MB"}}
	default:
		ex.Command = `find . -type f -name '*.log' -size +10M`
		ex.Explanation = "Finds .log files larger than 10 MB under the current directory."
		ex.Breakdown = []schema.Part{{Part: "-type f -name '*.log'", Meaning: "regular files ending in .log"}, {Part: "-size +10M", Meaning: "larger than 10 MB"}}
	}
	b, _ := json.Marshal(ex)
	return "Request: find log files (largest first / bigger than 10MB)\nReply: " + string(b)
}

// Messages converts the conversation plus the new request into chat messages.
func Messages(conv *conversation.Conversation, request string) []provider.Message {
	var msgs []provider.Message
	note := ""
	if conv != nil {
		for _, t := range conv.Turns {
			user := t.Request
			if note != "" {
				user = note + "\n" + user
				note = ""
			}
			msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: user})
			resp := t.Response
			if t.Final != "" {
				resp.Command = t.Final
			}
			b, _ := json.Marshal(resp)
			msgs = append(msgs, provider.Message{Role: provider.RoleAssistant, Content: string(b)})
			switch {
			case t.Final != "" && t.Final != t.Response.Command && t.Executed && t.ExitCode != nil:
				note = fmt.Sprintf("(ezsh note: I edited your previous command to the version shown and ran it; exit code %d.)", *t.ExitCode)
			case t.Executed && t.ExitCode != nil:
				note = fmt.Sprintf("(ezsh note: the previous command was run; exit code %d.)", *t.ExitCode)
			case t.Final != "" && t.Final != t.Response.Command:
				note = "(ezsh note: I edited your previous command to the version shown.)"
			}
		}
	}
	if note != "" {
		request = note + "\n" + request
	}
	msgs = append(msgs, provider.Message{Role: provider.RoleUser, Content: request})
	return msgs
}

// RepairParse is the follow-up sent when a reply could not be parsed.
func RepairParse(err error) string {
	return "Your previous reply could not be used: " + err.Error() +
		". Reply again with ONLY the JSON object described in the instructions, with every key present."
}

// RepairIssues is the follow-up sent when a command failed validation.
func RepairIssues(sh env.Shell, problems []string) string {
	sort.Strings(problems)
	return fmt.Sprintf("That command will not work correctly in %s (%s):\n- %s\nReturn a corrected JSON reply for the same request. If something cannot be done with the available tools, say so in \"warnings\" or suggest how to install what is missing.",
		sh.DisplayName(), sh, strings.Join(problems, "\n- "))
}

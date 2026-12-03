package safety

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/nware49/ezsh/internal/env"
)

// Severity of a validation issue.
type Severity int

// Issue severities.
const (
	// Warning is shown but does not block execution.
	Warning Severity = iota
	// Error means the command is very likely wrong for the target shell; the
	// engine asks the model to repair it, and the UI warns before running.
	Error
)

// Issue is a validation problem with a generated command.
type Issue struct {
	Severity Severity
	Code     string
	Message  string
}

// Report is the outcome of validating one command.
type Report struct {
	Assessment Assessment
	Issues     []Issue
	// Placeholder is set when the command contains unfilled placeholders
	// such as <PID> or /path/to/file; it must be edited before running.
	Placeholder string
}

// Errors returns the error-level issues.
func (r Report) Errors() []Issue {
	var out []Issue
	for _, i := range r.Issues {
		if i.Severity == Error {
			out = append(out, i)
		}
	}
	return out
}

// Validator checks commands against the detected environment.
type Validator struct {
	Env *env.Environment
	// LookPath reports whether an executable exists (defaults to exec.LookPath).
	LookPath func(name string) bool
	// NativeSyntax enables syntax checks with the real shell binary.
	NativeSyntax bool
	// Run executes a syntax checker (tests override it).
	Run func(ctx context.Context, name string, args ...string) (string, error)
}

// NewValidator returns a validator for env.
func NewValidator(e *env.Environment, nativeSyntax bool) *Validator {
	return &Validator{Env: e, NativeSyntax: nativeSyntax}
}

func (v *Validator) ctx() Context { return ContextFrom(v.Env) }

func (v *Validator) lookPath(name string) bool {
	if v.LookPath != nil {
		return v.LookPath(name)
	}
	if v.Env != nil && v.Env.HasUtility(strings.ToLower(name)) {
		return true
	}
	_, err := exec.LookPath(name)
	return err == nil
}

// Validate runs every check: risk analysis, shell compatibility, syntax and
// utility availability.
func (v *Validator) Validate(ctx context.Context, command string) Report {
	rep := Report{Assessment: Analyze(command, v.ctx())}
	rep.Issues = append(rep.Issues, v.Compat(command)...)
	rep.Issues = append(rep.Issues, v.Syntax(ctx, command)...)
	rep.Issues = append(rep.Issues, v.Availability(rep.Assessment)...)
	if ph := FindPlaceholder(command, v.Env.Shell.Name); ph != "" {
		rep.Placeholder = ph
		// A placeholder such as <PID> usually also breaks the syntax; report
		// the real cause instead of a confusing parser message.
		kept := rep.Issues[:0]
		for _, i := range rep.Issues {
			if i.Code != "syntax" {
				kept = append(kept, i)
			}
		}
		rep.Issues = append(kept, Issue{Error, "placeholder", fmt.Sprintf("contains the placeholder %s instead of a real value — compute it in the command, or ask which value to use", ph)})
	}
	if rep.Assessment.SessionChange && v.Env.Integration == "" {
		rep.Issues = append(rep.Issues, Issue{Warning, "session-state",
			"changes shell state (directory or variables); without shell integration (`ezsh init`) the change will not persist after ezsh exits"})
	}
	return rep
}

// --- compatibility ---------------------------------------------------------------------

var (
	cmdVarRe        = regexp.MustCompile(`%[A-Za-z_][A-Za-z0-9_()]*%`)
	psEnvRe         = regexp.MustCompile(`(?i)\$env:[a-z_]`)
	posixAssignRe   = regexp.MustCompile(`^(export\s+)?[A-Za-z_][A-Za-z0-9_]*=\S*(\s|$)`)
	psCmdletRe      = regexp.MustCompile(`^(?i)(get|set|new|remove|select|where|foreach|sort|invoke|start|stop|test|out|write|copy|move|rename|clear|add|measure|format|import|export|convertto|convertfrom|resolve|join|split|restart|enable|disable|install|uninstall|update|compare|group|tee|read|wait|push|pop)-[a-z]+$`)
	devNullRe       = regexp.MustCompile(`[12&]?>\s*/dev/null`)
	psDoLoopRe      = regexp.MustCompile(`;\s*do\s*\{`) // PowerShell do { } while/until loop
	nulRe           = regexp.MustCompile(`(?i)[12]?>\s*nul\b`)
	psAutomaticVars = map[string]bool{
		"HOME": true, "PWD": true, "PID": true, "PSHOME": true, "HOST": true, "PROFILE": true, "NULL": true, "TRUE": true,
		"FALSE": true, "ERROR": true, "INPUT": true, "MATCHES": true, "ARGS": true, "PSVERSIONTABLE": true, "LASTEXITCODE": true,
		"PSSCRIPTROOT": true, "PSCOMMANDPATH": true, "MYINVOCATION": true, "ISWINDOWS": true, "ISLINUX": true, "ISMACOS": true,
		"PSITEM": true, "PSEDITION": true, "OFS": true, "EXECUTIONCONTEXT": true, "SHELLID": true, "PSCULTURE": true,
	}
	upperVarRe = regexp.MustCompile(`\$([A-Z][A-Z0-9_]{1,})\b`)
)

// aliasParams lists the parameters of the cmdlets that common Windows
// PowerShell aliases (ls, rm, cp ...) resolve to. POSIX-style flags that are
// not a prefix of any of these fail at runtime.
var aliasParams = map[string][]string{
	"get-childitem":     {"path", "literalpath", "filter", "include", "exclude", "recurse", "depth", "force", "name", "attributes", "directory", "file", "hidden", "readonly", "system", "followsymlink"},
	"remove-item":       {"path", "literalpath", "filter", "include", "exclude", "recurse", "force", "credential", "stream"},
	"copy-item":         {"path", "literalpath", "destination", "container", "force", "filter", "include", "exclude", "recurse", "passthru", "credential", "fromsession", "tosession"},
	"move-item":         {"path", "literalpath", "destination", "force", "filter", "include", "exclude", "passthru", "credential"},
	"get-process":       {"name", "id", "inputobject", "includeusername", "module", "fileversioninfo", "computername"},
	"stop-process":      {"id", "name", "inputobject", "force", "passthru"},
	"get-content":       {"path", "literalpath", "readcount", "totalcount", "tail", "encoding", "raw", "wait", "delimiter", "head", "first", "last", "filter", "include", "exclude", "force", "stream", "asbytestream"},
	"invoke-webrequest": {"uri", "method", "body", "headers", "outfile", "usebasicparsing", "useragent", "credential", "contenttype", "infile", "passthru", "proxy", "timeoutsec", "maximumredirection", "websession", "sessionvariable", "skipcertificatecheck", "form", "resume", "authentication", "token"},
	"sort-object":       {"property", "descending", "unique", "top", "bottom", "stable", "casesensitive", "culture", "inputobject"},
	"start-sleep":       {"seconds", "milliseconds", "duration"},
	"compare-object":    {"referenceobject", "differenceobject", "syncwindow", "property", "excludedifferent", "includeequal", "passthru", "culture", "casesensitive"},
	"tee-object":        {"filepath", "literalpath", "append", "variable", "inputobject", "encoding"},
	"write-output":      {"inputobject", "noenumerate"},
	"set-location":      {"path", "literalpath", "passthru", "stackname"},
	"new-item":          {"path", "name", "itemtype", "value", "force", "credential"},
}

var commonParams = []string{"verbose", "debug", "erroraction", "warningaction", "informationaction", "errorvariable", "warningvariable",
	"informationvariable", "outvariable", "outbuffer", "pipelinevariable", "whatif", "confirm", "progressaction"}

// Compat detects syntax that belongs to a different shell than the target.
func (v *Validator) Compat(command string) []Issue {
	sh := v.Env.Shell.Name
	var issues []Issue
	add := func(sev Severity, code, msg string) { issues = append(issues, Issue{sev, code, msg}) }
	osFam := v.Env.OS.Family

	switch sh.Family() {
	case env.FamilyPowerShell:
		toks := lexPowerShell(command)
		for _, t := range toks {
			if t.kind == psSep && (t.text == "&&" || t.text == "||") && sh == env.PowerShell {
				add(Error, "ps51-chain", "Windows PowerShell 5.1 does not support && or ||; use ';' or `if ($?) { ... }`")
				break
			}
		}
		for _, stmt := range splitPSStatements(toks) {
			if len(stmt) == 0 || stmt[0].kind != psWord {
				continue
			}
			raw := stmt[0].val
			lname := strings.ToLower(raw)
			if lname == "export" || posixAssignRe.MatchString(stmt[0].text) && !strings.Contains(stmt[0].text, ":") {
				add(Error, "posix-assign", "`"+stmt[0].text+"` is POSIX shell syntax; in PowerShell set variables with $env:NAME = 'value'")
			}
			if target, ok := IsPowerShellAlias(lname, osFam); ok {
				if (lname == "curl" || lname == "wget") && sh == env.Pwsh {
					continue
				}
				for _, t := range stmt[1:] {
					if t.kind != psParamTok {
						continue
					}
					p := strings.TrimPrefix(t.val, "-")
					if i := strings.IndexByte(p, ':'); i >= 0 {
						p = p[:i]
					}
					if strings.HasPrefix(p, "-") || !paramExists(target, p) {
						add(Error, "alias-flags", fmt.Sprintf("in PowerShell `%s` is %s, which has no %s parameter; use the cmdlet's own parameters (or %s.exe for the native tool)", lname, cmdletDisplay(target), t.text, lname))
						break
					}
				}
				if lname == "where" && len(stmt) > 1 && stmt[1].kind == psWord && !strings.Contains(stmt[1].text, "{") && v.Env.IsWindows() {
					add(Error, "where-alias", "in PowerShell `where` is Where-Object; use `where.exe` or Get-Command to locate programs")
				}
			}
			if lname == "find" && v.Env.IsWindows() && len(stmt) > 1 && (stmt[1].val == "." || strings.HasPrefix(stmt[1].val, "-")) {
				add(Error, "find-exe", "on Windows `find` is find.exe (searches text in files), not POSIX find; use Get-ChildItem -Recurse")
			}
		}
		if v.Env.IsWindows() && devNullRe.MatchString(command) {
			add(Error, "devnull", "/dev/null does not exist on Windows; use `> $null` or `| Out-Null`")
		}
		if cmdVarRe.MatchString(command) {
			add(Error, "cmd-vars", "%NAME% is Command Prompt syntax; in PowerShell use $env:NAME")
		}
		if strings.Contains(command, " \\\n") || strings.HasSuffix(strings.TrimSpace(command), " \\") {
			add(Error, "posix-continuation", "PowerShell line continuation uses a backtick (`) or a trailing |, not a backslash")
		}
		// PowerShell's own do { } while/until loop also contains "; do"; only the POSIX form counts.
		posixText := psDoLoopRe.ReplaceAllString(command, ";{")
		for _, kw := range []string{"[[ ", " ]]", "; then", "; do", "; fi", "; done", "$((", "${"} {
			if strings.Contains(posixText, kw) && !(kw == "${" && regexp.MustCompile(`\$\{[A-Za-z_:]+\}`).MatchString(command)) {
				add(Error, "posix-syntax", "contains POSIX shell syntax ("+strings.TrimSpace(kw)+") that PowerShell does not understand")
				break
			}
		}
		for _, m := range upperVarRe.FindAllStringSubmatch(command, -1) {
			if !psAutomaticVars[m[1]] && !strings.Contains(strings.ToLower(command), "$"+strings.ToLower(m[1])+" =") && !strings.Contains(strings.ToLower(command), "$"+strings.ToLower(m[1])+"=") {
				add(Warning, "ps-envvar", fmt.Sprintf("$%s is a PowerShell variable, not an environment variable; did you mean $env:%s?", m[1], m[1]))
				break
			}
		}
	case env.FamilyCmd:
		lc := strings.ToLower(command)
		callsPS := strings.Contains(lc, "powershell") || strings.Contains(lc, "pwsh")
		if !callsPS && (psEnvRe.MatchString(command) || strings.Contains(command, "$_")) {
			add(Error, "ps-syntax", "contains PowerShell syntax ($env: / $_) that Command Prompt does not understand")
		}
		if strings.Contains(command, "%%") && regexp.MustCompile(`%%[A-Za-z]`).MatchString(command) {
			add(Error, "cmd-double-percent", "%%x is only valid inside batch files; at the interactive prompt FOR variables use a single % (e.g. %i)")
		}
		if devNullRe.MatchString(command) {
			add(Error, "devnull", "/dev/null does not exist in Command Prompt; redirect to nul")
		}
		if strings.Contains(command, "$(") && !callsPS {
			add(Error, "posix-subst", "$(...) command substitution does not exist in Command Prompt")
		}
		for _, w := range strings.Fields(command) {
			if strings.HasPrefix(w, "'") && !strings.HasSuffix(w, "'") && !strings.Contains(command, "for /f") && !strings.Contains(strings.ToLower(command), "for /f") {
				add(Warning, "cmd-single-quote", "Command Prompt does not treat single quotes as quotes; use double quotes")
				break
			}
		}
	default: // POSIX and fish
		lc := strings.ToLower(command)
		callsPS := strings.Contains(lc, "powershell") || strings.Contains(lc, "pwsh")
		if psEnvRe.MatchString(command) && !callsPS {
			add(Error, "ps-syntax", "$env:NAME is PowerShell syntax; use $NAME")
		}
		if cmdVarRe.MatchString(command) && !strings.Contains(command, "date +") && !strings.Contains(command, "printf") && !strings.Contains(command, "strftime") {
			add(Error, "cmd-vars", "%NAME% is Command Prompt syntax; use $NAME")
		}
		if nulRe.MatchString(command) {
			add(Error, "cmd-nul", "redirecting to nul is Command Prompt syntax; use /dev/null")
		}
		a := Analyze(command, v.ctx())
		for _, c := range a.Commands {
			if fam := a.CommandFamilies[c]; fam == env.FamilyPowerShell || fam == env.FamilyCmd {
				continue // nested code for another shell (pwsh -Command ...)
			}
			if psCmdletRe.MatchString(c) {
				add(Error, "ps-cmdlet", fmt.Sprintf("`%s` is a PowerShell cmdlet, not available in %s", c, sh.DisplayName()))
				break
			}
		}
		issues = append(issues, v.userlandIssues(command)...)
		if sh == env.Bash && !env.VersionAtLeast(v.Env.Shell.Version, 4, 0, true) {
			for _, f := range []string{"declare -A", "mapfile", "readarray", ",,}", "^^}", "&>>", "shopt -s globstar", "|&"} {
				if strings.Contains(command, f) {
					add(Error, "bash3", fmt.Sprintf("`%s` needs Bash 4+, but this is Bash %s", f, v.Env.Shell.Version))
					break
				}
			}
		}
		if sh == env.Fish {
			issues = append(issues, fishIssues(command, v.Env.Shell.Version)...)
		}
		if sh == env.Sh {
			for _, f := range []string{"[[ ", "<(", "function ", "$'", "&>", "==", "{1..", "${!", "declare ", "local -a", "source "} {
				if strings.Contains(command, f) {
					add(Error, "bashism", fmt.Sprintf("`%s` is Bash-only syntax; POSIX sh (%s) does not support it", strings.TrimSpace(f), orDefault(v.Env.Shell.Variant, "sh")))
					break
				}
			}
		}
	}
	return issues
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

func cmdletDisplay(lower string) string {
	parts := strings.Split(lower, "-")
	for i, p := range parts {
		if p != "" {
			parts[i] = strings.ToUpper(p[:1]) + p[1:]
		}
	}
	s := strings.Join(parts, "-")
	return strings.NewReplacer("Childitem", "ChildItem", "Webrequest", "WebRequest", "Restmethod", "RestMethod").Replace(s)
}

func paramExists(cmdlet, p string) bool {
	params, ok := aliasParams[cmdlet]
	if !ok {
		return true
	}
	p = strings.ToLower(p)
	for _, list := range [][]string{params, commonParams} {
		for _, name := range list {
			if strings.HasPrefix(name, p) {
				return true
			}
		}
	}
	return false
}

func splitPSStatements(toks []psToken) [][]psToken {
	var out [][]psToken
	var cur []psToken
	for _, t := range toks {
		if t.kind == psSep || t.kind == psPipe {
			out = append(out, cur)
			cur = nil
			continue
		}
		cur = append(cur, t)
	}
	return append(out, cur)
}

// userlandIssues flags GNU-only options on BSD systems and vice versa.
func (v *Validator) userlandIssues(command string) []Issue {
	var issues []Issue
	ul := v.Env.Userland
	a := newAnalysis(v.ctx())
	a.parse(command, v.Env.Shell.Name.Family(), v.Env.Shell.Name, 0)
	for _, p := range a.pipes {
		for _, c := range p.Stages {
			args := c.Args
			switch {
			case ul == "bsd":
				switch c.Name {
				case "sed":
					if i := indexOf(args, "-i"); i < len(args) && args[i] == "-i" && (i+1 >= len(args) || args[i+1] != "" && !strings.HasPrefix(args[i+1], ".")) {
						issues = append(issues, Issue{Error, "bsd-sed", "BSD/macOS sed needs an explicit backup suffix: use `sed -i '' ...` (or gsed)"})
					}
					if exactArg(args, "-r") {
						issues = append(issues, Issue{Error, "bsd-sed-r", "BSD/macOS sed uses -E for extended regexes, not -r"})
					}
				case "find":
					if exactArg(args, "-printf") {
						issues = append(issues, Issue{Error, "bsd-find", "BSD/macOS find has no -printf (use -exec stat, or gfind)"})
					}
				case "date":
					if flag(args, "d", "date") {
						issues = append(issues, Issue{Error, "bsd-date", "BSD/macOS date has no -d; use -v (e.g. date -v-1d) or gdate"})
					}
				case "stat":
					if flag(args, "c", "format") {
						issues = append(issues, Issue{Error, "bsd-stat", "BSD/macOS stat uses -f for formats, not -c"})
					}
				case "grep":
					if shortFlag(args, "P") {
						issues = append(issues, Issue{Error, "bsd-grep", "BSD/macOS grep has no -P (Perl regex); use -E or rg"})
					}
				case "ls":
					if longFlag(args, "color", "sort", "group-directories-first", "time-style", "human-readable") {
						issues = append(issues, Issue{Error, "bsd-ls", "BSD/macOS ls does not support GNU long options like --color or --sort"})
					}
				case "du":
					if longFlag(args, "max-depth") {
						issues = append(issues, Issue{Error, "bsd-du", "BSD/macOS du uses -d N instead of --max-depth"})
					}
				case "xargs":
					if exactArg(args, "-r", "--no-run-if-empty") {
						issues = append(issues, Issue{Warning, "bsd-xargs", "BSD/macOS xargs has no -r (it already skips empty input)"})
					}
				case "head", "tail":
					for _, x := range args {
						if strings.HasPrefix(x, "-") && len(x) > 1 && x[1] == '-' && isNumber(strings.TrimLeft(x, "-")) || c.Name == "head" && strings.HasPrefix(x, "-n-") {
							issues = append(issues, Issue{Error, "bsd-head", "negative line counts are a GNU extension"})
						}
					}
				}
			case ul == "gnu":
				switch c.Name {
				case "sed":
					if i := indexOf(args, "-i"); i < len(args)-1 && args[i] == "-i" && args[i+1] == "" {
						issues = append(issues, Issue{Error, "gnu-sed", "GNU sed takes no separate argument after -i; use `sed -i 's/a/b/' file`"})
					}
				case "date":
					if shortFlag(args, "v") {
						issues = append(issues, Issue{Error, "gnu-date", "GNU date has no -v; use -d (e.g. date -d '1 day ago')"})
					}
				case "stat":
					if exactArg(args, "-f") && !exactArg(args, "-c") {
						issues = append(issues, Issue{Warning, "gnu-stat", "on Linux `stat -f` shows filesystem status; file formats use -c"})
					}
				}
			}
		}
	}
	return issues
}

func fishIssues(command, version string) []Issue {
	var issues []Issue
	add := func(code, msg string) { issues = append(issues, Issue{Error, code, msg}) }
	checks := []struct{ needle, code, msg string }{
		{"[[", "fish-test", "fish has no [[ ]]; use `test` or `[ ]`"},
		{"$((", "fish-arith", "fish has no $(( )); use `math`"},
		{"${", "fish-braces", "fish variables are written $var, not ${var}"},
		{"<<", "fish-heredoc", "fish has no here-documents; use `printf` or `echo` with a pipe"},
		{"<(", "fish-procsubst", "fish has no <(...); use (command | psub)"},
		{"; then", "fish-if", "fish `if` blocks end with `end` and have no `then`"},
		{"; do", "fish-for", "fish loops are `for x in ...; ...; end` (no do/done)"},
		{"; done", "fish-for", "fish loops end with `end`, not `done`"},
		{"; fi", "fish-if", "fish `if` blocks end with `end`, not `fi`"},
		{"() {", "fish-function", "fish functions are `function name; ...; end`"},
	}
	for _, c := range checks {
		if strings.Contains(command, c.needle) {
			add(c.code, c.msg)
		}
	}
	if !env.VersionAtLeast(version, 3, 4, true) && strings.Contains(command, "$(") {
		add("fish-dollar-paren", "$(...) needs fish 3.4+; use (command)")
	}
	if !env.VersionAtLeast(version, 3, 0, true) && (strings.Contains(command, "&&") || strings.Contains(command, "||")) {
		add("fish-chain", "&& and || need fish 3.0+; use `; and` / `; or`")
	}
	return issues
}

// --- placeholders ----------------------------------------------------------------------------

var placeholderRes = []*regexp.Regexp{
	regexp.MustCompile(`<[A-Za-z][A-Za-z0-9_ .-]{0,30}>`),
	regexp.MustCompile(`\b(YOUR|MY)_[A-Z0-9_]{2,}\b`),
	regexp.MustCompile(`(^|[\s'"=:])/?path/to/[^\s'"]*`),
	regexp.MustCompile(`\[(PID|FILE|PATH|NAME|PORT|USER|HOST|BRANCH)\]`),
}

// FindPlaceholder returns the first unfilled placeholder in a command.
func FindPlaceholder(command string, sh env.Shell) string {
	for i, re := range placeholderRes {
		m := re.FindString(command)
		if m == "" {
			continue
		}
		if i == 0 && sh.Family() == env.FamilyPowerShell && strings.HasPrefix(m, "<#") {
			continue
		}
		return strings.Trim(strings.TrimSpace(m), `'"=:`)
	}
	return ""
}

// --- availability ----------------------------------------------------------------------------

var posixBuiltins = toSet("cd echo printf export unset set read test [ [[ source . alias unalias type command builtin eval exec exit return break continue local declare typeset let shift trap wait jobs fg bg kill pwd true false history ulimit umask getopts hash times readonly mapfile readarray compgen complete disown enable help logout popd pushd dirs shopt suspend caller coproc bind fc print whence autoload setopt unsetopt emulate zmodload rehash functions noglob time : if then else elif fi for while until do done case esac in function select { } ! sudo")

var fishBuiltins = toSet("set string math functions contains count status argparse and or not begin end switch case psub abbr bind commandline complete emit fish_add_path funced funcsave random read realpath set_color source test type ulimit wait echo printf cd pwd builtin command eval exec exit return history jobs fg bg disown path prompt_pwd open alias vared dirh prevd nextd pushd popd dirs time if else while for in function break continue true false :")

var cmdBuiltins = toSet("assoc break call cd chdir cls color copy date del dir echo endlocal erase exit for ftype goto if md mkdir mklink move path pause popd prompt pushd rd rem ren rename rmdir set setlocal shift start time title type ver verify vol else")

func toSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, f := range strings.Fields(s) {
		m[f] = true
	}
	return m
}

// Availability reports commands that are not installed.
func (v *Validator) Availability(a Assessment) []Issue {
	var issues []Issue
	sh := v.Env.Shell.Name
	for _, raw := range a.Commands {
		name := strings.Trim(raw, `"'`)
		n := normName(name)
		if n == "" || strings.HasPrefix(n, "[") || strings.HasPrefix(name, "./") || strings.HasPrefix(name, ".\\") {
			continue
		}
		fam := sh.Family()
		if f, ok := a.CommandFamilies[raw]; ok && f != "" {
			fam = f
		}
		switch fam {
		case env.FamilyPowerShell:
			if strings.Contains(n, "-") && !strings.Contains(n, ".") || psKeywords[n] || n == "mkdir" || n == "md" || n == "prompt" || n == "help" {
				continue
			}
			if _, ok := IsPowerShellAlias(n, v.Env.OS.Family); ok {
				continue
			}
		case env.FamilyCmd:
			if cmdBuiltins[n] {
				continue
			}
		case env.FamilyFish:
			if fishBuiltins[n] {
				continue
			}
		default:
			if posixBuiltins[n] {
				continue
			}
		}
		if v.lookPath(name) || v.lookPath(n) {
			continue
		}
		hint := ""
		if v.Env.WSL != nil && !strings.HasSuffix(strings.ToLower(name), ".exe") && v.lookPath(name+".exe") {
			continue
		}
		issues = append(issues, Issue{Error, "missing-utility", fmt.Sprintf("`%s` is not installed (not found on PATH)%s", name, hint)})
	}
	return issues
}

// --- native syntax checks -----------------------------------------------------------------------

// Syntax checks the command with a parser for the target shell. Bash, sh and
// zsh are parsed in-process; zsh, fish and PowerShell use the real shell
// with a no-execute mode when NativeSyntax is enabled. Nothing is executed.
func (v *Validator) Syntax(ctx context.Context, command string) []Issue {
	sh := v.Env.Shell.Name
	switch sh.Family() {
	case env.FamilyPOSIX:
		if sh == env.Zsh && v.NativeSyntax && v.Env.Shell.Path != "" {
			return v.native(ctx, v.Env.Shell.Path, "-n", "-c", command)
		}
		if _, err := ParsePOSIX(command, sh); err != nil {
			if sh == env.Zsh {
				return nil // the in-process zsh parser is partial; don't block
			}
			return []Issue{{Error, "syntax", fmt.Sprintf("%s syntax error: %v", sh.DisplayName(), err)}}
		}
		if sh != env.Sh && v.NativeSyntax && v.Env.Shell.Path != "" && v.Env.Shell.Variant != "msys" {
			return v.native(ctx, v.Env.Shell.Path, "-n", "-c", command)
		}
	case env.FamilyFish:
		if v.NativeSyntax && v.Env.Shell.Path != "" {
			return v.native(ctx, v.Env.Shell.Path, "--no-execute", "-c", command)
		}
	case env.FamilyPowerShell:
		if v.NativeSyntax && v.Env.Shell.Path != "" {
			script := "$e=$null; $s=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" +
				base64.StdEncoding.EncodeToString([]byte(command)) + "')); $null=[System.Management.Automation.Language.Parser]::ParseInput($s,[ref]$null,[ref]$e); " +
				"foreach($x in $e){ 'line ' + $x.Extent.StartLineNumber + ': ' + $x.Message }"
			return v.native(ctx, v.Env.Shell.Path, "-NoLogo", "-NoProfile", "-NonInteractive", "-EncodedCommand", EncodePowerShell(script))
		}
	case env.FamilyCmd:
		if strings.Count(command, `"`)%2 != 0 {
			return []Issue{{Error, "syntax", "unbalanced double quotes"}}
		}
		depth := 0
		inQ := false
		for i := 0; i < len(command); i++ {
			switch command[i] {
			case '"':
				inQ = !inQ
			case '^':
				i++
			case '(':
				if !inQ {
					depth++
				}
			case ')':
				if !inQ {
					depth--
				}
			}
		}
		if depth != 0 {
			return []Issue{{Error, "syntax", "unbalanced parentheses"}}
		}
	}
	return nil
}

func (v *Validator) native(ctx context.Context, name string, args ...string) []Issue {
	run := v.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) (string, error) {
			ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, name, args...)
			hideConsole(cmd)
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return strings.TrimSpace(string(out)), err
		}
	}
	out, err := run(ctx, name, args...)
	if ctx.Err() != nil {
		return nil
	}
	if v.Env.Shell.Name.Family() == env.FamilyPowerShell {
		if err != nil && out == "" {
			return nil // could not run the checker; don't block
		}
		if strings.TrimSpace(out) != "" {
			return []Issue{{Error, "syntax", "PowerShell parser: " + firstLines(out, 3)}}
		}
		return nil
	}
	if err != nil {
		var ee *exec.ExitError
		if asExitError(err, &ee) || out != "" {
			if out == "" {
				out = err.Error()
			}
			return []Issue{{Error, "syntax", v.Env.Shell.Name.DisplayName() + " syntax error: " + firstLines(out, 3)}}
		}
	}
	return nil
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[:n]
	}
	return strings.Join(lines, " | ")
}

// EncodePowerShell encodes a script for -EncodedCommand (base64 UTF-16LE).
func EncodePowerShell(script string) string {
	u := utf16.Encode([]rune(script))
	b := make([]byte, len(u)*2)
	for i, c := range u {
		b[2*i] = byte(c)
		b[2*i+1] = byte(c >> 8)
	}
	return base64.StdEncoding.EncodeToString(b)
}

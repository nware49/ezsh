package safety

import (
	"fmt"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// maxDepth bounds recursion into nested code (bash -c '...', script blocks).
const maxDepth = 5

// cmd is one simple command, as produced by any of the shell parsers.
type cmd struct {
	Name    string // normalised: lower-case base name without .exe
	Raw     string // name as written
	Args    []string
	Dynamic bool // the command name is computed at runtime
	// DynArgs marks args whose value is computed at runtime (same length as Args).
	DynArgs []bool
	Redirs  []redir
	// Subst lists the (normalised) names of commands executed inside
	// substitutions in this command's words: $(...), <(...), (...) etc.
	Subst  []string
	Text   string
	Family env.Family
	// FromStdin marks a command whose arguments come from stdin (xargs).
	FromStdin bool
	// Remote marks commands that run on another machine (ssh host cmd).
	Remote bool
}

type redir struct {
	Op     string
	Target string
}

type pipeline struct {
	Stages []*cmd
}

// analysis accumulates state while analysing one command line.
type analysis struct {
	ctx      Context
	pipes    []*pipeline
	findings []Finding
	readOnly bool
	session  bool
	commands map[string]env.Family
	funcs    map[string]bool
	notes    []string
	seen     map[string]bool
	allText  strings.Builder
	// nestCount bounds total nested analyses (bash -c 'bash -c ...').
	nestCount int
}

// Analyze classifies a command for the given context using rules only.
func Analyze(command string, ctx Context) Assessment {
	a := newAnalysis(ctx)
	command = strings.TrimSpace(command)
	if command == "" {
		return Assessment{ReadOnly: true}
	}
	a.parse(command, ctx.Shell.Family(), ctx.Shell, 0)
	a.evaluate()
	res := Assessment{Findings: a.findings, ReadOnly: a.readOnly, SessionChange: a.session, Note: strings.Join(a.notes, "; ")}
	res.CommandFamilies = map[string]env.Family{}
	for c, fam := range a.commands {
		res.Commands = append(res.Commands, c)
		res.CommandFamilies[c] = fam
	}
	res.finish()
	return res
}

func newAnalysis(ctx Context) *analysis {
	return &analysis{ctx: ctx, readOnly: true, commands: map[string]env.Family{}, funcs: map[string]bool{}, seen: map[string]bool{}}
}

// parse dispatches to the parser for the shell family and records pipelines.
func (a *analysis) parse(text string, fam env.Family, sh env.Shell, depth int) []*pipeline {
	if depth > maxDepth {
		a.add("nesting", High, "deeply nested code that ezsh cannot fully analyse", "")
		return nil
	}
	a.allText.WriteString(text)
	a.allText.WriteByte('\n')
	var pipes []*pipeline
	switch fam {
	case env.FamilyPowerShell:
		pipes = parsePowerShell(a, text, depth)
	case env.FamilyCmd:
		pipes = parseCmd(a, text, depth)
	case env.FamilyFish:
		pipes = parseFish(a, text, depth)
	default:
		pipes = parsePOSIX(a, text, sh, depth)
	}
	for _, p := range pipes {
		for _, c := range p.Stages {
			if c.Family == "" {
				c.Family = fam
			}
		}
	}
	a.pipes = append(a.pipes, pipes...)
	return pipes
}

// nested analyses an embedded code string and returns the command names in it.
func (a *analysis) nested(text string, fam env.Family, depth int) []string {
	a.nestCount++
	if a.nestCount > 64 {
		a.add("nesting", High, "deeply nested code that ezsh cannot fully analyse", "")
		return nil
	}
	var sh env.Shell
	switch fam {
	case env.FamilyPowerShell:
		sh = env.Pwsh
	case env.FamilyCmd:
		sh = env.Cmd
	case env.FamilyFish:
		sh = env.Fish
	default:
		sh = env.Bash
	}
	pipes := a.parse(text, fam, sh, depth+1)
	var names []string
	for _, p := range pipes {
		for _, c := range p.Stages {
			if c.Name != "" {
				names = append(names, c.Name)
			}
			names = append(names, c.Subst...)
		}
	}
	return names
}

func (a *analysis) add(rule string, risk Risk, reason, fragment string) {
	key := rule + "\x00" + reason + "\x00" + fragment
	if a.seen[key] {
		return
	}
	a.seen[key] = true
	if len(fragment) > 120 {
		fragment = fragment[:117] + "..."
	}
	a.findings = append(a.findings, Finding{Rule: rule, Risk: risk, Reason: reason, Fragment: fragment})
	if risk >= Medium {
		a.readOnly = false
	}
}

// evaluate applies per-command and per-pipeline rules.
func (a *analysis) evaluate() {
	// Rules may parse nested code (bash -c '...', powershell -Command ...),
	// which appends pipelines; iterate by index so those are evaluated too.
	for i := 0; i < len(a.pipes); i++ {
		p := a.pipes[i]
		for j, c := range p.Stages {
			a.evalCmd(c, p, j)
		}
		a.evalPipeline(p)
	}
	a.evalWholeLine()
}

// evalCmd applies rules to one command and reports whether it is read-only.
func (a *analysis) evalCmd(c *cmd, p *pipeline, stage int) bool {
	a.evalRedirs(c)
	if c.Dynamic {
		a.add("dynamic.command", High, "runs a command whose name is computed at runtime, so ezsh cannot see what it is", c.Text)
		return false
	}
	if c.Name == "" {
		return true
	}
	if a.funcs[c.Name] {
		return true // calls a function defined in the same command; its body was analysed
	}
	if c.Name != "[expression]" {
		// $x.Prop / $_.Length statements are values, not programs to look up on PATH
		a.commands[strings.Trim(c.Raw, `"'`)] = c.Family
	}

	r := &rc{a: a, c: c, p: p, stage: stage}
	matched := false
	if isVersionOrHelp(c.Args) {
		r.ro = true
		matched = true
	}
	if !matched {
		matched = a.applyRules(r)
	}
	if !matched {
		r.ro = false
		r.add("unverified", Medium, fmt.Sprintf("ezsh cannot verify that `%s` is read-only", c.Raw))
	}
	if !r.ro && !r.added {
		r.add("modifies", Medium, fmt.Sprintf("`%s` may change files or system state", c.Raw))
	}
	if !r.ro {
		a.readOnly = false
	}
	a.checkCredentials(c)
	return r.ro
}

// applyRules runs the rule tables appropriate for the command's dialect.
func (a *analysis) applyRules(r *rc) bool {
	c := r.c
	switch c.Family {
	case env.FamilyPowerShell:
		if powershellRules(r) {
			return true
		}
		if a.ctx.OS == "windows" || strings.HasSuffix(strings.ToLower(c.Raw), ".exe") {
			if windowsRules(r) {
				return true
			}
		} else if posixRules(r) {
			return true
		}
		return commonRules(r)
	case env.FamilyCmd:
		if cmdBuiltinRules(r) || windowsRules(r) {
			return true
		}
		return commonRules(r)
	default:
		if posixRules(r) || commonRules(r) {
			return true
		}
		if a.ctx.OS == "windows" || strings.HasSuffix(strings.ToLower(c.Raw), ".exe") {
			return windowsRules(r)
		}
		return false
	}
}

// --- rule context ---------------------------------------------------------------

// rc is passed to rule functions.
type rc struct {
	a     *analysis
	c     *cmd
	p     *pipeline
	stage int
	ro    bool
	added bool
}

func (r *rc) add(rule string, risk Risk, reason string) {
	r.added = true
	r.a.add(rule, risk, reason, r.c.Text)
}

func (r *rc) readOnly() bool { r.ro = true; return true }

// medium records a state-changing command with a reason.
func (r *rc) medium(rule, reason string) bool {
	r.add(rule, Medium, reason)
	return true
}

// inner re-evaluates the wrapped command of a wrapper (sudo, env, xargs ...).
func (r *rc) inner(args []string, dyn []bool) bool {
	if len(args) == 0 {
		return false
	}
	inner := &cmd{
		Raw: args[0], Name: normName(args[0]), Args: args[1:], Family: r.c.Family,
		Subst: r.c.Subst, Text: r.c.Text, FromStdin: r.c.FromStdin, Remote: r.c.Remote,
	}
	if len(dyn) == len(args) {
		inner.Dynamic = dyn[0]
		inner.DynArgs = dyn[1:]
	}
	r.ro = r.a.evalCmd(inner, r.p, r.stage)
	r.added = true // the inner command recorded its own reasons
	return true
}

// evalRedirs inspects output redirections.
func (a *analysis) evalRedirs(c *cmd) {
	for _, rd := range c.Redirs {
		if !strings.Contains(rd.Op, ">") {
			continue
		}
		t := strings.Trim(rd.Target, `"'`)
		lt := strings.ToLower(t)
		if t == "" || strings.HasPrefix(t, "&") || isNullDevice(lt) {
			continue
		}
		a.readOnly = false
		frag := strings.TrimSpace(rd.Op + " " + t)
		switch classifyWritePath(t, a.ctx) {
		case pathDevice:
			a.add("redirect.device", Critical, "writes directly to a disk or memory device", frag)
		case pathCriticalFile:
			a.add("redirect.critical", Critical, "overwrites a critical system file", frag)
		case pathSystem:
			a.add("redirect.system", High, "writes to a system configuration location", frag)
		case pathSecurity:
			a.add("redirect.security", High, "modifies SSH keys or security configuration", frag)
		case pathShellStartup:
			a.add("redirect.startup", Medium, "modifies a shell startup file", frag)
		default:
			if rd.Op == ">>" || strings.HasSuffix(rd.Op, ">>") {
				a.add("redirect.append", Medium, "appends to "+t, frag)
			} else {
				a.add("redirect.write", Medium, "writes (overwrites) "+t, frag)
			}
		}
	}
	if c.Name == "" && len(c.Redirs) > 0 && !c.Dynamic {
		for _, rd := range c.Redirs {
			if rd.Op == ">" && !isNullDevice(strings.ToLower(rd.Target)) {
				a.add("redirect.truncate", Medium, "truncates "+rd.Target+" to zero length", c.Text)
			}
		}
	}
}

func isNullDevice(lt string) bool {
	switch lt {
	case "/dev/null", "/dev/stdout", "/dev/stderr", "/dev/tty", "nul", "nul:", "$null", "con", "-":
		return true
	}
	return strings.HasPrefix(lt, "/dev/fd/")
}

// checkCredentials flags commands that read or transmit secret files.
func (a *analysis) checkCredentials(c *cmd) {
	if printsValues[c.Name] {
		for _, arg := range c.Args {
			if refsSecretVariable(arg) {
				a.add("credentials.variable", High, "prints a secret-looking environment variable", c.Text)
				return
			}
		}
	}
	if metadataOnly[c.Name] {
		return
	}
	for _, arg := range c.Args {
		if isCredentialPath(arg) {
			a.add("credentials.read", High, "reads or transmits a credential/secret file", c.Text)
			return
		}
		if looksLikeHistoryFile(arg) {
			a.add("credentials.history", Medium, "prints shell history, which can contain secrets", c.Text)
		}
	}
}

// evalPipeline applies rules that depend on how stages are connected.
func (a *analysis) evalPipeline(p *pipeline) {
	sawDownloader, sawDecoder, sawCredential := false, false, false
	for i, c := range p.Stages {
		name := effectiveName(c)
		if i > 0 && readsCodeFromStdin(c) {
			switch {
			case sawDownloader:
				a.add("remote.pipe", Critical, "downloads a script and runs it immediately without review", joinStages(p))
			case sawDecoder:
				a.add("obfuscated.pipe", Critical, "decodes hidden content and runs it", joinStages(p))
			default:
				a.add("stdin.interpreter", High, "pipes generated text into an interpreter", joinStages(p))
			}
		}
		if i > 0 && sawCredential && isNetworkSender(name) {
			a.add("credentials.exfiltrate", Critical, "sends credential data over the network", joinStages(p))
		}
		if isDownloader(c) {
			sawDownloader = true
		}
		if isDecoder(c) {
			sawDecoder = true
		}
		for _, arg := range c.Args {
			if isCredentialPath(arg) {
				sawCredential = true
			}
		}
		// Interpreters fed downloaded content through substitution:
		// bash <(curl ...), sh -c "$(curl ...)", eval "$(wget -O- ...)".
		if isInterpreterOrEval(name) {
			for _, s := range c.Subst {
				if downloaderNames[s] {
					a.add("remote.subst", Critical, "downloads a script and runs it immediately without review", c.Text)
				}
			}
		}
	}
}

// evalWholeLine applies rules spanning separate commands.
func (a *analysis) evalWholeLine() {
	var download, execute, credential, network bool
	for _, p := range a.pipes {
		for _, c := range p.Stages {
			name := effectiveName(c)
			if isDownloader(c) {
				download = true
			}
			if isNetworkSender(name) || isDownloader(c) {
				network = true
			}
			for _, arg := range c.Args {
				if isCredentialPath(arg) {
					credential = true
				}
			}
			if runsLocalFile(c) {
				execute = true
			}
		}
	}
	if download && execute {
		a.add("remote.download-exec", High, "downloads a file and then executes it", "")
	}
	if credential && network {
		a.add("credentials.exfiltrate", Critical, "combines credential files with a network transfer", "")
	}
	text := strings.ToLower(a.allText.String())
	if strings.Contains(text, ":(){") || strings.Contains(text, ":(){ :|:& };:") || strings.Contains(strings.ReplaceAll(text, " ", ""), ":(){:|:&};:") {
		a.add("forkbomb", Critical, "fork bomb: exhausts system resources", "")
	}
}

func joinStages(p *pipeline) string {
	parts := make([]string, 0, len(p.Stages))
	for _, c := range p.Stages {
		parts = append(parts, c.Raw)
	}
	return strings.Join(parts, " | ")
}

// normName normalises a command name: base name, lower case, no .exe.
func normName(n string) string {
	n = strings.Trim(n, `"'`)
	n = strings.TrimPrefix(n, `\`) // \rm bypasses aliases in POSIX shells
	if i := strings.LastIndexAny(n, `/\`); i >= 0 && i < len(n)-1 {
		n = n[i+1:]
	}
	n = strings.ToLower(n)
	for _, ext := range []string{".exe", ".com", ".cmd", ".bat"} {
		n = strings.TrimSuffix(n, ext)
	}
	return n
}

// isVersionOrHelp reports args that only ask for version/help output.
func isVersionOrHelp(args []string) bool {
	if len(args) != 1 {
		return false
	}
	switch strings.ToLower(args[0]) {
	case "--version", "-version", "--help", "-help", "-h", "/?", "-?", "version", "help", "-v", "-V":
		return true
	}
	return false
}

// effectiveName unwraps sudo/env-style prefixes for pipeline checks.
func effectiveName(c *cmd) string {
	name := c.Name
	args := c.Args
	for i := 0; i < 4; i++ {
		switch name {
		case "sudo", "doas", "env", "nice", "nohup", "time", "command", "exec", "stdbuf":
			j := 0
			for j < len(args) && (strings.HasPrefix(args[j], "-") || strings.Contains(args[j], "=")) {
				j++
			}
			if j >= len(args) {
				return name
			}
			name, args = normName(args[j]), args[j+1:]
		default:
			return name
		}
	}
	return name
}

var interpreterNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true, "fish": true, "ash": true, "mksh": true,
	"csh": true, "tcsh": true, "python": true, "python2": true, "python3": true, "perl": true, "ruby": true,
	"node": true, "php": true, "lua": true, "invoke-expression": true, "iex": true, "powershell": true,
	"pwsh": true, "cmd": true, "osascript": true, "deno": true, "bun": true, "tclsh": true, "r": false,
}

func isInterpreterOrEval(name string) bool {
	return interpreterNames[name] || name == "eval" || name == "source" || name == "." || name == "invoke-command"
}

// readsCodeFromStdin reports an interpreter that will execute its stdin.
func readsCodeFromStdin(c *cmd) bool {
	name := effectiveName(c)
	if name == "invoke-expression" || name == "iex" {
		return true
	}
	if name == "source" || name == "." {
		p := positionals(c.Args)
		return len(p) == 0 || p[0] == "-" || p[0] == "/dev/stdin"
	}
	if !interpreterNames[name] {
		return false
	}
	args := c.Args
	if name != c.Name {
		// skip wrapper args up to the interpreter
		for i, a := range args {
			if normName(a) == name {
				args = args[i+1:]
				break
			}
		}
	}
	for _, a := range args {
		la := strings.ToLower(a)
		switch {
		case la == "-" || la == "-s" || la == "/dev/stdin" || la == "-command" && false:
			return true
		case la == "-c" || la == "-e" || la == "-m" || la == "-r" || la == "/c" || la == "/k" || la == "-command" || la == "-file" || la == "-encodedcommand":
			return false
		case !strings.HasPrefix(la, "-"):
			return false // a script file argument: stdin is data
		}
	}
	return true
}

var downloaderNames = map[string]bool{
	"curl": true, "wget": true, "fetch": true, "aria2c": true, "http": true, "https": true, "xh": true,
	"invoke-webrequest": true, "invoke-restmethod": true, "iwr": true, "irm": true, "start-bitstransfer": true,
	"bitsadmin": true,
}

func isDownloader(c *cmd) bool {
	name := effectiveName(c)
	if downloaderNames[name] {
		return true
	}
	if name == "certutil" {
		for _, a := range c.Args {
			if strings.Contains(strings.ToLower(a), "urlcache") {
				return true
			}
		}
	}
	return false
}

func isDecoder(c *cmd) bool {
	name := effectiveName(c)
	switch name {
	case "base64", "base32", "basenc":
		return hasAnyArg(c.Args, "-d", "--decode", "-D")
	case "xxd":
		return hasAnyArg(c.Args, "-r", "-revert")
	case "openssl":
		return hasAnyArg(c.Args, "-d", "base64")
	case "certutil":
		return hasAnyArgFold(c.Args, "-decode", "/decode")
	case "gunzip", "zcat", "unxz", "xzcat", "bzcat":
		return true
	}
	return strings.Contains(strings.ToLower(c.Text), "frombase64string")
}

var networkSenders = map[string]bool{
	"curl": true, "wget": true, "nc": true, "ncat": true, "netcat": true, "socat": true, "scp": true, "sftp": true,
	"rsync": true, "ssh": true, "ftp": true, "invoke-webrequest": true, "invoke-restmethod": true, "iwr": true,
	"irm": true, "send-mailmessage": true, "mail": true, "sendmail": true, "telnet": true, "http": true, "xh": true,
}

func isNetworkSender(name string) bool { return networkSenders[name] }

// runsLocalFile reports commands that execute a (likely just downloaded) file.
func runsLocalFile(c *cmd) bool {
	name := effectiveName(c)
	raw := strings.Trim(c.Raw, `"'`)
	if strings.HasPrefix(raw, "./") || strings.HasPrefix(raw, ".\\") {
		return true
	}
	switch name {
	case "msiexec", "start-process", "invoke-item", "ii", "start":
		return true
	case "chmod":
		return hasAnyArg(c.Args, "+x", "u+x", "a+x", "755", "0755", "700", "0700")
	case "sh", "bash", "zsh", "python", "python3", "perl", "ruby", "node", "powershell", "pwsh":
		for _, a := range c.Args {
			if !strings.HasPrefix(a, "-") {
				return true
			}
		}
	}
	return false
}

func hasAnyArg(args []string, want ...string) bool {
	for _, a := range args {
		for _, w := range want {
			if a == w {
				return true
			}
		}
	}
	return false
}

func hasAnyArgFold(args []string, want ...string) bool {
	for _, a := range args {
		for _, w := range want {
			if strings.EqualFold(a, w) {
				return true
			}
		}
	}
	return false
}

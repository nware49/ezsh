package safety

import (
	"regexp"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// PowerShell tokenizer. It understands enough of the language to find every
// command invocation: quoting ('..' with '' escape, ".." with ` escape and
// $() subexpressions), here-strings, comments, script blocks {..},
// subexpressions $(..) @(..) (..), type literals [..]::Member(..), the call
// (&) and dot-source (.) operators, assignments, pipes, ; && || and
// redirections. Script blocks and subexpressions are analysed recursively.

type psKind int

const (
	psWord psKind = iota
	psString
	psVar
	psParamTok
	psBlock   // { ... }
	psSubexpr // $( ... ) @( ... ) ( ... )
	psType    // [Type] or [Type]::Member(...)
	psPipe
	psSep // ; newline && ||
	psCall
	psAssign
	psRedirect
	psComma
)

type psToken struct {
	kind  psKind
	text  string // raw text
	val   string // unquoted value
	inner string // contents of blocks/subexpressions/strings with $()
	dyn   bool
}

type psLexer struct {
	src  string
	i    int
	toks []psToken
}

func lexPowerShell(src string) []psToken {
	l := &psLexer{src: src}
	l.run()
	return l.toks
}

func (l *psLexer) peek(n int) byte {
	if l.i+n < len(l.src) {
		return l.src[l.i+n]
	}
	return 0
}

func (l *psLexer) emit(k psKind, text, val string) {
	l.toks = append(l.toks, psToken{kind: k, text: text, val: val})
}

func (l *psLexer) run() {
	for l.i < len(l.src) {
		c := l.src[l.i]
		switch {
		case c == ' ' || c == '\t' || c == '\r':
			l.i++
		case c == '`' && (l.peek(1) == '\n' || l.peek(1) == '\r'):
			l.i += 2 // line continuation
		case c == '\n' || c == ';':
			l.emit(psSep, string(c), "")
			l.i++
		case c == '#':
			for l.i < len(l.src) && l.src[l.i] != '\n' {
				l.i++
			}
		case c == '<' && l.peek(1) == '#':
			end := strings.Index(l.src[l.i:], "#>")
			if end < 0 {
				l.i = len(l.src)
			} else {
				l.i += end + 2
			}
		case c == '|':
			if l.peek(1) == '|' {
				l.emit(psSep, "||", "")
				l.i += 2
			} else {
				l.emit(psPipe, "|", "")
				l.i++
			}
		case c == '&':
			if l.peek(1) == '&' {
				l.emit(psSep, "&&", "")
				l.i += 2
			} else {
				l.emit(psCall, "&", "")
				l.i++
			}
		case c == ',':
			l.emit(psComma, ",", "")
			l.i++
		case c == '{':
			inner := l.balanced('{', '}')
			l.toks = append(l.toks, psToken{kind: psBlock, text: "{" + inner + "}", inner: inner})
		case c == '(':
			inner := l.balanced('(', ')')
			l.toks = append(l.toks, psToken{kind: psSubexpr, text: "(" + inner + ")", inner: inner, dyn: true})
		case (c == '$' || c == '@') && l.peek(1) == '(':
			l.i++
			inner := l.balanced('(', ')')
			l.toks = append(l.toks, psToken{kind: psSubexpr, text: string(c) + "(" + inner + ")", inner: inner, dyn: true})
		case c == '@' && (l.peek(1) == '"' || l.peek(1) == '\'') && (l.peek(2) == '\n' || l.peek(2) == '\r'):
			l.hereString()
		case c == '@' && l.peek(1) == '{':
			l.i++
			inner := l.balanced('{', '}')
			l.toks = append(l.toks, psToken{kind: psSubexpr, text: "@{" + inner + "}", inner: "", dyn: true})
		case c == '\'':
			l.singleQuoted()
		case c == '"':
			l.doubleQuoted()
		case c == '[' && l.atTokenStart():
			l.typeLiteral()
		case c == '$':
			l.variable()
		case c == '=' && l.peek(1) != '=':
			l.emit(psAssign, "=", "")
			l.i++
		case (c == '+' || c == '-' || c == '*' || c == '/' || c == '%' || c == '?') && l.peek(1) == '=' && l.atTokenStart():
			l.emit(psAssign, string(c)+"=", "")
			l.i += 2
		case c == '>' || (c == '*' || c >= '1' && c <= '6') && l.peek(1) == '>':
			l.redirect()
		case c == '-' && l.atTokenStart() && isIdentStart(l.peek(1)):
			l.param()
		default:
			start := l.i
			val := l.bareword()
			if l.i == start {
				l.i++ // unknown single char
				continue
			}
			l.emit(psWord, l.src[start:l.i], val)
		}
	}
}

// param lexes -Name or -Name:value.
func (l *psLexer) param() {
	start := l.i
	l.i++
	for l.i < len(l.src) && isIdentChar(l.src[l.i]) {
		l.i++
	}
	name := l.src[start:l.i]
	if l.peek(0) == ':' {
		l.i++
		val := l.bareword()
		if val == "" && (l.peek(0) == '$' || l.peek(0) == '\'' || l.peek(0) == '"') {
			// -Param:$value / -Param:'x': consume the value token separately
			l.emit(psParamTok, name, strings.ToLower(name))
			return
		}
		l.toks = append(l.toks, psToken{kind: psParamTok, text: l.src[start:l.i], val: strings.ToLower(name) + ":" + val})
		return
	}
	l.emit(psParamTok, name, strings.ToLower(name))
}

func isIdentStart(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' }
func isIdentChar(c byte) bool  { return isIdentStart(c) || c >= '0' && c <= '9' || c == '-' }

func (l *psLexer) atTokenStart() bool {
	if l.i == 0 {
		return true
	}
	return strings.ContainsRune(" \t\n;|&(,={", rune(l.src[l.i-1]))
}

// bareword reads an unquoted word, processing backtick escapes.
func (l *psLexer) bareword() string {
	var sb strings.Builder
	for l.i < len(l.src) {
		c := l.src[l.i]
		if strings.ContainsRune(" \t\r\n;|&(){},'\"", rune(c)) {
			break
		}
		if c == '>' {
			break
		}
		if c == '`' && l.i+1 < len(l.src) {
			sb.WriteByte(l.src[l.i+1])
			l.i += 2
			continue
		}
		if c == '$' && l.peek(1) == '(' {
			break
		}
		if c == '=' && sb.Len() == 0 {
			break
		}
		sb.WriteByte(c)
		l.i++
	}
	return sb.String()
}

// balanced reads from an opening delimiter to its match, respecting quotes.
func (l *psLexer) balanced(open, close byte) string {
	depth := 0
	start := l.i + 1
	inS, inD := false, false
	for l.i < len(l.src) {
		c := l.src[l.i]
		switch {
		case inS:
			if c == '\'' {
				inS = false
			}
		case inD:
			if c == '`' {
				l.i++
			} else if c == '"' {
				inD = false
			}
		case c == '\'':
			inS = true
		case c == '"':
			inD = true
		case c == '#' && (l.i == 0 || l.src[l.i-1] == ' ' || l.src[l.i-1] == '\n' || l.src[l.i-1] == '\t'):
			for l.i < len(l.src) && l.src[l.i] != '\n' {
				l.i++
			}
			continue
		case c == open:
			depth++
		case c == close:
			depth--
			if depth == 0 {
				inner := l.src[start:l.i]
				l.i++
				return inner
			}
		}
		l.i++
	}
	return l.src[min(start, len(l.src)):]
}

func (l *psLexer) singleQuoted() {
	start := l.i
	l.i++
	var sb strings.Builder
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '\'' {
			if l.peek(1) == '\'' {
				sb.WriteByte('\'')
				l.i += 2
				continue
			}
			l.i++
			break
		}
		sb.WriteByte(c)
		l.i++
	}
	l.toks = append(l.toks, psToken{kind: psString, text: l.src[start:l.i], val: sb.String()})
}

func (l *psLexer) doubleQuoted() {
	start := l.i
	l.i++
	var sb, inner strings.Builder
	dyn := false
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '`' && l.i+1 < len(l.src) {
			sb.WriteByte(l.src[l.i+1])
			l.i += 2
			continue
		}
		if c == '"' {
			if l.peek(1) == '"' {
				sb.WriteByte('"')
				l.i += 2
				continue
			}
			l.i++
			break
		}
		if c == '$' && l.peek(1) == '(' {
			l.i++
			sub := l.balanced('(', ')')
			inner.WriteString(sub + "\n")
			sb.WriteString("$(" + sub + ")")
			dyn = true
			continue
		}
		if c == '$' && (isIdentStart(l.peek(1)) || l.peek(1) == '{' || l.peek(1) == '_') {
			dyn = true
		}
		sb.WriteByte(c)
		l.i++
	}
	l.toks = append(l.toks, psToken{kind: psString, text: l.src[start:l.i], val: sb.String(), inner: inner.String(), dyn: dyn})
}

func (l *psLexer) hereString() {
	quote := l.src[l.i+1]
	start := l.i
	end := strings.Index(l.src[l.i+2:], "\n"+string(quote)+"@")
	var body string
	if end < 0 {
		body = l.src[l.i+2:]
		l.i = len(l.src)
	} else {
		body = l.src[l.i+2 : l.i+2+end]
		l.i += 2 + end + 3
	}
	tok := psToken{kind: psString, text: l.src[start:min(l.i, len(l.src))], val: strings.TrimLeft(body, "\r\n")}
	if quote == '"' && strings.Contains(body, "$(") {
		tok.dyn = true
		tok.inner = extractSubexprs(body)
	}
	l.toks = append(l.toks, tok)
}

func extractSubexprs(s string) string {
	var out strings.Builder
	for {
		i := strings.Index(s, "$(")
		if i < 0 {
			return out.String()
		}
		sub := &psLexer{src: s[i+1:]}
		out.WriteString(sub.balanced('(', ')') + "\n")
		s = s[i+1+sub.i:]
	}
}

func (l *psLexer) typeLiteral() {
	start := l.i
	depth := 0
	for l.i < len(l.src) {
		c := l.src[l.i]
		if c == '[' {
			depth++
		} else if c == ']' {
			depth--
			if depth == 0 {
				l.i++
				break
			}
		}
		l.i++
	}
	// [Type]::Member(...) or [Type]::Member
	if strings.HasPrefix(l.src[l.i:], "::") {
		l.i += 2
		for l.i < len(l.src) && isIdentChar(l.src[l.i]) {
			l.i++
		}
		text := l.src[start:l.i]
		if l.peek(0) == '(' {
			inner := l.balanced('(', ')')
			l.toks = append(l.toks, psToken{kind: psType, text: text + "(" + inner + ")", val: strings.ToLower(text), inner: inner, dyn: true})
			return
		}
		l.toks = append(l.toks, psToken{kind: psType, text: text, val: strings.ToLower(text)})
		return
	}
	text := l.src[start:l.i]
	l.toks = append(l.toks, psToken{kind: psType, text: text, val: strings.ToLower(text)})
}

func (l *psLexer) variable() {
	start := l.i
	l.i++
	if l.peek(0) == '{' {
		for l.i < len(l.src) && l.src[l.i] != '}' {
			l.i++
		}
		l.i++
	} else {
		for l.i < len(l.src) && (isIdentChar(l.src[l.i]) || l.src[l.i] == ':' || l.src[l.i] == '_' || l.src[l.i] == '?' || l.src[l.i] == '^' || l.src[l.i] == '$') {
			if l.src[l.i] == '-' {
				break
			}
			l.i++
		}
	}
	// member access / method calls: $x.Prop, $x.Method(...)
	for l.i < len(l.src) && (l.src[l.i] == '.' || l.src[l.i] == '[') {
		if l.src[l.i] == '[' {
			l.balanced('[', ']')
			continue
		}
		l.i++
		for l.i < len(l.src) && isIdentChar(l.src[l.i]) {
			l.i++
		}
		if l.peek(0) == '(' {
			l.balanced('(', ')')
		}
	}
	text := l.src[start:l.i]
	l.toks = append(l.toks, psToken{kind: psVar, text: text, val: strings.ToLower(text), dyn: true})
}

func (l *psLexer) redirect() {
	start := l.i
	for l.i < len(l.src) && (l.src[l.i] == '*' || l.src[l.i] >= '1' && l.src[l.i] <= '6' || l.src[l.i] == '>') {
		l.i++
	}
	if l.peek(0) == '&' && l.peek(1) >= '1' && l.peek(1) <= '6' {
		l.i += 2 // 2>&1
		return
	}
	l.emit(psRedirect, l.src[start:l.i], l.src[start:l.i])
}

// --- statement assembly ------------------------------------------------------------

var psNumberRe = regexp.MustCompile(`(?i)^[-+]?(\d+(\.\d+)?|0x[0-9a-f]+)(kb|mb|gb|tb|pb|l|d)?$`)

var psKeywords = map[string]bool{
	"if": true, "elseif": true, "else": true, "foreach": true, "for": true, "while": true, "do": true, "until": true,
	"switch": true, "try": true, "catch": true, "finally": true, "trap": true, "begin": true, "process": true,
	"end": true, "param": true, "return": true, "break": true, "continue": true, "throw": true, "exit": true,
	"data": true, "dynamicparam": true,
}

func parsePowerShell(a *analysis, text string, depth int) []*pipeline {
	toks := lexPowerShell(text)
	var pipes []*pipeline
	cur := &pipeline{}
	var stage []psToken
	flushStage := func() {
		if c := psStage(a, stage, depth); c != nil {
			cur.Stages = append(cur.Stages, c)
		}
		stage = nil
	}
	flushStmt := func() {
		flushStage()
		if len(cur.Stages) > 0 {
			pipes = append(pipes, cur)
		}
		cur = &pipeline{}
	}
	for _, t := range toks {
		switch t.kind {
		case psSep:
			flushStmt()
		case psPipe:
			flushStage()
		default:
			stage = append(stage, t)
		}
	}
	flushStmt()
	return pipes
}

// psStage converts the tokens of one pipeline stage into a cmd.
func psStage(a *analysis, toks []psToken, depth int) *cmd {
	if len(toks) == 0 {
		return nil
	}
	var sb strings.Builder
	for i, t := range toks {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(t.text)
	}
	c := &cmd{Family: env.FamilyPowerShell, Text: sb.String()}

	// Nested code anywhere in the stage is analysed.
	for _, t := range toks {
		switch {
		case t.kind == psBlock || t.kind == psSubexpr:
			if strings.TrimSpace(t.inner) != "" {
				c.Subst = append(c.Subst, a.nested(t.inner, env.FamilyPowerShell, depth)...)
			}
		case t.kind == psString && t.inner != "":
			c.Subst = append(c.Subst, a.nested(t.inner, env.FamilyPowerShell, depth)...)
		case t.kind == psType && t.inner != "":
			c.Subst = append(c.Subst, a.nested(t.inner, env.FamilyPowerShell, depth)...)
		}
	}

	i := 0
	// Leading keywords (if, foreach, ...) introduce structure; their
	// conditions and bodies were analysed above.
	if toks[0].kind == psWord && psKeywords[strings.ToLower(toks[0].val)] {
		kw := strings.ToLower(toks[0].val)
		if kw == "foreach" && len(toks) > 1 && toks[1].kind != psSubexpr {
			i = 0 // ForEach-Object alias in pipeline position
		} else {
			return &cmd{Family: env.FamilyPowerShell, Text: c.Text, Subst: c.Subst, Name: "", Raw: kw}
		}
	}
	if toks[0].kind == psWord && (strings.EqualFold(toks[0].val, "function") || strings.EqualFold(toks[0].val, "filter")) {
		a.session = true
		if len(toks) > 1 {
			a.funcs[strings.ToLower(toks[1].val)] = true
		}
		return nil
	}

	// Assignment: $x = <pipeline> / $env:X = ...
	if len(toks) >= 2 && toks[0].kind == psVar && toks[1].kind == psAssign {
		a.session = true
		lv := strings.ToLower(toks[0].val)
		if strings.HasPrefix(lv, "$env:") || strings.HasPrefix(lv, "${env:") {
			a.add("ps.envvar", Medium, "changes an environment variable for this session", c.Text)
		}
		rest := toks[2:]
		if len(rest) == 0 {
			return nil
		}
		if inner := psStage(a, rest, depth); inner != nil {
			return inner
		}
		return nil
	}

	first := toks[i]
	if first.kind == psWord && (psNumberRe.MatchString(first.val) || strings.HasPrefix(first.val, ".") && len(first.val) > 1 && isIdentStart(first.val[1])) {
		// a literal or member access used as an expression: (-1), .Count
		return &cmd{Family: env.FamilyPowerShell, Text: c.Text, Subst: c.Subst, Raw: first.val}
	}
	switch first.kind {
	case psCall, psWord:
		if first.kind == psCall || first.kind == psWord && first.val == "." && len(toks) > 1 {
			// & 'C:\tool.exe' args | & $cmd | & { block } | . .\script.ps1
			dot := first.kind == psWord
			i++
			if i >= len(toks) {
				return nil
			}
			target := toks[i]
			if dot {
				a.session = true
				a.add("ps.dotsource", Medium, "runs a script in the current session (dot-sourcing)", c.Text)
			}
			switch target.kind {
			case psBlock:
				return &cmd{Family: env.FamilyPowerShell, Text: c.Text, Subst: c.Subst}
			case psString, psWord:
				if target.dyn {
					c.Dynamic = true
				}
				c.Raw = target.val
				c.Name = normName(target.val)
			default:
				c.Dynamic = true
				c.Raw = target.text
			}
		} else {
			c.Raw = first.val
			c.Name = psCommandName(first.val, a.ctx.OS)
		}
		i++
	case psString:
		// "text" (> file): an output expression; nested $() was analysed above
		c.Raw = "\"...\""
		i++
	case psType:
		c.Raw = first.text
		c.Name = "[static]"
		c.Args = []string{first.val}
		psStaticCall(a, first, c)
		i++
	case psVar:
		// expression statement: $x, $x.Method(...)
		lv := strings.ToLower(first.text)
		c.Raw = first.text
		c.Name = "[expression]"
		if strings.Contains(lv, ".delete(") || strings.Contains(lv, ".kill(") || strings.Contains(lv, ".remove(") {
			a.add("ps.method", Medium, "calls a method that deletes or stops something", c.Text)
		}
		i++
	case psBlock, psSubexpr:
		c.Raw = first.text
		i++
	default:
		return nil
	}

	for ; i < len(toks); i++ {
		t := toks[i]
		switch t.kind {
		case psRedirect:
			target := ""
			if i+1 < len(toks) {
				i++
				target = toks[i].val
				if toks[i].kind == psVar {
					target = toks[i].text
				}
			}
			c.Redirs = append(c.Redirs, redir{Op: t.val, Target: target})
		case psParamTok:
			c.Args = append(c.Args, t.val)
			c.DynArgs = append(c.DynArgs, false)
		case psString, psWord:
			c.Args = append(c.Args, t.val)
			c.DynArgs = append(c.DynArgs, t.dyn)
		case psVar:
			c.Args = append(c.Args, t.text)
			c.DynArgs = append(c.DynArgs, true)
		case psBlock:
			c.Args = append(c.Args, "{...}")
			c.DynArgs = append(c.DynArgs, true)
		case psSubexpr, psType:
			c.Args = append(c.Args, t.text)
			c.DynArgs = append(c.DynArgs, true)
		}
	}
	return c
}

// psStaticCall inspects [Type]::Member(...) calls.
func psStaticCall(a *analysis, t psToken, c *cmd) {
	v := t.val
	switch {
	case strings.Contains(v, "io.directory]::delete") || strings.Contains(v, "io.file]::delete"):
		a.add("ps.static.delete", High, "deletes files through .NET APIs", c.Text)
	case strings.Contains(v, "io.file]::write") || strings.Contains(v, "io.file]::append") || strings.Contains(v, "io.file]::copy") || strings.Contains(v, "io.file]::move"):
		a.add("ps.static.write", Medium, "writes files through .NET APIs", c.Text)
	case strings.Contains(v, "environment]::setenvironmentvariable"):
		if strings.Contains(strings.ToLower(t.inner), "machine") {
			a.add("ps.static.env", High, "permanently changes a machine-wide environment variable", c.Text)
		} else {
			a.add("ps.static.env", Medium, "permanently changes an environment variable", c.Text)
		}
	case strings.Contains(v, "reflection.assembly]::load"):
		a.add("ps.static.assembly", High, "loads and runs arbitrary compiled code", c.Text)
	case strings.Contains(v, "diagnostics.process]::start"):
		a.add("ps.static.process", Medium, "starts a process", c.Text)
	case strings.Contains(v, "environment]::getenvironmentvariables"):
		a.add("ps.env.dump", Medium, "prints all environment variables, which may include secrets", c.Text)
	case strings.Contains(v, "marshal]::ptrtostring") || strings.Contains(v, "securestringtobstr"):
		a.add("ps.secret.reveal", High, "reveals the plain text of a secure string (password)", c.Text)
	case strings.Contains(v, "convert]::frombase64string"):
		a.add("ps.static.base64", Medium, "decodes base64 data", c.Text)
	case psHarmlessStatic(v):
		// [math]::Round, [IO.Path]::Combine, [datetime]::Now ...
	default:
		if strings.Contains(v, "::") {
			// Static property reads ([Environment]::OSVersion) are harmless;
			// method calls we don't know are unverified.
			if t.inner != "" || strings.HasSuffix(t.text, ")") {
				a.add("ps.static.unknown", Medium, "calls a .NET method ezsh cannot verify", c.Text)
			}
		}
	}
}

// psHarmlessStatic reports read-only static members of common .NET types.
func psHarmlessStatic(v string) bool {
	typ, member, ok := strings.Cut(strings.TrimPrefix(v, "["), "]::")
	if !ok {
		return false
	}
	typ = strings.TrimPrefix(typ, "system.")
	switch typ {
	case "math", "string", "int", "int32", "int64", "long", "double", "decimal", "datetime", "timespan", "char", "regex",
		"version", "guid", "bitconverter", "text.encoding", "uri", "net.ipaddress", "ipaddress", "io.path", "convert",
		"datetimeoffset", "globalization.cultureinfo", "runtime.interopservices.runtimeinformation", "array", "linq.enumerable":
		return typ != "convert" || strings.HasPrefix(member, "to")
	case "environment":
		for _, m := range []string{"getfolderpath", "getenvironmentvariable(", "expandenvironmentvariables", "osversion", "machinename",
			"username", "processorcount", "is64bit", "newline", "currentdirectory", "version", "tickcount", "getcommandlineargs"} {
			if strings.HasPrefix(member, m) {
				return true
			}
		}
	case "io.file", "io.directory":
		for _, m := range []string{"exists", "readall", "getlastwritetime", "getcreationtime", "getfiles", "getdirectories", "enumerate"} {
			if strings.HasPrefix(member, m) {
				return true
			}
		}
	}
	return false
}

// psAliases maps PowerShell aliases to cmdlets. Entries marked windowsOnly
// are not defined in PowerShell 6+ on Linux/macOS, where the name runs the
// native tool instead.
var psAliases = map[string]struct {
	target      string
	windowsOnly bool
}{
	"ac": {"add-content", false}, "cat": {"get-content", true}, "cd": {"set-location", false}, "chdir": {"set-location", false},
	"clc": {"clear-content", false}, "clear": {"clear-host", false}, "cls": {"clear-host", false}, "clhy": {"clear-history", false},
	"cli": {"clear-item", false}, "clp": {"clear-itemproperty", false}, "clv": {"clear-variable", false},
	"compare": {"compare-object", true}, "copy": {"copy-item", false}, "cp": {"copy-item", true}, "cpi": {"copy-item", false},
	"cpp": {"copy-itemproperty", false}, "curl": {"invoke-webrequest", true}, "cvpa": {"convert-path", false},
	"del": {"remove-item", false}, "diff": {"compare-object", true}, "dir": {"get-childitem", false}, "echo": {"write-output", false},
	"epal": {"export-alias", false}, "epcsv": {"export-csv", false}, "erase": {"remove-item", false},
	"etsn": {"enter-pssession", false}, "fl": {"format-list", false}, "foreach": {"foreach-object", false}, "%": {"foreach-object", false},
	"ft": {"format-table", false}, "fw": {"format-wide", false}, "gal": {"get-alias", false}, "gc": {"get-content", false},
	"gci": {"get-childitem", false}, "gcm": {"get-command", false}, "gcs": {"get-pscallstack", false}, "gdr": {"get-psdrive", false},
	"ghy": {"get-history", false}, "gi": {"get-item", false}, "gjb": {"get-job", false}, "gl": {"get-location", false},
	"gm": {"get-member", false}, "gmo": {"get-module", false}, "gp": {"get-itemproperty", false}, "gps": {"get-process", false},
	"group": {"group-object", false}, "gsv": {"get-service", false}, "gu": {"get-unique", false}, "gv": {"get-variable", false},
	"gwmi": {"get-wmiobject", false}, "h": {"get-history", false}, "history": {"get-history", false},
	"icm": {"invoke-command", false}, "iex": {"invoke-expression", false}, "ihy": {"invoke-history", false},
	"ii": {"invoke-item", false}, "ipal": {"import-alias", false}, "ipcsv": {"import-csv", false}, "ipmo": {"import-module", false},
	"irm": {"invoke-restmethod", false}, "iwmi": {"invoke-wmimethod", false}, "iwr": {"invoke-webrequest", false},
	"kill": {"stop-process", true}, "ls": {"get-childitem", true}, "man": {"help", true}, "md": {"new-item", false}, "mkdir": {"new-item", false},
	"measure": {"measure-object", false}, "mi": {"move-item", false}, "mount": {"new-psdrive", true}, "move": {"move-item", false},
	"mp": {"move-itemproperty", false}, "mv": {"move-item", true}, "nal": {"new-alias", false}, "ndr": {"new-psdrive", false},
	"ni": {"new-item", false}, "nsn": {"new-pssession", false}, "nv": {"new-variable", false}, "ogv": {"out-gridview", false},
	"oh": {"out-host", false}, "popd": {"pop-location", false}, "ps": {"get-process", true}, "pushd": {"push-location", false},
	"pwd": {"get-location", false}, "r": {"invoke-history", false}, "rd": {"remove-item", false}, "rdr": {"remove-psdrive", false},
	"ren": {"rename-item", false}, "ri": {"remove-item", false}, "rjb": {"remove-job", false}, "rm": {"remove-item", true},
	"rmdir": {"remove-item", false}, "rmo": {"remove-module", false}, "rni": {"rename-item", false}, "rnp": {"rename-itemproperty", false},
	"rp": {"remove-itemproperty", false}, "rsn": {"remove-pssession", false}, "rv": {"remove-variable", false},
	"rvpa": {"resolve-path", false}, "rwmi": {"remove-wmiobject", false}, "sajb": {"start-job", false}, "sal": {"set-alias", false},
	"saps": {"start-process", false}, "sasv": {"start-service", false}, "sc": {"set-content", true}, "scb": {"set-clipboard", false},
	"gcb": {"get-clipboard", false}, "select": {"select-object", false}, "set": {"set-variable", false}, "si": {"set-item", false},
	"sl": {"set-location", false}, "sleep": {"start-sleep", true}, "sls": {"select-string", false}, "sort": {"sort-object", true},
	"sp": {"set-itemproperty", false}, "spjb": {"stop-job", false}, "spps": {"stop-process", false}, "spsv": {"stop-service", false},
	"start": {"start-process", false}, "sv": {"set-variable", false}, "swmi": {"set-wmiinstance", false}, "tee": {"tee-object", true},
	"type": {"get-content", false}, "where": {"where-object", false}, "?": {"where-object", false}, "wjb": {"wait-job", false},
	"write": {"write-output", true}, "wget": {"invoke-webrequest", true}, "gin": {"get-computerinfo", false},
	"gtz": {"get-timezone", false}, "stz": {"set-timezone", false}, "dbp": {"disable-psbreakpoint", false},
}

// psCommandName normalises a PowerShell command name: strips a module
// qualifier and resolves aliases.
func psCommandName(raw, osFamily string) string {
	n := raw
	if i := strings.LastIndex(n, `\`); i > 0 && !strings.ContainsAny(n, ":/") && !strings.HasPrefix(n, ".") && strings.Contains(n[:i], ".") {
		n = n[i+1:] // module-qualified: Microsoft.PowerShell.Management\Remove-Item
	}
	if strings.ContainsAny(n, `/\`) || strings.HasSuffix(strings.ToLower(n), ".exe") {
		return normName(n)
	}
	ln := strings.ToLower(n)
	if al, ok := psAliases[ln]; ok {
		if al.windowsOnly && osFamily != "windows" && osFamily != "" {
			return ln // native tool on Linux/macOS pwsh
		}
		return al.target
	}
	return ln
}

// IsPowerShellAlias reports whether name is a PowerShell alias on this OS and
// returns its target cmdlet.
func IsPowerShellAlias(name, osFamily string) (string, bool) {
	al, ok := psAliases[strings.ToLower(name)]
	if !ok || al.windowsOnly && osFamily != "windows" {
		return "", false
	}
	return al.target, true
}

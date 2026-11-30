package safety

import (
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// parseFish tokenises fish syntax.
func parseFish(a *analysis, text string, depth int) []*pipeline {
	return parseFishLike(a, text, depth, true)
}

// parseFishLike is a small tokenizer shared by fish and the POSIX fallback
// (used only when the real POSIX parser rejects the input).
//
// fish: '...' (only \' and \\ escape), "..." (\" \\ \$ escape), (cmd) and
// $(cmd) substitution, keywords and/or/not/begin/end/if/else/while/for/switch/
// case/function, separators ; newline && || & |.
func parseFishLike(a *analysis, text string, depth int, fish bool) []*pipeline {
	fam := env.FamilyFish
	if !fish {
		fam = env.FamilyPOSIX
	}
	t := &fishTok{a: a, src: text, depth: depth, fish: fish, fam: fam}
	t.run()
	return t.pipes
}

type fishTok struct {
	a     *analysis
	src   string
	i     int
	depth int
	fish  bool
	fam   env.Family

	pipes   []*pipeline
	cur     *pipeline
	words   []string
	dyn     []bool
	redirs  []redir
	substs  []string
	pending string // pending redirect operator
	start   int
}

func (t *fishTok) run() {
	t.cur = &pipeline{}
	t.start = 0
	for t.i < len(t.src) {
		ch := t.src[t.i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\r':
			t.i++
		case ch == '\\' && t.i+1 < len(t.src) && t.src[t.i+1] == '\n':
			t.i += 2
		case ch == '\n' || ch == ';':
			t.endStmt()
			t.i++
		case ch == '#' && t.atWordStart():
			for t.i < len(t.src) && t.src[t.i] != '\n' {
				t.i++
			}
		case ch == '|':
			if t.peek(1) == '|' {
				t.endStmt()
				t.i += 2
			} else {
				t.endStage()
				t.i++
			}
		case ch == '&':
			switch t.peek(1) {
			case '&':
				t.endStmt()
				t.i += 2
			case '|':
				t.endStage()
				t.i += 2
			case '>':
				t.i += 2
				if t.peek(0) == '>' {
					t.i++
					t.pending = "&>>"
				} else {
					t.pending = "&>"
				}
			default:
				t.endStmt()
				t.i++
			}
		case ch == '>' || ch == '<' || (ch >= '0' && ch <= '9' && (t.peek(1) == '>' || t.peek(1) == '<') && t.atWordStart()):
			t.readRedirect()
		default:
			val, dyn := t.readWord()
			if t.pending != "" {
				t.redirs = append(t.redirs, redir{Op: t.pending, Target: val})
				t.pending = ""
				continue
			}
			if len(t.words) == 0 && t.keyword(val) {
				continue
			}
			t.words = append(t.words, val)
			t.dyn = append(t.dyn, dyn)
		}
	}
	t.endStmt()
}

func (t *fishTok) atWordStart() bool {
	return t.i == 0 || strings.ContainsRune(" \t\n;|&(", rune(t.src[t.i-1]))
}

func (t *fishTok) peek(n int) byte {
	if t.i+n < len(t.src) {
		return t.src[t.i+n]
	}
	return 0
}

// keyword handles fish/sh structural keywords at command position.
func (t *fishTok) keyword(w string) bool {
	switch w {
	case "and", "or", "not", "!", "begin", "end", "else", "then", "do", "done", "fi", "esac", "in", "{", "}", "time":
		return true
	case "if", "while", "until":
		return true // the condition is itself a command
	case "for":
		// skip "for VAR in ..." words up to the separator
		for t.i < len(t.src) && t.src[t.i] != ';' && t.src[t.i] != '\n' {
			t.i++
		}
		return true
	case "function":
		t.a.session = true
		name, _ := t.readWordSkipSpace()
		t.a.funcs[strings.ToLower(name)] = true
		for t.i < len(t.src) && t.src[t.i] != ';' && t.src[t.i] != '\n' {
			t.i++
		}
		return true
	case "switch", "case":
		for t.i < len(t.src) && t.src[t.i] != ';' && t.src[t.i] != '\n' {
			t.i++
		}
		return true
	}
	return false
}

func (t *fishTok) readWordSkipSpace() (string, bool) {
	for t.i < len(t.src) && (t.src[t.i] == ' ' || t.src[t.i] == '\t') {
		t.i++
	}
	return t.readWord()
}

func (t *fishTok) readRedirect() {
	start := t.i
	for t.i < len(t.src) && t.src[t.i] >= '0' && t.src[t.i] <= '9' {
		t.i++
	}
	for t.i < len(t.src) && (t.src[t.i] == '>' || t.src[t.i] == '<' || t.src[t.i] == '?' || t.src[t.i] == '|') {
		t.i++
	}
	op := t.src[start:t.i]
	if t.peek(0) == '&' {
		// 2>&1 style duplication
		t.i++
		for t.i < len(t.src) && (t.src[t.i] >= '0' && t.src[t.i] <= '9' || t.src[t.i] == '-') {
			t.i++
		}
		return
	}
	if strings.HasPrefix(strings.TrimLeft(op, "0123456789"), "<") {
		// input redirection or heredoc: consume target, no effect
		t.pending = ""
		val, _ := t.readWordSkipSpace()
		_ = val
		return
	}
	t.pending = strings.TrimLeft(op, "0123456789")
	if t.pending == "" {
		t.pending = ">"
	}
}

// readWord reads one word, handling quotes, escapes and substitutions.
func (t *fishTok) readWord() (string, bool) {
	var sb strings.Builder
	dyn := false
	for t.i < len(t.src) {
		ch := t.src[t.i]
		switch {
		case ch == ' ' || ch == '\t' || ch == '\n' || ch == ';' || ch == '|' || ch == '&' || ch == '\r':
			return sb.String(), dyn
		case (ch == '>' || ch == '<') && sb.Len() > 0:
			return sb.String(), dyn
		case ch == '>' || ch == '<':
			return sb.String(), dyn
		case ch == '\\':
			if t.i+1 < len(t.src) {
				sb.WriteByte(t.src[t.i+1])
			}
			t.i += 2
		case ch == '\'':
			t.i++
			for t.i < len(t.src) && t.src[t.i] != '\'' {
				if t.fish && t.src[t.i] == '\\' && t.i+1 < len(t.src) && (t.src[t.i+1] == '\'' || t.src[t.i+1] == '\\') {
					t.i++
				}
				sb.WriteByte(t.src[t.i])
				t.i++
			}
			t.i++
		case ch == '"':
			t.i++
			for t.i < len(t.src) && t.src[t.i] != '"' {
				c := t.src[t.i]
				if c == '\\' && t.i+1 < len(t.src) {
					sb.WriteByte(t.src[t.i+1])
					t.i += 2
					continue
				}
				if c == '$' && t.peek(1) == '(' {
					t.i++
					sb.WriteString("$(" + t.subst() + ")")
					dyn = true
					continue
				}
				if c == '$' || c == '`' && !t.fish {
					dyn = true
				}
				sb.WriteByte(c)
				t.i++
			}
			t.i++
		case ch == '$' && t.peek(1) == '(':
			t.i++
			sb.WriteString("$(" + t.subst() + ")")
			dyn = true
		case ch == '(' && (t.fish || sb.Len() > 0 && strings.HasSuffix(sb.String(), "<")):
			sb.WriteString("(" + t.subst() + ")")
			dyn = true
		case ch == '`' && !t.fish:
			t.i++
			start := t.i
			for t.i < len(t.src) && t.src[t.i] != '`' {
				t.i++
			}
			inner := t.src[start:min(t.i, len(t.src))]
			t.i++
			names := t.a.nested(inner, t.fam, t.depth)
			t.substs = append(t.substs, names...)
			sb.WriteString("`...`")
			dyn = true
		case ch == '$':
			dyn = true
			sb.WriteByte(ch)
			t.i++
		default:
			sb.WriteByte(ch)
			t.i++
		}
	}
	return sb.String(), dyn
}

// subst reads a balanced (...) starting at t.i and analyses its contents.
func (t *fishTok) subst() string {
	if t.peek(0) != '(' {
		return ""
	}
	depth := 0
	start := t.i + 1
	inS, inD := false, false
	for t.i < len(t.src) {
		c := t.src[t.i]
		switch {
		case inS:
			if c == '\'' {
				inS = false
			}
		case inD:
			if c == '\\' {
				t.i++
			} else if c == '"' {
				inD = false
			}
		case c == '\'':
			inS = true
		case c == '"':
			inD = true
		case c == '(':
			depth++
		case c == ')':
			depth--
			if depth == 0 {
				inner := t.src[start:t.i]
				t.i++
				names := t.a.nested(inner, t.fam, t.depth)
				t.substs = append(t.substs, names...)
				return strings.Join(names, " ")
			}
		}
		t.i++
	}
	inner := t.src[start:]
	names := t.a.nested(inner, t.fam, t.depth)
	t.substs = append(t.substs, names...)
	return strings.Join(names, " ")
}

func (t *fishTok) endStage() {
	if len(t.words) > 0 || len(t.redirs) > 0 {
		c := &cmd{Family: t.fam, Redirs: t.redirs, Subst: t.substs}
		if len(t.words) > 0 {
			c.Raw = t.words[0]
			c.Name = normName(t.words[0])
			c.Dynamic = t.dyn[0]
			c.Args = t.words[1:]
			c.DynArgs = t.dyn[1:]
		}
		c.Text = strings.TrimSpace(strings.Join(t.words, " "))
		if t.fish && (c.Name == "set" && hasAnyArg(c.Args, "-x", "-gx", "-Ux", "-U", "-g", "--export", "--global", "--universal") ||
			c.Name == "cd" || c.Name == "abbr" || c.Name == "alias" || c.Name == "source" || c.Name == "fish_add_path" || c.Name == "funcsave") {
			t.a.session = true
		}
		t.cur.Stages = append(t.cur.Stages, c)
	}
	t.words, t.dyn, t.redirs, t.substs, t.pending = nil, nil, nil, nil, ""
}

func (t *fishTok) endStmt() {
	t.endStage()
	if len(t.cur.Stages) > 0 {
		t.pipes = append(t.pipes, t.cur)
	}
	t.cur = &pipeline{}
}

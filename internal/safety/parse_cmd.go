package safety

import (
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// CMD tokenizer. cmd.exe has no real grammar; this models its practical
// rules: ^ escapes (outside quotes), "..." quoting (single quotes are not
// quotes), & && | || operators, ( ) blocks, redirections, @ echo
// suppression, and the IF / FOR prefixes whose trailing part is a command.

type cmdTok struct {
	text   string
	op     string // "&", "&&", "|", "||", "(", ")", ">", ">>", "2>", "<" ...
	quoted bool
	dyn    bool
}

func lexCmd(src string) []cmdTok {
	var toks []cmdTok
	var sb strings.Builder
	quoted, inQuote, dyn := false, false, false
	flush := func() {
		if sb.Len() > 0 {
			toks = append(toks, cmdTok{text: sb.String(), quoted: quoted, dyn: dyn})
			sb.Reset()
		}
		quoted, dyn = false, false
	}
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inQuote {
			if c == '"' {
				inQuote = false
				continue
			}
			if c == '%' || c == '!' {
				dyn = dyn || strings.Count(src[i:], string(c)) >= 2
			}
			sb.WriteByte(c)
			continue
		}
		switch c {
		case '^':
			if i+1 < len(src) {
				i++
				if src[i] != '\n' {
					sb.WriteByte(src[i])
				}
			}
		case '"':
			inQuote, quoted = true, true
		case ' ', '\t', '\r', ',', ';', '=':
			if c == '=' && sb.Len() > 0 {
				sb.WriteByte(c) // keep set X=Y / /option=value together
				continue
			}
			flush()
		case '\n':
			flush()
			toks = append(toks, cmdTok{op: "&"})
		case '&', '|':
			flush()
			if i+1 < len(src) && src[i+1] == c {
				toks = append(toks, cmdTok{op: string(c) + string(c)})
				i++
			} else {
				toks = append(toks, cmdTok{op: string(c)})
			}
		case '(', ')':
			flush()
			toks = append(toks, cmdTok{op: string(c)})
		case '<', '>':
			// N>, N>>, >&N, <
			fd := ""
			if sb.Len() == 1 && sb.String()[0] >= '0' && sb.String()[0] <= '9' {
				fd = sb.String()
				sb.Reset()
			}
			flush()
			op := fd + string(c)
			if c == '>' && i+1 < len(src) && src[i+1] == '>' {
				op += ">"
				i++
			}
			if i+1 < len(src) && src[i+1] == '&' {
				// 2>&1: duplication, consume the target fd
				i += 2
				for i < len(src) && src[i] >= '0' && src[i] <= '9' {
					i++
				}
				i--
				continue
			}
			toks = append(toks, cmdTok{op: op})
		case '%', '!':
			if strings.Count(src[i+1:], string(c)) >= 1 {
				dyn = true
			}
			sb.WriteByte(c)
		default:
			sb.WriteByte(c)
		}
	}
	flush()
	return toks
}

func parseCmd(a *analysis, text string, depth int) []*pipeline {
	toks := lexCmd(text)
	var pipes []*pipeline
	cur := &pipeline{}
	var words []cmdTok
	var redirs []redir
	pending := ""

	flushStage := func() {
		if c := cmdStage(a, words, depth); c != nil {
			c.Redirs = redirs
			cur.Stages = append(cur.Stages, c)
		} else if len(redirs) > 0 {
			cur.Stages = append(cur.Stages, &cmd{Family: env.FamilyCmd, Redirs: redirs})
		}
		words, redirs, pending = nil, nil, ""
	}
	flushStmt := func() {
		flushStage()
		if len(cur.Stages) > 0 {
			pipes = append(pipes, cur)
		}
		cur = &pipeline{}
	}
	// FOR loops: "for [opts] %v in (set) do command". The set may hold a
	// command in single quotes (for /f); the command after DO is a stage.
	forState := 0 // 1: header, 2: inside (set), 3: expecting DO
	var set []string
	for _, t := range toks {
		if forState == 0 && t.op == "" && len(words) == 0 && pending == "" && strings.EqualFold(strings.TrimPrefix(t.text, "@"), "for") {
			forState = 1
			continue
		}
		switch forState {
		case 1:
			if t.op == "(" {
				forState, set = 2, nil
			}
			continue
		case 2:
			if t.op == ")" {
				forState = 3
				joined := strings.TrimSpace(strings.Join(set, " "))
				if len(joined) > 2 && (joined[0] == '\'' && joined[len(joined)-1] == '\'' || joined[0] == '`' && joined[len(joined)-1] == '`') {
					a.nested(joined[1:len(joined)-1], env.FamilyCmd, depth)
				}
				continue
			}
			if t.op == "|" {
				set = append(set, "|")
			} else if t.op != "" {
				set = append(set, t.op)
			} else {
				set = append(set, t.text)
			}
			continue
		case 3:
			forState = 0
			if t.op == "" && strings.EqualFold(t.text, "do") {
				continue
			}
		}
		switch t.op {
		case "":
			if pending != "" {
				redirs = append(redirs, redir{Op: pending, Target: t.text})
				pending = ""
				continue
			}
			words = append(words, t)
		case "|":
			flushStage()
		case "&", "&&", "||", "(", ")":
			flushStmt()
		default:
			if strings.Contains(t.op, ">") {
				pending = strings.TrimLeft(t.op, "0123456789")
				if strings.HasPrefix(t.op, "2") {
					pending = "2" + pending
				}
			} else {
				pending = "<"
			}
		}
	}
	flushStmt()
	// input redirections have no effect on risk
	for _, p := range pipes {
		for _, c := range p.Stages {
			kept := c.Redirs[:0]
			for _, r := range c.Redirs {
				if r.Op != "<" {
					kept = append(kept, r)
				}
			}
			c.Redirs = kept
		}
	}
	return pipes
}

// cmdStage turns words into a cmd, peeling IF/FOR prefixes.
func cmdStage(a *analysis, words []cmdTok, depth int) *cmd {
	for len(words) > 0 {
		w := strings.ToLower(strings.TrimPrefix(words[0].text, "@"))
		switch w {
		case "":
			words = words[1:]
			continue
		case "if":
			words = cmdSkipIfCondition(words[1:])
			continue
		case "else":
			words = words[1:]
			continue
		case "for":
			// FOR /F ... IN ('command') DO command
			doIdx := -1
			for i, t := range words {
				if strings.EqualFold(t.text, "do") && !t.quoted {
					doIdx = i
					break
				}
			}
			for _, t := range words {
				if t.quoted == false && strings.HasPrefix(t.text, "'") && strings.HasSuffix(t.text, "'") && len(t.text) > 2 {
					a.nested(t.text[1:len(t.text)-1], env.FamilyCmd, depth)
				}
			}
			if doIdx < 0 {
				return nil
			}
			words = words[doIdx+1:]
			continue
		}
		break
	}
	if len(words) == 0 {
		return nil
	}
	c := &cmd{Family: env.FamilyCmd}
	parts := make([]string, 0, len(words))
	for _, w := range words {
		parts = append(parts, w.text)
	}
	c.Text = strings.Join(parts, " ")
	first := strings.TrimPrefix(words[0].text, "@")
	c.Raw = first
	c.Name = normName(first)
	c.Dynamic = words[0].dyn && strings.HasPrefix(strings.TrimSpace(first), "%") || words[0].dyn && strings.HasPrefix(first, "!")
	for _, w := range words[1:] {
		// split combined switches: /s/q -> /s /q
		if strings.HasPrefix(w.text, "/") && strings.Count(w.text, "/") > 1 && !strings.Contains(w.text, ":") && !w.quoted {
			for _, part := range strings.Split(w.text, "/")[1:] {
				if part != "" {
					c.Args = append(c.Args, "/"+part)
					c.DynArgs = append(c.DynArgs, false)
				}
			}
			continue
		}
		c.Args = append(c.Args, w.text)
		c.DynArgs = append(c.DynArgs, w.dyn)
	}
	switch c.Name {
	case "cd", "chdir", "pushd", "popd", "path", "prompt", "doskey", "title", "color", "chcp", "setlocal", "endlocal":
		a.session = true
	case "set":
		if len(c.Args) > 0 {
			a.session = true
		}
	}
	return c
}

// cmdSkipIfCondition removes "[/i] [not] condition" from IF.
func cmdSkipIfCondition(words []cmdTok) []cmdTok {
	i := 0
	if i < len(words) && strings.EqualFold(words[i].text, "/i") {
		i++
	}
	if i < len(words) && strings.EqualFold(words[i].text, "not") {
		i++
	}
	if i >= len(words) {
		return nil
	}
	switch strings.ToLower(words[i].text) {
	case "exist", "defined", "errorlevel", "cmdextversion":
		i += 2
	default:
		// a==b  |  a == b  |  a EQU b
		if strings.Contains(words[i].text, "==") {
			i++
			if strings.HasSuffix(words[i-1].text, "==") {
				i++
			}
		} else if i+2 < len(words) {
			i += 3
		} else {
			i = len(words)
		}
	}
	if i > len(words) {
		return nil
	}
	return words[i:]
}

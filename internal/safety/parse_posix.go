package safety

import (
	"bytes"
	"strings"

	"mvdan.cc/sh/v3/syntax"

	"github.com/nware49/ezsh/internal/env"
)

// ParsePOSIX parses text with the dialect for sh and returns a syntax error,
// if any. It is used both by the analyser and by syntax validation.
func ParsePOSIX(text string, sh env.Shell) (*syntax.File, error) {
	return syntax.NewParser(syntax.Variant(posixVariant(sh))).Parse(strings.NewReader(text), "")
}

func posixVariant(sh env.Shell) syntax.LangVariant {
	switch sh {
	case env.Sh:
		return syntax.LangPOSIX
	case env.Zsh:
		return syntax.LangZsh
	default:
		return syntax.LangBash
	}
}

type posixWalker struct {
	a     *analysis
	depth int
	pipes []*pipeline
	src   string
}

func parsePOSIX(a *analysis, text string, sh env.Shell, depth int) []*pipeline {
	f, err := ParsePOSIX(text, sh)
	if err != nil && sh != env.Bash {
		// zsh support in the parser is partial and sh is strict: retry as bash
		// so we can still analyse what the command does.
		f, err = ParsePOSIX(text, env.Bash)
	}
	if err != nil {
		a.notes = append(a.notes, "could not fully parse the command ("+err.Error()+"); used a simpler scan")
		return parseFishLike(a, text, depth, false)
	}
	w := &posixWalker{a: a, depth: depth, src: text}
	w.stmts(f.Stmts)
	return w.pipes
}

func (w *posixWalker) text(n syntax.Node) string {
	start, end := n.Pos().Offset(), n.End().Offset()
	if int(end) <= len(w.src) && start < end {
		return strings.TrimSpace(w.src[start:end])
	}
	var buf bytes.Buffer
	syntax.NewPrinter().Print(&buf, n)
	return strings.TrimSpace(buf.String())
}

func (w *posixWalker) stmts(list []*syntax.Stmt) {
	for _, s := range list {
		w.stmt(s)
	}
}

func (w *posixWalker) stmt(s *syntax.Stmt) {
	if s == nil {
		return
	}
	if bin, ok := s.Cmd.(*syntax.BinaryCmd); ok && (bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll) {
		p := &pipeline{}
		w.flattenPipe(s, p)
		if len(p.Stages) > 0 {
			w.pipes = append(w.pipes, p)
		}
		return
	}
	if c := w.command(s.Cmd, s.Redirs, s); c != nil {
		w.pipes = append(w.pipes, &pipeline{Stages: []*cmd{c}})
	}
}

func (w *posixWalker) flattenPipe(s *syntax.Stmt, p *pipeline) {
	if bin, ok := s.Cmd.(*syntax.BinaryCmd); ok && (bin.Op == syntax.Pipe || bin.Op == syntax.PipeAll) {
		w.flattenPipe(bin.X, p)
		w.flattenPipe(bin.Y, p)
		return
	}
	if c := w.command(s.Cmd, s.Redirs, s); c != nil {
		p.Stages = append(p.Stages, c)
	} else {
		// compound stage (subshell, loop): represent as an opaque stage so
		// pipe-into-interpreter rules still see the position.
		p.Stages = append(p.Stages, &cmd{Raw: "(...)", Text: w.text(s), Family: env.FamilyPOSIX})
	}
}

// command handles one command node; simple commands are returned, compound
// commands are walked recursively and return nil.
func (w *posixWalker) command(node syntax.Command, redirs []*syntax.Redirect, s *syntax.Stmt) *cmd {
	switch x := node.(type) {
	case nil:
		if len(redirs) > 0 {
			c := &cmd{Text: w.text(s), Family: env.FamilyPOSIX}
			w.addRedirs(c, redirs)
			return c
		}
		return nil
	case *syntax.CallExpr:
		return w.call(x, redirs, s)
	case *syntax.BinaryCmd:
		w.stmt(x.X)
		w.stmt(x.Y)
	case *syntax.Subshell:
		w.stmts(x.Stmts)
	case *syntax.Block:
		w.stmts(x.Stmts)
	case *syntax.IfClause:
		for ic := x; ic != nil; ic = ic.Else {
			w.stmts(ic.Cond)
			w.stmts(ic.Then)
		}
	case *syntax.WhileClause:
		w.stmts(x.Cond)
		w.stmts(x.Do)
	case *syntax.ForClause:
		if wi, ok := x.Loop.(*syntax.WordIter); ok {
			for _, word := range wi.Items {
				w.word(word, nil)
			}
		}
		w.stmts(x.Do)
	case *syntax.CaseClause:
		w.word(x.Word, nil)
		for _, item := range x.Items {
			w.stmts(item.Stmts)
		}
	case *syntax.FuncDecl:
		if x.Name != nil {
			w.a.funcs[strings.ToLower(x.Name.Value)] = true
		}
		w.a.session = true
		if x.Body != nil {
			w.stmt(x.Body)
		}
	case *syntax.DeclClause:
		variant := ""
		if x.Variant != nil {
			variant = x.Variant.Value
		}
		hasAssign := false
		for _, as := range x.Args {
			if as.Value != nil {
				w.word(as.Value, nil)
				hasAssign = true
			}
			if !as.Naked || variant == "export" || variant == "unset" {
				hasAssign = true
			}
		}
		if variant == "export" || variant == "readonly" || hasAssign {
			w.a.session = true
		}
		c := &cmd{Name: variant, Raw: variant, Text: w.text(s), Family: env.FamilyPOSIX}
		for _, as := range x.Args {
			if as.Name != nil {
				c.Args = append(c.Args, as.Name.Value)
			}
		}
		w.addRedirs(c, redirs)
		return c
	case *syntax.TimeClause:
		w.stmt(x.Stmt)
	case *syntax.CoprocClause:
		w.stmt(x.Stmt)
	case *syntax.TestClause, *syntax.ArithmCmd, *syntax.LetClause:
		// [[ ... ]], (( ... )), let: no external command; walk for substitutions.
		syntax.Walk(x, func(n syntax.Node) bool {
			if cs, ok := n.(*syntax.CmdSubst); ok {
				w.substStmts(cs.Stmts)
				return false
			}
			return true
		})
	default:
		w.a.notes = append(w.a.notes, "unrecognised shell construct")
	}
	return nil
}

func (w *posixWalker) call(x *syntax.CallExpr, redirs []*syntax.Redirect, s *syntax.Stmt) *cmd {
	c := &cmd{Text: w.text(s), Family: env.FamilyPOSIX}
	for _, as := range x.Assigns {
		if as.Value != nil {
			w.word(as.Value, c)
		}
	}
	if len(x.Args) == 0 {
		if len(x.Assigns) > 0 {
			w.a.session = true // VAR=value changes the shell's variables
		}
		w.addRedirs(c, redirs)
		if len(c.Redirs) == 0 && len(c.Subst) == 0 {
			return nil
		}
		return c
	}
	for i, word := range x.Args {
		val, dyn := w.word(word, c)
		if i == 0 {
			c.Raw = val
			c.Name = normName(val)
			c.Dynamic = dyn
			continue
		}
		c.Args = append(c.Args, val)
		c.DynArgs = append(c.DynArgs, dyn)
	}
	w.addRedirs(c, redirs)
	return c
}

func (w *posixWalker) addRedirs(c *cmd, redirs []*syntax.Redirect) {
	for _, r := range redirs {
		op := r.Op.String()
		target := ""
		if r.Word != nil {
			target, _ = w.word(r.Word, c)
		}
		switch r.Op {
		case syntax.DplOut, syntax.DplIn:
			// >&2, 2>&1: fd duplication, unless the target is a file name
			if isAllDigits(target) || target == "-" {
				continue
			}
		case syntax.Hdoc, syntax.DashHdoc:
			continue
		case syntax.WordHdoc, syntax.RdrIn:
			continue
		}
		c.Redirs = append(c.Redirs, redir{Op: op, Target: target})
	}
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// word returns the word's literal value and whether any part is dynamic.
// Nested substitutions are analysed and recorded in c.Subst.
func (w *posixWalker) word(word *syntax.Word, c *cmd) (string, bool) {
	if word == nil {
		return "", false
	}
	var sb strings.Builder
	dyn := false
	var parts func([]syntax.WordPart)
	parts = func(ps []syntax.WordPart) {
		for _, part := range ps {
			switch p := part.(type) {
			case *syntax.Lit:
				sb.WriteString(p.Value)
			case *syntax.SglQuoted:
				sb.WriteString(p.Value)
			case *syntax.DblQuoted:
				parts(p.Parts)
			case *syntax.ParamExp:
				dyn = true
				name := ""
				if p.Param != nil {
					name = p.Param.Value
				}
				if p.Short {
					sb.WriteString("$" + name)
				} else {
					sb.WriteString("${" + name + "}")
				}
			case *syntax.CmdSubst:
				dyn = true
				names := w.substStmts(p.Stmts)
				if c != nil {
					c.Subst = append(c.Subst, names...)
				}
				sb.WriteString("$(" + strings.Join(names, " ") + ")")
			case *syntax.ProcSubst:
				dyn = true
				names := w.substStmts(p.Stmts)
				if c != nil {
					c.Subst = append(c.Subst, names...)
				}
				sb.WriteString("<(" + strings.Join(names, " ") + ")")
			case *syntax.ArithmExp:
				dyn = true
				sb.WriteString("$((...))")
			case *syntax.ExtGlob:
				sb.WriteString(w.text(p))
			default:
				dyn = true
				sb.WriteString(w.text(part))
			}
		}
	}
	parts(word.Parts)
	return sb.String(), dyn
}

// substStmts analyses statements inside a substitution and returns the
// command names they run.
func (w *posixWalker) substStmts(stmts []*syntax.Stmt) []string {
	sub := &posixWalker{a: w.a, depth: w.depth + 1, src: w.src}
	sub.stmts(stmts)
	w.pipes = append(w.pipes, sub.pipes...)
	var names []string
	for _, p := range sub.pipes {
		for _, c := range p.Stages {
			if c.Name != "" {
				names = append(names, effectiveName(c))
			}
			names = append(names, c.Subst...)
		}
	}
	return names
}

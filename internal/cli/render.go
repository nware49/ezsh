package cli

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/term"

	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/safety"
	"github.com/nware49/ezsh/internal/schema"
)

// Highlight renders a command with syntax colors for its shell.
func (u *UI) Highlight(command string, sh env.Shell, theme string) string {
	if !u.color {
		return command
	}
	return highlight(command, sh, u.style)
}

// indent prefixes every line.
func indent(s, prefix string) string {
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = prefix + l
	}
	return strings.Join(lines, "\n")
}

// RiskBadge formats a risk level with color.
func (u *UI) RiskBadge(r safety.Risk) string {
	label := r.String()
	switch r {
	case safety.Low:
		return u.Green(label)
	case safety.Medium:
		return u.Yellow(label)
	case safety.High:
		return u.BoldRed(label)
	default:
		return u.style("1;37;41", " "+label+" ")
	}
}

// renderCommand prints the command block, explanation, warnings and risk.
func (a *App) renderCommand(r *schema.Response, rep safety.Report, edited bool) {
	u := a.ui
	u.Println()
	u.Println(indent(u.Highlight(r.Command, a.env.Shell.Name, a.cfg.UI.Theme), "  "))
	u.Println()
	if edited {
		u.Printf("  %s\n", u.Dim("(edited — the explanation below describes the original command)"))
	}
	if r.Explanation != "" {
		u.Printf("  %s\n", wrap(r.Explanation, 2, u.explanationWidth()))
	}
	for _, as := range r.Assumptions {
		u.Printf("  %s %s\n", u.Dim(u.Sym("↳", "-")), u.Dim("Assuming "+lowerFirst(as)))
	}
	for _, w := range r.Warnings {
		u.Printf("  %s %s\n", u.Yellow(u.Sym("⚠", "!")), w)
	}
	for _, i := range rep.Issues {
		switch i.Severity {
		case safety.Error:
			u.Printf("  %s %s\n", u.Red(u.Sym("✗", "x")), i.Message)
		default:
			u.Printf("  %s %s\n", u.Yellow(u.Sym("⚠", "!")), i.Message)
		}
	}
	a.renderRisk(rep.Assessment, true)
}

func (a *App) renderRisk(as safety.Assessment, details bool) {
	u := a.ui
	reasons := as.Reasons()
	line := fmt.Sprintf("  Risk: %s", u.RiskBadge(as.Risk))
	switch {
	case len(reasons) > 0:
		line += u.Dim(" · ") + reasons[0]
	case as.ReadOnly:
		line += u.Dim(" · read-only")
	}
	u.Println(line)
	if !details {
		return
	}
	for _, r := range reasonsAfterFirst(reasons, 3) {
		u.Printf("        %s\n", u.Dim(u.Sym("· ", "- ")+r))
	}
	if as.ModelKnown && as.ModelRisk < as.RuleRisk {
		u.Printf("        %s\n", u.Dim(fmt.Sprintf("(the model rated this %s; ezsh's own checks raised it)", as.ModelRisk)))
	}
}

func reasonsAfterFirst(rs []string, max int) []string {
	if len(rs) <= 1 {
		return nil
	}
	rs = rs[1:]
	if len(rs) > max {
		rs = rs[:max]
	}
	return rs
}

// renderExplain prints the breakdown and alternatives.
func (a *App) renderExplain(r *schema.Response) {
	u := a.ui
	u.Println()
	if len(r.Breakdown) == 0 {
		u.Printf("  %s\n", u.Dim("(no breakdown provided)"))
	}
	for _, p := range r.Breakdown {
		u.Printf("  %s  %s\n", u.Cyan(p.Part), u.Dim(u.Sym("—", "-")+" "+p.Meaning))
	}
	if len(r.Alternatives) > 0 {
		u.Printf("\n  %s\n", u.Bold("Alternatives:"))
		for i, alt := range r.Alternatives {
			u.Printf("  %s %s\n", u.Bold(fmt.Sprintf("[%d]", i+1)), u.Highlight(alt.Command, a.env.Shell.Name, a.cfg.UI.Theme))
			if alt.Explanation != "" {
				u.Printf("      %s\n", u.Dim(alt.Explanation))
			}
		}
	}
}

func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	r := []rune(s)
	if len(r) > 1 && r[1] >= 'A' && r[1] <= 'Z' {
		return s // acronym
	}
	if r[0] >= 'A' && r[0] <= 'Z' {
		r[0] += 'a' - 'A'
	}
	return string(r)
}

// wrap soft-wraps text to width, indenting continuation lines.
// defaultExplanationWidth is used when the terminal width is unknown (piped output, --print).
const defaultExplanationWidth = 88

// maxExplanationWidth keeps the explanation readable in a very wide terminal.
const maxExplanationWidth = 100

// explanationWidth is the width the explanation is wrapped at: the real terminal width when stdout
// is a terminal, otherwise defaultExplanationWidth.
func (u *UI) explanationWidth() int {
	f, ok := u.out.(*os.File)
	if !ok || !term.IsTerminal(int(f.Fd())) {
		return defaultExplanationWidth
	}
	w, _, err := term.GetSize(int(f.Fd()))
	if err != nil {
		return defaultExplanationWidth
	}
	return explanationWidthFor(w)
}

// explanationWidthFor picks the wrap width for a terminal that is termWidth columns wide. The
// explanation is printed with a 2-column indent, so it gets min(termWidth-2, 100) columns.
func explanationWidthFor(termWidth int) int {
	if termWidth <= 0 {
		return defaultExplanationWidth
	}
	return min(termWidth-2, maxExplanationWidth)
}

func wrap(s string, indentN, width int) string {
	words := strings.Fields(s)
	var lines []string
	cur := ""
	for _, w := range words {
		if cur != "" && len(cur)+1+len(w) > width {
			lines = append(lines, cur)
			cur = w
			continue
		}
		if cur == "" {
			cur = w
		} else {
			cur += " " + w
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return strings.Join(lines, "\n"+strings.Repeat(" ", indentN))
}

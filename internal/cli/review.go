package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/execute"
	"github.com/nware49/ezsh/internal/safety"
	"github.com/nware49/ezsh/internal/schema"
)

type reviewMode int

const (
	modeREPL reviewMode = iota
	modeOneShot
	modeWidget
)

type outcome int

const (
	outCancelled outcome = iota
	outExecuted
	outHandedOff // written for the shell wrapper to run; ezsh must exit
	outInserted  // widget: placed on the prompt line
	outCopied
)

// review shows a generated command and lets the user run, copy, modify,
// explain or cancel it. It never runs anything without an explicit action,
// except when the user opted in to auto-running rule-verified read-only
// commands.
func (a *App) review(resp *schema.Response, rep safety.Report, turn *conversation.Turn, mode reviewMode) (outcome, int) {
	u := a.ui
	current := *resp
	edited := false
	render := true
	for {
		if render {
			a.renderCommand(&current, rep, edited)
			render = false
			if mode != modeWidget && !edited && a.autoRunAllowed(rep) {
				u.Printf("  %s\n", u.Dim("auto-running: verified read-only (safety.auto_execute = low)"))
				return a.execute(current.Command, rep, turn, mode)
			}
		}
		key, err := u.ReadKey(a.menu(mode, len(current.Alternatives)))
		if err != nil {
			u.Println()
			return outCancelled, 0
		}
		u.Println()
		switch {
		case key == 'q' || key == 'Q' || key == 'n' || key == 'N':
			u.Printf("  %s\n", u.Dim("cancelled"))
			return outCancelled, 0
		case mode == modeWidget && (key == '\r' || key == 'i' || key == 'e'):
			return a.insert(current.Command, rep, turn)
		case key == 'e' || key == 'E' || key == 'r' || key == 'y':
			return a.execute(current.Command, rep, turn, mode)
		case key == '\r':
			u.Printf("  %s\n", u.Dim("press e to run, or q to cancel"))
		case key == 'c' || key == 'C':
			how, err := CopyToClipboard(current.Command, a.env.WSL != nil, os.Stderr)
			if err != nil {
				a.printError(err)
				continue
			}
			u.Printf("  %s Copied to the %s.\n", u.Green(u.Sym("✓", "ok")), how)
			turn.Final = current.Command
			if mode != modeREPL {
				return outCopied, 0
			}
		case key == 'm' || key == 'M':
			next, ok := a.modify(current.Command)
			if !ok || next == current.Command {
				continue
			}
			current.Command = next
			current.Alternatives = nil
			edited = true
			turn.Final = next
			rep = a.revalidate(next, "")
			render = true
		case key == 'x' || key == 'X' || key == '?':
			a.renderExplain(&current)
		case key >= '1' && key <= '9' && int(key-'0') <= len(current.Alternatives):
			alt := current.Alternatives[key-'1']
			current.Alternatives = append(append([]schema.Alternative{}, current.Alternatives[:key-'1']...), current.Alternatives[key-'0':]...)
			current.Alternatives = append(current.Alternatives, schema.Alternative{Command: current.Command, Explanation: current.Explanation})
			current.Command, current.Explanation = alt.Command, alt.Explanation
			current.Breakdown = nil
			turn.Final = alt.Command
			rep = a.revalidate(alt.Command, resp.RiskLevel)
			render = true
		}
	}
}

func (a *App) menu(mode reviewMode, alts int) string {
	u := a.ui
	k := func(key, label string) string { return u.Bold("["+key+"]") + " " + label }
	var items []string
	if mode == modeWidget {
		items = []string{k("enter", "insert"), k("m", "modify"), k("x", "explain"), k("c", "copy"), k("q", "cancel")}
	} else {
		run := "run"
		if a.integrated() {
			run = "run in shell"
		}
		items = []string{k("e", run), k("c", "copy"), k("m", "modify"), k("x", "explain")}
		if alts == 1 {
			items = append(items, k("1", "alternative"))
		} else if alts > 1 {
			items = append(items, k(fmt.Sprintf("1-%d", alts), "alternative"))
		}
		items = append(items, k("q", "cancel"))
	}
	return "\n  " + strings.Join(items, "  ") + "  "
}

// integrated reports whether approved commands go back to the user's shell.
func (a *App) integrated() bool {
	return a.opts.Handoff != "" && a.env.Integration != ""
}

func (a *App) autoRunAllowed(rep safety.Report) bool {
	return a.cfg.Safety.AutoExecute == "low" && rep.Assessment.ReadOnly && rep.Assessment.RuleRisk == safety.Low &&
		rep.Assessment.Risk == safety.Low && len(rep.Issues) == 0 && rep.Placeholder == ""
}

// policyFor returns the configured confirmation policy for a risk level.
func (a *App) policyFor(r safety.Risk) string {
	switch r {
	case safety.Low:
		return a.cfg.Safety.Low
	case safety.Medium:
		return a.cfg.Safety.Medium
	case safety.High:
		return a.cfg.Safety.High
	default:
		return a.cfg.Safety.Critical
	}
}

// approve applies placeholder, validation and risk-policy gates.
func (a *App) approve(command string, rep safety.Report, verb string) bool {
	u := a.ui
	if rep.Placeholder != "" {
		u.Printf("  %s The command still contains the placeholder %s. Press m to edit it first.\n", u.Yellow(u.Sym("⚠", "!")), u.Bold(rep.Placeholder))
		return false
	}
	risk := rep.Assessment.Risk
	switch a.policyFor(risk) {
	case config.PolicyBlock:
		u.Printf("  %s Blocked: your safety policy does not allow %s commands (safety.%s = block).\n",
			u.Red(u.Sym("⛔", "x")), risk, risk.Key())
		return false
	case config.PolicyType:
		u.Printf("  %s This is a %s-risk command: %s\n", u.Red(u.Sym("⚠", "!")), u.RiskBadge(risk), strings.Join(rep.Assessment.Reasons(), "; "))
		if !u.TypeConfirm(fmt.Sprintf("  Type %s to %s it: ", u.Bold("yes"), verb), "yes") {
			u.Printf("  %s\n", u.Dim("not confirmed — nothing was run"))
			return false
		}
	}
	if errs := rep.Errors(); len(errs) > 0 {
		if !u.Confirm(fmt.Sprintf("  %s ezsh found %d problem(s) with this command (listed above). %s anyway?", u.Yellow(u.Sym("⚠", "!")), len(errs), capitalize(verb))) {
			return false
		}
	}
	return true
}

// execute runs (or hands off) an approved command.
func (a *App) execute(command string, rep safety.Report, turn *conversation.Turn, mode reviewMode) (outcome, int) {
	if !a.approve(command, rep, "run") {
		return outCancelled, 0
	}
	u := a.ui
	turn.Final = command
	if a.integrated() {
		if err := execute.WriteHandoff(a.opts.Handoff, command, a.env.Shell.Name, mode == modeREPL); err != nil {
			a.printError(err)
			return outCancelled, 1
		}
		turn.Executed = true
		return outHandedOff, 0
	}
	u.Println()
	res, err := execute.Run(context.Background(), command, execute.Options{
		Shell: a.env.Shell, OS: a.env.OS.Family, Dir: a.env.CWD,
		Timeout: a.cfg.Execution.Timeout.D(), LoadProfile: a.cfg.Execution.LoadProfile,
	})
	if err != nil {
		a.printError(err)
		return outCancelled, 1
	}
	turn.Executed = true
	code := res.ExitCode
	turn.ExitCode = &code
	switch {
	case res.TimedOut:
		u.Printf("\n%s %s\n", u.Red(u.Sym("⏱", "!")), u.Dim(fmt.Sprintf("killed after %s (execution.timeout)", elapsed(res.Duration))))
	case res.Interrupted:
		u.Printf("\n%s %s\n", u.Yellow(u.Sym("⏹", "!")), u.Dim(fmt.Sprintf("interrupted · exit %d · %s", code, elapsed(res.Duration))))
	case code == 0:
		u.Printf("%s %s\n", u.Green(u.Sym("✓", "ok")), u.Dim(fmt.Sprintf("exit 0 · %s", elapsed(res.Duration))))
	default:
		u.Printf("%s %s\n", u.Red(u.Sym("✗", "x")), u.Dim(fmt.Sprintf("exit %d · %s", code, elapsed(res.Duration))))
	}
	if rep.Assessment.SessionChange {
		u.Printf("%s\n", u.Dim("note: directory/variable changes ended with the command. Run `ezsh init <shell>` once to make them stick."))
	}
	return outExecuted, code
}

// insert places the command on the shell prompt line (widget mode).
func (a *App) insert(command string, rep safety.Report, turn *conversation.Turn) (outcome, int) {
	if rep.Assessment.Risk >= safety.High && a.policyFor(rep.Assessment.Risk) == config.PolicyBlock {
		a.ui.Printf("  %s Blocked by your safety policy (safety.%s = block).\n", a.ui.Red("x"), rep.Assessment.Risk.Key())
		return outCancelled, 0
	}
	if a.opts.Handoff == "" {
		fmt.Println(command)
		return outInserted, 0
	}
	if err := execute.WriteHandoff(a.opts.Handoff, command, env.Bash, false); err != nil {
		a.printError(err)
		return outCancelled, 1
	}
	turn.Final = command
	return outInserted, 0
}

// modify lets the user edit the command inline (single line) or in their
// editor (multi-line).
func (a *App) modify(command string) (string, bool) {
	u := a.ui
	if strings.Contains(command, "\n") && u.Interactive() {
		if edited, err := editInEditor(command, a.env); err == nil {
			return strings.TrimSpace(edited), strings.TrimSpace(edited) != ""
		} else {
			u.Printf("  %s %v; editing as one line\n", u.Yellow("!"), err)
		}
		command = joinLines(command, a.env.Shell.Name)
	}
	line, err := u.EditLine(u.Cyan("  edit "+u.Sym("❯", ">")+" "), command)
	if err != nil || strings.TrimSpace(line) == "" {
		return command, false
	}
	return strings.TrimSpace(line), true
}

func joinLines(c string, sh env.Shell) string {
	lines := strings.Split(c, "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(lines[i]), "`"))
	}
	sep := " "
	if sh.Family() == env.FamilyCmd {
		sep = " & "
	}
	out := ""
	for i, l := range lines {
		if l == "" {
			continue
		}
		if i > 0 && out != "" && !strings.HasSuffix(out, "|") && !strings.HasPrefix(l, "|") && sep == " " && sh.Family() != env.FamilyPowerShell {
			out += " ;"
		}
		if out != "" {
			out += sep
		}
		out += l
	}
	return out
}

func editInEditor(text string, e *env.Environment) (string, error) {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		if e.IsWindows() {
			editor = "notepad"
		} else {
			for _, c := range []string{"nano", "vi"} {
				if _, err := exec.LookPath(c); err == nil {
					editor = c
					break
				}
			}
		}
	}
	if editor == "" {
		return "", fmt.Errorf("no editor found (set $EDITOR)")
	}
	ext := ".sh"
	switch e.Shell.Name.Family() {
	case env.FamilyPowerShell:
		ext = ".ps1"
	case env.FamilyCmd:
		ext = ".cmd"
	case env.FamilyFish:
		ext = ".fish"
	}
	dir, err := os.MkdirTemp("", "ezsh-edit-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	p := filepath.Join(dir, "command"+ext)
	if err := os.WriteFile(p, []byte(text+"\n"), 0o600); err != nil {
		return "", err
	}
	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], p)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("editor %s failed: %w", editor, err)
	}
	b, err := os.ReadFile(p)
	return strings.TrimRight(string(b), "\r\n"), err
}

// revalidate checks an edited or alternative command.
func (a *App) revalidate(command, modelRisk string) safety.Report {
	v := safety.NewValidator(a.env, a.cfg.Shell.SyntaxCheck)
	rep := v.Validate(context.Background(), command)
	if modelRisk != "" {
		rep.Assessment = rep.Assessment.WithModel(modelRisk)
	}
	return rep
}

func capitalize(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"regexp"
	"strings"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/engine"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/schema"
)

// generate runs the engine with a spinner; Ctrl-C cancels.
func (a *App) generate(request string) (*engine.Result, error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := a.ensureModel(ctx); err != nil {
		return nil, err
	}
	eng, err := a.engine()
	if err != nil {
		return nil, err
	}
	label := a.provider
	if m := a.model(); m != "" {
		label += "/" + m
	}
	sp := a.ui.StartSpinner("generating " + a.ui.Dim("("+label+")"))
	defer sp.Stop()
	thinking := false
	res, err := eng.Generate(ctx, a.conv, request, func(p provider.Progress) {
		switch p.Kind {
		case provider.ProgressThinking:
			if !thinking {
				thinking = true
				sp.Update("thinking " + a.ui.Dim("("+label+")"))
			}
		case provider.ProgressToken:
			sp.Update(fmt.Sprintf("writing %s", a.ui.Dim("("+label+")")))
		case provider.ProgressStatus:
			sp.Update(p.Text + " " + a.ui.Dim("("+label+")"))
		}
	})
	sp.Stop()
	if err != nil {
		a.log.Warn("generation failed", "provider", a.provider, "model", a.model(), "error", err)
		return nil, err
	}
	a.log.Info("generated", "provider", a.provider, "model", res.Model, "attempts", res.Attempts, "elapsed", res.Elapsed)
	return res, nil
}

// handle generates and reviews one request; it returns whether ezsh should
// exit (because the command was handed to the shell) and an exit code.
func (a *App) handle(request string, mode reviewMode) (exit bool, code int) {
	res, err := a.generate(request)
	if err != nil {
		a.printError(err)
		return mode != modeREPL, 1
	}
	turn := conversation.Turn{Request: request, Response: res.Response.Compact()}
	recorded := false
	defer func() {
		if !recorded {
			a.conv.Add(turn)
		}
	}()
	u := a.ui
	switch res.Response.Kind {
	case schema.KindClarification:
		u.Printf("\n  %s %s\n", u.Cyan("?"), res.Response.Question)
		if mode == modeREPL {
			u.Printf("  %s\n", u.Dim("(answer below)"))
			return false, 0
		}
		a.conv.Add(turn)
		recorded = true
		answer, err := u.ReadLine(u.Cyan("  answer " + u.Sym("❯", ">") + " "))
		if err != nil || strings.TrimSpace(answer) == "" {
			return true, 0
		}
		return a.handle(answer, mode)
	case schema.KindRefusal:
		u.Printf("\n  %s %s\n", u.Yellow(u.Sym("⊘", "!")), res.Response.Explanation)
		return mode != modeREPL, 0
	}
	if res.Truncated {
		u.Printf("  %s\n", u.Yellow("the model hit its token limit; the answer may be incomplete"))
	}
	out, c := a.review(res.Response, res.Report, &turn, mode)
	switch out {
	case outHandedOff, outInserted:
		return true, c
	case outExecuted:
		return mode != modeREPL, c
	}
	return mode != modeREPL, c
}

var runIntentRe = regexp.MustCompile(`(?i)^\s*(now\s+)?(run|execute|do)\s+(it|that|this)\s*(now|please)?[.!]*\s*$|^\s*(go|run|yes,? run it)[.!]*\s*$`)

// repl is the interactive session.
func (a *App) repl() int {
	u := a.ui
	if !a.opts.Resume {
		a.banner()
	} else if a.opts.LastExit != nil {
		sym := u.Green(u.Sym("✓", "ok"))
		if *a.opts.LastExit != 0 {
			sym = u.Red(u.Sym("✗", "x"))
		}
		u.Printf("%s %s\n", sym, u.Dim(fmt.Sprintf("exit %d", *a.opts.LastExit)))
	}
	prompt := u.Cyan("ezsh "+u.Sym("❯", ">")) + " "
	for {
		line, err := u.ReadLine(prompt)
		if errors.Is(err, ErrInterrupt) {
			if strings.TrimSpace(line) == "" {
				u.Printf("%s\n", u.Dim("(Ctrl-D or /exit to quit)"))
			}
			continue
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				u.Println()
				return 0
			}
			a.printError(err)
			return 1
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "/") {
			if quit := a.slash(line); quit {
				return 0
			}
			continue
		}
		if runIntentRe.MatchString(line) {
			if exit, code := a.rerunLast(modeREPL); exit {
				return code
			}
			continue
		}
		if exit, code := a.handle(line, modeREPL); exit {
			return code
		}
		_ = a.store.Save(a.sessionPID(), a.conv)
	}
}

// rerunLast re-reviews the previous command ("now run it").
func (a *App) rerunLast(mode reviewMode) (bool, int) {
	last := a.conv.LastCommand()
	if last == nil {
		a.ui.Printf("%s\n", a.ui.Dim("There is no previous command to run yet."))
		return false, 0
	}
	cmd := last.Command()
	rep := a.revalidate(cmd, "")
	resp := &schema.Response{Kind: schema.KindCommand, Command: cmd, Explanation: last.Response.Explanation}
	turn := conversation.Turn{Request: "run it", Response: resp.Compact()}
	defer func() { a.conv.Add(turn) }()
	out, code := a.review(resp, rep, &turn, mode)
	if out == outHandedOff {
		return true, code
	}
	return false, code
}

func (a *App) banner() {
	u := a.ui
	label := a.provider
	if m := a.model(); m != "" {
		label += "/" + m
	} else if a.provider == "codex" || a.provider == "claude" {
		label += " (default model)"
	}
	u.Printf("%s %s %s %s\n", u.Bold("ezsh"), u.Dim(VersionString()), u.Dim("·"), u.Dim(a.env.Summary()+" · "+label))
	for _, w := range a.warnings {
		u.Printf("%s %s\n", u.Yellow("!"), w)
	}
	if a.conv.Len() > 0 {
		u.Printf("%s\n", u.Dim(fmt.Sprintf("continuing this terminal's conversation (%d earlier turns; /clear to start over)", a.conv.Len())))
	}
	tip := "Describe what you want to do. /help for commands, Ctrl-D to exit."
	if a.env.Integration == "" && a.env.Shell.Name != env.Unknown {
		tip += " Tip: `" + initCommand(a.env.Shell.Name) + "` lets commands run in your own shell session."
	}
	u.Printf("%s\n", u.Dim(tip))
}

// initCommand is the command that sets up integration for a shell, as the
// README recommends it.
func initCommand(s env.Shell) string {
	switch s {
	case env.Pwsh, env.PowerShell:
		return "ezsh init powershell --save"
	case env.Cmd:
		return "ezsh init cmd --install"
	}
	return "ezsh init " + string(s)
}

// slash handles /commands; it returns true to quit.
func (a *App) slash(line string) bool {
	u := a.ui
	fields := strings.Fields(line)
	cmd, args := strings.ToLower(fields[0]), fields[1:]
	switch cmd {
	case "/exit", "/quit", "/q":
		return true
	case "/help", "/?":
		u.Print(slashHelp)
	case "/clear":
		a.conv.Clear()
		_ = a.store.Delete(a.sessionPID())
		u.Printf("%s\n", u.Dim("conversation cleared"))
	case "/history":
		if a.conv.Len() == 0 {
			u.Printf("%s\n", u.Dim("no history yet"))
		}
		for i, t := range a.conv.Turns {
			u.Printf("%s %s\n", u.Dim(fmt.Sprintf("%2d.", i+1)), t.Request)
			if c := t.Command(); c != "" {
				status := ""
				if t.Executed && t.ExitCode != nil {
					status = u.Dim(fmt.Sprintf("  (ran, exit %d)", *t.ExitCode))
				}
				u.Printf("    %s%s\n", u.Highlight(c, a.env.Shell.Name, a.cfg.UI.Theme), status)
			} else if t.Response.Question != "" {
				u.Printf("    %s %s\n", u.Cyan("?"), t.Response.Question)
			}
		}
	case "/env":
		a.printEnv(false)
	case "/config":
		u.Printf("config file: %s\n", a.cfgPath)
		u.Printf("provider: %s   model: %s   shell: %s\n", a.provider, orDash(a.model()), a.env.ShellLabel())
		u.Printf("%s\n", u.Dim("edit with `ezsh config edit` or `ezsh config set KEY VALUE`"))
	case "/copy":
		last := a.conv.LastCommand()
		if last == nil {
			u.Printf("%s\n", u.Dim("nothing to copy yet"))
			break
		}
		how, err := CopyToClipboard(last.Command(), a.env.WSL != nil, os.Stderr)
		if err != nil {
			a.printError(err)
			break
		}
		u.Printf("%s Copied to the %s.\n", u.Green(u.Sym("✓", "ok")), how)
	case "/run":
		if exit, _ := a.rerunLast(modeREPL); exit {
			return true
		}
	case "/provider":
		a.slashProvider(args)
	case "/model", "/models":
		a.slashModel(cmd, args)
	case "/shell":
		if len(args) == 0 {
			u.Printf("target shell: %s %s\n", a.env.ShellLabel(), u.Dim("(detected by "+a.env.Shell.DetectedBy+")"))
			break
		}
		sh, _ := env.ParseShell(args[0])
		if sh == env.Unknown {
			u.Printf("%s unknown shell %q (pwsh, powershell, cmd, bash, zsh, fish, sh)\n", u.Red("x"), args[0])
			break
		}
		a.env = env.Detect(context.Background(), env.SystemProbe{}, env.Options{ShellOverride: string(sh), OverrideSource: "/shell", Cache: a.vcache})
		u.Printf("%s Now generating for %s. Commands run through %s (not your current session).\n", u.Green(u.Sym("✓", "ok")), a.env.ShellLabel(), a.env.Shell.Name.DisplayName())
	default:
		u.Printf("%s unknown command %s — try /help\n", u.Yellow("?"), cmd)
	}
	return false
}

func (u *UI) Print(s string) { fmt.Fprint(u.out, s) }

const slashHelp = `  /model [name] [--default]   list models, or switch (optionally save as default)
  /provider [name]            show or switch provider (ollama, codex, claude, openai)
  /shell [name]               show or change the target shell
  /env                        show the detected environment
  /history                    show this conversation
  /clear                      forget the conversation
  /copy                       copy the last command
  /run                        review and run the last command again
  /config                     show config location and current settings
  /exit                       quit (or Ctrl-D)
  Follow-ups like "now only .log files" or "sort those by size" refine the previous command.
`

func (a *App) slashProvider(args []string) {
	u := a.ui
	if len(args) == 0 {
		u.Printf("provider: %s %s\n", u.Bold(a.provider), u.Dim("(available: "+strings.Join(a.reg.IDs(), ", ")+")"))
		return
	}
	id := strings.ToLower(args[0])
	p, err := a.reg.Get(id)
	if err != nil {
		a.printError(err)
		return
	}
	sp := u.StartSpinner("checking " + id)
	st := p.Status(context.Background())
	sp.Stop()
	if st.Err != nil {
		a.printError(st.Err)
		if !u.Confirm("  Switch anyway?") {
			return
		}
	}
	a.provider = id
	u.Printf("%s Using %s %s\n", u.Green(u.Sym("✓", "ok")), u.Bold(id), u.Dim(st.Detail))
	if len(args) > 1 && args[1] == "--default" {
		if err := config.SetInFile(a.cfgPath, "provider", id); err != nil {
			a.printError(err)
		} else {
			a.cfg.Provider = id
			u.Printf("%s\n", u.Dim("saved as the default provider"))
		}
	}
}

func (a *App) slashModel(cmd string, args []string) {
	u := a.ui
	p, err := a.currentProvider()
	if err != nil {
		a.printError(err)
		return
	}
	sp := u.StartSpinner("listing " + a.provider + " models")
	models, err := p.ListModels(context.Background())
	sp.Stop()
	if err != nil {
		a.printError(err)
		return
	}
	saveDefault := false
	var name string
	for _, x := range args {
		if x == "--default" || x == "-d" {
			saveDefault = true
		} else {
			name = x
		}
	}
	if name == "" {
		if len(models) == 0 {
			u.Printf("%s\n", u.Dim("no models found"))
			return
		}
		if cmd == "/models" || !u.Interactive() {
			for _, m := range models {
				marker := "  "
				if m.ID == a.model() {
					marker = u.Green(u.Sym("● ", "* "))
				}
				u.Printf("%s%s %s\n", marker, m.ID, u.Dim(modelDetails(m)))
			}
			return
		}
		picked, ok := a.pickModel(models, "Choose a model")
		if !ok {
			return
		}
		name = picked
		saveDefault = u.Confirm("  Save as your default " + a.provider + " model?")
	}
	m, ok := provider.FindModel(models, name)
	if !ok && len(models) > 0 {
		u.Printf("%s %q is not in the %s model list; using it anyway\n", u.Yellow("!"), name, a.provider)
		m.ID = name
	} else if !ok {
		m.ID = name
	}
	a.models[a.provider] = m.ID
	u.Printf("%s Using %s\n", u.Green(u.Sym("✓", "ok")), u.Bold(a.provider+"/"+m.ID))
	if saveDefault {
		a.saveDefaultModel(m.ID, true)
	}
}

// oneShot handles `ezsh <request>`.
func (a *App) oneShot(request string) int {
	_, code := a.handle(request, modeOneShot)
	return code
}

// printOnly handles `ezsh --print <request>`: the command goes to stdout,
// everything else to stderr, and nothing is ever executed.
func (a *App) printOnly(request string) int {
	if request == "" {
		fmt.Fprintln(os.Stderr, "ezsh: --print needs a request")
		return 2
	}
	res, err := a.generate(request)
	if err != nil {
		a.printError(err)
		return 1
	}
	a.conv.Add(conversation.Turn{Request: request, Response: res.Response.Compact()})
	switch res.Response.Kind {
	case schema.KindClarification:
		fmt.Fprintln(os.Stderr, "?", res.Response.Question)
		return 3
	case schema.KindRefusal:
		fmt.Fprintln(os.Stderr, res.Response.Explanation)
		return 4
	}
	fmt.Println(res.Response.Command)
	for _, i := range res.Report.Issues {
		fmt.Fprintf(os.Stderr, "warning: %s\n", i.Message)
	}
	if res.Report.Assessment.Risk >= 2 {
		fmt.Fprintf(os.Stderr, "risk: %s\n", res.Report.Assessment.Summary())
	}
	return 0
}

// widget handles the key binding: the prompt line becomes the command.
func (a *App) widget(request string) int {
	if request == "" {
		return 0
	}
	_, code := a.handle(request, modeWidget)
	return code
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

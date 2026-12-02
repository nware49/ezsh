package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/provider/ollama"
	"github.com/nware49/ezsh/internal/safety"
	"github.com/nware49/ezsh/internal/shellinit"
)

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet("ezsh "+name, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return fs
}

// executablePath returns the resolved path of the running ezsh binary.
func executablePath() string {
	p, err := os.Executable()
	if err != nil {
		return "ezsh"
	}
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return p
}

// cmdInit prints shell integration: `ezsh init <shell>`.
func cmdInit(opts *Options) int {
	fs := newFlagSet("init")
	key := fs.String("key", "", "key binding for the prompt widget (e.g. ctrl-g, alt-e, none)")
	noKey := fs.Bool("no-key", false, "do not install the key binding")
	install := fs.Bool("install", false, "save the script and load it from your shell profile (cmd: HKCU AutoRun); the installers run this for you")
	uninstall := fs.Bool("uninstall", false, "remove what --install added")
	save := fs.Bool("save", false, "write the script to a file for your profile to load, so new shells don't start ezsh")
	if err := fs.Parse(reorderFlags(opts.Args)); err != nil {
		return 2
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: ezsh init <bash|zsh|fish|powershell|cmd> [--key ctrl-g|--no-key] [--save|--install|--uninstall]")
		return 2
	}
	shell := strings.ToLower(fs.Arg(0))
	k := *key
	if k == "" {
		cfgPath := opts.ConfigPath
		if cfgPath == "" {
			cfgPath = config.Path()
		}
		if res, err := config.Load(cfgPath); err == nil {
			k = res.Config.UI.Keybinding
		} else {
			k = "ctrl-g"
		}
	}
	if *noKey {
		k = "none"
	}
	bin := executablePath()
	if strings.Contains(bin, "go-build") {
		fmt.Fprintln(os.Stderr, "ezsh: warning: running from `go run`; build and install ezsh first so the integration points at a stable path")
	}
	if sh, _ := env.ParseShell(shell); sh == env.Cmd && (*install || *uninstall) {
		return cmdInstall(bin, *uninstall)
	}
	script, err := shellinit.Generate(shell, shellinit.Options{Bin: bin, Key: k, Windows: runtime.GOOS == "windows"})
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	if *install || *uninstall {
		return installProfiles(shell, script, *uninstall)
	}
	if *save {
		return saveInit(shell, script)
	}
	fmt.Print(script)
	return 0
}

// saveInit writes the integration script to a file that the shell profile
// loads directly. Running `ezsh init` from the profile starts ezsh in every
// new shell, which is slow where antivirus scans each launch of ezsh.exe.
func saveInit(shell, script string) int {
	name, err := shellinit.SavedName(shell)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	path := filepath.Join(config.StateDir(), name)
	if err := writeFileAtomic(path, savedScript(shell, script)); err != nil {
		fmt.Fprintln(os.Stderr, "ezsh: saving the integration script:", err)
		return 1
	}
	profile, line := shellinit.SourceLine(shell, path)
	fmt.Println("Saved", path)
	fmt.Printf("Load it from %s with this line, in place of any `ezsh init %s` line:\n", profile, shell)
	fmt.Println("  " + line)
	fmt.Println("ezsh keeps this file up to date itself when ezsh is updated or moved.")
	fmt.Printf("Run `ezsh init %s --save` again after you change ui.keybinding.\n", shell)
	return 0
}

// savedScript returns the file content for a saved script.
func savedScript(shell, script string) []byte {
	if sh, _ := env.ParseShell(shell); sh.Family() == env.FamilyPowerShell {
		// Windows PowerShell 5.1 reads a script without a BOM in the ANSI
		// code page, which garbles a non-ASCII path to ezsh.exe.
		return append([]byte("\ufeff"), script...)
	}
	return []byte(script)
}

// writeFileAtomic replaces path in one step, so a shell starting meanwhile
// never loads a half-written script.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// reorderFlags moves flags before positional args so `init bash --key x`
// works with the standard flag package.
func reorderFlags(args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") {
			flags = append(flags, a)
			if (a == "--key" || a == "-key" || a == "--provider" || a == "-provider" || a == "--set" || a == "-set" || a == "--shell" || a == "-shell") && i+1 < len(args) {
				flags = append(flags, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return append(flags, pos...)
}

// cmdConfig manages the config file.
func cmdConfig(opts *Options) int {
	path := opts.ConfigPath
	if path == "" {
		path = config.Path()
	}
	args := opts.Args
	sub := "show"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "path":
		fmt.Println(path)
	case "init":
		if err := config.WriteTemplate(path); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 1
		}
		fmt.Println("created", path)
	case "show":
		b, err := os.ReadFile(path)
		if err != nil {
			fmt.Printf("# %s does not exist yet; these are the defaults (create it with `ezsh config init`)\n\n", path)
			fmt.Print(config.Template())
			return 0
		}
		fmt.Printf("# %s\n", path)
		os.Stdout.Write(b)
		if res, err := config.Load(path); err != nil {
			fmt.Fprintln(os.Stderr, "\nezsh:", err)
			return 1
		} else {
			for _, w := range res.Warnings {
				fmt.Fprintln(os.Stderr, "warning:", w)
			}
		}
	case "keys":
		for _, k := range config.Keys() {
			fmt.Println(k)
		}
	case "get":
		if len(args) != 1 {
			fmt.Fprintln(os.Stderr, "usage: ezsh config get KEY")
			return 2
		}
		res, err := config.Load(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 1
		}
		v, err := res.Config.Get(args[0])
		if err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 2
		}
		fmt.Println(v)
	case "set":
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: ezsh config set KEY VALUE   (see `ezsh config keys`)")
			return 2
		}
		if err := config.SetInFile(path, args[0], args[1]); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 1
		}
		fmt.Printf("%s = %s\n", args[0], args[1])
	case "edit":
		if _, err := os.Stat(path); err != nil {
			if err := config.WriteTemplate(path); err != nil {
				fmt.Fprintln(os.Stderr, "ezsh:", err)
				return 1
			}
		}
		editor := os.Getenv("VISUAL")
		if editor == "" {
			editor = os.Getenv("EDITOR")
		}
		if editor == "" {
			editor = "vi"
			if runtime.GOOS == "windows" {
				editor = "notepad"
			} else if _, err := exec.LookPath("nano"); err == nil {
				editor = "nano"
			}
		}
		parts := strings.Fields(editor)
		cmd := exec.Command(parts[0], append(parts[1:], path)...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh:", err)
			return 1
		}
		if _, err := config.Load(path); err != nil {
			fmt.Fprintln(os.Stderr, "ezsh: the file has problems:", err)
			return 1
		}
	default:
		fmt.Fprintln(os.Stderr, "usage: ezsh config [path|show|init|edit|keys|get KEY|set KEY VALUE]")
		return 2
	}
	return 0
}

// cmdEnv prints the detected environment.
func (a *App) cmdEnv() int {
	fs := newFlagSet("env")
	asJSON := fs.Bool("json", false, "print JSON")
	if err := fs.Parse(a.opts.Args); err != nil {
		return 2
	}
	if *asJSON {
		b, _ := json.MarshalIndent(a.env, "", "  ")
		fmt.Println(string(b))
		return 0
	}
	a.printEnv(true)
	return 0
}

func (a *App) printEnv(notes bool) {
	u, e := a.ui, a.env
	row := func(k, v string) {
		if v != "" {
			u.Printf("  %-14s %s\n", u.Dim(k), v)
		}
	}
	row("os", fmt.Sprintf("%s (%s/%s)", e.OS.Name, e.OS.Family, e.OS.Arch))
	if e.OS.Kernel != "" {
		row("kernel", e.OS.Kernel)
	}
	if e.WSL != nil {
		row("wsl", fmt.Sprintf("WSL%d %s (Windows interop: %v)", e.WSL.Version, e.WSL.Distro, e.WSL.Interop))
	}
	shell := e.Shell.Name.DisplayName()
	if e.Shell.Version != "" {
		shell += " " + e.Shell.Version
	}
	if e.Shell.Variant != "" {
		shell += " [" + e.Shell.Variant + "]"
	}
	row("shell", shell)
	row("shell path", e.Shell.Path)
	row("detected by", e.Shell.DetectedBy)
	integ := "not active (run `" + initCommand(e.Shell.Name) + "`)"
	if e.Integration != "" {
		integ = "active (" + e.Integration + ")"
	}
	row("integration", integ)
	term := e.Terminal.Name
	if e.Terminal.Multiplexer != "" {
		term += " + " + e.Terminal.Multiplexer
	}
	if e.Terminal.SSH {
		term += " (over SSH)"
	}
	row("terminal", term)
	row("userland", e.Userland)
	row("cwd", e.CWD)
	if e.Elevated {
		row("privileges", "elevated (root/Administrator)")
	}
	var caps []string
	for k, v := range e.Capabilities {
		if v {
			caps = append(caps, k)
		}
	}
	sort.Strings(caps)
	row("capabilities", strings.Join(caps, ", "))
	row("utilities", strings.Join(e.Utilities, " "))
	if notes && len(e.Notes) > 0 {
		u.Printf("\n  %s\n", u.Dim("detection notes:"))
		for _, n := range e.Notes {
			u.Printf("    %s\n", u.Dim("· "+n))
		}
	}
}

// cmdModels lists models: `ezsh models [--provider p] [--set NAME]`, or
// downloads one with `ezsh models --pull [NAME]`.
func (a *App) cmdModels() int {
	fs := newFlagSet("models")
	set := fs.String("set", "", "save NAME as the default model for the provider")
	prov := fs.String("provider", "", "provider to list (default: current)")
	pull := fs.Bool("pull", false, "download a model with Ollama: `models --pull [NAME]` (default: "+ollama.RecommendedModel+")")
	if err := fs.Parse(reorderFlags(a.opts.Args)); err != nil {
		return 2
	}
	if *prov != "" {
		a.provider = strings.ToLower(*prov)
	}
	p, err := a.currentProvider()
	if err != nil {
		a.printError(err)
		return 2
	}
	if *pull {
		return a.cmdPull(p, fs.Args())
	}
	models, err := p.ListModels(context.Background())
	if err != nil {
		a.printError(err)
		return 1
	}
	if *set != "" {
		m, ok := provider.FindModel(models, *set)
		if !ok {
			a.ui.Errorf("%s %q is not available from %s\n", a.ui.Red("x"), *set, a.provider)
			return 1
		}
		a.saveDefaultModel(m.ID, true)
		return 0
	}
	if len(models) == 0 {
		a.ui.Printf("%s\n", a.ui.Dim("no models found"))
		if a.provider == "ollama" {
			a.ui.Printf("%s\n", a.ui.Dim("download the recommended model with `ezsh models --pull`"))
		}
		return 0
	}
	for _, m := range models {
		marker := "  "
		if m.ID == a.model() {
			marker = a.ui.Green(a.ui.Sym("● ", "* "))
		}
		a.ui.Printf("%s%s %s\n", marker, m.ID, a.ui.Dim(modelDetails(m)))
	}
	if a.provider == "codex" && a.model() == "" {
		a.ui.Printf("%s\n", a.ui.Dim("(no codex.model set: Codex uses its own default)"))
	}
	return 0
}

// cmdPull downloads a model with Ollama: `ezsh models --pull [NAME]`. With
// no default model set yet, the downloaded one becomes the default.
func (a *App) cmdPull(p provider.Provider, args []string) int {
	op, ok := p.(*ollama.Provider)
	if !ok {
		a.ui.Errorf("%s --pull downloads models with Ollama; the current provider is %s (use --provider ollama)\n", a.ui.Red("x"), a.provider)
		return 2
	}
	if len(args) > 1 {
		a.ui.Errorf("usage: ezsh models --pull [NAME]\n")
		return 2
	}
	name := ollama.RecommendedModel
	if len(args) == 1 {
		name = args[0]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	id, err := a.pullModel(ctx, op, name)
	if err != nil {
		a.printError(err)
		return 1
	}
	if a.model() == "" {
		a.saveDefaultModel(id, true)
	} else if a.model() != id {
		a.ui.Printf("%s\n", a.ui.Dim("Make it the default with `ezsh models --set "+id+"`."))
	}
	return 0
}

// cmdCheck analyses a command without a model: `ezsh check [--shell s] <command>`.
func (a *App) cmdCheck() int {
	command := strings.TrimSpace(strings.Join(a.opts.Args, " "))
	if command == "" || command == "-" {
		b, _ := io.ReadAll(os.Stdin)
		command = strings.TrimSpace(string(b))
	}
	if command == "" {
		fmt.Fprintln(os.Stderr, "usage: ezsh check [--shell NAME] <command>   (or pipe the command on stdin)")
		return 2
	}
	rep := safety.NewValidator(a.env, a.cfg.Shell.SyntaxCheck).Validate(context.Background(), command)
	u := a.ui
	u.Printf("%s %s\n", u.Dim("shell:"), a.env.ShellLabel())
	u.Println(indent(u.Highlight(command, a.env.Shell.Name, a.cfg.UI.Theme), "  "))
	u.Println()
	a.renderRisk(rep.Assessment, false)
	for _, f := range rep.Assessment.Findings {
		u.Printf("    %s %-9s %s %s\n", u.Dim("·"), f.Risk, f.Reason, u.Dim("["+f.Rule+"]"))
	}
	for _, i := range rep.Issues {
		sev := u.Yellow("warning")
		if i.Severity == safety.Error {
			sev = u.Red("error")
		}
		u.Printf("  %s: %s\n", sev, i.Message)
	}
	if rep.Assessment.Note != "" {
		u.Printf("  %s\n", u.Dim(rep.Assessment.Note))
	}
	u.Printf("  %s %s\n", u.Dim("policy:"), a.policyFor(rep.Assessment.Risk))
	return int(rep.Assessment.Risk)
}

// cmdDoctor checks the installation.
func (a *App) cmdDoctor() int {
	u := a.ui
	ok := func(s string) { u.Printf("  %s %s\n", u.Green(u.Sym("✓", "ok")), s) }
	bad := func(s string, hint string) {
		u.Printf("  %s %s\n", u.Red(u.Sym("✗", "x")), s)
		if hint != "" {
			u.Printf("      %s\n", u.Dim(hint))
		}
	}
	warn := func(s string) { u.Printf("  %s %s\n", u.Yellow("!"), s) }
	problems := 0

	u.Printf("%s\n", u.Bold("ezsh "+VersionString()))
	u.Printf("\n%s\n", u.Bold("Configuration"))
	if _, err := os.Stat(a.cfgPath); err == nil {
		ok("config: " + a.cfgPath)
	} else {
		ok("config: defaults (no file at " + a.cfgPath + ")")
	}
	for _, w := range a.warnings {
		warn(w)
	}
	u.Printf("\n%s\n", u.Bold("Environment"))
	ok(fmt.Sprintf("shell: %s (detected by %s)", a.env.ShellLabel(), a.env.Shell.DetectedBy))
	if a.env.Shell.Path == "" && a.env.Shell.Name != env.Cmd {
		bad("could not locate the shell executable", "commands cannot be run by ezsh itself; integration still works")
		problems++
	}
	ok("os: " + a.env.OSLabel())
	if a.env.Integration != "" {
		ok("shell integration: active")
	} else {
		warn("shell integration: not active — run `" + initCommand(a.env.Shell.Name) + "` (see README) so commands run in your own session")
	}
	if a.cfg.Shell.SyntaxCheck {
		switch a.env.Shell.Name.Family() {
		case env.FamilyPOSIX, env.FamilyFish, env.FamilyPowerShell:
			if a.env.Shell.Path != "" {
				ok("syntax checking with " + a.env.Shell.Path)
			}
		case env.FamilyCmd:
			ok("syntax checking: basic (cmd.exe has no parser)")
		}
	}

	u.Printf("\n%s\n", u.Bold("Providers"))
	type result struct {
		id     string
		st     provider.Status
		models []provider.Model
		err    error
	}
	ids := a.reg.IDs()
	results := make([]result, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			p, _ := a.reg.Get(id)
			r := result{id: id, st: p.Status(context.Background())}
			if r.st.Err == nil {
				r.models, r.err = p.ListModels(context.Background())
			}
			results[i] = r
		}(i, id)
	}
	sp := u.StartSpinner("checking providers")
	wg.Wait()
	sp.Stop()
	for _, r := range results {
		label := r.id
		if r.id == a.provider {
			label += " (current)"
		}
		if r.st.Err != nil {
			if r.id == a.provider {
				problems++
				bad(label+": "+r.st.Err.Error(), provider.Hint(r.st.Err))
			} else {
				u.Printf("  %s %s\n", u.Dim("-"), u.Dim(label+": "+r.st.Err.Error()))
			}
			continue
		}
		detail := r.st.Detail
		if r.err == nil {
			detail += fmt.Sprintf(", %d model(s)", len(r.models))
		}
		ok(label + ": " + detail)
		if r.id == a.provider {
			m := a.model()
			switch {
			case r.id == "ollama" && r.err == nil && len(r.models) == 0:
				bad("no models installed", "download the recommended model with `ezsh models --pull`")
				problems++
			case m == "" && r.id != "codex" && r.id != "claude":
				warn("no default model set — you'll be asked to pick one (or `ezsh models --set NAME`)")
			case m != "" && r.err == nil:
				if _, found := provider.FindModel(r.models, m); !found {
					bad("model "+m+" is not available", "choose one with `ezsh models`")
					problems++
				} else {
					ok("model: " + m)
				}
			}
		}
	}
	u.Printf("\n%s\n", u.Bold("Files"))
	ok("state/logs: " + config.StateDir())
	ok("cache: " + config.CacheDir())
	if problems > 0 {
		u.Printf("\n%s\n", u.Red(fmt.Sprintf("%d problem(s) found", problems)))
		return 1
	}
	u.Printf("\n%s\n", u.Green("everything looks good"))
	return 0
}

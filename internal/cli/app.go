// Package cli implements ezsh's command-line interface.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/engine"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/provider/claude"
	"github.com/nware49/ezsh/internal/provider/codex"
	"github.com/nware49/ezsh/internal/provider/ollama"
	"github.com/nware49/ezsh/internal/provider/openai"
	"github.com/nware49/ezsh/internal/safety"
)

// Version is set at build time with -ldflags "-X .../cli.Version=v1.2.3".
var Version = ""

// VersionString returns the version, falling back to module build info.
func VersionString() string {
	if Version != "" {
		return Version
	}
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "dev"
	}
	if v := bi.Main.Version; v != "" && v != "(devel)" && !strings.HasPrefix(v, "v0.0.0-") {
		return v
	}
	rev, dirty := "", false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			rev = s.Value
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if len(rev) > 7 {
		rev = rev[:7]
	}
	if rev == "" {
		return "dev"
	}
	if dirty {
		rev += "-dirty"
	}
	return "dev+" + rev
}

// App wires configuration, environment, providers and UI together.
type App struct {
	opts     *Options
	cfg      *config.Config
	cfgPath  string
	warnings []string
	env      *env.Environment
	reg      *provider.Registry
	provider string
	models   map[string]string // current model per provider (session)
	conv     *conversation.Conversation
	store    conversation.Store
	ui       *UI
	log      *slog.Logger
	logClose func()
	vcache   *env.VersionCache
}

// Main runs ezsh and returns the process exit code.
func Main(argv []string) int {
	opts, err := ParseArgs(argv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 2
	}
	if opts.Help || opts.Subcommand == "help" {
		fmt.Print(usage)
		return 0
	}
	if opts.Version || opts.Subcommand == "version" {
		fmt.Println("ezsh", VersionString())
		return 0
	}
	switch opts.Subcommand {
	case "init":
		return cmdInit(opts)
	case "config":
		return cmdConfig(opts)
	}
	app, err := newApp(opts)
	if err != nil {
		fmt.Fprintln(os.Stderr, "ezsh:", err)
		return 1
	}
	defer app.close()
	app.refreshSavedScripts()
	switch opts.Subcommand {
	case "env":
		return app.cmdEnv()
	case "models":
		return app.cmdModels()
	case "check":
		return app.cmdCheck()
	case "doctor":
		return app.cmdDoctor()
	}
	if opts.Print {
		return app.printOnly(opts.Request())
	}
	if opts.Widget {
		return app.widget(opts.Request())
	}
	if opts.Resume || opts.Request() == "" {
		return app.repl()
	}
	return app.oneShot(opts.Request())
}

// refreshSavedScripts brings saved integration scripts up to date with this
// build (see refreshSavedScripts in refresh.go). Failures are only logged:
// the scripts that are there still work.
func (a *App) refreshSavedScripts() {
	paths, err := refreshSavedScripts(executablePath())
	for _, p := range paths {
		a.log.Info("updated the saved integration script for this ezsh", "path", p)
	}
	if err != nil {
		a.log.Warn("could not update a saved integration script", "err", err)
	}
}

func newApp(opts *Options) (*App, error) {
	cfgPath := opts.ConfigPath
	if cfgPath == "" {
		cfgPath = config.Path()
	}
	res, err := config.Load(cfgPath)
	if err != nil {
		return nil, err
	}
	cfg := res.Config
	if opts.Provider != "" {
		cfg.Provider = strings.ToLower(opts.Provider)
		if err := cfg.Validate(); err != nil {
			return nil, err
		}
	}
	if opts.Debug {
		cfg.Log.Level = "debug"
	}
	color := cfg.UI.Color
	if opts.NoColor {
		color = "never"
	}
	hist := ""
	if cfg.History.SaveInput {
		hist = filepath.Join(config.StateDir(), "history")
		_ = os.MkdirAll(config.StateDir(), 0o700)
	}
	a := &App{
		opts: opts, cfg: cfg, cfgPath: cfgPath, warnings: res.Warnings,
		models: map[string]string{}, ui: NewUI(color, hist),
	}
	a.log, a.logClose = newLogger(cfg.Log.Level)
	a.vcache = env.LoadVersionCache(filepath.Join(config.CacheDir(), "shell-versions.json"))

	override, source := cfg.Shell.Override, "config"
	if opts.Shell != "" {
		override, source = opts.Shell, "flag"
	}
	a.env = env.Detect(context.Background(), env.SystemProbe{}, env.Options{
		ShellOverride: override, OverrideSource: source,
		Integration: opts.Integration, IntegrationVersion: opts.ShellVersion, IntegrationPID: opts.ShellPID,
		Cache: a.vcache, NoVersionProbe: !cfg.Shell.ProbeVersion,
	})
	if opts.Integration != "" && opts.Shell != "" {
		a.env.Integration = "" // running for a different shell than the session
	}
	a.log.Debug("environment", "summary", a.env.Summary(), "notes", a.env.Notes)

	a.reg = provider.NewRegistry()
	a.registerProviders()
	a.provider = cfg.Provider
	if opts.Model != "" {
		a.models[a.provider] = opts.Model
	}
	ttl := cfg.History.SessionTTL.D()
	if opts.Print {
		ttl = 0 // scripted use: no context carried between calls
	}
	a.store = conversation.Store{Dir: filepath.Join(config.StateDir(), "sessions"), TTL: ttl}
	a.conv = a.store.Load(a.sessionPID(), cfg.History.Turns)
	if a.opts.LastExit != nil {
		if t := a.conv.Last(); t != nil && t.Executed && t.ExitCode == nil {
			code := *a.opts.LastExit
			t.ExitCode = &code
		}
	}
	return a, nil
}

func (a *App) registerProviders() {
	host, explicit, err := ollama.ResolveHost(a.cfg.Ollama.Host, os.Getenv("OLLAMA_HOST"))
	if err != nil {
		a.warnings = append(a.warnings, err.Error())
		host = ollama.DefaultHost
	}
	var fallback []string
	if !explicit && a.env.WSL != nil && a.env.WSL.Version == 2 {
		if gw := env.WSLHostIP(env.SystemProbe{}); gw != "" {
			fallback = append(fallback, "http://"+gw+":11434")
		}
	}
	a.reg.Register(ollama.New(ollama.Config{
		Host: host, FallbackHosts: fallback, KeepAlive: a.cfg.Ollama.KeepAlive, Think: a.cfg.Ollama.Think,
		NumCtx: a.cfg.Ollama.NumCtx, LoadTimeout: a.cfg.Ollama.LoadTimeout.D(),
	}))
	a.reg.Register(codex.New(codex.Config{
		Binary: a.cfg.Codex.Binary, ReasoningEffort: a.cfg.Codex.ReasoningEffort, Profile: a.cfg.Codex.Profile,
		FallbackModels: a.cfg.Codex.Models, CacheDir: config.CacheDir(), ClientVersion: VersionString(),
	}))
	a.reg.Register(claude.New(claude.Config{
		Binary: a.cfg.Claude.Binary, Effort: a.cfg.Claude.Effort,
		SubscriptionOnly: a.cfg.Claude.SubscriptionOnly, ExtraModels: a.cfg.Claude.Models,
	}))
	a.reg.Register(openai.New(openai.Config{BaseURL: a.cfg.OpenAI.BaseURL, APIKeyEnv: a.cfg.OpenAI.APIKeyEnv}))
}

// sessionPID identifies the interactive shell for conversation continuity.
func (a *App) sessionPID() int {
	if a.opts.ShellPID > 0 {
		return a.opts.ShellPID
	}
	return a.env.Shell.PID
}

func (a *App) close() {
	_ = a.store.Save(a.sessionPID(), a.conv)
	a.vcache.Save()
	a.ui.Close()
	if a.logClose != nil {
		a.logClose()
	}
}

// model returns the model to use for the current provider.
func (a *App) model() string {
	if m, ok := a.models[a.provider]; ok {
		return m
	}
	return a.cfg.ModelFor(a.provider)
}

func (a *App) currentProvider() (provider.Provider, error) { return a.reg.Get(a.provider) }

// engine builds a generation engine for the current settings.
func (a *App) engine() (*engine.Engine, error) {
	p, err := a.currentProvider()
	if err != nil {
		return nil, err
	}
	v := safety.NewValidator(a.env, a.cfg.Shell.SyntaxCheck)
	return &engine.Engine{
		Provider: p, Model: a.model(), Env: a.env, Validator: v,
		Temperature: a.cfg.Generation.Temperature, MaxTokens: a.cfg.Generation.MaxTokens,
		MaxRepairs: a.cfg.Generation.MaxRepairs, Timeout: a.cfg.Generation.Timeout.D(), Log: a.log,
	}, nil
}

// ensureModel makes sure a model is selected for providers that need one,
// asking the user to pick from the discovered list on first use.
func (a *App) ensureModel(ctx context.Context) error {
	if a.provider == "codex" || a.provider == "claude" || a.model() != "" {
		return nil
	}
	p, err := a.currentProvider()
	if err != nil {
		return err
	}
	sp := a.ui.StartSpinner("looking for installed models")
	models, err := p.ListModels(ctx)
	sp.Stop()
	if err != nil {
		return err
	}
	if len(models) == 0 {
		if op, ok := p.(*ollama.Provider); ok && a.ui.Interactive() {
			if done, err := a.offerRecommendedModel(ctx, op); done || err != nil {
				return err
			}
		}
		hint := "Install one first."
		if a.provider == "ollama" {
			hint = "Download the recommended model with `ezsh models --pull`, or install any model with `ollama pull NAME`."
		}
		return &provider.Error{Kind: provider.ErrNoModel, Message: "no models are available from " + a.provider, Hint: hint}
	}
	if len(models) == 1 {
		a.models[a.provider] = models[0].ID
		a.ui.Errorf("%s Using %s (the only model found). Change it with /model.\n", a.ui.Dim("·"), a.ui.Bold(models[0].ID))
		a.saveDefaultModel(models[0].ID, false)
		return nil
	}
	if !a.ui.Interactive() {
		names := make([]string, 0, len(models))
		for _, m := range models {
			names = append(names, m.ID)
		}
		return &provider.Error{Kind: provider.ErrNoModel, Message: "no default " + a.provider + " model is set",
			Hint: "Choose one with `ezsh models --set NAME` (available: " + strings.Join(names, ", ") + ")."}
	}
	m, ok := a.pickModel(models, "Choose a default model")
	if !ok {
		return &provider.Error{Kind: provider.ErrNoModel, Message: "no model selected"}
	}
	a.models[a.provider] = m
	a.saveDefaultModel(m, false)
	return nil
}

// offerRecommendedModel runs when Ollama has no models yet: it offers to
// download the recommended model and makes it the default. It reports
// whether a model is now selected.
func (a *App) offerRecommendedModel(ctx context.Context, op *ollama.Provider) (bool, error) {
	a.ui.Errorf("%s No models are installed in Ollama yet.\n", a.ui.Yellow("!"))
	a.ui.Errorf("  The recommended model is Gemma 4 E4B (%s), a download of several GB.\n", ollama.RecommendedModel)
	if !a.ui.Confirm("Download it now?") {
		return false, nil
	}
	id, err := a.pullModel(ctx, op, ollama.RecommendedModel)
	if err != nil {
		return false, err
	}
	a.models[a.provider] = id
	a.saveDefaultModel(id, true)
	return true, nil
}

// pullModel downloads a model through Ollama with a progress line and
// returns the name Ollama lists it under (e.g. with ":latest" added).
func (a *App) pullModel(ctx context.Context, op *ollama.Provider, name string) (string, error) {
	sp := a.ui.StartSpinner("downloading " + name)
	err := op.Pull(ctx, name, func(pr ollama.PullProgress) {
		msg := "downloading " + name
		switch {
		case pr.Total > 0:
			msg += fmt.Sprintf(": %s of %s (%d%%)", gigabytes(pr.Completed), gigabytes(pr.Total), pr.Completed*100/pr.Total)
		case pr.Status != "":
			msg += ": " + pr.Status
		}
		sp.Update(msg)
	})
	sp.Stop()
	if err != nil {
		return "", err
	}
	a.ui.Errorf("%s Downloaded %s\n", a.ui.Green(a.ui.Sym("✓", "ok")), a.ui.Bold(name))
	if models, err := op.ListModels(ctx); err == nil {
		if m, ok := provider.FindModel(models, name); ok {
			return m.ID, nil
		}
	}
	return name, nil
}

func gigabytes(n int64) string { return fmt.Sprintf("%.2f GB", float64(n)/1e9) }

// saveDefaultModel persists the model as the provider's default.
func (a *App) saveDefaultModel(model string, announce bool) {
	key := a.provider + ".model"
	if err := config.SetInFile(a.cfgPath, key, model); err != nil {
		a.ui.Errorf("%s could not save %s: %v\n", a.ui.Yellow("!"), key, err)
		return
	}
	a.cfg.SetModelFor(a.provider, model)
	if announce {
		a.ui.Printf("%s Saved %s as the default %s model.\n", a.ui.Green(a.ui.Sym("✓", "ok")), a.ui.Bold(model), a.provider)
	}
}

// pickModel shows a numbered list and reads a choice.
func (a *App) pickModel(models []provider.Model, title string) (string, bool) {
	a.ui.Printf("%s\n", a.ui.Bold(title+":"))
	current := a.model()
	for i, m := range models {
		marker := "  "
		if m.ID == current {
			marker = a.ui.Green(a.ui.Sym("● ", "* "))
		}
		a.ui.Printf("  %s%2d) %s %s\n", marker, i+1, m.ID, a.ui.Dim(modelDetails(m)))
	}
	line, err := a.ui.ReadLine(fmt.Sprintf("Number (1-%d): ", len(models)))
	if err != nil {
		return "", false
	}
	var n int
	if _, err := fmt.Sscanf(strings.TrimSpace(line), "%d", &n); err != nil || n < 1 || n > len(models) {
		if m, ok := provider.FindModel(models, strings.TrimSpace(line)); ok {
			return m.ID, true
		}
		return "", false
	}
	return models[n-1].ID, true
}

func modelDetails(m provider.Model) string {
	var parts []string
	if m.Description != "" {
		parts = append(parts, m.Description)
	}
	if m.SizeBytes > 0 {
		parts = append(parts, fmt.Sprintf("%.1f GB", float64(m.SizeBytes)/1e9))
	}
	if m.ContextLength > 0 {
		parts = append(parts, fmt.Sprintf("%dk ctx", m.ContextLength/1024))
	}
	if m.Capabilities.Thinking {
		parts = append(parts, "thinking")
	}
	if m.Remote {
		parts = append(parts, "cloud")
	}
	if m.Default {
		parts = append(parts, "default")
	}
	if len(parts) == 0 {
		return ""
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// printError prints a provider error with its hint.
func (a *App) printError(err error) {
	if errors.Is(err, context.Canceled) {
		a.ui.Errorf("%s cancelled\n", a.ui.Dim(a.ui.Sym("⏹", "x")))
		return
	}
	a.ui.Errorf("%s %v\n", a.ui.Red(a.ui.Sym("✗", "x")), err)
	if h := provider.Hint(err); h != "" {
		a.ui.Errorf("  %s %s\n", a.ui.Dim("hint:"), h)
	}
}

// --- logging ---------------------------------------------------------------------------

type lazyFile struct {
	path string
	once sync.Once
	f    *os.File
}

func (l *lazyFile) Write(p []byte) (int, error) {
	l.once.Do(func() {
		_ = os.MkdirAll(filepath.Dir(l.path), 0o700)
		l.f, _ = os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	})
	if l.f == nil {
		return len(p), nil
	}
	return l.f.Write(p)
}

func newLogger(level string) (*slog.Logger, func()) {
	if level == "off" {
		return slog.New(slog.NewTextHandler(io.Discard, nil)), func() {}
	}
	var lv slog.Level
	switch level {
	case "debug":
		lv = slog.LevelDebug
	case "info":
		lv = slog.LevelInfo
	case "error":
		lv = slog.LevelError
	default:
		lv = slog.LevelWarn
	}
	lf := &lazyFile{path: filepath.Join(config.StateDir(), "ezsh.log")}
	h := slog.NewTextHandler(lf, &slog.HandlerOptions{Level: lv})
	return slog.New(h).With("pid", os.Getpid()), func() {
		if lf.f != nil {
			lf.f.Close()
		}
	}
}

func elapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

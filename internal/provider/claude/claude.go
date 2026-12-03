// Package claude uses Claude models through the user's existing Claude Code
// CLI sign-in, so requests count toward their Claude plan (Pro/Max/Team)
// usage rather than pay-per-token API billing. It only uses the CLI's
// documented automation surfaces:
//
//   - `claude -p` (print mode) with --output-format json and --json-schema
//     for generation, with every built-in tool disabled (--tools ""), no MCP
//     servers, no settings files, no session persistence and an empty working
//     directory. Claude Code handles authentication itself; ezsh never reads,
//     copies or forwards its credentials.
//   - `claude auth status` for sign-in status.
//
// With SubscriptionOnly set, ANTHROPIC_API_KEY and ANTHROPIC_AUTH_TOKEN are
// removed from the CLI's environment so it can't silently switch to API-key
// billing.
package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/nware49/ezsh/internal/proc"
	"github.com/nware49/ezsh/internal/provider"
)

// Config configures the provider.
type Config struct {
	Binary           string
	Effort           string
	SubscriptionOnly bool
	// ExtraModels are offered in addition to the built-in aliases.
	ExtraModels []string
}

// Provider runs the Claude Code CLI.
type Provider struct {
	cfg Config

	mu      sync.Mutex
	path    string
	batch   bool // path is a Windows batch launcher, run through cmd.exe
	version string
}

// New constructs the provider.
func New(cfg Config) *Provider {
	if cfg.Binary == "" {
		cfg.Binary = "claude"
	}
	return &Provider{cfg: cfg}
}

// ID implements provider.Provider.
func (p *Provider) ID() string { return "claude" }

var installHint = "Install Claude Code (see https://code.claude.com) and sign in with `claude` (choose your Claude account), then try again."

// maxArgSystem bounds the system prompt passed on the command line; longer
// prompts go through stdin (Windows limits a command line to 32767 chars).
const maxArgSystem = 24 * 1024

func (p *Provider) binary() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path != "" {
		return p.path, nil
	}
	path, err := exec.LookPath(p.cfg.Binary)
	if err != nil {
		return "", &provider.Error{Kind: provider.ErrUnavailable, Message: "the Claude Code CLI (`" + p.cfg.Binary + "`) was not found", Hint: installHint}
	}
	p.path, p.batch = resolveLauncher(path)
	return p.path, nil
}

// viaBatch reports whether the CLI runs through a Windows batch launcher.
// Call it after binary.
func (p *Provider) viaBatch() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.batch
}

// childEnv returns the environment for the CLI.
func (p *Provider) childEnv() []string {
	env := os.Environ()
	if !p.cfg.SubscriptionOnly {
		return env
	}
	out := env[:0:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func (p *Provider) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	bin, err := p.binary()
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = p.childEnv()
	hideWindow(cmd)
	cmd.Cancel = func() error { return proc.KillTree(cmd.Process.Pid) }
	cmd.WaitDelay = 3 * time.Second
	return cmd, nil
}

func (p *Provider) run(ctx context.Context, timeout time.Duration, args ...string) (string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := p.command(ctx, args...)
	if err != nil {
		return "", -1, err
	}
	out, err := cmd.CombinedOutput()
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return string(out), code, err
	}
	return string(out), code, nil
}

func (p *Provider) cliVersion(ctx context.Context) string {
	p.mu.Lock()
	v := p.version
	p.mu.Unlock()
	if v != "" {
		return v
	}
	out, _, err := p.run(ctx, 15*time.Second, "--version")
	if err != nil {
		return ""
	}
	v = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(lastLine(out)), "(Claude Code)"))
	p.mu.Lock()
	p.version = v
	p.mu.Unlock()
	return v
}

type authStatus struct {
	LoggedIn         bool   `json:"loggedIn"`
	AuthMethod       string `json:"authMethod"`
	APIProvider      string `json:"apiProvider"`
	SubscriptionType string `json:"subscriptionType"`
}

// Status implements provider.Provider.
func (p *Provider) Status(ctx context.Context) provider.Status {
	if _, err := p.binary(); err != nil {
		return provider.Status{Err: err}
	}
	st := provider.Status{Available: true, Version: p.cliVersion(ctx)}
	out, _, err := p.run(ctx, 20*time.Second, "auth", "status")
	if err != nil {
		st.Err = provider.Errorf(provider.ErrUnavailable, "", "could not run `claude auth status`: %v", err)
		return st
	}
	var as authStatus
	if i := strings.Index(out, "{"); i >= 0 {
		_ = json.Unmarshal([]byte(out[i:]), &as)
	}
	if !as.LoggedIn {
		st.Err = &provider.Error{Kind: provider.ErrAuth, Message: "Claude Code is not signed in",
			Hint: "Run `claude` and sign in with your Claude account (or `claude auth login`), then try again."}
		return st
	}
	st.Authenticated = true
	switch {
	case as.AuthMethod == "claude.ai" && as.SubscriptionType != "":
		st.Detail = "signed in with Claude " + titleCase(as.SubscriptionType) + " (plan usage)"
	case as.AuthMethod == "claude.ai":
		st.Detail = "signed in with a Claude account (plan usage)"
	case as.AuthMethod != "":
		st.Detail = "signed in (" + as.AuthMethod + ")"
	default:
		st.Detail = "signed in"
	}
	if st.Version != "" {
		st.Detail = "Claude Code " + st.Version + ", " + st.Detail
	}
	return st
}

// ListModels implements provider.Provider. The CLI has no model-list command,
// so this offers its stable aliases plus any configured names.
func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	if _, err := p.binary(); err != nil {
		return nil, err
	}
	caps := provider.Capabilities{StructuredOutput: true, Thinking: true}
	models := []provider.Model{
		{ID: "haiku", Name: "Claude Haiku (latest)", Provider: "claude", Description: "fastest; lightest on plan usage", Capabilities: caps},
		{ID: "sonnet", Name: "Claude Sonnet (latest)", Provider: "claude", Description: "balanced", Capabilities: caps},
		{ID: "opus", Name: "Claude Opus (latest)", Provider: "claude", Description: "most capable; heaviest on plan usage", Capabilities: caps},
	}
	seen := map[string]bool{"haiku": true, "sonnet": true, "opus": true}
	for _, m := range p.cfg.ExtraModels {
		if m = strings.TrimSpace(m); m != "" && !seen[m] {
			seen[m] = true
			models = append(models, provider.Model{ID: m, Name: m, Provider: "claude", Capabilities: caps})
		}
	}
	return models, nil
}

var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._:/@+\[\]-]+$`)

// result is the single JSON object `claude -p --output-format json` prints.
type result struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	IsError          bool            `json:"is_error"`
	Result           string          `json:"result"`
	StructuredOutput json.RawMessage `json:"structured_output"`
	StopReason       string          `json:"stop_reason"`
	Usage            *struct {
		InputTokens              int `json:"input_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
		OutputTokens             int `json:"output_tokens"`
	} `json:"usage"`
	ModelUsage map[string]json.RawMessage `json:"modelUsage"`
}

// generateArgs returns the CLI arguments for a request, and whether the system
// prompt must be embedded in the stdin prompt instead.
//
// batch means the CLI is reached through a Windows batch launcher, whose
// cmd.exe would cut a multi-line --system-prompt at its first newline (losing
// every flag after it) and could mangle the quoted JSON schema. Then the
// system prompt goes in a file in work and the schema is left to the prompt's
// own instructions: ezsh validates the reply and asks for a correction when
// it doesn't match.
func generateArgs(req provider.Request, effort, work string, batch bool) ([]string, bool, error) {
	args := []string{"-p",
		"--output-format", "json",
		"--tools", "",
		"--strict-mcp-config",
		"--setting-sources", "",
		"--no-session-persistence",
	}
	embedSystem := false
	switch {
	case batch:
		file := filepath.Join(work, "system-prompt.txt")
		if err := os.WriteFile(file, []byte(req.System), 0o600); err != nil {
			return nil, false, err
		}
		args = append(args, "--system-prompt-file", file)
	case len(req.System) <= maxArgSystem:
		args = append(args, "--system-prompt", req.System)
	default:
		args = append(args, "--system-prompt", "You are a text-only command generator used by the ezsh tool. Follow the instructions in the user message.")
		embedSystem = true
	}
	if len(req.Schema) > 0 && !batch {
		var compact bytes.Buffer
		if json.Compact(&compact, req.Schema) == nil {
			args = append(args, "--json-schema", compact.String())
		}
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if effort != "" {
		args = append(args, "--effort", strings.ToLower(effort))
	}
	return args, embedSystem, nil
}

// Generate implements provider.Provider.
func (p *Provider) Generate(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if req.Model != "" && !modelNameRe.MatchString(req.Model) {
		return nil, provider.Errorf(provider.ErrModelNotFound, "", "invalid model name %q", req.Model)
	}
	work, err := os.MkdirTemp("", "ezsh-claude-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	if _, err := p.binary(); err != nil {
		return nil, err
	}
	args, embedSystem, err := generateArgs(req, p.cfg.Effort, work, p.viaBatch())
	if err != nil {
		return nil, err
	}
	cmd, err := p.command(ctx, args...)
	if err != nil {
		return nil, err
	}
	cmd.Dir = work
	cmd.Stdin = strings.NewReader(BuildPrompt(req, embedSystem))
	var stdout, stderr limitedBuffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "waiting for Claude"})
	if err := cmd.Start(); err != nil {
		return nil, provider.Errorf(provider.ErrUnavailable, installHint, "could not start Claude Code: %v", err)
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, provider.Errorf(provider.ErrTimeout, "Increase generation.timeout, or use a faster model such as `haiku`.", "Claude did not finish in time")
		}
		return nil, ctx.Err()
	}

	res, perr := parseResult(stdout.String())
	if perr != nil {
		detail := strings.TrimSpace(lastLine(stderr.String()))
		if detail == "" {
			detail = strings.TrimSpace(lastLine(stdout.String()))
		}
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		return nil, classify(detail + "\n" + stderr.String())
	}
	if res.IsError {
		return nil, classify(res.Result + "\n" + res.Subtype + "\n" + stderr.String())
	}
	text := ""
	if len(res.StructuredOutput) > 0 && string(res.StructuredOutput) != "null" {
		text = string(res.StructuredOutput)
	} else {
		text = strings.TrimSpace(res.Result)
	}
	if text == "" {
		return nil, provider.Errorf(provider.ErrBadResponse, "", "Claude returned an empty reply (%s)", res.Subtype)
	}
	model := req.Model
	for name := range res.ModelUsage {
		model = name
		break
	}
	if model == "" {
		model = "claude default"
	}
	out := &provider.Response{Text: text, Model: model, Truncated: res.StopReason == "max_tokens"}
	if res.Usage != nil {
		out.Usage = provider.Usage{
			PromptTokens:     res.Usage.InputTokens + res.Usage.CacheCreationInputTokens + res.Usage.CacheReadInputTokens,
			CompletionTokens: res.Usage.OutputTokens,
		}
	}
	return out, nil
}

// parseResult finds the result object in the CLI's stdout.
func parseResult(out string) (*result, error) {
	out = strings.TrimSpace(out)
	var r result
	if err := json.Unmarshal([]byte(out), &r); err == nil && r.Type == "result" {
		return &r, nil
	}
	// Fall back to the last line that parses as a result object.
	lines := strings.Split(out, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var r result
		if json.Unmarshal([]byte(strings.TrimSpace(lines[i])), &r) == nil && r.Type == "result" {
			return &r, nil
		}
	}
	return nil, errors.New("no result in Claude Code output")
}

// classify maps Claude Code failure text to a typed error.
func classify(text string) error {
	lo := strings.ToLower(text)
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	if first == "" {
		first = "Claude Code failed"
	}
	switch {
	case containsAny(lo, "not logged in", "please run /login", "invalid api key", "401", "unauthorized", "oauth token", "token has expired", "authentication"):
		return &provider.Error{Kind: provider.ErrAuth, Message: "Claude Code is not signed in or the session expired: " + shorten(first, 160),
			Hint: "Run `claude` and sign in with your Claude account (check with `claude auth status`), then try again."}
	case containsAny(lo, "usage limit", "rate limit", "429", "quota", "limit reached", "overloaded"):
		return &provider.Error{Kind: provider.ErrUnavailable, Message: "Claude usage or rate limit reached: " + shorten(first, 160),
			Hint: "Wait for your plan's limit to reset, use a lighter model (`/model haiku`), or switch with `/provider ollama`."}
	case containsAny(lo, "model") && containsAny(lo, "not found", "does not exist", "not available", "invalid model", "unknown model"):
		return &provider.Error{Kind: provider.ErrModelNotFound, Message: shorten(first, 200),
			Hint: "Use haiku, sonnet or opus (`ezsh models --provider claude`), or a full model name your plan includes."}
	case containsAny(lo, "connection", "network", "enotfound", "econnrefused", "timed out", "proxy"):
		return &provider.Error{Kind: provider.ErrUnavailable, Message: "Claude Code could not reach the service: " + shorten(first, 160),
			Hint: "Check your network connection and proxy settings."}
	}
	return provider.Errorf(provider.ErrBadResponse, "", "Claude Code failed: %s", shorten(first, 200))
}

// BuildPrompt flattens the conversation into one user message. When
// includeSystem is set the system instructions are embedded too.
func BuildPrompt(req provider.Request, includeSystem bool) string {
	var sb strings.Builder
	if includeSystem {
		sb.WriteString("<instructions>\n")
		sb.WriteString(req.System)
		sb.WriteString("\n</instructions>\n\n")
	}
	if len(req.Messages) > 1 {
		sb.WriteString("<conversation>\n")
		for _, m := range req.Messages[:len(req.Messages)-1] {
			role := "User"
			if m.Role == provider.RoleAssistant {
				role = "Assistant"
			}
			sb.WriteString(role + ": " + m.Content + "\n")
		}
		sb.WriteString("</conversation>\n\n")
	}
	if n := len(req.Messages); n > 0 {
		if n > 1 || includeSystem {
			sb.WriteString("Current request: ")
		}
		sb.WriteString(req.Messages[n-1].Content + "\n")
	}
	return sb.String()
}

func titleCase(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func containsAny(s string, subs ...string) bool {
	for _, x := range subs {
		if strings.Contains(s, x) {
			return true
		}
	}
	return false
}

func shorten(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) <= n {
		return s
	}
	return s[:n-3] + "..."
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return lines[len(lines)-1]
}

// limitedBuffer keeps at most 4 MiB.
type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len() < 4*1024*1024 {
		b.Buffer.Write(p)
	}
	return len(p), nil
}

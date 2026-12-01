// Package codex uses cloud models through the user's existing Codex CLI
// sign-in. It only uses Codex's documented automation surfaces:
//
//   - `codex exec` (non-interactive mode, --output-schema, --json) for
//     generation. Codex reuses its own saved credentials; ezsh never reads,
//     copies or forwards them (~/.codex/auth.json is never touched).
//   - `codex login status` for authentication status.
//   - `codex app-server` JSON-RPC `model/list` for model discovery. The CLI
//     marks app-server as experimental, so failures fall back to the
//     configured model list.
package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nware49/ezsh/internal/proc"
	"github.com/nware49/ezsh/internal/provider"
)

// Config configures the provider.
type Config struct {
	Binary          string
	ReasoningEffort string
	Profile         string
	FallbackModels  []string
	CacheDir        string
	// ClientVersion is reported to app-server as clientInfo.version.
	ClientVersion string
}

// Provider runs the Codex CLI.
type Provider struct {
	cfg Config

	mu       sync.Mutex
	path     string
	version  string
	features map[string]bool
}

// New constructs the provider.
func New(cfg Config) *Provider {
	if cfg.Binary == "" {
		cfg.Binary = "codex"
	}
	if cfg.ClientVersion == "" {
		cfg.ClientVersion = "dev"
	}
	return &Provider{cfg: cfg}
}

// ID implements provider.Provider.
func (p *Provider) ID() string { return "codex" }

var installHint = "Install the Codex CLI (`npm install -g @openai/codex`, or see https://developers.openai.com/codex) and sign in with `codex login`."

func (p *Provider) binary() (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.path != "" {
		return p.path, nil
	}
	path, err := exec.LookPath(p.cfg.Binary)
	if err != nil {
		return "", &provider.Error{Kind: provider.ErrUnavailable, Message: "the Codex CLI (`" + p.cfg.Binary + "`) was not found", Hint: installHint}
	}
	p.path = path
	return path, nil
}

// run executes codex with args and returns combined output.
func (p *Provider) run(ctx context.Context, timeout time.Duration, args ...string) (string, int, error) {
	bin, err := p.binary()
	if err != nil {
		return "", -1, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Stdin = nil
	hideWindow(cmd)
	cmd.Cancel = func() error { return proc.KillTree(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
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
	out, _, err := p.run(ctx, 10*time.Second, "--version")
	if err != nil {
		return ""
	}
	v = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lastLine(out)), "codex-cli"))
	p.mu.Lock()
	p.version = v
	p.mu.Unlock()
	return v
}

// Status implements provider.Provider.
func (p *Provider) Status(ctx context.Context) provider.Status {
	if _, err := p.binary(); err != nil {
		return provider.Status{Err: err}
	}
	st := provider.Status{Available: true, Version: p.cliVersion(ctx)}
	out, code, err := p.run(ctx, 15*time.Second, "login", "status")
	if err != nil {
		st.Err = provider.Errorf(provider.ErrUnavailable, "", "could not run `codex login status`: %v", err)
		return st
	}
	if code != 0 {
		st.Err = &provider.Error{Kind: provider.ErrAuth, Message: "Codex is not signed in",
			Hint: "Run `codex login` to sign in with your ChatGPT account (or an API key), then try again."}
		return st
	}
	st.Authenticated = true
	lo := strings.ToLower(out)
	switch {
	case strings.Contains(lo, "chatgpt"):
		st.Detail = "signed in with ChatGPT"
	case strings.Contains(lo, "api key"):
		st.Detail = "signed in with an API key"
	default:
		st.Detail = "signed in"
	}
	if st.Version != "" {
		st.Detail = "Codex CLI " + st.Version + ", " + st.Detail
	}
	return st
}

// --- model discovery ---------------------------------------------------------------

type modelCache struct {
	Version string           `json:"version"`
	Fetched time.Time        `json:"fetched"`
	Models  []provider.Model `json:"models"`
}

// ListModels implements provider.Provider.
func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	if _, err := p.binary(); err != nil {
		return nil, err
	}
	version := p.cliVersion(ctx)
	cachePath := ""
	if p.cfg.CacheDir != "" {
		cachePath = filepath.Join(p.cfg.CacheDir, "codex-models.json")
		if b, err := os.ReadFile(cachePath); err == nil {
			var mc modelCache
			if json.Unmarshal(b, &mc) == nil && mc.Version == version && time.Since(mc.Fetched) < 24*time.Hour && len(mc.Models) > 0 {
				return mc.Models, nil
			}
		}
	}
	models, err := p.appServerModels(ctx)
	if err != nil || len(models) == 0 {
		return p.fallbackModels(), nil
	}
	if cachePath != "" {
		if b, err := json.Marshal(modelCache{Version: version, Fetched: time.Now(), Models: models}); err == nil {
			_ = os.MkdirAll(p.cfg.CacheDir, 0o700)
			_ = os.WriteFile(cachePath, b, 0o600)
		}
	}
	return models, nil
}

func (p *Provider) fallbackModels() []provider.Model {
	var out []provider.Model
	for _, m := range p.cfg.FallbackModels {
		out = append(out, provider.Model{ID: m, Name: m, Provider: "codex", Capabilities: provider.Capabilities{StructuredOutput: true}})
	}
	return out
}

type rpcMessage struct {
	ID     *int            `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

type appModel struct {
	ID          string `json:"id"`
	Model       string `json:"model"`
	DisplayName string `json:"displayName"`
	Description string `json:"description"`
	Hidden      bool   `json:"hidden"`
	IsDefault   bool   `json:"isDefault"`
}

// appServerModels asks `codex app-server` for the model catalogue over
// JSON-RPC (stdio): initialize -> initialized -> model/list (paginated).
func (p *Provider) appServerModels(ctx context.Context) ([]provider.Model, error) {
	bin, err := p.binary()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "app-server")
	hideWindow(cmd)
	cmd.Cancel = func() error { return proc.KillTree(cmd.Process.Pid) }
	cmd.WaitDelay = 2 * time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		_ = stdin.Close()
		cancel()
		_ = cmd.Wait()
	}()

	sc := bufio.NewScanner(stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	send := func(v any) error {
		b, _ := json.Marshal(v)
		_, err := stdin.Write(append(b, '\n'))
		return err
	}
	await := func(id int) (json.RawMessage, error) {
		for sc.Scan() {
			var m rpcMessage
			if json.Unmarshal(sc.Bytes(), &m) != nil || m.ID == nil || *m.ID != id || m.Method != "" {
				continue // notifications and server requests are ignored
			}
			if m.Error != nil {
				return nil, fmt.Errorf("app-server error %d: %s", m.Error.Code, m.Error.Message)
			}
			return m.Result, nil
		}
		if err := sc.Err(); err != nil {
			return nil, err
		}
		return nil, errors.New("app-server closed the connection")
	}

	if err := send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{
		"clientInfo": map[string]any{"name": "ezsh", "title": "ezsh", "version": p.cfg.ClientVersion}}}); err != nil {
		return nil, err
	}
	if _, err := await(1); err != nil {
		return nil, err
	}
	if err := send(map[string]any{"method": "initialized"}); err != nil {
		return nil, err
	}
	var models []provider.Model
	cursor := ""
	for page := 0; page < 20; page++ {
		id := 2 + page
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		if err := send(map[string]any{"id": id, "method": "model/list", "params": params}); err != nil {
			return nil, err
		}
		raw, err := await(id)
		if err != nil {
			return nil, err
		}
		var res struct {
			Data       []appModel `json:"data"`
			NextCursor *string    `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		for _, m := range res.Data {
			if m.Hidden {
				continue
			}
			id := m.ID
			if id == "" {
				id = m.Model
			}
			name := m.DisplayName
			if name == "" {
				name = id
			}
			models = append(models, provider.Model{ID: id, Name: name, Provider: "codex", Description: m.Description,
				Default: m.IsDefault, Capabilities: provider.Capabilities{StructuredOutput: true, Thinking: true}})
		}
		if res.NextCursor == nil || *res.NextCursor == "" {
			break
		}
		cursor = *res.NextCursor
	}
	sort.SliceStable(models, func(i, j int) bool { return models[i].Default && !models[j].Default })
	return models, nil
}

// --- generation -------------------------------------------------------------------

// features detects which `codex exec` flags this CLI version supports.
func (p *Provider) execFeatures(ctx context.Context) map[string]bool {
	p.mu.Lock()
	f := p.features
	p.mu.Unlock()
	if f != nil {
		return f
	}
	out, _, err := p.run(ctx, 10*time.Second, "exec", "--help")
	f = map[string]bool{}
	if err == nil {
		for _, flag := range []string{"--ephemeral", "--ignore-rules", "--output-schema", "--json", "--output-last-message", "--skip-git-repo-check", "--color", "--sandbox"} {
			f[flag] = strings.Contains(out, flag)
		}
	}
	p.mu.Lock()
	p.features = f
	p.mu.Unlock()
	return f
}

var modelNameRe = regexp.MustCompile(`^[A-Za-z0-9._:/@+-]+$`)

type execEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"`
	Item    *struct {
		Type    string `json:"type"`
		Text    string `json:"text"`
		Message string `json:"message"`
	} `json:"item"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
	Usage *struct {
		InputTokens  int `json:"input_tokens"`
		OutputTokens int `json:"output_tokens"`
	} `json:"usage"`
}

// Generate implements provider.Provider.
func (p *Provider) Generate(ctx context.Context, req provider.Request) (*provider.Response, error) {
	bin, err := p.binary()
	if err != nil {
		return nil, err
	}
	if req.Model != "" && !modelNameRe.MatchString(req.Model) {
		return nil, provider.Errorf(provider.ErrModelNotFound, "", "invalid model name %q", req.Model)
	}
	feat := p.execFeatures(ctx)
	tmp, err := os.MkdirTemp("", "ezsh-codex-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	work := filepath.Join(tmp, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		return nil, err
	}
	outPath := filepath.Join(tmp, "last-message.txt")

	args := []string{"exec"}
	if feat["--json"] {
		args = append(args, "--json")
	}
	if feat["--color"] {
		args = append(args, "--color", "never")
	}
	if feat["--skip-git-repo-check"] {
		args = append(args, "--skip-git-repo-check")
	}
	if feat["--sandbox"] {
		args = append(args, "--sandbox", "read-only")
	}
	if feat["--ephemeral"] {
		args = append(args, "--ephemeral")
	}
	if feat["--ignore-rules"] {
		args = append(args, "--ignore-rules")
	}
	if feat["--output-schema"] && len(req.Schema) > 0 {
		schemaPath := filepath.Join(tmp, "schema.json")
		if err := os.WriteFile(schemaPath, req.Schema, 0o600); err != nil {
			return nil, err
		}
		args = append(args, "--output-schema", schemaPath)
	}
	if feat["--output-last-message"] {
		args = append(args, "-o", outPath)
	}
	args = append(args, "-C", work)
	if req.Model != "" {
		args = append(args, "-m", req.Model)
	}
	if p.cfg.ReasoningEffort != "" {
		args = append(args, "-c", fmt.Sprintf("model_reasoning_effort=%q", p.cfg.ReasoningEffort))
	}
	if p.cfg.Profile != "" {
		args = append(args, "-p", p.cfg.Profile)
	}
	args = append(args, "-")

	cmd := exec.CommandContext(ctx, bin, args...)
	hideWindow(cmd)
	cmd.Dir = work
	cmd.Stdin = strings.NewReader(BuildPrompt(req))
	cmd.Cancel = func() error { return proc.KillTree(cmd.Process.Pid) }
	cmd.WaitDelay = 3 * time.Second
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "starting Codex"})
	if err := cmd.Start(); err != nil {
		return nil, provider.Errorf(provider.ErrUnavailable, installHint, "could not start Codex: %v", err)
	}

	var (
		lastMessage string
		failure     string
		errMsgs     []string
		usage       provider.Usage
		rawOut      limitedBuffer
	)
	sc := bufio.NewScanner(io.TeeReader(stdout, &rawOut))
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		var ev execEvent
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "turn.started":
			req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "waiting for Codex"})
		case "item.started", "item.updated", "item.completed":
			if ev.Item == nil {
				continue
			}
			switch ev.Item.Type {
			case "reasoning":
				req.Emit(provider.Progress{Kind: provider.ProgressThinking, Text: ev.Item.Text})
			case "agent_message":
				if ev.Type == "item.completed" {
					lastMessage = ev.Item.Text
				}
				req.Emit(provider.Progress{Kind: provider.ProgressToken, Text: ev.Item.Text})
			case "command_execution", "mcp_tool_call", "web_search", "file_change":
				req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "Codex is using a tool"})
			case "error":
				errMsgs = append(errMsgs, ev.Item.Message)
			}
		case "error":
			errMsgs = append(errMsgs, ev.Message)
			req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "Codex: " + shorten(ev.Message, 60)})
		case "turn.failed":
			if ev.Error != nil {
				failure = ev.Error.Message
			}
		case "turn.completed":
			if ev.Usage != nil {
				usage = provider.Usage{PromptTokens: ev.Usage.InputTokens, CompletionTokens: ev.Usage.OutputTokens}
			}
		}
	}
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, provider.Errorf(provider.ErrTimeout, "Codex can be slow to start; increase generation.timeout or use a lower codex.reasoning_effort.", "Codex did not finish in time")
		}
		return nil, ctx.Err()
	}
	text := ""
	if b, err := os.ReadFile(outPath); err == nil {
		text = strings.TrimSpace(string(b))
	}
	if text == "" {
		text = strings.TrimSpace(lastMessage)
	}
	if text == "" && !feat["--json"] {
		text = strings.TrimSpace(rawOut.String())
	}
	code := 0
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	if failure != "" || (code != 0 && text == "") || waitErr != nil && text == "" {
		detail := failure
		if detail == "" && len(errMsgs) > 0 {
			detail = errMsgs[len(errMsgs)-1]
		}
		if detail == "" {
			detail = strings.TrimSpace(lastLine(stderr.String()))
		}
		if detail == "" && waitErr != nil {
			detail = waitErr.Error()
		}
		return nil, classify(detail + "\n" + stderr.String())
	}
	model := req.Model
	if model == "" {
		model = "codex default"
	}
	return &provider.Response{Text: text, Model: model, Usage: usage}, nil
}

// classify maps Codex failure text to a typed error.
func classify(text string) error {
	lo := strings.ToLower(text)
	first := strings.TrimSpace(strings.SplitN(strings.TrimSpace(text), "\n", 2)[0])
	if first == "" {
		first = "Codex failed"
	}
	switch {
	case containsAny(lo, "not logged in", "401", "unauthorized", "please log in", "login required", "refresh token", "token expired", "authentication", "codex login"):
		return &provider.Error{Kind: provider.ErrAuth, Message: "Codex is not signed in or the session expired: " + shorten(first, 160),
			Hint: "Run `codex login` (check with `codex login status`), then try again."}
	case containsAny(lo, "usage limit", "rate limit", "429", "quota"):
		return &provider.Error{Kind: provider.ErrUnavailable, Message: "Codex usage or rate limit reached: " + shorten(first, 160),
			Hint: "Wait for your limit to reset, or switch to a local model with `/provider ollama`."}
	case containsAny(lo, "model") && containsAny(lo, "not found", "does not exist", "not supported", "unknown model", "invalid model"):
		return &provider.Error{Kind: provider.ErrModelNotFound, Message: shorten(first, 200),
			Hint: "Pick a model from `ezsh models --provider codex`, or leave codex.model empty to use Codex's default."}
	case containsAny(lo, "connection", "network", "dns", "timed out", "proxy", "stream disconnected"):
		return &provider.Error{Kind: provider.ErrUnavailable, Message: "Codex could not reach the service: " + shorten(first, 160),
			Hint: "Check your network connection and proxy settings."}
	}
	return provider.Errorf(provider.ErrBadResponse, "", "Codex failed: %s", shorten(first, 200))
}

// BuildPrompt flattens the chat request into a single Codex prompt. Codex is
// an agent, so the prompt also asks it not to use tools.
func BuildPrompt(req provider.Request) string {
	var sb strings.Builder
	sb.WriteString("You are being used as a text-only command generator by the ezsh tool. Do not run commands, read files or use any tools: answer directly from the instructions below.\n\n")
	sb.WriteString("<instructions>\n")
	sb.WriteString(req.System)
	sb.WriteString("\n</instructions>\n\n")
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
		sb.WriteString("Current request: " + req.Messages[n-1].Content + "\n\n")
	}
	sb.WriteString("Reply with only the JSON object.\n")
	return sb.String()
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

// limitedBuffer keeps at most 256 KiB.
type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.Len() < 256*1024 {
		b.Buffer.Write(p)
	}
	return len(p), nil
}

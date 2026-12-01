package codex

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/provider"
)

// The test binary doubles as a fake `codex` executable: when
// EZSH_FAKE_CODEX_MODE is set it behaves like the Codex CLI instead of
// running tests.
func TestMain(m *testing.M) {
	if mode := os.Getenv("EZSH_FAKE_CODEX_MODE"); mode != "" {
		os.Exit(fakeCodex(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

const fullHelp = "Usage: codex exec [OPTIONS] [PROMPT]\n --ephemeral --ignore-rules --output-schema <FILE> --json -o, --output-last-message <FILE> --skip-git-repo-check --color <COLOR> -s, --sandbox <MODE>"

func fakeCodex(mode string, args []string) int {
	if log := os.Getenv("EZSH_FAKE_CODEX_LOG"); log != "" {
		f, _ := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	if len(args) == 0 {
		return 2
	}
	switch {
	case args[0] == "--version":
		fmt.Println("codex-cli 0.172.0")
		return 0
	case len(args) >= 2 && args[0] == "login" && args[1] == "status":
		if mode == "loggedout" {
			fmt.Println("Not logged in")
			return 1
		}
		fmt.Println("Logged in using ChatGPT")
		return 0
	case len(args) >= 2 && args[0] == "exec" && args[1] == "--help":
		if mode == "oldcli" {
			fmt.Println("Usage: codex exec [OPTIONS] [PROMPT]\n --json --skip-git-repo-check")
			return 0
		}
		fmt.Println(fullHelp)
		return 0
	case args[0] == "app-server":
		if mode == "noappserver" {
			fmt.Fprintln(os.Stderr, "error: unrecognized subcommand 'app-server'")
			return 2
		}
		return fakeAppServer()
	case args[0] == "exec":
		prompt, _ := io.ReadAll(os.Stdin)
		if p := os.Getenv("EZSH_FAKE_CODEX_PROMPT"); p != "" {
			os.WriteFile(p, prompt, 0o600)
		}
		emit := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
		emit(map[string]any{"type": "thread.started", "thread_id": "t1"})
		emit(map[string]any{"type": "turn.started"})
		switch mode {
		case "loggedout":
			emit(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "unexpected status 401 Unauthorized: Missing bearer or basic authentication"}})
			return 1
		case "ratelimit":
			emit(map[string]any{"type": "error", "message": "You've hit your usage limit. Try again later."})
			emit(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "You've hit your usage limit."}})
			return 1
		case "badmodel":
			emit(map[string]any{"type": "turn.failed", "error": map[string]any{"message": "The model `gpt-nope` does not exist or you do not have access to it."}})
			return 1
		case "hang":
			time.Sleep(30 * time.Second)
			return 0
		}
		reply := `{"kind":"command","command":"git branch --merged main","shell":"bash","explanation":"Lists merged branches.","breakdown":[],"risk_level":"low","warnings":[],"assumptions":[],"question":"","alternatives":[]}`
		emit(map[string]any{"type": "item.completed", "item": map[string]any{"id": "i0", "type": "reasoning", "text": "thinking"}})
		emit(map[string]any{"type": "item.completed", "item": map[string]any{"id": "i1", "type": "agent_message", "text": reply}})
		emit(map[string]any{"type": "turn.completed", "usage": map[string]any{"input_tokens": 1200, "output_tokens": 80}})
		for i, a := range args {
			if a == "-o" && i+1 < len(args) {
				os.WriteFile(args[i+1], []byte(reply), 0o600)
			}
		}
		return 0
	}
	return 2
}

func fakeAppServer() int {
	sc := bufio.NewScanner(os.Stdin)
	out := func(v any) { b, _ := json.Marshal(v); fmt.Println(string(b)) }
	for sc.Scan() {
		var m map[string]any
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		id, hasID := m["id"]
		switch m["method"] {
		case "initialize":
			out(map[string]any{"method": "configWarning", "params": map[string]any{"summary": "noise"}})
			out(map[string]any{"id": id, "result": map[string]any{"userAgent": "fake"}})
		case "model/list":
			params, _ := m["params"].(map[string]any)
			if params["cursor"] == nil {
				out(map[string]any{"id": id, "result": map[string]any{"data": []any{
					map[string]any{"id": "gpt-6.2-sol", "model": "gpt-6.2-sol", "displayName": "GPT-6.2-Sol", "description": "Fast", "hidden": false, "isDefault": true},
					map[string]any{"id": "secret-internal", "model": "x", "displayName": "Hidden", "hidden": true, "isDefault": false},
				}, "nextCursor": "page2"}})
			} else {
				out(map[string]any{"id": id, "result": map[string]any{"data": []any{
					map[string]any{"id": "gpt-5.5", "model": "gpt-5.5", "displayName": "GPT-5.5", "description": "Older", "hidden": false, "isDefault": false},
				}, "nextCursor": nil}})
			}
		default:
			if hasID {
				out(map[string]any{"id": id, "error": map[string]any{"code": -32601, "message": "unknown"}})
			}
		}
	}
	return 0
}

func newFake(t *testing.T, mode string) (*Provider, string) {
	t.Helper()
	t.Setenv("EZSH_FAKE_CODEX_MODE", mode)
	log := filepath.Join(t.TempDir(), "args.log")
	t.Setenv("EZSH_FAKE_CODEX_LOG", log)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return New(Config{Binary: exe, ReasoningEffort: "low", CacheDir: t.TempDir(), FallbackModels: []string{"gpt-fallback"}}), log
}

func TestNotInstalled(t *testing.T) {
	p := New(Config{Binary: "definitely-not-codex-xyz"})
	st := p.Status(context.Background())
	if st.Available || !errors.Is(st.Err, provider.ErrUnavailable) || !strings.Contains(provider.Hint(st.Err), "codex login") {
		t.Errorf("status = %+v", st)
	}
	if _, err := p.Generate(context.Background(), provider.Request{}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

func TestStatusSignedIn(t *testing.T) {
	p, _ := newFake(t, "ok")
	st := p.Status(context.Background())
	if !st.Available || !st.Authenticated || !strings.Contains(st.Detail, "ChatGPT") || st.Version != "0.172.0" {
		t.Errorf("status = %+v", st)
	}
}

func TestStatusLoggedOut(t *testing.T) {
	p, _ := newFake(t, "loggedout")
	st := p.Status(context.Background())
	if st.Authenticated || !errors.Is(st.Err, provider.ErrAuth) || !strings.Contains(provider.Hint(st.Err), "codex login") {
		t.Errorf("status = %+v", st)
	}
}

func TestGenerateSuccess(t *testing.T) {
	p, log := newFake(t, "ok")
	promptFile := filepath.Join(t.TempDir(), "prompt.txt")
	t.Setenv("EZSH_FAKE_CODEX_PROMPT", promptFile)
	var thinking bool
	resp, err := p.Generate(context.Background(), provider.Request{
		Model: "gpt-6.2-sol", System: "SYSTEM PROMPT", Schema: json.RawMessage(`{"type":"object"}`),
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "earlier"}, {Role: provider.RoleAssistant, Content: "{}"}, {Role: provider.RoleUser, Content: "branches merged into main"}},
		OnProgress: func(pr provider.Progress) {
			if pr.Kind == provider.ProgressThinking {
				thinking = true
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Text, "git branch --merged main") || resp.Usage.PromptTokens != 1200 || !thinking {
		t.Errorf("resp = %+v thinking=%v", resp, thinking)
	}
	b, _ := os.ReadFile(log)
	args := string(b)
	for _, want := range []string{"exec --json", "--sandbox read-only", "--ephemeral", "--ignore-rules", "--output-schema", "-o ", "-m gpt-6.2-sol", `model_reasoning_effort="low"`, "--skip-git-repo-check", "-C "} {
		if !strings.Contains(args, want) {
			t.Errorf("args missing %q:\n%s", want, args)
		}
	}
	prompt, _ := os.ReadFile(promptFile)
	for _, want := range []string{"Do not run commands", "SYSTEM PROMPT", "<conversation>", "Current request: branches merged into main"} {
		if !strings.Contains(string(prompt), want) {
			t.Errorf("prompt missing %q", want)
		}
	}
}

func TestGenerateOldCLIUsesJSONLMessage(t *testing.T) {
	p, log := newFake(t, "oldcli")
	resp, err := p.Generate(context.Background(), provider.Request{System: "s", Messages: []provider.Message{{Role: provider.RoleUser, Content: "x"}}})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Text, "git branch") || resp.Model != "codex default" {
		t.Errorf("resp = %+v", resp)
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "--ephemeral") || strings.Contains(string(b), "--output-schema") || strings.Contains(string(b), " -m ") {
		t.Errorf("unsupported flags passed: %s", b)
	}
}

func TestGenerateErrors(t *testing.T) {
	cases := map[string]error{
		"loggedout": provider.ErrAuth,
		"ratelimit": provider.ErrUnavailable,
		"badmodel":  provider.ErrModelNotFound,
	}
	for mode, want := range cases {
		p, _ := newFake(t, mode)
		_, err := p.Generate(context.Background(), provider.Request{Model: "gpt-nope", Messages: []provider.Message{{Role: provider.RoleUser, Content: "x"}}})
		if !errors.Is(err, want) || provider.Hint(err) == "" {
			t.Errorf("%s: err = %v (hint %q)", mode, err, provider.Hint(err))
		}
	}
}

func TestGenerateTimeoutKillsCodex(t *testing.T) {
	p, _ := newFake(t, "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := p.Generate(ctx, provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "x"}}})
	if !errors.Is(err, provider.ErrTimeout) {
		t.Errorf("err = %v", err)
	}
	if time.Since(start) > 8*time.Second {
		t.Errorf("took %s", time.Since(start))
	}
}

func TestRejectsSuspiciousModelName(t *testing.T) {
	p, _ := newFake(t, "ok")
	if _, err := p.Generate(context.Background(), provider.Request{Model: "x; rm -rf /"}); !errors.Is(err, provider.ErrModelNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestListModelsViaAppServer(t *testing.T) {
	p, _ := newFake(t, "ok")
	ms, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	if strings.Join(ids, ",") != "gpt-6.2-sol,gpt-5.5" || !ms[0].Default {
		t.Errorf("models = %+v", ms)
	}
	// Second call is served from the cache even if app-server breaks.
	t.Setenv("EZSH_FAKE_CODEX_MODE", "noappserver")
	ms2, _ := p.ListModels(context.Background())
	if len(ms2) != 2 {
		t.Errorf("cache not used: %+v", ms2)
	}
}

func TestListModelsFallback(t *testing.T) {
	p, _ := newFake(t, "noappserver")
	ms, err := p.ListModels(context.Background())
	if err != nil || len(ms) != 1 || ms[0].ID != "gpt-fallback" {
		t.Errorf("models=%+v err=%v", ms, err)
	}
}

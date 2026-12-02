package claude

import (
	"errors"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/provider"
)

func TestParseResultStructured(t *testing.T) {
	out := `{"type":"result","subtype":"success","is_error":false,"result":"{\"a\":1}","structured_output":{"a":1},"stop_reason":"end_turn","usage":{"input_tokens":2,"cache_creation_input_tokens":10,"cache_read_input_tokens":5,"output_tokens":7}}`
	r, err := parseResult(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(r.StructuredOutput) != `{"a":1}` || r.Usage.OutputTokens != 7 {
		t.Errorf("%+v", r)
	}
}

func TestParseResultLastLine(t *testing.T) {
	out := "some warning\n{\"type\":\"result\",\"is_error\":true,\"result\":\"Not logged in · Please run /login\"}\n"
	r, err := parseResult(out)
	if err != nil || !r.IsError {
		t.Fatalf("%+v %v", r, err)
	}
	if !errors.Is(classify(r.Result), provider.ErrAuth) {
		t.Error("expected auth error")
	}
}

func TestParseResultGarbage(t *testing.T) {
	if _, err := parseResult("boom"); err == nil {
		t.Error("expected error")
	}
}

func TestClassifyLimit(t *testing.T) {
	if !errors.Is(classify("Claude AI usage limit reached|1733000000"), provider.ErrUnavailable) {
		t.Error("expected limit -> unavailable")
	}
}

func TestBuildPrompt(t *testing.T) {
	req := provider.Request{System: "SYS", Messages: []provider.Message{
		{Role: provider.RoleUser, Content: "list files"},
		{Role: provider.RoleAssistant, Content: `{"command":"ls"}`},
		{Role: provider.RoleUser, Content: "only big ones"},
	}}
	p := BuildPrompt(req, false)
	if strings.Contains(p, "SYS") || !strings.Contains(p, "Assistant: {\"command\":\"ls\"}") || !strings.Contains(p, "Current request: only big ones") {
		t.Errorf("prompt:\n%s", p)
	}
	if p := BuildPrompt(req, true); !strings.Contains(p, "<instructions>\nSYS") {
		t.Errorf("system not embedded:\n%s", p)
	}
	single := BuildPrompt(provider.Request{Messages: []provider.Message{{Role: provider.RoleUser, Content: "hi"}}}, false)
	if single != "hi\n" {
		t.Errorf("single = %q", single)
	}
}

func TestChildEnvStripsAPIKeys(t *testing.T) {
	t.Setenv("ANTHROPIC_API_KEY", "sk-test")
	t.Setenv("ANTHROPIC_AUTH_TOKEN", "tok")
	for _, kv := range New(Config{SubscriptionOnly: true}).childEnv() {
		if strings.HasPrefix(kv, "ANTHROPIC_API_KEY=") || strings.HasPrefix(kv, "ANTHROPIC_AUTH_TOKEN=") {
			t.Errorf("leaked %s", kv)
		}
	}
	found := false
	for _, kv := range New(Config{}).childEnv() {
		if kv == "ANTHROPIC_API_KEY=sk-test" {
			found = true
		}
	}
	if !found {
		t.Error("key should pass through when SubscriptionOnly is off")
	}
}

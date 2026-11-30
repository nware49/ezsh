package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/safety"
	"github.com/nware49/ezsh/internal/schema"
)

// scripted is a fake provider returning canned replies in order.
type scripted struct {
	replies []string
	err     error
	calls   int
	reqs    []provider.Request
	delay   time.Duration
}

func (s *scripted) ID() string                                           { return "fake" }
func (s *scripted) Status(context.Context) provider.Status               { return provider.Status{Available: true} }
func (s *scripted) ListModels(context.Context) ([]provider.Model, error) { return nil, nil }
func (s *scripted) Generate(ctx context.Context, r provider.Request) (*provider.Response, error) {
	s.reqs = append(s.reqs, r)
	if s.delay > 0 {
		select {
		case <-time.After(s.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if s.err != nil {
		return nil, s.err
	}
	i := s.calls
	s.calls++
	if i >= len(s.replies) {
		i = len(s.replies) - 1
	}
	return &provider.Response{Text: s.replies[i], Model: r.Model}, nil
}

func reply(kind, cmd, shell, risk string) string {
	b, _ := json.Marshal(schema.Response{Kind: schema.Kind(kind), Command: cmd, Shell: shell, Explanation: "x", RiskLevel: risk,
		Breakdown: []schema.Part{}, Warnings: []string{}, Assumptions: []string{}, Alternatives: []schema.Alternative{}})
	return string(b)
}

func newEngine(p provider.Provider, sh env.Shell, osFam, version string) *Engine {
	e := &env.Environment{OS: env.OSInfo{Family: osFam}, Shell: env.ShellInfo{Name: sh, Family: sh.Family(), Version: version},
		Userland: map[string]string{"windows": "windows", "linux": "gnu", "darwin": "bsd"}[osFam], CWD: "/w", Home: "/home/u"}
	v := safety.NewValidator(e, false)
	v.LookPath = func(string) bool { return true }
	return &Engine{Provider: p, Model: "m", Env: e, Validator: v, Temperature: 0.1, MaxTokens: 512, MaxRepairs: 1}
}

func TestGenerateHappyPath(t *testing.T) {
	p := &scripted{replies: []string{reply("command", "Get-ChildItem -Recurse -Filter *.py", "pwsh", "low")}}
	eng := newEngine(p, env.Pwsh, "windows", "7.4")
	res, err := eng.Generate(context.Background(), conversation.New(5), "find python files", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Attempts != 1 || res.Response.Command != "Get-ChildItem -Recurse -Filter *.py" || res.Report.Assessment.Risk != safety.Low {
		t.Errorf("res = %+v", res)
	}
	if len(p.reqs[0].Schema) == 0 || !strings.Contains(p.reqs[0].System, "PowerShell") {
		t.Error("schema/system prompt not sent")
	}
}

func TestModelClaimingLowCannotLowerRisk(t *testing.T) {
	p := &scripted{replies: []string{reply("command", "rm -rf ~", "bash", "low")}}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	res, err := eng.Generate(context.Background(), nil, "clean up", nil)
	if err != nil {
		t.Fatal(err)
	}
	a := res.Report.Assessment
	if a.Risk != safety.Critical || a.ModelRisk != safety.Low || !a.ModelKnown {
		t.Errorf("assessment = %+v", a)
	}
}

func TestRepairsWrongShell(t *testing.T) {
	p := &scripted{replies: []string{
		reply("command", "find . -name '*.py'", "bash", "low"),
		reply("command", "Get-ChildItem -Recurse -Filter *.py", "powershell", "low"),
	}}
	eng := newEngine(p, env.PowerShell, "windows", "5.1")
	res, err := eng.Generate(context.Background(), nil, "find python files", nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Attempts != 2 || !strings.HasPrefix(res.Response.Command, "Get-ChildItem") {
		t.Errorf("res = %+v", res)
	}
	last := p.reqs[1].Messages
	if !strings.Contains(last[len(last)-1].Content, "will not work correctly in Windows PowerShell") {
		t.Errorf("repair message = %q", last[len(last)-1].Content)
	}
}

func TestRepairsPS51ChainOperator(t *testing.T) {
	p := &scripted{replies: []string{
		reply("command", "mkdir test; cd test && git init", "powershell", "medium"),
		reply("command", "New-Item -ItemType Directory test; Set-Location test; git init", "powershell", "medium"),
	}}
	eng := newEngine(p, env.PowerShell, "windows", "5.1")
	res, err := eng.Generate(context.Background(), nil, "make a git repo in a new test dir", nil)
	if err != nil || res.Attempts != 2 || strings.Contains(res.Response.Command, "&&") {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestRepairsMalformedJSON(t *testing.T) {
	p := &scripted{replies: []string{"Sure! Use ls -la", reply("command", "ls -la", "bash", "low")}}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	res, err := eng.Generate(context.Background(), nil, "list files", nil)
	if err != nil || res.Attempts != 2 || res.Response.Command != "ls -la" {
		t.Errorf("res=%+v err=%v", res, err)
	}
}

func TestUnusableAfterRepairs(t *testing.T) {
	p := &scripted{replies: []string{"nope", "still nope"}}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	_, err := eng.Generate(context.Background(), nil, "list files", nil)
	if !errors.Is(err, ErrUnusable) || provider.Hint(err) == "" {
		t.Errorf("err = %v", err)
	}
	if p.calls != 2 {
		t.Errorf("calls = %d", p.calls)
	}
}

func TestIssuesKeptWhenRepairBudgetExhausted(t *testing.T) {
	p := &scripted{replies: []string{reply("command", "ls -la", "pwsh", "low")}}
	eng := newEngine(p, env.Pwsh, "windows", "7.4")
	eng.MaxRepairs = 0
	res, err := eng.Generate(context.Background(), nil, "list files", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Report.Errors()) == 0 {
		t.Error("expected alias-flags error to be reported to the UI")
	}
}

func TestClarificationAndRefusalPassThrough(t *testing.T) {
	for _, kind := range []string{"clarification", "refusal"} {
		b, _ := json.Marshal(map[string]any{"kind": kind, "command": "", "question": "Which directory?", "explanation": "nope"})
		p := &scripted{replies: []string{string(b)}}
		eng := newEngine(p, env.Bash, "linux", "5.2")
		res, err := eng.Generate(context.Background(), nil, "delete the files", nil)
		if err != nil || string(res.Response.Kind) != kind || res.Attempts != 1 {
			t.Errorf("%s: res=%+v err=%v", kind, res, err)
		}
	}
}

func TestProviderErrorsPropagate(t *testing.T) {
	p := &scripted{err: &provider.Error{Kind: provider.ErrUnavailable, Message: "down", Hint: "start it"}}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	_, err := eng.Generate(context.Background(), nil, "x", nil)
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

func TestOverallTimeout(t *testing.T) {
	p := &scripted{replies: []string{reply("command", "ls", "bash", "low")}, delay: time.Second}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	eng.Timeout = 50 * time.Millisecond
	_, err := eng.Generate(context.Background(), nil, "x", nil)
	if !errors.Is(err, provider.ErrTimeout) {
		t.Errorf("err = %v", err)
	}
}

func TestConversationContextIsSent(t *testing.T) {
	p := &scripted{replies: []string{reply("command", "find . -name '*.py' -mtime -7", "bash", "low")}}
	eng := newEngine(p, env.Bash, "linux", "5.2")
	conv := conversation.New(5)
	conv.Add(conversation.Turn{Request: "find python files", Response: schema.Compact{Kind: schema.KindCommand, Command: "find . -name '*.py'"}})
	if _, err := eng.Generate(context.Background(), conv, "only last week", nil); err != nil {
		t.Fatal(err)
	}
	msgs := p.reqs[0].Messages
	if len(msgs) != 3 || !strings.Contains(msgs[1].Content, "find . -name") {
		t.Errorf("messages = %+v", msgs)
	}
}

func TestShellMismatchFamilies(t *testing.T) {
	eng := newEngine(&scripted{}, env.Zsh, "darwin", "5.9")
	if eng.shellMismatch("bash") != "" || eng.shellMismatch("sh") != "" || eng.shellMismatch("") != "" {
		t.Error("POSIX shells should be compatible")
	}
	if eng.shellMismatch("powershell") == "" || eng.shellMismatch("cmd.exe") == "" {
		t.Error("expected mismatch")
	}
}

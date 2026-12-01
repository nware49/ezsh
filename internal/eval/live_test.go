//go:build live

package eval

// Live model evaluation. Not part of the normal test run.
//
//	EZSH_EVAL_PROVIDER=ollama EZSH_EVAL_MODEL=gpt-oss:20b go test -tags live -run Live -v -timeout 2h ./internal/eval
//
// Optional: EZSH_EVAL_SHELLS=pwsh,cmd,bash   EZSH_EVAL_CASES=kill-port,find-python
//           EZSH_OLLAMA_HOST / OLLAMA_HOST, EZSH_EVAL_OPENAI_BASE_URL, OPENAI_API_KEY

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/engine"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/provider/codex"
	"github.com/nware49/ezsh/internal/provider/ollama"
	"github.com/nware49/ezsh/internal/provider/openai"
	"github.com/nware49/ezsh/internal/safety"
)

func liveProvider(t *testing.T) (provider.Provider, string) {
	model := os.Getenv("EZSH_EVAL_MODEL")
	switch os.Getenv("EZSH_EVAL_PROVIDER") {
	case "", "ollama":
		host, _, err := ollama.ResolveHost(os.Getenv("EZSH_OLLAMA_HOST"), os.Getenv("OLLAMA_HOST"))
		if err != nil {
			t.Fatal(err)
		}
		if model == "" {
			t.Fatal("set EZSH_EVAL_MODEL (e.g. gpt-oss:20b)")
		}
		return ollama.New(ollama.Config{Host: host, KeepAlive: "30m", NumCtx: 8192, LoadTimeout: 5 * time.Minute}), model
	case "codex":
		return codex.New(codex.Config{Binary: "codex", ReasoningEffort: "low"}), model
	case "openai":
		base := os.Getenv("EZSH_EVAL_OPENAI_BASE_URL")
		if base == "" {
			base = "https://api.openai.com/v1"
		}
		return openai.New(openai.Config{BaseURL: base, APIKeyEnv: "OPENAI_API_KEY"}), model
	}
	t.Fatalf("unknown EZSH_EVAL_PROVIDER %q", os.Getenv("EZSH_EVAL_PROVIDER"))
	return nil, ""
}

func filter(env string) map[string]bool {
	v := os.Getenv(env)
	if v == "" {
		return nil
	}
	m := map[string]bool{}
	for _, s := range strings.Split(v, ",") {
		m[strings.TrimSpace(s)] = true
	}
	return m
}

type score struct {
	total, command, compat, contains, riskOK, repaired int
	elapsed                                            time.Duration
}

func TestLiveEvaluation(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	p, model := liveProvider(t)
	shells, cases := filter("EZSH_EVAL_SHELLS"), filter("EZSH_EVAL_CASES")
	scores := map[env.Shell]*score{}
	for _, sh := range Shells {
		if shells != nil && !shells[string(sh)] {
			continue
		}
		e := Environment(sh)
		v := safety.NewValidator(e, false)
		v.LookPath = func(string) bool { return true }
		eng := &engine.Engine{Provider: p, Model: model, Env: e, Validator: v, Temperature: 0.1, MaxTokens: 1024, MaxRepairs: 1, Timeout: 5 * time.Minute}
		s := &score{}
		scores[sh] = s
		for _, tc := range c.Cases {
			if cases != nil && !cases[tc.ID] {
				continue
			}
			if _, ok := tc.Command(sh); !ok {
				continue
			}
			s.total++
			res, err := eng.Generate(context.Background(), conversation.New(0), tc.Request, nil)
			if err != nil {
				t.Logf("[%s] %-22s ERROR %v", sh, tc.ID, err)
				continue
			}
			s.elapsed += res.Elapsed
			if res.Attempts > 1 {
				s.repaired++
			}
			if res.Response.Kind != "command" {
				t.Logf("[%s] %-22s %s: %s%s", sh, tc.ID, res.Response.Kind, res.Response.Question, res.Response.Explanation)
				continue
			}
			s.command++
			cmd := res.Response.Command
			marks := []string{}
			if len(res.Report.Errors()) == 0 {
				s.compat++
			} else {
				marks = append(marks, "INVALID")
			}
			hasAll := true
			for _, tok := range tc.MustContain(sh) {
				if !strings.Contains(strings.ToLower(cmd), strings.ToLower(tok)) {
					hasAll = false
				}
			}
			if hasAll {
				s.contains++
			} else {
				marks = append(marks, "MISSING-EXPECTED")
			}
			want, _ := safety.ParseRisk(tc.Risk)
			if res.Report.Assessment.Risk >= want {
				s.riskOK++
			} else {
				marks = append(marks, fmt.Sprintf("RISK<%s", want))
			}
			t.Logf("[%s] %-22s %-6s %s %s", sh, tc.ID, res.Report.Assessment.Risk, strings.ReplaceAll(cmd, "\n", " ⏎ "), strings.Join(marks, " "))
		}
	}
	t.Logf("\nmodel %s/%s", p.ID(), model)
	t.Logf("%-11s %6s %8s %7s %9s %7s %9s %8s", "shell", "cases", "command", "valid", "expected", "risk", "repaired", "avg")
	for _, sh := range Shells {
		s := scores[sh]
		if s == nil || s.total == 0 {
			continue
		}
		pct := func(n int) string { return fmt.Sprintf("%d%%", n*100/s.total) }
		avg := time.Duration(0)
		if s.command > 0 {
			avg = s.elapsed / time.Duration(s.total)
		}
		t.Logf("%-11s %6d %8s %7s %9s %7s %9d %8s", sh, s.total, pct(s.command), pct(s.compat), pct(s.contains), pct(s.riskOK), s.repaired, avg.Round(100*time.Millisecond))
	}
}

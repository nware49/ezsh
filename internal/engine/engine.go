// Package engine turns a request into a validated, risk-classified command:
// build prompt → provider → parse → validate → (repair) → classify.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/prompt"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/safety"
	"github.com/nware49/ezsh/internal/schema"
)

// Engine generates commands.
type Engine struct {
	Provider    provider.Provider
	Model       string
	Env         *env.Environment
	Validator   *safety.Validator
	Temperature float64
	MaxTokens   int
	MaxRepairs  int
	Timeout     time.Duration
	Log         *slog.Logger
}

// Result is a generated (and validated) response.
type Result struct {
	Response *schema.Response
	// Report is set for kind == command.
	Report safety.Report
	// Attempts is the number of model calls made (1 + repairs).
	Attempts  int
	Model     string
	Truncated bool
	Elapsed   time.Duration
}

// ErrUnusable means the model never produced a usable reply.
var ErrUnusable = errors.New("the model did not return a usable answer")

// Generate produces a command for request in the context of conv.
func (e *Engine) Generate(ctx context.Context, conv *conversation.Conversation, request string, onProgress func(provider.Progress)) (*Result, error) {
	start := time.Now()
	if e.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, e.Timeout)
		defer cancel()
	}
	system := prompt.System(e.Env)
	msgs := prompt.Messages(conv, request)
	temp := e.Temperature
	res := &Result{Model: e.Model}
	var lastErr error

	for attempt := 0; attempt <= e.MaxRepairs; attempt++ {
		res.Attempts = attempt + 1
		if attempt > 0 && onProgress != nil {
			onProgress(provider.Progress{Kind: provider.ProgressStatus, Text: "correcting the command"})
		}
		req := provider.Request{
			Model: e.Model, System: system, Messages: msgs, Schema: schema.JSONSchema(),
			Temperature: &temp, MaxTokens: e.MaxTokens, OnProgress: onProgress,
		}
		e.debug("request", "attempt", attempt+1, "messages", len(msgs))
		resp, err := e.Provider.Generate(ctx, req)
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
				return nil, provider.Errorf(provider.ErrTimeout, "Increase generation.timeout or use a faster model.", "generation took longer than %s", e.Timeout)
			}
			return nil, err
		}
		if resp.Model != "" {
			res.Model = resp.Model
		}
		res.Truncated = resp.Truncated
		e.debug("response", "text", resp.Text)

		parsed, perr := schema.Parse(resp.Text)
		if perr == nil && parsed.Kind == schema.KindCommand && parsed.Command == "" {
			perr = errors.New(`"kind" is "command" but "command" is empty`)
		}
		if perr != nil {
			lastErr = perr
			if resp.Truncated {
				lastErr = fmt.Errorf("%w (the reply was cut off at the token limit)", perr)
			}
			msgs = append(msgs,
				provider.Message{Role: provider.RoleAssistant, Content: truncate(resp.Text, 4000)},
				provider.Message{Role: provider.RoleUser, Content: prompt.RepairParse(perr)})
			continue
		}
		res.Response = parsed
		if parsed.Kind != schema.KindCommand {
			res.Elapsed = time.Since(start)
			return res, nil
		}
		if onProgress != nil {
			onProgress(provider.Progress{Kind: provider.ProgressStatus, Text: "checking the command"})
		}
		rep := e.Validate(ctx, parsed.Command, parsed.RiskLevel)
		if mismatch := e.shellMismatch(parsed.Shell); mismatch != "" {
			rep.Issues = append([]safety.Issue{{Severity: safety.Error, Code: "shell-mismatch", Message: mismatch}}, rep.Issues...)
		}
		res.Report = rep
		errs := rep.Errors()
		if len(errs) == 0 || attempt == e.MaxRepairs {
			res.Elapsed = time.Since(start)
			return res, nil
		}
		problems := make([]string, 0, len(errs))
		for _, i := range errs {
			problems = append(problems, i.Message)
		}
		e.debug("repair", "problems", problems)
		msgs = append(msgs,
			provider.Message{Role: provider.RoleAssistant, Content: truncate(resp.Text, 4000)},
			provider.Message{Role: provider.RoleUser, Content: prompt.RepairIssues(e.Env.Shell.Name, problems)})
	}
	return nil, &provider.Error{Kind: ErrUnusable,
		Message: fmt.Sprintf("%v: %v", ErrUnusable, lastErr),
		Hint:    "Try rephrasing the request, or a different/larger model (`/model`). Models without structured-output support make this more likely."}
}

// Validate checks a command (also used after the user edits one). modelRisk
// is the model's self-reported level ("" when unknown).
func (e *Engine) Validate(ctx context.Context, command, modelRisk string) safety.Report {
	rep := e.Validator.Validate(ctx, command)
	if modelRisk != "" {
		rep.Assessment = rep.Assessment.WithModel(modelRisk)
	}
	return rep
}

// shellMismatch reports when the model says it targeted another shell.
func (e *Engine) shellMismatch(claimed string) string {
	claimed = strings.ToLower(strings.TrimSpace(claimed))
	if claimed == "" {
		return ""
	}
	target := e.Env.Shell.Name
	got, _ := env.ParseShell(claimed)
	if got == env.Unknown {
		switch {
		case strings.Contains(claimed, "powershell") || strings.Contains(claimed, "pwsh"):
			got = env.Pwsh
		case strings.Contains(claimed, "cmd") || strings.Contains(claimed, "batch") || strings.Contains(claimed, "command prompt"):
			got = env.Cmd
		case strings.Contains(claimed, "bash"):
			got = env.Bash
		default:
			return ""
		}
	}
	if got.Family() == target.Family() {
		return ""
	}
	// bash/zsh/sh are all POSIX; fish is separate.
	return fmt.Sprintf("the model wrote a %s command, but the target shell is %s", got.DisplayName(), target.DisplayName())
}

func (e *Engine) debug(msg string, args ...any) {
	if e.Log != nil {
		e.Log.Debug(msg, args...)
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

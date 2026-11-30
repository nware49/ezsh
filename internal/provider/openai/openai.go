// Package openai implements a provider for any OpenAI-compatible
// /v1/chat/completions endpoint (OpenAI, OpenRouter, LM Studio, vLLM,
// llama.cpp server, Groq, ...). The API key is read from an environment
// variable named in the config; it is never stored in the config file.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/nware49/ezsh/internal/provider"
)

// Config configures the provider.
type Config struct {
	BaseURL    string
	APIKeyEnv  string
	HTTPClient *http.Client
}

// Provider talks to an OpenAI-compatible API.
type Provider struct {
	cfg    Config
	client *http.Client
}

// New constructs the provider.
func New(cfg Config) *Provider {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.BaseURL == "" {
		cfg.BaseURL = "https://api.openai.com/v1"
	}
	c := cfg.HTTPClient
	if c == nil {
		c = &http.Client{Transport: &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
			TLSHandshakeTimeout: 10 * time.Second,
		}}
	}
	return &Provider{cfg: cfg, client: c}
}

// ID implements provider.Provider.
func (p *Provider) ID() string { return "openai" }

func (p *Provider) isOpenAI() bool {
	u, err := url.Parse(p.cfg.BaseURL)
	return err == nil && strings.HasSuffix(u.Hostname(), "openai.com")
}

func (p *Provider) isLocal() bool {
	u, err := url.Parse(p.cfg.BaseURL)
	if err != nil {
		return false
	}
	h := u.Hostname()
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate())
}

func (p *Provider) key() string {
	if p.cfg.APIKeyEnv == "" {
		return ""
	}
	return strings.TrimSpace(os.Getenv(p.cfg.APIKeyEnv))
}

func (p *Provider) missingKey() error {
	if p.key() != "" || p.isLocal() {
		return nil
	}
	name := p.cfg.APIKeyEnv
	if name == "" {
		name = "OPENAI_API_KEY"
	}
	return &provider.Error{Kind: provider.ErrAuth, Message: fmt.Sprintf("no API key: $%s is not set", name),
		Hint: fmt.Sprintf("Set %s in your environment (ezsh never stores keys in its config), or point openai.api_key_env at the variable that holds your key.", name)}
}

// Status implements provider.Provider.
func (p *Provider) Status(ctx context.Context) provider.Status {
	if err := p.missingKey(); err != nil {
		return provider.Status{Available: true, Err: err}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var out struct{}
	if err := p.do(ctx, http.MethodGet, "/models", nil, &out); err != nil {
		return provider.Status{Err: err}
	}
	return provider.Status{Available: true, Authenticated: true, Detail: p.cfg.BaseURL}
}

// ListModels implements provider.Provider.
func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	if err := p.missingKey(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := p.do(ctx, http.MethodGet, "/models", nil, &out); err != nil {
		return nil, err
	}
	var models []provider.Model
	for _, m := range out.Data {
		id := strings.ToLower(m.ID)
		if p.isOpenAI() && (strings.Contains(id, "embedding") || strings.Contains(id, "whisper") || strings.Contains(id, "tts") ||
			strings.Contains(id, "dall-e") || strings.Contains(id, "moderation") || strings.Contains(id, "image") || strings.Contains(id, "audio") || strings.Contains(id, "realtime")) {
			continue
		}
		models = append(models, provider.Model{ID: m.ID, Name: m.ID, Provider: "openai", Capabilities: provider.Capabilities{StructuredOutput: true}})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

type chatRequest struct {
	Model               string         `json:"model"`
	Messages            []chatMsg      `json:"messages"`
	Temperature         *float64       `json:"temperature,omitempty"`
	MaxTokens           int            `json:"max_tokens,omitempty"`
	MaxCompletionTokens int            `json:"max_completion_tokens,omitempty"`
	ResponseFormat      map[string]any `json:"response_format,omitempty"`
}

type chatMsg struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type chatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
			Refusal *string `json:"refusal"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

// Generate implements provider.Provider.
func (p *Provider) Generate(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if req.Model == "" {
		return nil, &provider.Error{Kind: provider.ErrNoModel, Message: "no model selected for the OpenAI-compatible provider",
			Hint: "Set openai.model in the config or pick one with `/model`."}
	}
	if err := p.missingKey(); err != nil {
		return nil, err
	}
	cr := chatRequest{Model: req.Model, Temperature: req.Temperature}
	if req.System != "" {
		cr.Messages = append(cr.Messages, chatMsg{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		cr.Messages = append(cr.Messages, chatMsg{Role: string(m.Role), Content: m.Content})
	}
	if p.isOpenAI() {
		cr.MaxCompletionTokens = req.MaxTokens
	} else {
		cr.MaxTokens = req.MaxTokens
	}
	if len(req.Schema) > 0 {
		var schema any
		_ = json.Unmarshal(req.Schema, &schema)
		cr.ResponseFormat = map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "ezsh_command", "strict": true, "schema": schema}}
	}
	req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "waiting for " + req.Model})

	var out chatResponse
	var err error
	for attempt := 0; attempt < 4; attempt++ {
		err = p.do(ctx, http.MethodPost, "/chat/completions", cr, &out)
		var pe *provider.Error
		if err == nil || !errors.As(err, &pe) || pe.Kind != provider.ErrBadResponse || !strings.Contains(pe.Message, "400") {
			break
		}
		// Adapt to servers that reject optional parameters.
		lo := strings.ToLower(pe.Message)
		switch {
		case strings.Contains(lo, "temperature") && cr.Temperature != nil:
			cr.Temperature = nil
		case strings.Contains(lo, "max_tokens") && cr.MaxTokens > 0:
			cr.MaxCompletionTokens, cr.MaxTokens = cr.MaxTokens, 0
		case strings.Contains(lo, "max_completion_tokens") && cr.MaxCompletionTokens > 0:
			cr.MaxTokens, cr.MaxCompletionTokens = cr.MaxCompletionTokens, 0
		case (strings.Contains(lo, "response_format") || strings.Contains(lo, "json_schema")) && cr.ResponseFormat != nil:
			if cr.ResponseFormat["type"] == "json_schema" {
				cr.ResponseFormat = map[string]any{"type": "json_object"}
			} else {
				cr.ResponseFormat = nil
			}
		default:
			attempt = 4
		}
	}
	if err != nil {
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return nil, provider.Errorf(provider.ErrTimeout, "", "the API did not answer in time")
			}
			return nil, ctx.Err()
		}
		return nil, err
	}
	if len(out.Choices) == 0 {
		return nil, provider.Errorf(provider.ErrBadResponse, "", "the API returned no choices")
	}
	ch := out.Choices[0]
	text := ""
	if ch.Message.Content != nil {
		text = *ch.Message.Content
	}
	if text == "" && ch.Message.Refusal != nil {
		b, _ := json.Marshal(map[string]any{"kind": "refusal", "command": "", "explanation": *ch.Message.Refusal})
		text = string(b)
	}
	model := out.Model
	if model == "" {
		model = req.Model
	}
	return &provider.Response{Text: text, Model: model, Truncated: ch.FinishReason == "length",
		Usage: provider.Usage{PromptTokens: out.Usage.PromptTokens, CompletionTokens: out.Usage.CompletionTokens}}, nil
}

func (p *Provider) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	hreq, err := http.NewRequestWithContext(ctx, method, p.cfg.BaseURL+path, body)
	if err != nil {
		return err
	}
	hreq.Header.Set("Content-Type", "application/json")
	if k := p.key(); k != "" {
		hreq.Header.Set("Authorization", "Bearer "+k)
	}
	resp, err := p.client.Do(hreq)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &provider.Error{Kind: provider.ErrUnavailable, Message: fmt.Sprintf("cannot reach %s: %v", p.cfg.BaseURL, err),
			Hint: "Check openai.base_url and your network/proxy settings."}
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode/100 != 2 {
		msg := strings.TrimSpace(string(b))
		var e struct {
			Error struct {
				Message string `json:"message"`
				Code    any    `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &e) == nil && e.Error.Message != "" {
			msg = e.Error.Message
		}
		switch resp.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return &provider.Error{Kind: provider.ErrAuth, Message: "the API rejected the credentials: " + msg,
				Hint: fmt.Sprintf("Check the key in $%s.", p.cfg.APIKeyEnv)}
		case http.StatusNotFound:
			return &provider.Error{Kind: provider.ErrModelNotFound, Message: msg, Hint: "Check the model name with `ezsh models --provider openai`."}
		case http.StatusTooManyRequests:
			return &provider.Error{Kind: provider.ErrUnavailable, Message: "rate limited: " + msg, Hint: "Wait and try again, or check your plan's quota."}
		}
		return &provider.Error{Kind: provider.ErrBadResponse, Message: fmt.Sprintf("API error %d: %s", resp.StatusCode, msg)}
	}
	if err := json.Unmarshal(b, out); err != nil {
		return provider.Errorf(provider.ErrBadResponse, "", "unexpected API response: %v", err)
	}
	return nil
}

// Package ollama implements the local Ollama provider using Ollama's HTTP API
// (/api/version, /api/tags, /api/show, /api/chat).
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nware49/ezsh/internal/provider"
)

// DefaultHost is used when neither config nor OLLAMA_HOST set one.
const DefaultHost = "http://localhost:11434"

// RecommendedModel is the local model suggested when none is installed:
// Gemma 4 E4B, pulled from Hugging Face (ggml-org/gemma-4-E4B-it-GGUF).
const RecommendedModel = "hf.co/ggml-org/gemma-4-E4B-it-GGUF"

// Config configures the provider.
type Config struct {
	// Host is the base URL (already resolved; see ResolveHost).
	Host string
	// FallbackHosts are tried when Host refuses connections (e.g. the Windows
	// host when running inside WSL2).
	FallbackHosts []string
	KeepAlive     string
	// Think: "", "low", "medium", "high", "max", "true", "false".
	Think  string
	NumCtx int
	// LoadTimeout bounds the wait for the first streamed chunk.
	LoadTimeout time.Duration
	// IdleTimeout bounds the gap between streamed chunks after the first.
	IdleTimeout time.Duration
	// HTTPClient overrides the client (tests).
	HTTPClient *http.Client
}

// Provider talks to an Ollama server.
type Provider struct {
	cfg    Config
	client *http.Client

	mu      sync.Mutex
	base    string
	showMem map[string]*showInfo
}

// New constructs the provider.
func New(cfg Config) *Provider {
	if cfg.Host == "" {
		cfg.Host = DefaultHost
	}
	if cfg.LoadTimeout <= 0 {
		cfg.LoadTimeout = 3 * time.Minute
	}
	if cfg.IdleTimeout <= 0 {
		cfg.IdleTimeout = 90 * time.Second
	}
	c := cfg.HTTPClient
	if c == nil {
		dialer := &net.Dialer{Timeout: 3 * time.Second, KeepAlive: 30 * time.Second}
		c = &http.Client{Transport: &http.Transport{
			Proxy:               proxyUnlessLocal,
			DialContext:         dialer.DialContext,
			TLSHandshakeTimeout: 5 * time.Second,
			MaxIdleConns:        4,
			IdleConnTimeout:     90 * time.Second,
		}}
	}
	return &Provider{cfg: cfg, client: c, showMem: map[string]*showInfo{}}
}

// proxyUnlessLocal honours HTTP(S)_PROXY except for loopback and private
// addresses, which corporate proxies cannot reach anyway.
func proxyUnlessLocal(r *http.Request) (*url.URL, error) {
	host := r.URL.Hostname()
	if host == "localhost" {
		return nil, nil
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return nil, nil
	}
	return http.ProxyFromEnvironment(r)
}

// ID implements provider.Provider.
func (p *Provider) ID() string { return "ollama" }

// ResolveHost applies precedence: explicit config, then $OLLAMA_HOST, then the
// default. It reports whether the host was set explicitly.
func ResolveHost(configured, envHost string) (string, bool, error) {
	if strings.TrimSpace(configured) != "" {
		h, err := NormalizeHost(configured)
		return h, true, err
	}
	if strings.TrimSpace(envHost) != "" {
		h, err := NormalizeHost(envHost)
		return h, true, err
	}
	return DefaultHost, false, nil
}

// NormalizeHost turns Ollama-style host values ("0.0.0.0", ":11434",
// "example:8080", "https://x/ollama") into a usable base URL.
func NormalizeHost(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return DefaultHost, nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid Ollama host %q: %w", raw, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("invalid Ollama host %q: scheme must be http or https", raw)
	}
	host, port := u.Hostname(), u.Port()
	switch host {
	case "", "0.0.0.0":
		host = "127.0.0.1"
	case "::":
		host = "::1"
	}
	if port == "" && u.Scheme == "http" {
		port = "11434"
	}
	hp := host
	if strings.Contains(host, ":") {
		hp = "[" + host + "]"
	}
	if port != "" {
		hp += ":" + port
	}
	u.Host = hp
	u.RawQuery, u.Fragment = "", ""
	return strings.TrimRight(u.String(), "/"), nil
}

// --- API types (subset of github.com/ollama/ollama/api) -------------------------

type versionResp struct {
	Version string `json:"version"`
}

type tagsResp struct {
	Models []struct {
		Name       string `json:"name"`
		Model      string `json:"model"`
		Size       int64  `json:"size"`
		RemoteHost string `json:"remote_host"`
		Details    struct {
			Family        string `json:"family"`
			ParameterSize string `json:"parameter_size"`
			Quantization  string `json:"quantization_level"`
		} `json:"details"`
	} `json:"models"`
}

type showResp struct {
	Capabilities []string       `json:"capabilities"`
	ModelInfo    map[string]any `json:"model_info"`
	RemoteHost   string         `json:"remote_host"`
	Details      struct {
		Family string `json:"family"`
	} `json:"details"`
	Thinking *struct {
		Values  []any `json:"values"`
		Default any   `json:"default"`
	} `json:"thinking"`
}

type showInfo struct {
	caps        map[string]bool
	ctxLen      int
	remote      bool
	family      string
	thinkValues []any
}

type chatMessage struct {
	Role     string `json:"role"`
	Content  string `json:"content"`
	Thinking string `json:"thinking,omitempty"`
}

type chatRequest struct {
	Model     string          `json:"model"`
	Messages  []chatMessage   `json:"messages"`
	Stream    bool            `json:"stream"`
	Format    json.RawMessage `json:"format,omitempty"`
	Think     any             `json:"think,omitempty"`
	KeepAlive string          `json:"keep_alive,omitempty"`
	Options   map[string]any  `json:"options,omitempty"`
}

type chatChunk struct {
	Model           string      `json:"model"`
	Message         chatMessage `json:"message"`
	Done            bool        `json:"done"`
	DoneReason      string      `json:"done_reason"`
	PromptEvalCount int         `json:"prompt_eval_count"`
	EvalCount       int         `json:"eval_count"`
	Error           string      `json:"error"`
}

type apiError struct {
	Error string `json:"error"`
}

// --- base URL selection ----------------------------------------------------------

func (p *Provider) baseURL(ctx context.Context) (string, error) {
	p.mu.Lock()
	if p.base != "" {
		b := p.base
		p.mu.Unlock()
		return b, nil
	}
	p.mu.Unlock()

	candidates := append([]string{p.cfg.Host}, p.cfg.FallbackHosts...)
	var firstErr error
	for _, c := range candidates {
		if _, err := p.version(ctx, c); err == nil {
			p.mu.Lock()
			p.base = c
			p.mu.Unlock()
			return c, nil
		} else if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return p.cfg.Host, firstErr
}

// Host returns the base URL in use (after fallback selection).
func (p *Provider) Host() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.base != "" {
		return p.base
	}
	return p.cfg.Host
}

func (p *Provider) version(ctx context.Context, base string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var v versionResp
	if err := p.getJSON(ctx, base+"/api/version", &v); err != nil {
		return "", err
	}
	return v.Version, nil
}

func (p *Provider) unavailable(err error) error {
	hint := "Start Ollama (run `ollama serve` or open the Ollama app), or set ollama.host / OLLAMA_HOST."
	if len(p.cfg.FallbackHosts) > 0 {
		hint += " In WSL2, Ollama running on Windows is reachable only with mirrored networking or OLLAMA_HOST=0.0.0.0 set on the Windows side."
	}
	return &provider.Error{Kind: provider.ErrUnavailable,
		Message: fmt.Sprintf("cannot reach Ollama at %s: %v", p.cfg.Host, rootCause(err)), Hint: hint}
}

// Status implements provider.Provider.
func (p *Provider) Status(ctx context.Context) provider.Status {
	base, err := p.baseURL(ctx)
	if err != nil {
		return provider.Status{Err: p.unavailable(err)}
	}
	v, _ := p.version(ctx, base)
	return provider.Status{Available: true, Authenticated: true, Version: v,
		Detail: fmt.Sprintf("Ollama %s at %s", v, base)}
}

// ListModels implements provider.Provider.
func (p *Provider) ListModels(ctx context.Context) ([]provider.Model, error) {
	base, err := p.baseURL(ctx)
	if err != nil {
		return nil, p.unavailable(err)
	}
	var tags tagsResp
	lctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := p.getJSON(lctx, base+"/api/tags", &tags); err != nil {
		return nil, p.classify(err, "")
	}
	models := make([]provider.Model, len(tags.Models))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, t := range tags.Models {
		models[i] = provider.Model{ID: t.Name, Name: t.Name, Provider: "ollama", SizeBytes: t.Size,
			Remote: t.RemoteHost != "", Capabilities: provider.Capabilities{Streaming: true, StructuredOutput: t.RemoteHost == ""}}
		if t.Details.ParameterSize != "" {
			models[i].Description = strings.TrimSpace(t.Details.ParameterSize + " " + t.Details.Quantization)
		}
		wg.Add(1)
		go func(i int, name string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			sctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if info, err := p.show(sctx, name); err == nil {
				models[i].ContextLength = info.ctxLen
				models[i].Capabilities.Thinking = info.caps["thinking"]
				models[i].Remote = models[i].Remote || info.remote
				models[i].Capabilities.StructuredOutput = !models[i].Remote
				if len(info.caps) > 0 && !info.caps["completion"] {
					models[i].ID = "" // embedding-only: not usable for chat
				}
			}
		}(i, t.Name)
	}
	wg.Wait()
	out := models[:0]
	for _, m := range models {
		if m.ID != "" {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out, nil
}

func (p *Provider) show(ctx context.Context, model string) (*showInfo, error) {
	p.mu.Lock()
	if s, ok := p.showMem[model]; ok {
		p.mu.Unlock()
		return s, nil
	}
	p.mu.Unlock()
	base, err := p.baseURL(ctx)
	if err != nil {
		return nil, p.unavailable(err)
	}
	var sr showResp
	if err := p.postJSON(ctx, base+"/api/show", map[string]any{"model": model}, &sr); err != nil {
		return nil, err
	}
	info := &showInfo{caps: map[string]bool{}, remote: sr.RemoteHost != "", family: sr.Details.Family}
	for _, c := range sr.Capabilities {
		info.caps[c] = true
	}
	for k, v := range sr.ModelInfo {
		if strings.HasSuffix(k, ".context_length") {
			if f, ok := v.(float64); ok {
				info.ctxLen = int(f)
			}
		}
	}
	if sr.Thinking != nil {
		info.thinkValues = sr.Thinking.Values
	}
	p.mu.Lock()
	p.showMem[model] = info
	p.mu.Unlock()
	return info, nil
}

// thinkValue chooses the `think` parameter for a model, or nil to omit it.
func (p *Provider) thinkValue(info *showInfo) any {
	if info == nil || !info.caps["thinking"] {
		return nil
	}
	want := strings.ToLower(strings.TrimSpace(p.cfg.Think))
	var levels []string
	acceptsFalse := false
	for _, v := range info.thinkValues {
		switch x := v.(type) {
		case string:
			levels = append(levels, strings.ToLower(x))
		case bool:
			if !x {
				acceptsFalse = true
			}
		}
	}
	lowest := func() any {
		for _, l := range []string{"low", "medium", "high", "max"} {
			for _, have := range levels {
				if have == l {
					return l
				}
			}
		}
		if acceptsFalse {
			return false
		}
		if len(info.thinkValues) == 0 {
			// No metadata: gpt-oss only accepts levels; others accept bools.
			if strings.Contains(strings.ToLower(info.family), "gptoss") || strings.Contains(strings.ToLower(info.family), "gpt-oss") {
				return "low"
			}
			return false
		}
		return nil
	}
	switch want {
	case "":
		return lowest()
	case "true":
		return true
	case "false":
		if len(levels) > 0 && !acceptsFalse {
			return lowest()
		}
		return false
	default:
		if len(levels) == 0 && len(info.thinkValues) == 0 {
			return want
		}
		for _, have := range levels {
			if have == want {
				return want
			}
		}
		return lowest()
	}
}

// Generate implements provider.Provider.
func (p *Provider) Generate(ctx context.Context, req provider.Request) (*provider.Response, error) {
	if req.Model == "" {
		return nil, &provider.Error{Kind: provider.ErrNoModel, Message: "no Ollama model selected",
			Hint: "Pick one with `ezsh models` or `/model <name>`, or set ollama.model in the config."}
	}
	base, err := p.baseURL(ctx)
	if err != nil {
		return nil, p.unavailable(err)
	}
	info, err := p.show(ctx, req.Model)
	if err != nil {
		if e := p.classify(err, req.Model); errors.Is(e, provider.ErrModelNotFound) {
			return nil, p.modelNotFound(ctx, req.Model)
		} else if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		info = nil // proceed without capability data
	}

	msgs := make([]chatMessage, 0, len(req.Messages)+1)
	if req.System != "" {
		msgs = append(msgs, chatMessage{Role: "system", Content: req.System})
	}
	for _, m := range req.Messages {
		msgs = append(msgs, chatMessage{Role: string(m.Role), Content: m.Content})
	}
	cr := chatRequest{Model: req.Model, Messages: msgs, Stream: true, KeepAlive: p.cfg.KeepAlive, Options: map[string]any{}}
	if len(req.Schema) > 0 && (info == nil || !info.remote) {
		cr.Format = req.Schema
	}
	cr.Think = p.thinkValue(info)
	if req.Temperature != nil {
		cr.Options["temperature"] = *req.Temperature
	}
	if req.MaxTokens > 0 {
		n := req.MaxTokens
		if cr.Think != nil && cr.Think != false {
			n += 4096 // thinking tokens count against num_predict
		}
		cr.Options["num_predict"] = n
	}
	if p.cfg.NumCtx > 0 {
		cr.Options["num_ctx"] = p.cfg.NumCtx
	}

	resp, err := p.chat(ctx, base, cr, req)
	var pe *provider.Error
	if err != nil && errors.As(err, &pe) && pe.Kind == provider.ErrBadResponse {
		lower := strings.ToLower(pe.Message)
		// Retry once without optional features the server rejected.
		switch {
		case cr.Think != nil && strings.Contains(lower, "think"):
			cr.Think = nil
			resp, err = p.chat(ctx, base, cr, req)
		case cr.Format != nil && (strings.Contains(lower, "format") || strings.Contains(lower, "schema") || strings.Contains(lower, "structured")):
			cr.Format = nil
			resp, err = p.chat(ctx, base, cr, req)
		}
	}
	return resp, err
}

func (p *Provider) chat(ctx context.Context, base string, cr chatRequest, req provider.Request) (*provider.Response, error) {
	body, err := json.Marshal(cr)
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Watchdog: first chunk may take a long time (model load); afterwards the
	// stream must keep moving.
	var (
		wdMu     sync.Mutex
		timedOut bool
	)
	timer := time.AfterFunc(p.cfg.LoadTimeout, func() {
		wdMu.Lock()
		timedOut = true
		wdMu.Unlock()
		cancel()
	})
	defer timer.Stop()
	isTimedOut := func() bool {
		wdMu.Lock()
		defer wdMu.Unlock()
		return timedOut
	}

	req.Emit(provider.Progress{Kind: provider.ProgressStatus, Text: "waiting for " + cr.Model})
	hreq, err := http.NewRequestWithContext(cctx, http.MethodPost, base+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	hreq.Header.Set("Content-Type", "application/json")
	hresp, err := p.client.Do(hreq)
	if err != nil {
		if isTimedOut() {
			return nil, p.timeoutErr(cr.Model, true)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, p.classify(err, cr.Model)
	}
	defer hresp.Body.Close()
	if hresp.StatusCode != http.StatusOK {
		return nil, p.statusErr(hresp, cr.Model)
	}

	var (
		sb     strings.Builder
		out    = &provider.Response{Model: cr.Model}
		tokens int
		first  = true
	)
	sc := bufio.NewScanner(hresp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if first {
			first = false
		}
		timer.Reset(p.cfg.IdleTimeout)
		var ch chatChunk
		if err := json.Unmarshal(line, &ch); err != nil {
			return nil, provider.Errorf(provider.ErrBadResponse, "", "malformed stream from Ollama: %v", err)
		}
		if ch.Error != "" {
			return nil, provider.Errorf(provider.ErrBadResponse, "", "Ollama error: %s", ch.Error)
		}
		if ch.Message.Thinking != "" {
			req.Emit(provider.Progress{Kind: provider.ProgressThinking, Text: ch.Message.Thinking})
		}
		if ch.Message.Content != "" {
			sb.WriteString(ch.Message.Content)
			tokens++
			req.Emit(provider.Progress{Kind: provider.ProgressToken, Tokens: tokens, Text: ch.Message.Content})
		}
		if ch.Done {
			out.Truncated = ch.DoneReason == "length"
			out.Usage = provider.Usage{PromptTokens: ch.PromptEvalCount, CompletionTokens: ch.EvalCount}
			out.Text = sb.String()
			return out, nil
		}
	}
	if err := sc.Err(); err != nil {
		if isTimedOut() {
			return nil, p.timeoutErr(cr.Model, first)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, provider.Errorf(provider.ErrBadResponse, "", "reading Ollama stream: %v", err)
	}
	if isTimedOut() {
		return nil, p.timeoutErr(cr.Model, first)
	}
	return nil, provider.Errorf(provider.ErrBadResponse, "", "Ollama stream ended before the response was complete")
}

func (p *Provider) timeoutErr(model string, loading bool) error {
	if loading {
		return provider.Errorf(provider.ErrTimeout,
			"Large models can take a while to load the first time. Increase ollama.load_timeout, or use a smaller model.",
			"%s did not start responding within %s", model, p.cfg.LoadTimeout)
	}
	return provider.Errorf(provider.ErrTimeout, "", "%s stopped responding (no output for %s)", model, p.cfg.IdleTimeout)
}

func (p *Provider) modelNotFound(ctx context.Context, model string) error {
	hint := fmt.Sprintf("Run `ollama pull %s`, or choose an installed model with `/model`.", model)
	if ms, err := p.ListModels(ctx); err == nil {
		if len(ms) == 0 {
			hint = fmt.Sprintf("No models are installed. Run `ollama pull %s` (or another model) first.", model)
		} else {
			names := make([]string, 0, len(ms))
			for _, m := range ms {
				names = append(names, m.ID)
			}
			hint += " Installed: " + strings.Join(names, ", ")
		}
	}
	return &provider.Error{Kind: provider.ErrModelNotFound, Message: fmt.Sprintf("model %q is not installed in Ollama", model), Hint: hint}
}

// --- HTTP helpers --------------------------------------------------------------

func (p *Provider) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return p.statusErr(resp, "")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

func (p *Provider) postJSON(ctx context.Context, u string, in, out any) error {
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return p.statusErr(resp, "")
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}

func (p *Provider) statusErr(resp *http.Response, model string) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var ae apiError
	msg := strings.TrimSpace(string(b))
	if json.Unmarshal(b, &ae) == nil && ae.Error != "" {
		msg = ae.Error
	}
	if msg == "" {
		msg = resp.Status
	}
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return &provider.Error{Kind: provider.ErrModelNotFound, Message: msg}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return &provider.Error{Kind: provider.ErrAuth, Message: "Ollama: " + msg,
			Hint: "Cloud models require `ollama signin`."}
	default:
		return &provider.Error{Kind: provider.ErrBadResponse, Message: fmt.Sprintf("Ollama returned %d: %s", resp.StatusCode, msg)}
	}
}

// classify maps transport errors to typed provider errors.
func (p *Provider) classify(err error, model string) error {
	var pe *provider.Error
	if errors.As(err, &pe) {
		return pe
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return provider.Errorf(provider.ErrTimeout, "", "request to Ollama timed out")
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) && opErr.Op == "dial" {
		return p.unavailable(err)
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return p.unavailable(err)
	}
	return provider.Errorf(provider.ErrBadResponse, "", "Ollama request failed: %v", err)
}

func rootCause(err error) error {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			return err
		}
		var opErr *net.OpError
		if errors.As(err, &opErr) && opErr.Err != nil {
			return opErr.Err
		}
		err = u
	}
}

// PullProgress reports how far a model download has got. Total is 0 until
// Ollama knows the size.
type PullProgress struct {
	Status           string
	Completed, Total int64
}

type pullLine struct {
	Status    string `json:"status"`
	Digest    string `json:"digest"`
	Total     int64  `json:"total"`
	Completed int64  `json:"completed"`
	Error     string `json:"error"`
}

// pullIdleTimeout bounds the wait between progress lines while pulling.
var pullIdleTimeout = 2 * time.Minute

// Pull downloads a model with Ollama's /api/pull, calling progress (if not
// nil) as it goes. A model name like hf.co/user/repo pulls a GGUF from
// Hugging Face.
func (p *Provider) Pull(ctx context.Context, model string, progress func(PullProgress)) error {
	base, err := p.baseURL(ctx)
	if err != nil {
		return p.unavailable(err)
	}
	body, err := json.Marshal(map[string]any{"model": model, "name": model, "stream": true})
	if err != nil {
		return err
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wdMu    sync.Mutex
		stalled bool
	)
	watchdog := time.AfterFunc(pullIdleTimeout, func() {
		wdMu.Lock()
		stalled = true
		wdMu.Unlock()
		cancel()
	})
	defer watchdog.Stop()
	stalledErr := func() error {
		wdMu.Lock()
		defer wdMu.Unlock()
		if !stalled {
			return nil
		}
		return provider.Errorf(provider.ErrTimeout, "Check your network connection, then try again.",
			"downloading %s stalled (no progress for %s)", model, pullIdleTimeout)
	}

	req, err := http.NewRequestWithContext(cctx, http.MethodPost, base+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client.Do(req)
	if err != nil {
		if e := stalledErr(); e != nil {
			return e
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return p.classify(err, model)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return p.statusErr(resp, model)
	}

	// Each layer reports its own size and progress; add them up.
	type layer struct{ completed, total int64 }
	layers := map[string]layer{}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		watchdog.Reset(pullIdleTimeout)
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var l pullLine
		if err := json.Unmarshal(line, &l); err != nil {
			continue
		}
		if l.Error != "" {
			kind := provider.ErrBadResponse
			if lower := strings.ToLower(l.Error); strings.Contains(lower, "not found") || strings.Contains(lower, "does not exist") {
				kind = provider.ErrModelNotFound
			}
			return provider.Errorf(kind, "Check the model name, and that Ollama can reach the internet.",
				"Ollama could not download %s: %s", model, l.Error)
		}
		if l.Digest != "" && l.Total > 0 {
			layers[l.Digest] = layer{l.Completed, l.Total}
		}
		if l.Status == "success" {
			return nil
		}
		if progress != nil {
			var done, total int64
			for _, ly := range layers {
				done += ly.completed
				total += ly.total
			}
			progress(PullProgress{Status: l.Status, Completed: done, Total: total})
		}
	}
	if e := stalledErr(); e != nil {
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err := sc.Err(); err != nil {
		return provider.Errorf(provider.ErrBadResponse, "", "reading Ollama's download progress: %v", err)
	}
	return provider.Errorf(provider.ErrBadResponse, "Run `ollama pull "+model+"` to see what went wrong.",
		"Ollama stopped before %s finished downloading", model)
}

package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/provider"
)

// fakeOllama emulates the subset of the Ollama API ezsh uses.
type fakeOllama struct {
	t      *testing.T
	models map[string]fakeModel
	// chunks returned by /api/chat (NDJSON lines). Empty = derive from reply.
	reply       string
	thinking    string
	rawChunks   []string
	chatStatus  int
	chatBody    string
	stallFirst  time.Duration
	rejectThink bool

	mu       sync.Mutex
	lastChat map[string]any
	chats    int
}

type fakeModel struct {
	caps     []string
	family   string
	thinking []any
	remote   bool
	ctxLen   int
}

func (f *fakeOllama) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"0.40.19"}`)
	})
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		type m struct {
			Name       string `json:"name"`
			Size       int64  `json:"size"`
			RemoteHost string `json:"remote_host,omitempty"`
		}
		out := struct {
			Models []m `json:"models"`
		}{Models: []m{}}
		for name, fm := range f.models {
			mm := m{Name: name, Size: 13 << 30}
			if fm.remote {
				mm.RemoteHost = "https://ollama.com"
			}
			out.Models = append(out.Models, mm)
		}
		json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Model string }
		json.NewDecoder(r.Body).Decode(&req)
		fm, ok := f.models[req.Model]
		if !ok {
			w.WriteHeader(404)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, req.Model)
			return
		}
		resp := map[string]any{
			"capabilities": fm.caps,
			"details":      map[string]any{"family": fm.family},
			"model_info":   map[string]any{fm.family + ".context_length": fm.ctxLen},
		}
		if fm.thinking != nil {
			resp["thinking"] = map[string]any{"values": fm.thinking, "default": fm.thinking[0]}
		}
		if fm.remote {
			resp["remote_host"] = "https://ollama.com"
		}
		json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.lastChat = body
		f.chats++
		f.mu.Unlock()
		if f.rejectThink && body["think"] != nil {
			w.WriteHeader(400)
			fmt.Fprint(w, `{"error":"invalid think value"}`)
			return
		}
		if f.chatStatus != 0 {
			w.WriteHeader(f.chatStatus)
			fmt.Fprint(w, f.chatBody)
			return
		}
		model, _ := body["model"].(string)
		if _, ok := f.models[model]; !ok {
			w.WriteHeader(404)
			fmt.Fprintf(w, `{"error":"model '%s' not found"}`, model)
			return
		}
		fl, _ := w.(http.Flusher)
		if f.stallFirst > 0 {
			select {
			case <-time.After(f.stallFirst):
			case <-r.Context().Done():
				return
			}
		}
		lines := f.rawChunks
		if lines == nil {
			if f.thinking != "" {
				b, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "content": "", "thinking": f.thinking}, "done": false})
				lines = append(lines, string(b))
			}
			for _, part := range splitN(f.reply, 3) {
				b, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "content": part}, "done": false})
				lines = append(lines, string(b))
			}
			lines = append(lines, `{"message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","eval_count":42,"prompt_eval_count":300}`)
		}
		for _, l := range lines {
			fmt.Fprintln(w, l)
			if fl != nil {
				fl.Flush()
			}
		}
	})
	return mux
}

func splitN(s string, n int) []string {
	if len(s) < n {
		return []string{s}
	}
	size := len(s) / n
	var out []string
	for i := 0; i < n-1; i++ {
		out = append(out, s[i*size:(i+1)*size])
	}
	return append(out, s[(n-1)*size:])
}

func newServer(t *testing.T, f *fakeOllama) (*httptest.Server, *Provider) {
	f.t = t
	srv := httptest.NewServer(f.handler())
	t.Cleanup(srv.Close)
	p := New(Config{Host: srv.URL, KeepAlive: "5m", NumCtx: 4096, LoadTimeout: 2 * time.Second, IdleTimeout: time.Second})
	return srv, p
}

func stdModels() map[string]fakeModel {
	return map[string]fakeModel{
		"gpt-oss:20b":          {caps: []string{"completion", "tools", "thinking"}, family: "gptoss", thinking: []any{"low", "medium", "high"}, ctxLen: 131072},
		"gemma4-31b-it:q4-16k": {caps: []string{"completion", "vision"}, family: "gemma4", ctxLen: 16384},
		"qwen3:8b":             {caps: []string{"completion", "thinking"}, family: "qwen3", thinking: []any{true, false}, ctxLen: 40960},
		"nomic-embed-text":     {caps: []string{"embedding"}, family: "nomic-bert"},
		"gpt-oss:120b-cloud":   {caps: []string{"completion", "thinking"}, family: "gptoss", remote: true},
	}
}

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"":                              DefaultHost,
		"0.0.0.0":                       "http://127.0.0.1:11434",
		"0.0.0.0:11434":                 "http://127.0.0.1:11434",
		":11434":                        "http://127.0.0.1:11434",
		"localhost:8080":                "http://localhost:8080",
		"http://192.168.1.5:11434/":     "http://192.168.1.5:11434",
		"https://ai.example.com/ollama": "https://ai.example.com/ollama",
		"[::]:11434":                    "http://[::1]:11434",
	}
	for in, want := range cases {
		got, err := NormalizeHost(in)
		if err != nil || got != want {
			t.Errorf("NormalizeHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	if _, err := NormalizeHost("ftp://x"); err == nil {
		t.Error("ftp accepted")
	}
}

func TestResolveHostPrecedence(t *testing.T) {
	if h, explicit, _ := ResolveHost("", ""); h != DefaultHost || explicit {
		t.Errorf("default: %s %v", h, explicit)
	}
	if h, explicit, _ := ResolveHost("", "0.0.0.0"); h != "http://127.0.0.1:11434" || !explicit {
		t.Errorf("env: %s %v", h, explicit)
	}
	if h, _, _ := ResolveHost("http://box:1", "0.0.0.0"); h != "http://box:1" {
		t.Errorf("config should win: %s", h)
	}
}

func TestOllamaUnavailable(t *testing.T) {
	// Grab a free port and close it so nothing listens there.
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	addr := l.Addr().String()
	l.Close()
	p := New(Config{Host: "http://" + addr})
	st := p.Status(context.Background())
	if st.Available || !errors.Is(st.Err, provider.ErrUnavailable) {
		t.Fatalf("status = %+v", st)
	}
	if provider.Hint(st.Err) == "" {
		t.Error("missing hint")
	}
	if _, err := p.ListModels(context.Background()); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("ListModels err = %v", err)
	}
	if _, err := p.Generate(context.Background(), provider.Request{Model: "x"}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Generate err = %v", err)
	}
}

func TestFallbackHost(t *testing.T) {
	f := &fakeOllama{models: stdModels()}
	srv := httptest.NewServer(f.handler())
	defer srv.Close()
	l, _ := net.Listen("tcp", "127.0.0.1:0")
	dead := "http://" + l.Addr().String()
	l.Close()
	p := New(Config{Host: dead, FallbackHosts: []string{srv.URL}})
	if st := p.Status(context.Background()); !st.Available {
		t.Fatalf("fallback not used: %+v", st)
	}
	if p.Host() != srv.URL {
		t.Errorf("Host() = %s", p.Host())
	}
}

func TestListModels(t *testing.T) {
	_, p := newServer(t, &fakeOllama{models: stdModels()})
	ms, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	got := strings.Join(ids, ",")
	if got != "gemma4-31b-it:q4-16k,gpt-oss:120b-cloud,gpt-oss:20b,qwen3:8b" {
		t.Fatalf("models = %s (embedding model must be excluded)", got)
	}
	for _, m := range ms {
		switch m.ID {
		case "gpt-oss:20b":
			if !m.Capabilities.Thinking || m.ContextLength != 131072 || !m.Capabilities.StructuredOutput {
				t.Errorf("gpt-oss caps: %+v", m)
			}
		case "gpt-oss:120b-cloud":
			if !m.Remote || m.Capabilities.StructuredOutput {
				t.Errorf("cloud model should be remote without structured output: %+v", m)
			}
		}
	}
}

func TestNoModelsInstalled(t *testing.T) {
	_, p := newServer(t, &fakeOllama{models: map[string]fakeModel{}})
	ms, err := p.ListModels(context.Background())
	if err != nil || len(ms) != 0 {
		t.Fatalf("got %v %v", ms, err)
	}
	_, err = p.Generate(context.Background(), provider.Request{Model: "gpt-oss:20b"})
	if !errors.Is(err, provider.ErrModelNotFound) || !strings.Contains(provider.Hint(err), "No models are installed") {
		t.Errorf("err = %v hint = %q", err, provider.Hint(err))
	}
}

func TestModelNotFoundListsInstalled(t *testing.T) {
	_, p := newServer(t, &fakeOllama{models: stdModels()})
	_, err := p.Generate(context.Background(), provider.Request{Model: "llama9:400b"})
	if !errors.Is(err, provider.ErrModelNotFound) {
		t.Fatalf("err = %v", err)
	}
	if h := provider.Hint(err); !strings.Contains(h, "gpt-oss:20b") || !strings.Contains(h, "ollama pull llama9:400b") {
		t.Errorf("hint = %q", h)
	}
}

func TestNoModelSelected(t *testing.T) {
	_, p := newServer(t, &fakeOllama{models: stdModels()})
	if _, err := p.Generate(context.Background(), provider.Request{}); !errors.Is(err, provider.ErrNoModel) {
		t.Errorf("err = %v", err)
	}
}

func TestGenerateStreamsAndSendsOptions(t *testing.T) {
	reply := `{"kind":"command","command":"ls -la"}`
	f := &fakeOllama{models: stdModels(), reply: reply, thinking: "Let me think"}
	_, p := newServer(t, f)
	temp := 0.1
	var mu sync.Mutex
	var kinds []provider.ProgressKind
	resp, err := p.Generate(context.Background(), provider.Request{
		Model: "gpt-oss:20b", System: "sys", Messages: []provider.Message{{Role: provider.RoleUser, Content: "list"}},
		Schema: json.RawMessage(`{"type":"object"}`), Temperature: &temp, MaxTokens: 512,
		OnProgress: func(pr provider.Progress) { mu.Lock(); kinds = append(kinds, pr.Kind); mu.Unlock() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Text != reply || resp.Usage.CompletionTokens != 42 || resp.Truncated {
		t.Errorf("resp = %+v", resp)
	}
	body := f.lastChat
	if body["think"] != "low" {
		t.Errorf("think = %v, want low for gpt-oss", body["think"])
	}
	if _, ok := body["format"].(map[string]any); !ok {
		t.Errorf("format schema not sent: %v", body["format"])
	}
	opts := body["options"].(map[string]any)
	if opts["temperature"] != 0.1 || opts["num_ctx"] != float64(4096) || opts["num_predict"] != float64(512+4096) {
		t.Errorf("options = %v", opts)
	}
	msgs := body["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["role"] != "system" {
		t.Errorf("messages = %v", msgs)
	}
	hasThinking := false
	for _, k := range kinds {
		if k == provider.ProgressThinking {
			hasThinking = true
		}
	}
	if !hasThinking {
		t.Error("no thinking progress emitted")
	}
}

func TestThinkSelection(t *testing.T) {
	cases := []struct {
		model, cfg string
		want       any
	}{
		{"gpt-oss:20b", "", "low"},
		{"gpt-oss:20b", "high", "high"},
		{"gpt-oss:20b", "false", "low"}, // gpt-oss cannot disable thinking
		{"qwen3:8b", "", false},
		{"qwen3:8b", "true", true},
		{"gemma4-31b-it:q4-16k", "", nil}, // not a thinking model: omit
	}
	for _, c := range cases {
		f := &fakeOllama{models: stdModels(), reply: "{}"}
		_, p := newServer(t, f)
		p.cfg.Think = c.cfg
		if _, err := p.Generate(context.Background(), provider.Request{Model: c.model}); err != nil {
			t.Fatalf("%s: %v", c.model, err)
		}
		if got := f.lastChat["think"]; got != c.want {
			t.Errorf("%s think=%q: sent %v, want %v", c.model, c.cfg, got, c.want)
		}
	}
}

func TestRemoteModelSkipsFormat(t *testing.T) {
	f := &fakeOllama{models: stdModels(), reply: "{}"}
	_, p := newServer(t, f)
	if _, err := p.Generate(context.Background(), provider.Request{Model: "gpt-oss:120b-cloud", Schema: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.lastChat["format"]; ok {
		t.Error("format sent to cloud model")
	}
}

func TestRetryWithoutRejectedThink(t *testing.T) {
	f := &fakeOllama{models: stdModels(), reply: "{}", rejectThink: true}
	_, p := newServer(t, f)
	if _, err := p.Generate(context.Background(), provider.Request{Model: "gpt-oss:20b"}); err != nil {
		t.Fatal(err)
	}
	if f.chats != 2 {
		t.Errorf("chats = %d, want 2 (retry without think)", f.chats)
	}
}

func TestLoadTimeout(t *testing.T) {
	f := &fakeOllama{models: stdModels(), reply: "{}", stallFirst: 3 * time.Second}
	_, p := newServer(t, f)
	p.cfg.LoadTimeout = 200 * time.Millisecond
	start := time.Now()
	_, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if !errors.Is(err, provider.ErrTimeout) {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 2*time.Second {
		t.Error("timeout not enforced promptly")
	}
	if !strings.Contains(provider.Hint(err), "load_timeout") {
		t.Errorf("hint = %q", provider.Hint(err))
	}
}

func TestCancellation(t *testing.T) {
	f := &fakeOllama{models: stdModels(), reply: "{}", stallFirst: 3 * time.Second}
	_, p := newServer(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, err := p.Generate(ctx, provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}

func TestMalformedStream(t *testing.T) {
	f := &fakeOllama{models: stdModels(), rawChunks: []string{`{"message":{"content":"{\"kind\""}`, `not json`}}
	_, p := newServer(t, f)
	_, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if !errors.Is(err, provider.ErrBadResponse) {
		t.Errorf("err = %v", err)
	}
}

func TestTruncatedStream(t *testing.T) {
	f := &fakeOllama{models: stdModels(), rawChunks: []string{`{"message":{"content":"{\"kind\""},"done":false}`}}
	_, p := newServer(t, f)
	_, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if !errors.Is(err, provider.ErrBadResponse) || !strings.Contains(err.Error(), "ended") {
		t.Errorf("err = %v", err)
	}
}

func TestStreamErrorField(t *testing.T) {
	f := &fakeOllama{models: stdModels(), rawChunks: []string{`{"error":"model runner has unexpectedly stopped"}`}}
	_, p := newServer(t, f)
	_, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if err == nil || !strings.Contains(err.Error(), "unexpectedly stopped") {
		t.Errorf("err = %v", err)
	}
}

func TestLengthDoneReason(t *testing.T) {
	f := &fakeOllama{models: stdModels(), rawChunks: []string{`{"message":{"content":"{"},"done":true,"done_reason":"length"}`}}
	_, p := newServer(t, f)
	resp, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if err != nil || !resp.Truncated {
		t.Errorf("resp=%+v err=%v", resp, err)
	}
}

func TestServerError(t *testing.T) {
	f := &fakeOllama{models: stdModels(), chatStatus: 500, chatBody: `{"error":"out of memory"}`}
	_, p := newServer(t, f)
	_, err := p.Generate(context.Background(), provider.Request{Model: "gemma4-31b-it:q4-16k"})
	if !errors.Is(err, provider.ErrBadResponse) || !strings.Contains(err.Error(), "out of memory") {
		t.Errorf("err = %v", err)
	}
}

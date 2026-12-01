package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/provider"
)

type fakeAPI struct {
	rejectParam string // reject requests containing this JSON key with 400
	status      int
	bodies      []map[string]any
	auth        []string
}

func (f *fakeAPI) server(t *testing.T) *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		f.auth = append(f.auth, r.Header.Get("Authorization"))
		if f.status != 0 {
			w.WriteHeader(f.status)
			fmt.Fprint(w, `{"error":{"message":"bad key"}}`)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-x"},{"id":"text-embedding-3"},{"id":"a-model"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		f.bodies = append(f.bodies, body)
		if f.status != 0 {
			w.WriteHeader(f.status)
			fmt.Fprint(w, `{"error":{"message":"nope"}}`)
			return
		}
		if _, ok := body[f.rejectParam]; ok && f.rejectParam != "" {
			w.WriteHeader(400)
			fmt.Fprintf(w, `{"error":{"message":"Unsupported parameter: '%s'"}}`, f.rejectParam)
			return
		}
		fmt.Fprint(w, `{"model":"gpt-x-2026","choices":[{"message":{"content":"{\"kind\":\"command\",\"command\":\"ls\"}"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestGenerateSendsSchemaAndKey(t *testing.T) {
	f := &fakeAPI{}
	srv := f.server(t)
	t.Setenv("EZSH_TEST_KEY", "sk-test")
	p := New(Config{BaseURL: srv.URL + "/v1", APIKeyEnv: "EZSH_TEST_KEY"})
	temp := 0.1
	resp, err := p.Generate(context.Background(), provider.Request{Model: "gpt-x", System: "sys", Temperature: &temp, MaxTokens: 100,
		Messages: []provider.Message{{Role: provider.RoleUser, Content: "list"}}, Schema: json.RawMessage(`{"type":"object"}`)})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(resp.Text, `"ls"`) || resp.Model != "gpt-x-2026" || resp.Usage.PromptTokens != 10 {
		t.Errorf("resp = %+v", resp)
	}
	b := f.bodies[0]
	rf := b["response_format"].(map[string]any)
	if rf["type"] != "json_schema" || b["max_tokens"] != float64(100) {
		t.Errorf("body = %v", b)
	}
	msgs := b["messages"].([]any)
	if msgs[0].(map[string]any)["role"] != "system" {
		t.Errorf("messages = %v", msgs)
	}
}

func TestAdaptsToRejectedParams(t *testing.T) {
	for _, param := range []string{"temperature", "response_format", "max_tokens"} {
		f := &fakeAPI{rejectParam: param}
		srv := f.server(t)
		p := New(Config{BaseURL: srv.URL + "/v1"}) // local: no key required
		temp := 0.2
		_, err := p.Generate(context.Background(), provider.Request{Model: "m", Temperature: &temp, MaxTokens: 50,
			Messages: []provider.Message{{Role: provider.RoleUser, Content: "x"}}, Schema: json.RawMessage(`{}`)})
		if err != nil {
			t.Errorf("%s: %v", param, err)
		}
		if _, still := f.bodies[len(f.bodies)-1][param]; still {
			t.Errorf("%s still sent after rejection", param)
		}
	}
}

func TestMissingKeyForRemote(t *testing.T) {
	t.Setenv("EZSH_NO_SUCH_KEY", "")
	p := New(Config{BaseURL: "https://api.openai.com/v1", APIKeyEnv: "EZSH_NO_SUCH_KEY"})
	_, err := p.Generate(context.Background(), provider.Request{Model: "gpt-x"})
	if !errors.Is(err, provider.ErrAuth) || !strings.Contains(provider.Hint(err), "EZSH_NO_SUCH_KEY") {
		t.Errorf("err = %v", err)
	}
	st := p.Status(context.Background())
	if st.Err == nil {
		t.Error("expected status error")
	}
}

func TestAuthAndRateLimitErrors(t *testing.T) {
	for status, want := range map[int]error{401: provider.ErrAuth, 429: provider.ErrUnavailable, 404: provider.ErrModelNotFound, 500: provider.ErrBadResponse} {
		f := &fakeAPI{status: status}
		srv := f.server(t)
		p := New(Config{BaseURL: srv.URL + "/v1"})
		_, err := p.Generate(context.Background(), provider.Request{Model: "m", Messages: []provider.Message{{Role: provider.RoleUser, Content: "x"}}})
		if !errors.Is(err, want) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}

func TestListModels(t *testing.T) {
	f := &fakeAPI{}
	srv := f.server(t)
	p := New(Config{BaseURL: srv.URL + "/v1"})
	ms, err := p.ListModels(context.Background())
	if err != nil || len(ms) != 3 || ms[0].ID != "a-model" {
		t.Errorf("models=%+v err=%v", ms, err)
	}
}

func TestNoModel(t *testing.T) {
	p := New(Config{BaseURL: "http://localhost:1/v1"})
	if _, err := p.Generate(context.Background(), provider.Request{}); !errors.Is(err, provider.ErrNoModel) {
		t.Errorf("err = %v", err)
	}
}

func TestUnreachable(t *testing.T) {
	p := New(Config{BaseURL: "http://127.0.0.1:1/v1"})
	_, err := p.Generate(context.Background(), provider.Request{Model: "m"})
	if !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("err = %v", err)
	}
}

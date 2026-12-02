package ollama

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/provider"
)

// pullServer streams lines from /api/pull and records the request body.
func pullServer(t *testing.T, lines []string, stall time.Duration) (*Provider, *map[string]any) {
	t.Helper()
	got := map[string]any{}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"version":"0.40.19"}`) })
	mux.HandleFunc("/api/pull", func(w http.ResponseWriter, r *http.Request) {
		json.NewDecoder(r.Body).Decode(&got)
		fl, _ := w.(http.Flusher)
		for _, l := range lines {
			fmt.Fprintln(w, l)
			if fl != nil {
				fl.Flush()
			}
		}
		if stall > 0 {
			select {
			case <-time.After(stall):
			case <-r.Context().Done():
			}
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return New(Config{Host: srv.URL}), &got
}

func TestPullReportsProgressAcrossLayers(t *testing.T) {
	p, got := pullServer(t, []string{
		`{"status":"pulling manifest"}`,
		`{"status":"pulling aaa","digest":"sha256:aaa","total":100,"completed":0}`,
		`{"status":"pulling bbb","digest":"sha256:bbb","total":300,"completed":0}`,
		`{"status":"pulling aaa","digest":"sha256:aaa","total":100,"completed":100}`,
		`{"status":"pulling bbb","digest":"sha256:bbb","total":300,"completed":150}`,
		`{"status":"pulling bbb","digest":"sha256:bbb","total":300,"completed":300}`,
		`{"status":"verifying sha256 digest"}`,
		`{"status":"writing manifest"}`,
		`{"status":"success"}`,
	}, 0)
	var seen []PullProgress
	if err := p.Pull(context.Background(), RecommendedModel, func(pr PullProgress) { seen = append(seen, pr) }); err != nil {
		t.Fatal(err)
	}
	if (*got)["model"] != RecommendedModel || (*got)["stream"] != true {
		t.Errorf("request body: %v", *got)
	}
	want := map[[2]int64]bool{{250, 400}: false, {400, 400}: false}
	for _, s := range seen {
		if _, ok := want[[2]int64{s.Completed, s.Total}]; ok {
			want[[2]int64{s.Completed, s.Total}] = true
		}
	}
	for k, ok := range want {
		if !ok {
			t.Errorf("never reported %d of %d: %+v", k[0], k[1], seen)
		}
	}
}

func TestPullErrors(t *testing.T) {
	p, _ := pullServer(t, []string{`{"status":"pulling manifest"}`, `{"error":"pull model manifest: file does not exist"}`}, 0)
	err := p.Pull(context.Background(), "hf.co/nobody/nothing", nil)
	if !errors.Is(err, provider.ErrModelNotFound) || provider.Hint(err) == "" {
		t.Errorf("missing model: %v", err)
	}

	p, _ = pullServer(t, []string{`{"status":"pulling manifest"}`}, 0)
	if err := p.Pull(context.Background(), "x", nil); !errors.Is(err, provider.ErrBadResponse) {
		t.Errorf("stream ended without success: %v", err)
	}

	old := pullIdleTimeout
	pullIdleTimeout = 100 * time.Millisecond
	t.Cleanup(func() { pullIdleTimeout = old })
	p, _ = pullServer(t, []string{`{"status":"pulling manifest"}`}, 5*time.Second)
	start := time.Now()
	if err := p.Pull(context.Background(), "x", nil); !errors.Is(err, provider.ErrTimeout) || time.Since(start) > 3*time.Second {
		t.Errorf("stalled download: %v after %s", err, time.Since(start))
	}

	ctx, cancel := context.WithCancel(context.Background())
	p, _ = pullServer(t, []string{`{"status":"pulling manifest"}`}, 5*time.Second)
	time.AfterFunc(50*time.Millisecond, cancel)
	if err := p.Pull(ctx, "x", nil); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled download: %v", err)
	}
}

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/nware49/ezsh/internal/provider/ollama"
)

// emptyOllama has no models until /api/pull downloads one.
func emptyOllama(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var (
		mu     sync.Mutex
		models []string
		pulls  []string
	)
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"version":"0.40.19"}`) })
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		out := []map[string]any{}
		for _, m := range models {
			out = append(out, map[string]any{"name": m, "size": 5e9})
		}
		json.NewEncoder(w).Encode(map[string]any{"models": out})
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"capabilities":["completion"],"details":{"family":"gemma4"},"model_info":{"gemma4.context_length":131072}}`)
	})
	mux.HandleFunc("/api/pull", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Model string }
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		pulls = append(pulls, body.Model)
		mu.Unlock()
		if strings.Contains(body.Model, "missing") {
			fmt.Fprintln(w, `{"error":"pull model manifest: file does not exist"}`)
			return
		}
		fmt.Fprintln(w, `{"status":"pulling manifest"}`)
		fmt.Fprintln(w, `{"status":"pulling abc","digest":"sha256:abc","total":5000000000,"completed":5000000000}`)
		fmt.Fprintln(w, `{"status":"success"}`)
		mu.Lock()
		models = append(models, body.Model+":latest") // as Ollama lists it
		mu.Unlock()
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, &pulls
}

func TestE2EModelsPull(t *testing.T) {
	srv, pulls := emptyOllama(t)
	code, out := runMain(t, srv, "", "doctor")
	if code != 1 || !strings.Contains(out, "no models installed") || !strings.Contains(out, "ezsh models --pull") {
		t.Errorf("doctor with no models: code %d\n%s", code, out)
	}
	code, out = runMain(t, srv, "", "models")
	if !strings.Contains(out, "ezsh models --pull") {
		t.Errorf("models with none installed should suggest --pull:\n%s", out)
	}

	code, out = runMain(t, srv, "", "models", "--pull")
	if code != 0 || !strings.Contains(out, "Downloaded "+ollama.RecommendedModel) {
		t.Fatalf("pull: code %d\n%s", code, out)
	}
	if len(*pulls) != 1 || (*pulls)[0] != ollama.RecommendedModel {
		t.Errorf("pulled %v, want the recommended model", *pulls)
	}
	// runMain sets EZSH_MODEL, so the download doesn't replace the default.
	if !strings.Contains(out, "ezsh models --set "+ollama.RecommendedModel+":latest") {
		t.Errorf("should say how to make it the default:\n%s", out)
	}

	code, out = runMain(t, srv, "", "models", "--pull", "hf.co/someone/missing")
	if code != 1 || !strings.Contains(out, "file does not exist") {
		t.Errorf("failed pull: code %d\n%s", code, out)
	}
	code, out = runMain(t, srv, "", "models", "--provider", "openai", "--pull")
	if code != 2 || !strings.Contains(out, "--provider ollama") {
		t.Errorf("--pull with another provider: code %d\n%s", code, out)
	}
}

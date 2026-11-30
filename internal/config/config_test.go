package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func TestDefaultIsValid(t *testing.T) {
	if err := Default().Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTemplateMatchesDefaults(t *testing.T) {
	// The commented template must decode to exactly the built-in defaults so
	// documentation never drifts from behaviour.
	var fromTemplate Config
	if err := toml.Unmarshal([]byte(Template()), &fromTemplate); err != nil {
		t.Fatalf("template does not parse: %v", err)
	}
	a, _ := toml.Marshal(fromTemplate)
	b, _ := toml.Marshal(Default())
	if string(a) != string(b) {
		t.Errorf("template defaults differ from Default():\n--- template\n%s\n--- default\n%s", a, b)
	}
}

func TestLoadMissingFileUsesDefaults(t *testing.T) {
	res, err := Load(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Exists || res.Config.Provider != "ollama" {
		t.Errorf("unexpected: %+v", res)
	}
}

func TestLoadOverridesAndUnknownKeys(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte(`
provider = "codex"
bogus = 1
[ollama]
model = "gpt-oss:20b"
load_timeout = "45s"
[safety]
critical = "block"
`), 0o600)
	res, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c := res.Config
	if c.Provider != "codex" || c.Ollama.Model != "gpt-oss:20b" || c.Ollama.LoadTimeout.D() != 45*time.Second {
		t.Errorf("overrides not applied: %+v", c)
	}
	if c.Safety.Critical != "block" || c.Safety.High != "type" {
		t.Errorf("safety: %+v", c.Safety)
	}
	if len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "bogus") {
		t.Errorf("warnings = %v", res.Warnings)
	}
}

func TestLoadRejectsInvalid(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.toml")
	os.WriteFile(p, []byte("[safety]\ncritical = \"confirm\"\n"), 0o600)
	if _, err := Load(p); err == nil || !strings.Contains(err.Error(), "critical") {
		t.Errorf("expected critical policy error, got %v", err)
	}
	os.WriteFile(p, []byte("[generation]\ntimeout = \"soon\"\n"), 0o600)
	if _, err := Load(p); err == nil {
		t.Error("expected duration error")
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("EZSH_PROVIDER", "openai")
	t.Setenv("EZSH_MODEL", "gpt-x")
	res, err := Load(filepath.Join(t.TempDir(), "none.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Config.Provider != "openai" || res.Config.OpenAI.Model != "gpt-x" {
		t.Errorf("env not applied: %+v", res.Config)
	}
}

func TestSetInFileAndGet(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "c.toml")
	steps := [][2]string{
		{"ollama.model", "gemma4-31b-it:q4-16k"},
		{"generation.temperature", "0.3"},
		{"execution.timeout", "90s"},
		{"shell.syntax_check", "false"},
		{"codex.models", "gpt-a, gpt-b"},
	}
	for _, s := range steps {
		if err := SetInFile(p, s[0], s[1]); err != nil {
			t.Fatalf("set %s: %v", s[0], err)
		}
	}
	res, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c := res.Config
	if c.Ollama.Model != "gemma4-31b-it:q4-16k" || c.Generation.Temperature != 0.3 ||
		c.Execution.Timeout.D() != 90*time.Second || c.Shell.SyntaxCheck || len(c.Codex.Models) != 2 {
		t.Errorf("values not persisted: %+v", c)
	}
	if v, _ := c.Get("codex.models"); v != "gpt-a,gpt-b" {
		t.Errorf("Get = %q", v)
	}
	if err := SetInFile(p, "safety.critical", "confirm"); err == nil {
		t.Error("invalid value accepted")
	}
	if err := SetInFile(p, "nope.key", "1"); err == nil {
		t.Error("unknown key accepted")
	}
	if err := SetInFile(p, "generation.max_tokens", "lots"); err == nil {
		t.Error("bad int accepted")
	}
}

func TestKeysIncludesNested(t *testing.T) {
	keys := strings.Join(Keys(), " ")
	for _, k := range []string{"provider", "ollama.host", "safety.auto_execute", "history.session_ttl"} {
		if !strings.Contains(keys, k) {
			t.Errorf("missing key %s", k)
		}
	}
}

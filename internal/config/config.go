// Package config loads, validates and edits ezsh's TOML configuration.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	_ "embed"

	"github.com/pelletier/go-toml/v2"
)

// Config is the full configuration. Every field has a default; the file only
// needs the keys a user wants to change.
type Config struct {
	Provider   string           `toml:"provider"`
	Ollama     OllamaConfig     `toml:"ollama"`
	Codex      CodexConfig      `toml:"codex"`
	Claude     ClaudeConfig     `toml:"claude"`
	OpenAI     OpenAIConfig     `toml:"openai"`
	Generation GenerationConfig `toml:"generation"`
	Shell      ShellConfig      `toml:"shell"`
	Execution  ExecutionConfig  `toml:"execution"`
	Safety     SafetyConfig     `toml:"safety"`
	History    HistoryConfig    `toml:"history"`
	UI         UIConfig         `toml:"ui"`
	Log        LogConfig        `toml:"log"`
}

// OllamaConfig configures the local Ollama provider.
type OllamaConfig struct {
	// Host is the Ollama URL. Empty means $OLLAMA_HOST or http://localhost:11434.
	Host string `toml:"host"`
	// Model is the default model; empty means "ask on first use".
	Model     string `toml:"model"`
	KeepAlive string `toml:"keep_alive"`
	// Think is the thinking level for thinking-capable models:
	// "" (lowest supported), "low", "medium", "high", "true", "false".
	Think string `toml:"think"`
	// NumCtx is the context window to request (0 = model default).
	NumCtx int `toml:"num_ctx"`
	// LoadTimeout bounds the wait for the first token (covers model load).
	LoadTimeout Duration `toml:"load_timeout"`
}

// CodexConfig configures the Codex CLI provider.
type CodexConfig struct {
	Binary string `toml:"binary"`
	// Model is passed with -m; empty uses Codex's own configured default.
	Model           string   `toml:"model"`
	ReasoningEffort string   `toml:"reasoning_effort"`
	Profile         string   `toml:"profile"`
	Models          []string `toml:"models"`
}

// ClaudeConfig configures the Claude Code CLI provider.
type ClaudeConfig struct {
	Binary string `toml:"binary"`
	// Model is passed with --model: an alias (haiku, sonnet, opus) or a full
	// model name. Empty uses Claude Code's own default.
	Model string `toml:"model"`
	// Effort is passed with --effort (low, medium, high, xhigh, max); empty = CLI default.
	Effort string `toml:"effort"`
	// SubscriptionOnly removes ANTHROPIC_API_KEY and ANTHROPIC_AUTH_TOKEN from
	// the CLI's environment, so requests use your claude.ai sign-in (plan
	// usage) and never fall back to pay-per-token API billing.
	SubscriptionOnly bool     `toml:"subscription_only"`
	Models           []string `toml:"models"`
}

// OpenAIConfig configures any OpenAI-compatible endpoint.
type OpenAIConfig struct {
	BaseURL   string `toml:"base_url"`
	APIKeyEnv string `toml:"api_key_env"`
	Model     string `toml:"model"`
}

// GenerationConfig holds provider-independent generation settings.
type GenerationConfig struct {
	Temperature float64  `toml:"temperature"`
	MaxTokens   int      `toml:"max_tokens"`
	Timeout     Duration `toml:"timeout"`
	MaxRepairs  int      `toml:"max_repairs"`
}

// ShellConfig controls shell detection and validation.
type ShellConfig struct {
	Override     string `toml:"override"`
	SyntaxCheck  bool   `toml:"syntax_check"`
	ProbeVersion bool   `toml:"probe_version"`
}

// ExecutionConfig controls command execution.
type ExecutionConfig struct {
	Timeout     Duration `toml:"timeout"`
	LoadProfile bool     `toml:"load_profile"`
}

// SafetyConfig maps risk levels to the confirmation they require.
type SafetyConfig struct {
	Low         string `toml:"low"`
	Medium      string `toml:"medium"`
	High        string `toml:"high"`
	Critical    string `toml:"critical"`
	AutoExecute string `toml:"auto_execute"`
}

// HistoryConfig controls conversation context.
type HistoryConfig struct {
	Turns int `toml:"turns"`
	// SessionTTL keeps the conversation for the same interactive shell between
	// ezsh invocations (requests and commands only, never output). 0 disables.
	SessionTTL Duration `toml:"session_ttl"`
	// SaveInput persists the REPL's input history (your typed requests).
	SaveInput bool `toml:"save_input"`
}

// UIConfig controls presentation.
type UIConfig struct {
	Color      string `toml:"color"`
	Keybinding string `toml:"keybinding"`
	Theme      string `toml:"theme"`
}

// LogConfig controls the log file.
type LogConfig struct {
	Level string `toml:"level"`
}

// Policy values for SafetyConfig.
const (
	PolicyConfirm = "confirm"
	PolicyType    = "type"
	PolicyBlock   = "block"
)

// Default returns the built-in configuration.
func Default() *Config {
	return &Config{
		Provider: "ollama",
		Ollama: OllamaConfig{
			KeepAlive:   "10m",
			NumCtx:      8192,
			LoadTimeout: Duration(180 * time.Second),
		},
		Codex: CodexConfig{
			Binary:          "codex",
			ReasoningEffort: "low",
		},
		Claude: ClaudeConfig{
			Binary:           "claude",
			Model:            "haiku",
			Effort:           "low",
			SubscriptionOnly: true,
		},
		OpenAI: OpenAIConfig{
			BaseURL:   "https://api.openai.com/v1",
			APIKeyEnv: "OPENAI_API_KEY",
		},
		Generation: GenerationConfig{
			Temperature: 0.1,
			MaxTokens:   1024,
			Timeout:     Duration(240 * time.Second),
			MaxRepairs:  1,
		},
		Shell: ShellConfig{SyntaxCheck: true, ProbeVersion: true},
		Safety: SafetyConfig{
			Low: PolicyConfirm, Medium: PolicyConfirm, High: PolicyType, Critical: PolicyType,
			AutoExecute: "never",
		},
		History: HistoryConfig{Turns: 6, SessionTTL: Duration(30 * time.Minute)},
		UI:      UIConfig{Color: "auto", Keybinding: "ctrl-g", Theme: "auto"},
		Log:     LogConfig{Level: "warn"},
	}
}

// Providers are the known provider IDs.
var Providers = []string{"ollama", "codex", "claude", "openai"}

// Validate checks enumerations and ranges.
func (c *Config) Validate() error {
	var errs []string
	if !contains(Providers, c.Provider) {
		errs = append(errs, fmt.Sprintf("provider %q is not one of %s", c.Provider, strings.Join(Providers, ", ")))
	}
	for name, v := range map[string]string{
		"safety.low": c.Safety.Low, "safety.medium": c.Safety.Medium,
		"safety.high": c.Safety.High, "safety.critical": c.Safety.Critical,
	} {
		if !contains([]string{PolicyConfirm, PolicyType, PolicyBlock}, v) {
			errs = append(errs, fmt.Sprintf("%s = %q must be confirm, type or block", name, v))
		}
	}
	if c.Safety.Critical == PolicyConfirm {
		errs = append(errs, "safety.critical cannot be \"confirm\"; use \"type\" or \"block\"")
	}
	if !contains([]string{"never", "low"}, c.Safety.AutoExecute) {
		errs = append(errs, fmt.Sprintf("safety.auto_execute = %q must be never or low", c.Safety.AutoExecute))
	}
	if c.Generation.Temperature < 0 || c.Generation.Temperature > 2 {
		errs = append(errs, "generation.temperature must be between 0 and 2")
	}
	if c.Generation.MaxTokens < 64 {
		errs = append(errs, "generation.max_tokens must be at least 64")
	}
	if c.Generation.MaxRepairs < 0 || c.Generation.MaxRepairs > 3 {
		errs = append(errs, "generation.max_repairs must be between 0 and 3")
	}
	if !contains([]string{"", "low", "medium", "high", "max", "true", "false"}, strings.ToLower(c.Ollama.Think)) {
		errs = append(errs, fmt.Sprintf("ollama.think = %q must be low, medium, high, max, true, false or empty", c.Ollama.Think))
	}
	if !contains([]string{"", "low", "medium", "high", "xhigh", "max"}, strings.ToLower(c.Claude.Effort)) {
		errs = append(errs, fmt.Sprintf("claude.effort = %q must be low, medium, high, xhigh, max or empty", c.Claude.Effort))
	}
	if !contains([]string{"auto", "always", "never"}, c.UI.Color) {
		errs = append(errs, fmt.Sprintf("ui.color = %q must be auto, always or never", c.UI.Color))
	}
	if !contains([]string{"off", "error", "warn", "info", "debug"}, c.Log.Level) {
		errs = append(errs, fmt.Sprintf("log.level = %q must be off, error, warn, info or debug", c.Log.Level))
	}
	if c.History.Turns < 0 || c.History.Turns > 50 {
		errs = append(errs, "history.turns must be between 0 and 50")
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return errors.New("invalid configuration:\n  - " + strings.Join(errs, "\n  - "))
	}
	return nil
}

// ModelFor returns the configured model for a provider.
func (c *Config) ModelFor(provider string) string {
	switch provider {
	case "ollama":
		return c.Ollama.Model
	case "codex":
		return c.Codex.Model
	case "claude":
		return c.Claude.Model
	case "openai":
		return c.OpenAI.Model
	}
	return ""
}

// SetModelFor sets the model for a provider (in memory).
func (c *Config) SetModelFor(provider, model string) {
	switch provider {
	case "ollama":
		c.Ollama.Model = model
	case "codex":
		c.Codex.Model = model
	case "claude":
		c.Claude.Model = model
	case "openai":
		c.OpenAI.Model = model
	}
}

// Result is a loaded configuration plus non-fatal warnings.
type Result struct {
	Config   *Config
	Path     string
	Exists   bool
	Warnings []string
}

// Load reads the file at path over the defaults, then applies environment
// overrides. A missing file is not an error.
func Load(path string) (*Result, error) {
	res := &Result{Config: Default(), Path: path}
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", path, err)
	default:
		res.Exists = true
		if err := decode(b, res); err != nil {
			return nil, fmt.Errorf("parsing %s: %w", path, err)
		}
	}
	res.Warnings = append(res.Warnings, applyEnv(res.Config)...)
	if err := res.Config.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return res, nil
}

func decode(b []byte, res *Result) error {
	strict := toml.NewDecoder(bytes.NewReader(b))
	strict.DisallowUnknownFields()
	cfg := Default()
	err := strict.Decode(cfg)
	var sme *toml.StrictMissingError
	if errors.As(err, &sme) {
		for _, e := range sme.Errors {
			res.Warnings = append(res.Warnings, fmt.Sprintf("unknown config key %q (ignored)", strings.Join(e.Key(), ".")))
		}
		cfg = Default()
		err = toml.NewDecoder(bytes.NewReader(b)).Decode(cfg)
	}
	if err != nil {
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			return fmt.Errorf("line %d, column %d: %s", row, col, de.Error())
		}
		return err
	}
	res.Config = cfg
	return nil
}

// applyEnv applies EZSH_* environment overrides.
func applyEnv(c *Config) []string {
	var warns []string
	if v := os.Getenv("EZSH_PROVIDER"); v != "" {
		c.Provider = strings.ToLower(v)
	}
	if v := os.Getenv("EZSH_MODEL"); v != "" {
		c.SetModelFor(c.Provider, v)
	}
	if v := os.Getenv("EZSH_OLLAMA_HOST"); v != "" {
		c.Ollama.Host = v
	}
	if v := os.Getenv("EZSH_SHELL"); v != "" {
		c.Shell.Override = v
	}
	if v := os.Getenv("EZSH_LOG_LEVEL"); v != "" {
		c.Log.Level = strings.ToLower(v)
	}
	return warns
}

// --- paths -----------------------------------------------------------------

// Path returns the configuration file path ($EZSH_CONFIG overrides).
func Path() string {
	if p := os.Getenv("EZSH_CONFIG"); p != "" {
		return p
	}
	return filepath.Join(ConfigDir(), "config.toml")
}

// ConfigDir is %APPDATA%\ezsh on Windows, else $XDG_CONFIG_HOME/ezsh or
// ~/.config/ezsh (also on macOS, where developers expect dotfiles).
func ConfigDir() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("APPDATA"); d != "" {
			return filepath.Join(d, "ezsh")
		}
	}
	if d := os.Getenv("XDG_CONFIG_HOME"); d != "" {
		return filepath.Join(d, "ezsh")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "ezsh")
}

// CacheDir holds disposable data (model lists, shell versions).
func CacheDir() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "ezsh", "cache")
		}
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "ezsh")
	}
	if runtime.GOOS == "darwin" {
		if d, err := os.UserCacheDir(); err == nil {
			return filepath.Join(d, "ezsh")
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "ezsh")
}

// StateDir holds logs, session state and input history.
func StateDir() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "ezsh")
		}
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "ezsh")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "ezsh")
}

// --- template & editing ----------------------------------------------------

//go:embed default.toml
var defaultTemplate string

// Template returns the commented default configuration file.
func Template() string { return defaultTemplate }

// WriteTemplate creates the config file from the template. It refuses to
// overwrite an existing file.
func WriteTemplate(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s already exists", path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(defaultTemplate), 0o600)
}

// Keys lists every settable dotted key with its kind, sorted.
func Keys() []string {
	var out []string
	walkFields(reflect.TypeOf(Config{}), "", func(key string, _ reflect.StructField) {
		out = append(out, key)
	})
	sort.Strings(out)
	return out
}

func walkFields(t reflect.Type, prefix string, fn func(string, reflect.StructField)) {
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		tag := strings.Split(f.Tag.Get("toml"), ",")[0]
		if tag == "" || tag == "-" {
			continue
		}
		key := tag
		if prefix != "" {
			key = prefix + "." + tag
		}
		if f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeOf(Duration(0)) {
			walkFields(f.Type, key, fn)
			continue
		}
		fn(key, f)
	}
}

// fieldByKey resolves a dotted key to a settable value inside c.
func fieldByKey(c *Config, key string) (reflect.Value, error) {
	v := reflect.ValueOf(c).Elem()
	for _, part := range strings.Split(key, ".") {
		if v.Kind() != reflect.Struct {
			return reflect.Value{}, fmt.Errorf("unknown key %q", key)
		}
		found := false
		for i := 0; i < v.NumField(); i++ {
			if strings.Split(v.Type().Field(i).Tag.Get("toml"), ",")[0] == part {
				v = v.Field(i)
				found = true
				break
			}
		}
		if !found {
			return reflect.Value{}, fmt.Errorf("unknown key %q (see `ezsh config keys`)", key)
		}
	}
	if v.Kind() == reflect.Struct && v.Type() != reflect.TypeOf(Duration(0)) {
		return reflect.Value{}, fmt.Errorf("%q is a section, not a key", key)
	}
	return v, nil
}

// Get returns the string form of a key's value.
func (c *Config) Get(key string) (string, error) {
	v, err := fieldByKey(c, key)
	if err != nil {
		return "", err
	}
	switch x := v.Interface().(type) {
	case Duration:
		return x.String(), nil
	case []string:
		return strings.Join(x, ","), nil
	default:
		return fmt.Sprint(x), nil
	}
}

// parseValue converts a string into the type of the key.
func parseValue(c *Config, key, raw string) (any, error) {
	v, err := fieldByKey(c, key)
	if err != nil {
		return nil, err
	}
	switch v.Interface().(type) {
	case Duration:
		d, err := time.ParseDuration(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", key, err)
		}
		return Duration(d).String(), nil
	case []string:
		if strings.TrimSpace(raw) == "" {
			return []string{}, nil
		}
		parts := strings.Split(raw, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		return parts, nil
	}
	switch v.Kind() {
	case reflect.String:
		return raw, nil
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return nil, fmt.Errorf("%s expects true or false", key)
		}
		return b, nil
	case reflect.Int, reflect.Int64:
		n, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("%s expects an integer", key)
		}
		return n, nil
	case reflect.Float64:
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return nil, fmt.Errorf("%s expects a number", key)
		}
		return f, nil
	}
	return nil, fmt.Errorf("%s cannot be set from the command line", key)
}

// SetInFile updates one dotted key in the TOML file at path, creating the
// file if needed, and validates the result before writing. Only keys present
// in the file are written back (comments are not preserved).
func SetInFile(path, key, raw string) error {
	value, err := parseValue(Default(), key, raw)
	if err != nil {
		return err
	}
	doc := map[string]any{}
	if b, err := os.ReadFile(path); err == nil {
		if err := toml.Unmarshal(b, &doc); err != nil {
			return fmt.Errorf("parsing %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	parts := strings.Split(key, ".")
	m := doc
	for _, p := range parts[:len(parts)-1] {
		sub, ok := m[p].(map[string]any)
		if !ok {
			sub = map[string]any{}
			m[p] = sub
		}
		m = sub
	}
	m[parts[len(parts)-1]] = value
	out, err := toml.Marshal(doc)
	if err != nil {
		return err
	}
	// Validate by decoding the new document.
	res := &Result{Config: Default()}
	if err := decode(out, res); err != nil {
		return err
	}
	if err := res.Config.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, out, 0o600)
}

// --- Duration --------------------------------------------------------------

// Duration is a time.Duration that (un)marshals as a Go duration string.
type Duration time.Duration

// D returns the time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// String formats the duration, using "0s" for zero.
func (d Duration) String() string { return time.Duration(d).String() }

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "0" {
		*d = 0
		return nil
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("invalid duration %q (use e.g. 30s, 2m, 1h)", s)
	}
	*d = Duration(v)
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

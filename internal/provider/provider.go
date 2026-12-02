// Package provider defines the interface every model backend implements.
// Providers move text only: they never parse or validate commands, so no
// provider-specific behaviour leaks into generation logic.
package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
)

// Provider is a model backend.
type Provider interface {
	// ID is the stable identifier ("ollama", "codex", "claude", "openai").
	ID() string
	// Status reports reachability/authentication without generating.
	Status(ctx context.Context) Status
	// ListModels discovers the models this provider can use.
	ListModels(ctx context.Context) ([]Model, error)
	// Generate sends one request and returns the raw model text.
	Generate(ctx context.Context, req Request) (*Response, error)
}

// Role of a chat message.
type Role string

// Message roles.
const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one chat turn.
type Message struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

// Request is a provider-independent generation request.
type Request struct {
	Model    string
	System   string
	Messages []Message
	// Schema is a JSON Schema the response must satisfy (structured output).
	Schema      json.RawMessage
	Temperature *float64
	MaxTokens   int
	// OnProgress receives streaming progress; may be nil.
	OnProgress func(Progress)
}

// ProgressKind classifies a progress event.
type ProgressKind int

// Progress kinds.
const (
	ProgressStatus   ProgressKind = iota // free-form status ("loading model")
	ProgressThinking                     // model is reasoning
	ProgressToken                        // answer tokens are streaming
)

// Progress is a streaming update.
type Progress struct {
	Kind   ProgressKind
	Text   string
	Tokens int
}

// Emit calls OnProgress if set.
func (r Request) Emit(p Progress) {
	if r.OnProgress != nil {
		r.OnProgress(p)
	}
}

// Response is the raw model output.
type Response struct {
	Text  string
	Model string
	// Truncated is true when the model hit its token limit.
	Truncated bool
	Usage     Usage
}

// Usage reports token counts when available.
type Usage struct {
	PromptTokens     int
	CompletionTokens int
}

// Capabilities a model may have.
type Capabilities struct {
	StructuredOutput bool `json:"structured_output"`
	Thinking         bool `json:"thinking"`
	Streaming        bool `json:"streaming"`
}

// Model describes one available model.
type Model struct {
	ID            string
	Name          string
	Provider      string
	Description   string
	ContextLength int
	SizeBytes     int64
	Capabilities  Capabilities
	// Default marks the provider's own default model (e.g. Codex's).
	Default bool
	// Remote marks models served from the cloud through a local provider.
	Remote bool
}

// Status describes provider health.
type Status struct {
	Available     bool
	Authenticated bool
	Version       string
	// Detail is a short human-readable description ("signed in (ChatGPT)").
	Detail string
	// Err explains why the provider is not usable.
	Err error
}

// --- typed errors ------------------------------------------------------------

// Sentinel error kinds. Wrap them with *Error to add a message and hint.
var (
	ErrUnavailable   = errors.New("provider unavailable")
	ErrAuth          = errors.New("authentication failed")
	ErrModelNotFound = errors.New("model not found")
	ErrTimeout       = errors.New("request timed out")
	ErrBadResponse   = errors.New("bad response from provider")
	ErrNoModel       = errors.New("no model selected")
)

// Error is a provider error with an actionable hint.
type Error struct {
	Kind    error
	Message string
	Hint    string
}

func (e *Error) Error() string {
	if e.Message == "" {
		return e.Kind.Error()
	}
	return e.Message
}

// Unwrap lets errors.Is match the Kind.
func (e *Error) Unwrap() error { return e.Kind }

// Errorf builds a typed error.
func Errorf(kind error, hint, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...), Hint: hint}
}

// Hint extracts a hint from an error chain.
func Hint(err error) string {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Hint
	}
	return ""
}

// --- registry ------------------------------------------------------------------

// Registry holds constructed providers by ID.
type Registry struct {
	mu        sync.Mutex
	providers map[string]Provider
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry { return &Registry{providers: map[string]Provider{}} }

// Register adds or replaces a provider.
func (r *Registry) Register(p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.providers[p.ID()] = p
}

// Get returns a provider by ID.
func (r *Registry) Get(id string) (Provider, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.providers[strings.ToLower(id)]
	if !ok {
		return nil, fmt.Errorf("unknown provider %q (available: %s)", id, strings.Join(r.idsLocked(), ", "))
	}
	return p, nil
}

// IDs returns the registered provider IDs, sorted.
func (r *Registry) IDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.idsLocked()
}

func (r *Registry) idsLocked() []string {
	ids := make([]string, 0, len(r.providers))
	for id := range r.providers {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// FindModel returns the model with the given ID (exact, then case-insensitive,
// then unique prefix such as "gpt-oss" for "gpt-oss:20b").
func FindModel(models []Model, id string) (Model, bool) {
	for _, m := range models {
		if m.ID == id {
			return m, true
		}
	}
	for _, m := range models {
		if strings.EqualFold(m.ID, id) {
			return m, true
		}
	}
	var match []Model
	for _, m := range models {
		if strings.HasPrefix(strings.ToLower(m.ID), strings.ToLower(id)) {
			match = append(match, m)
		}
	}
	if len(match) == 1 {
		return match[0], true
	}
	return Model{}, false
}

// Package schema defines the structured response ezsh requests from models,
// its JSON Schema, and a lenient parser that tolerates common model quirks.
package schema

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Version of the response schema. Bump on breaking changes only; adding
// fields is backwards compatible because unknown fields are ignored.
const Version = 1

// Kind of response.
type Kind string

// Response kinds.
const (
	KindCommand       Kind = "command"
	KindClarification Kind = "clarification"
	KindRefusal       Kind = "refusal"
)

// Response is the model's structured answer.
type Response struct {
	Kind         Kind          `json:"kind"`
	Command      string        `json:"command"`
	Shell        string        `json:"shell"`
	Explanation  string        `json:"explanation"`
	Breakdown    []Part        `json:"breakdown"`
	RiskLevel    string        `json:"risk_level"`
	Warnings     []string      `json:"warnings"`
	Assumptions  []string      `json:"assumptions"`
	Question     string        `json:"question"`
	Alternatives []Alternative `json:"alternatives"`
}

// Part explains one fragment of the command.
type Part struct {
	Part    string `json:"part"`
	Meaning string `json:"meaning"`
}

// Alternative is another way to do the same thing.
type Alternative struct {
	Command     string `json:"command"`
	Explanation string `json:"explanation"`
}

// jsonSchema is strict-mode compatible (every property required,
// additionalProperties false) so the same schema works for Ollama grammars,
// OpenAI structured outputs and Codex --output-schema.
const jsonSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["kind", "command", "shell", "explanation", "breakdown", "risk_level", "warnings", "assumptions", "question", "alternatives"],
  "properties": {
    "kind": {"type": "string", "enum": ["command", "clarification", "refusal"]},
    "command": {"type": "string"},
    "shell": {"type": "string"},
    "explanation": {"type": "string"},
    "breakdown": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["part", "meaning"],
        "properties": {"part": {"type": "string"}, "meaning": {"type": "string"}}
      }
    },
    "risk_level": {"type": "string", "enum": ["low", "medium", "high", "critical"]},
    "warnings": {"type": "array", "items": {"type": "string"}},
    "assumptions": {"type": "array", "items": {"type": "string"}},
    "question": {"type": "string"},
    "alternatives": {
      "type": "array",
      "items": {
        "type": "object",
        "additionalProperties": false,
        "required": ["command", "explanation"],
        "properties": {"command": {"type": "string"}, "explanation": {"type": "string"}}
      }
    }
  }
}`

// JSONSchema returns the response JSON Schema.
func JSONSchema() json.RawMessage { return json.RawMessage(jsonSchema) }

// ErrNoJSON means no JSON object could be found in the text.
var ErrNoJSON = errors.New("no JSON object found in the reply")

// Parse extracts and decodes a Response from raw model text. It accepts:
// plain JSON, JSON wrapped in Markdown fences, JSON preceded or followed by
// prose, and harmless key-case or type variations. It never guesses a command
// out of free text.
func Parse(raw string) (*Response, error) {
	text := strings.TrimSpace(strings.TrimPrefix(raw, "\ufeff"))
	if text == "" {
		return nil, errors.New("the reply was empty")
	}
	var lastErr error
	for _, candidate := range candidates(text) {
		r, err := decode(candidate)
		if err == nil {
			r.normalize()
			return r, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrNoJSON
	}
	return nil, lastErr
}

// candidates yields substrings likely to hold the JSON object, best first.
func candidates(text string) []string {
	var out []string
	out = append(out, text)
	if inner, ok := stripFence(text); ok {
		out = append(out, inner)
	}
	if obj, ok := firstObject(text); ok {
		out = append(out, obj)
	}
	return out
}

func stripFence(s string) (string, bool) {
	start := strings.Index(s, "```")
	if start < 0 {
		return "", false
	}
	rest := s[start+3:]
	if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
		rest = rest[nl+1:] // drop the info string (```json)
	}
	end := strings.LastIndex(rest, "```")
	if end < 0 {
		return strings.TrimSpace(rest), true
	}
	return strings.TrimSpace(rest[:end]), true
}

// firstObject returns the first balanced {...} object, respecting strings.
func firstObject(s string) (string, bool) {
	start := strings.IndexByte(s, '{')
	for start >= 0 {
		depth, inStr, esc := 0, false, false
		for i := start; i < len(s); i++ {
			c := s[i]
			if inStr {
				switch {
				case esc:
					esc = false
				case c == '\\':
					esc = true
				case c == '"':
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[start : i+1], true
				}
			}
		}
		next := strings.IndexByte(s[start+1:], '{')
		if next < 0 {
			break
		}
		start += next + 1
	}
	return "", false
}

// decode unmarshals loosely: keys are matched case-insensitively by
// encoding/json, and scalar-vs-array mismatches are repaired.
func decode(s string) (*Response, error) {
	var generic map[string]any
	if err := json.Unmarshal([]byte(s), &generic); err != nil {
		return nil, fmt.Errorf("invalid JSON: %w", err)
	}
	fixLoose(generic)
	b, _ := json.Marshal(generic)
	var r Response
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("unexpected JSON shape: %w", err)
	}
	if r.Kind == "" && r.Command == "" && r.Question == "" && r.Explanation == "" {
		return nil, errors.New("the JSON object has none of the expected fields (kind, command, explanation)")
	}
	return &r, nil
}

// fixLoose repairs common deviations in place.
func fixLoose(m map[string]any) {
	// Accept a few synonyms.
	for from, to := range map[string]string{"cmd": "command", "risk": "risk_level", "type": "kind", "clarifying_question": "question"} {
		if v, ok := m[from]; ok {
			if _, exists := m[to]; !exists {
				m[to] = v
			}
			delete(m, from)
		}
	}
	for _, k := range []string{"warnings", "assumptions"} {
		switch v := m[k].(type) {
		case string:
			if strings.TrimSpace(v) == "" {
				m[k] = []any{}
			} else {
				m[k] = []any{v}
			}
		case nil:
			delete(m, k)
		}
	}
	for _, k := range []string{"breakdown", "alternatives"} {
		switch v := m[k].(type) {
		case []any:
			out := v[:0]
			for _, item := range v {
				switch x := item.(type) {
				case map[string]any:
					out = append(out, x)
				case string:
					if k == "alternatives" {
						out = append(out, map[string]any{"command": x, "explanation": ""})
					} else {
						out = append(out, map[string]any{"part": x, "meaning": ""})
					}
				}
			}
			m[k] = out
		case string, map[string]any, nil:
			delete(m, k)
		}
	}
	for _, k := range []string{"kind", "command", "shell", "explanation", "risk_level", "question"} {
		switch v := m[k].(type) {
		case nil:
			delete(m, k)
		case []any:
			// Some models emit multi-line commands as an array of lines.
			var lines []string
			for _, x := range v {
				lines = append(lines, fmt.Sprint(x))
			}
			m[k] = strings.Join(lines, "\n")
		case string:
		default:
			m[k] = fmt.Sprint(v)
		}
	}
}

// normalize cleans fields after decoding.
func (r *Response) normalize() {
	r.Kind = Kind(strings.ToLower(strings.TrimSpace(string(r.Kind))))
	r.Command = CleanCommand(r.Command)
	r.Shell = strings.ToLower(strings.TrimSpace(r.Shell))
	r.RiskLevel = strings.ToLower(strings.TrimSpace(r.RiskLevel))
	r.Explanation = strings.TrimSpace(r.Explanation)
	r.Question = strings.TrimSpace(r.Question)
	switch r.Kind {
	case KindCommand, KindClarification, KindRefusal:
	case "question", "clarify":
		r.Kind = KindClarification
	case "refuse":
		r.Kind = KindRefusal
	default:
		switch {
		case r.Command != "":
			r.Kind = KindCommand
		case r.Question != "":
			r.Kind = KindClarification
		default:
			r.Kind = KindRefusal
		}
	}
	if r.Kind == KindClarification && r.Question == "" {
		r.Question = r.Explanation
	}
	r.Warnings = nonEmpty(r.Warnings)
	r.Assumptions = nonEmpty(r.Assumptions)
	alts := r.Alternatives[:0]
	for _, a := range r.Alternatives {
		a.Command = CleanCommand(a.Command)
		if a.Command != "" && a.Command != r.Command {
			alts = append(alts, a)
		}
	}
	r.Alternatives = alts
	parts := r.Breakdown[:0]
	for _, p := range r.Breakdown {
		if strings.TrimSpace(p.Part) != "" {
			parts = append(parts, p)
		}
	}
	r.Breakdown = parts
}

func nonEmpty(in []string) []string {
	out := in[:0]
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// CleanCommand strips Markdown fences and shell prompt prefixes ("$ ",
// "PS C:\> ", "> ") that models sometimes include, and trims whitespace.
func CleanCommand(c string) string {
	c = strings.TrimSpace(c)
	if strings.HasPrefix(c, "```") {
		if inner, ok := stripFence(c); ok {
			c = inner
		}
	}
	if strings.HasPrefix(c, "`") && strings.HasSuffix(c, "`") && len(c) > 1 && !strings.Contains(c[1:len(c)-1], "`") {
		c = c[1 : len(c)-1]
	}
	lines := strings.Split(c, "\n")
	if len(lines) == 1 {
		for _, prefix := range []string{"$ ", "% ", "# ", "> "} {
			if strings.HasPrefix(c, prefix) && len(c) > len(prefix) {
				c = c[len(prefix):]
				break
			}
		}
		if strings.HasPrefix(c, "PS ") {
			if i := strings.Index(c, "> "); i > 0 && i < 260 {
				c = c[i+2:]
			}
		}
	}
	return strings.TrimRight(strings.TrimSpace(c), "\r")
}

// Compact is the minimal form of a response kept in conversation history.
type Compact struct {
	Kind        Kind   `json:"kind"`
	Command     string `json:"command,omitempty"`
	Explanation string `json:"explanation,omitempty"`
	Question    string `json:"question,omitempty"`
}

// Compact returns the history form of the response.
func (r *Response) Compact() Compact {
	return Compact{Kind: r.Kind, Command: r.Command, Explanation: r.Explanation, Question: r.Question}
}

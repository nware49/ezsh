// Package conversation keeps a bounded history of requests and the commands
// produced for them, so follow-ups ("now sort those by size") have context.
// It never stores command output.
package conversation

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/nware49/ezsh/internal/schema"
)

// Turn is one request/response exchange.
type Turn struct {
	Request  string         `json:"request"`
	Response schema.Compact `json:"response"`
	// Final is the command as finally accepted (after user edits).
	Final    string    `json:"final,omitempty"`
	Executed bool      `json:"executed,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
	At       time.Time `json:"at"`
}

// Command returns the command the user ended up with for this turn.
func (t Turn) Command() string {
	if t.Final != "" {
		return t.Final
	}
	return t.Response.Command
}

// Conversation is a bounded list of turns.
type Conversation struct {
	Turns []Turn `json:"turns"`
	// Max is the number of turns kept (0 = keep none).
	Max int `json:"-"`
}

// New returns an empty conversation keeping max turns.
func New(max int) *Conversation { return &Conversation{Max: max} }

// Add appends a turn and trims to Max.
func (c *Conversation) Add(t Turn) {
	if c.Max <= 0 {
		c.Turns = nil
		return
	}
	if t.At.IsZero() {
		t.At = time.Now()
	}
	c.Turns = append(c.Turns, t)
	if len(c.Turns) > c.Max {
		c.Turns = append([]Turn(nil), c.Turns[len(c.Turns)-c.Max:]...)
	}
}

// Last returns the most recent turn, or nil.
func (c *Conversation) Last() *Turn {
	if len(c.Turns) == 0 {
		return nil
	}
	return &c.Turns[len(c.Turns)-1]
}

// LastCommand returns the most recent turn that produced a command.
func (c *Conversation) LastCommand() *Turn {
	for i := len(c.Turns) - 1; i >= 0; i-- {
		if c.Turns[i].Command() != "" && c.Turns[i].Response.Kind == schema.KindCommand {
			return &c.Turns[i]
		}
	}
	return nil
}

// Clear removes all turns.
func (c *Conversation) Clear() { c.Turns = nil }

// Len returns the number of turns.
func (c *Conversation) Len() int { return len(c.Turns) }

// --- per-shell-session persistence -----------------------------------------------

// Store keeps a conversation per interactive shell (keyed by its PID) for a
// limited time, so successive `ezsh` invocations in the same terminal share
// context. Files are private to the user and hold requests and commands only.
type Store struct {
	Dir string
	TTL time.Duration
}

func (s Store) path(shellPID int) string {
	return filepath.Join(s.Dir, "session-"+strconv.Itoa(shellPID)+".json")
}

type stored struct {
	Saved time.Time `json:"saved"`
	Turns []Turn    `json:"turns"`
}

// Load returns the saved conversation for a shell, or an empty one when none
// exists, it expired, or persistence is disabled.
func (s Store) Load(shellPID, max int) *Conversation {
	c := New(max)
	if s.TTL <= 0 || shellPID <= 0 || s.Dir == "" {
		return c
	}
	b, err := os.ReadFile(s.path(shellPID))
	if err != nil {
		return c
	}
	var st stored
	if json.Unmarshal(b, &st) != nil || time.Since(st.Saved) > s.TTL {
		_ = os.Remove(s.path(shellPID))
		return c
	}
	for _, t := range st.Turns {
		c.Add(t)
	}
	return c
}

// Save writes the conversation (no-op when persistence is disabled).
func (s Store) Save(shellPID int, c *Conversation) error {
	if s.TTL <= 0 || shellPID <= 0 || s.Dir == "" {
		return nil
	}
	if c.Len() == 0 {
		return s.Delete(shellPID)
	}
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(stored{Saved: time.Now(), Turns: c.Turns})
	if err != nil {
		return err
	}
	tmp := s.path(shellPID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path(shellPID))
}

// Delete removes a shell's saved conversation.
func (s Store) Delete(shellPID int) error {
	if s.Dir == "" || shellPID <= 0 {
		return nil
	}
	err := os.Remove(s.path(shellPID))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Prune removes expired session files.
func (s Store) Prune() {
	if s.Dir == "" {
		return
	}
	entries, err := os.ReadDir(s.Dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if info, err := e.Info(); err == nil && filepath.Ext(e.Name()) == ".json" &&
			len(e.Name()) > 8 && e.Name()[:8] == "session-" && time.Since(info.ModTime()) > s.TTL+time.Hour {
			_ = os.Remove(filepath.Join(s.Dir, e.Name()))
		}
	}
}

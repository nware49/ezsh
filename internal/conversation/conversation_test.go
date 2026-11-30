package conversation

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nware49/ezsh/internal/schema"
)

func turn(req, cmd string) Turn {
	return Turn{Request: req, Response: schema.Compact{Kind: schema.KindCommand, Command: cmd}}
}

func TestBounded(t *testing.T) {
	c := New(2)
	c.Add(turn("a", "1"))
	c.Add(turn("b", "2"))
	c.Add(turn("c", "3"))
	if c.Len() != 2 || c.Turns[0].Request != "b" || c.Last().Request != "c" {
		t.Errorf("turns = %+v", c.Turns)
	}
	c.Clear()
	if c.Len() != 0 || c.Last() != nil {
		t.Error("clear failed")
	}
	z := New(0)
	z.Add(turn("a", "1"))
	if z.Len() != 0 {
		t.Error("max 0 should keep nothing")
	}
}

func TestLastCommandSkipsClarifications(t *testing.T) {
	c := New(5)
	c.Add(turn("find py files", "find . -name '*.py'"))
	c.Add(Turn{Request: "delete them", Response: schema.Compact{Kind: schema.KindClarification, Question: "All of them?"}})
	lc := c.LastCommand()
	if lc == nil || lc.Command() != "find . -name '*.py'" {
		t.Errorf("LastCommand = %+v", lc)
	}
	lc.Final = "find . -name '*.py' -mtime -7"
	if c.LastCommand().Command() != "find . -name '*.py' -mtime -7" {
		t.Error("Final not preferred")
	}
}

func TestStoreRoundTripAndTTL(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir, TTL: time.Hour}
	c := New(5)
	code := 0
	tr := turn("list files", "ls")
	tr.Executed, tr.ExitCode = true, &code
	c.Add(tr)
	if err := s.Save(4242, c); err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(filepath.Join(dir, "session-4242.json"))
	if info.Mode().Perm() != 0o600 && os.Getenv("GOOS") != "windows" && filepath.Separator == '/' {
		t.Errorf("perm = %v", info.Mode().Perm())
	}
	got := s.Load(4242, 5)
	if got.Len() != 1 || got.Last().Command() != "ls" || got.Last().ExitCode == nil {
		t.Errorf("loaded %+v", got.Turns)
	}
	if s.Load(1111, 5).Len() != 0 {
		t.Error("other shell should be empty")
	}
	expired := Store{Dir: dir, TTL: time.Nanosecond}
	time.Sleep(time.Millisecond)
	if expired.Load(4242, 5).Len() != 0 {
		t.Error("expired session loaded")
	}
	disabled := Store{Dir: dir, TTL: 0}
	if err := disabled.Save(1, c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "session-1.json")); err == nil {
		t.Error("disabled store wrote a file")
	}
}

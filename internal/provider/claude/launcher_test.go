package claude

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/provider"
)

// npmShim is the launcher npm writes for claude on Windows.
const npmShim = "@ECHO off\r\nGOTO start\r\n:find_dp0\r\nSET dp0=%~dp0\r\nEXIT /b\r\n:start\r\nSETLOCAL\r\nCALL :find_dp0\r\n" +
	"\"%dp0%\\node_modules\\@anthropic-ai\\claude-code\\bin\\claude.exe\"   %*\r\n"

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestResolveLauncherNpmShim(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "claude.cmd")
	exe := filepath.Join(dir, "node_modules", "@anthropic-ai", "claude-code", "bin", "claude.exe")
	write(t, shim, npmShim)
	write(t, exe, "MZ")
	got, batch := resolveLauncher(shim)
	if got != exe || batch {
		t.Errorf("resolveLauncher = %q, %v; want %q, false", got, batch, exe)
	}
}

func TestResolveLauncherTildeForm(t *testing.T) {
	dir := t.TempDir()
	shim := filepath.Join(dir, "claude.CMD")
	exe := filepath.Join(dir, "bin", "claude.exe")
	write(t, shim, "@\"%~dp0\\bin\\claude.exe\" %*\r\n")
	write(t, exe, "MZ")
	if got, batch := resolveLauncher(shim); got != exe || batch {
		t.Errorf("resolveLauncher = %q, %v; want %q, false", got, batch, exe)
	}
}

func TestResolveLauncherKeepsBatchWithoutExe(t *testing.T) {
	dir := t.TempDir()
	// an older npm launcher that starts node with a script: no exe to run directly
	shim := filepath.Join(dir, "claude.cmd")
	write(t, shim, "\"%_prog%\"  \"%dp0%\\node_modules\\@anthropic-ai\\claude-code\\cli.js\" %*\r\n")
	if got, batch := resolveLauncher(shim); got != shim || !batch {
		t.Errorf("resolveLauncher = %q, %v; want the launcher itself, true", got, batch)
	}
	// a launcher naming an exe that isn't there
	write(t, shim, npmShim)
	if got, batch := resolveLauncher(shim); got != shim || !batch {
		t.Errorf("missing target: resolveLauncher = %q, %v", got, batch)
	}
}

func TestResolveLauncherPlainExe(t *testing.T) {
	for _, p := range []string{`C:\tools\claude.exe`, "/usr/local/bin/claude"} {
		if got, batch := resolveLauncher(p); got != p || batch {
			t.Errorf("resolveLauncher(%q) = %q, %v", p, got, batch)
		}
	}
}

func TestGenerateArgsBatchAvoidsMultilineArgs(t *testing.T) {
	work := t.TempDir()
	req := provider.Request{System: "line one\nline two & <stuff>", Schema: []byte(`{"type":"object"}`), Model: "haiku"}
	args, embed, err := generateArgs(req, "low", work, true)
	if err != nil {
		t.Fatal(err)
	}
	if embed {
		t.Error("system prompt should be in a file, not embedded in stdin")
	}
	for _, a := range args {
		if strings.ContainsAny(a, "\n\"") {
			t.Errorf("argument %q would be re-parsed by cmd.exe", a)
		}
	}
	if slices.Contains(args, "--json-schema") || slices.Contains(args, "--system-prompt") {
		t.Errorf("batch args should not carry the schema or an inline prompt: %q", args)
	}
	i := slices.Index(args, "--system-prompt-file")
	if i < 0 {
		t.Fatalf("no --system-prompt-file in %q", args)
	}
	if b, err := os.ReadFile(args[i+1]); err != nil || string(b) != req.System {
		t.Errorf("system prompt file = %q, %v", b, err)
	}
	if j := slices.Index(args, "--model"); j < 0 || args[j+1] != "haiku" {
		t.Errorf("model missing: %q", args)
	}
}

func TestGenerateArgsDirect(t *testing.T) {
	req := provider.Request{System: "line one\nline two", Schema: []byte("{ \"type\": \"object\" }"), Model: "sonnet"}
	args, embed, err := generateArgs(req, "", t.TempDir(), false)
	if err != nil || embed {
		t.Fatalf("embed=%v err=%v", embed, err)
	}
	if i := slices.Index(args, "--system-prompt"); i < 0 || args[i+1] != req.System {
		t.Errorf("inline system prompt missing: %q", args)
	}
	if i := slices.Index(args, "--json-schema"); i < 0 || args[i+1] != `{"type":"object"}` {
		t.Errorf("compact schema missing: %q", args)
	}
	long := provider.Request{System: strings.Repeat("x", maxArgSystem+1)}
	if _, embed, _ := generateArgs(long, "", t.TempDir(), false); !embed {
		t.Error("an over-long system prompt should be embedded in stdin")
	}
}

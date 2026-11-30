package cli

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/env"
)

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;]*m")

func mark(code, s string) string { return "<" + code + ">" + s + "</>" }

func TestHighlightPreservesText(t *testing.T) {
	cases := []struct {
		sh  env.Shell
		cmd string
	}{
		{env.Bash, `find . -type f -name '*.py' | xargs grep -n "TODO $USER" 2>/dev/null && echo done # comment`},
		{env.Pwsh, "Get-ChildItem -Recurse -File |\n    Where-Object { $_.Length -gt 100MB } |\n    Select-Object FullName, Length"},
		{env.Cmd, `for /f "tokens=5" %a in ('netstat -ano ^| findstr :3000') do taskkill /PID %a /F`},
		{env.Fish, `for f in *.py; echo (basename $f); end`},
		{env.Zsh, `print -l ${(s.:.)PATH} $(pwd)`},
	}
	style := func(code, s string) string { return "\x1b[" + code + "m" + s + "\x1b[0m" }
	for _, c := range cases {
		got := highlight(c.cmd, c.sh, style)
		if plain := ansiRe.ReplaceAllString(got, ""); plain != c.cmd {
			t.Errorf("[%s] text changed:\n got  %q\n want %q", c.sh, plain, c.cmd)
		}
	}
}

func TestHighlightRoles(t *testing.T) {
	got := highlight(`sudo rm -rf "$DIR" | tee log.txt`, env.Bash, mark)
	for _, want := range []string{"<1;34>sudo</>", "<1;34>rm</>", "<36>-rf</>", `<32>"$DIR"</>`, "<33>|</>", "<1;34>tee</>"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %s in %s", want, got)
		}
	}
	got = highlight(`Get-Process | Stop-Process -Force`, env.Pwsh, mark)
	if !strings.Contains(got, "<1;36>Get-Process</>") || !strings.Contains(got, "<36>-Force</>") {
		t.Errorf("pwsh: %s", got)
	}
	got = highlight(`dir /s /b %USERPROFILE%`, env.Cmd, mark)
	if !strings.Contains(got, "<36>/s</>") || !strings.Contains(got, "<35>%USERPROFILE%</>") {
		t.Errorf("cmd: %s", got)
	}
}

package cli

import (
	"regexp"
	"slices"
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

func TestHighlightPowerShellHashtableKeys(t *testing.T) {
	for _, tc := range []struct {
		name, src string
		commands  []string
	}{
		{"calculated property", "Select-Object @{Name='Process';Expression={Get-Date; Get-Item}}; Write-Output ok", []string{"Select-Object", "Get-Date", "Get-Item", "Write-Output"}},
		{"nested table and array", "$table=@{Child=@{\nFirst=1;Second=2};Items=@(Get-Date; Get-Item)}; Get-ChildItem", []string{"Get-Date", "Get-Item", "Get-ChildItem"}},
		{"two calculated properties", `Select-Object @{Name='a';Expression={(Get-Process).Name}},@{Name='b';Expression={Get-Date}}`, []string{"Select-Object", "Get-Process", "Get-Date"}},
		{"ordinary script block", "ForEach-Object { Get-Date; Write-Output '@{a;b}' }", []string{"ForEach-Object", "Get-Date", "Write-Output"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var commands []string
			got := highlight(tc.src, env.Pwsh, func(code, text string) string {
				if code == "1;34" || code == "1;36" {
					commands = append(commands, text)
				}
				return text
			})
			if got != tc.src || !slices.Equal(commands, tc.commands) {
				t.Fatalf("text %q, command tokens %q; want %q, %q", got, commands, tc.src, tc.commands)
			}
		})
	}
}

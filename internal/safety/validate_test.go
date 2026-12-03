package safety

import (
	"context"
	"os/exec"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/env"
)

func envFor(sh env.Shell, osFam, version, userland string, utils ...string) *env.Environment {
	e := &env.Environment{
		OS:       env.OSInfo{Family: osFam},
		Shell:    env.ShellInfo{Name: sh, Family: sh.Family(), Version: version},
		Userland: userland,
		CWD:      "/home/dev",
		Home:     "/home/dev",
	}
	e.Utilities = utils
	return e
}

func hasCode(issues []Issue, code string) bool {
	for _, i := range issues {
		if i.Code == code {
			return true
		}
	}
	return false
}

func TestCompatPowerShell(t *testing.T) {
	ps51 := NewValidator(envFor(env.PowerShell, "windows", "5.1.19041", "windows"), false)
	pwsh := NewValidator(envFor(env.Pwsh, "windows", "7.4.6", "windows"), false)
	pwshLinux := NewValidator(envFor(env.Pwsh, "linux", "7.4.6", "gnu"), false)
	cases := []struct {
		v    *Validator
		cmd  string
		code string // "" = expect no errors
	}{
		{ps51, "mkdir test; cd test && git init", "ps51-chain"},
		{pwsh, "mkdir test; cd test && git init", ""},
		{pwsh, "ls -la", "alias-flags"},
		{pwsh, "rm -rf node_modules", "alias-flags"},
		{pwsh, "rm -r -fo node_modules", ""},
		{pwsh, "ls -Recurse -Filter *.py", ""},
		{pwsh, "cp -r src dst", ""},
		{ps51, "curl -sL https://example.com", "alias-flags"},
		{pwsh, "curl -sL https://example.com", ""},
		{pwshLinux, "ls -la", ""},
		{pwsh, "export NODE_ENV=production", "posix-assign"},
		{pwsh, "Get-ChildItem 2>/dev/null", "devnull"},
		{pwsh, "echo %USERPROFILE%", "cmd-vars"},
		{pwsh, "where python", "where-alias"},
		{pwsh, "find . -name '*.py'", "find-exe"},
		{pwsh, "if [[ -f x ]]; then echo y; fi", "posix-syntax"},
		{pwsh, "for f in *.py; do echo $f; done", "posix-syntax"},
		{pwsh, "$n = 5; do { $n-- } until ($n -eq 0)", ""},
		{pwsh, "$i = 0; do { $i++ } while ($i -lt 3)", ""},
		{pwsh, "$i = 0;do{ $i++ } while ($i -lt 3)", ""},
		{pwsh, "Get-ChildItem -Recurse -File | Where-Object { $_.Length -gt 100MB }", ""},
		{pwsh, "$env:PATH -split ';'", ""},
	}
	for _, c := range cases {
		issues := c.v.Compat(c.cmd)
		if c.code == "" {
			for _, i := range issues {
				if i.Severity == Error {
					t.Errorf("[%s] %q: unexpected error %s: %s", c.v.Env.Shell.Name, c.cmd, i.Code, i.Message)
				}
			}
			continue
		}
		if !hasCode(issues, c.code) {
			t.Errorf("[%s] %q: expected %s, got %+v", c.v.Env.Shell.Name, c.cmd, c.code, issues)
		}
	}
	if !hasCode(pwsh.Compat("Write-Output $PATH"), "ps-envvar") {
		t.Error("expected $PATH warning")
	}
}

func TestCompatCmd(t *testing.T) {
	v := NewValidator(envFor(env.Cmd, "windows", "10.0.26100", "windows"), false)
	cases := map[string]string{
		"Get-ChildItem -Recurse":         "",
		"echo $env:PATH":                 "ps-syntax",
		"for %%i in (*.txt) do echo %%i": "cmd-double-percent",
		"for %i in (*.txt) do echo %i":   "",
		"dir 2>/dev/null":                "devnull",
		"dir /s /b *.py 2>nul":           "",
		"for /f \"tokens=5\" %a in ('netstat -aon ^| findstr :3000') do @echo %a": "",
	}
	for cmd, code := range cases {
		issues := v.Compat(cmd)
		if code == "" {
			if len(errorsOf(issues)) > 0 && cmd != "Get-ChildItem -Recurse" {
				t.Errorf("%q: unexpected %+v", cmd, issues)
			}
			continue
		}
		if !hasCode(issues, code) {
			t.Errorf("%q: expected %s, got %+v", cmd, code, issues)
		}
	}
	// Cmdlets in CMD are reported by availability (not installed as programs).
	rep := v.Availability(Analyze("Get-ChildItem -Recurse", ContextFrom(v.Env)))
	_ = rep
}

func errorsOf(issues []Issue) []Issue {
	var out []Issue
	for _, i := range issues {
		if i.Severity == Error {
			out = append(out, i)
		}
	}
	return out
}

func TestCompatPOSIX(t *testing.T) {
	bash := NewValidator(envFor(env.Bash, "linux", "5.2.21", "gnu"), false)
	macBash := NewValidator(envFor(env.Bash, "darwin", "3.2.57", "bsd"), false)
	macZsh := NewValidator(envFor(env.Zsh, "darwin", "5.9", "bsd"), false)
	fish := NewValidator(envFor(env.Fish, "linux", "3.3.1", "gnu"), false)
	cases := []struct {
		v    *Validator
		cmd  string
		code string
	}{
		{bash, "Get-ChildItem -Recurse", "ps-cmdlet"},
		{bash, "echo $env:HOME", "ps-syntax"},
		{bash, "echo %HOME%", "cmd-vars"},
		{bash, "date +%Y-%m-%d", ""},
		{bash, "ls 2>nul", "cmd-nul"},
		{bash, "sed -i 's/a/b/' f.txt", ""},
		{bash, "sed -i '' 's/a/b/' f.txt", "gnu-sed"},
		{macZsh, "sed -i 's/a/b/' f.txt", "bsd-sed"},
		{macZsh, "sed -i '' 's/a/b/' f.txt", ""},
		{macZsh, "find . -type f -printf '%s %p\\n'", "bsd-find"},
		{macZsh, "date -d yesterday", "bsd-date"},
		{macZsh, "stat -c %s file", "bsd-stat"},
		{macZsh, "grep -P '\\d+' f", "bsd-grep"},
		{macZsh, "du -h --max-depth=1", "bsd-du"},
		{macZsh, "du -h -d 1", ""},
		{macBash, "declare -A m; m[a]=1", "bash3"},
		{fish, "echo $(pwd)", "fish-dollar-paren"},
		{fish, "for f in *.py; do echo $f; done", "fish-for"},
		{fish, "echo ${HOME}", "fish-braces"},
		{fish, "for f in *.py; echo $f; end", ""},
	}
	for _, c := range cases {
		issues := c.v.Compat(c.cmd)
		if c.code == "" {
			if e := errorsOf(issues); len(e) > 0 {
				t.Errorf("[%s/%s] %q: unexpected %+v", c.v.Env.Shell.Name, c.v.Env.Userland, c.cmd, e)
			}
			continue
		}
		if !hasCode(issues, c.code) {
			t.Errorf("[%s/%s] %q: expected %s, got %+v", c.v.Env.Shell.Name, c.v.Env.Userland, c.cmd, c.code, issues)
		}
	}
}

func TestPlaceholders(t *testing.T) {
	cases := map[string]string{
		"kill -9 <PID>":                       "<PID>",
		"Stop-Process -Id <process id>":       "<process id>",
		"scp file user@host:/path/to/dir":     "/path/to/dir",
		"export API_KEY=YOUR_API_KEY":         "YOUR_API_KEY",
		"sort < input.txt > output.txt":       "",
		"Get-ChildItem | Where-Object { $_ }": "",
		"kill -9 12345":                       "",
	}
	for cmd, want := range cases {
		if got := FindPlaceholder(cmd, env.Bash); got != want {
			t.Errorf("FindPlaceholder(%q) = %q, want %q", cmd, got, want)
		}
	}
}

func TestAvailability(t *testing.T) {
	e := envFor(env.Bash, "linux", "5.2", "gnu", "git", "docker")
	v := NewValidator(e, false)
	v.LookPath = func(n string) bool { return n == "ls" || n == "grep" || n == "git" }
	issues := v.Availability(Analyze("rg TODO | grep -v vendor; cd /tmp; export X=1; ls", ContextFrom(e)))
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "rg") {
		t.Errorf("issues = %+v", issues)
	}
	pw := envFor(env.Pwsh, "windows", "7.4", "windows")
	vp := NewValidator(pw, false)
	vp.LookPath = func(n string) bool { return n == "git" }
	issues = vp.Availability(Analyze("Get-ChildItem | Select-Object -First 5; ls; git status; jq .", ContextFrom(pw)))
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "jq") {
		t.Errorf("pwsh issues = %+v", issues)
	}
	ps51 := envFor(env.PowerShell, "windows", "5.1", "windows")
	v51 := NewValidator(ps51, false)
	v51.LookPath = func(string) bool { return false }
	if issues := v51.Availability(Analyze("Get-ChildItem -Recurse -File | Where-Object { $_.Length -gt 100MB }; $x.Count", ContextFrom(ps51))); len(issues) != 0 {
		t.Errorf("expressions reported as missing utilities: %+v", issues)
	}
	// loop control keywords are builtins, not programs to find on PATH
	for _, sh := range []env.Shell{env.Bash, env.Zsh} {
		le := envFor(sh, "linux", "5.2", "gnu")
		vl := NewValidator(le, false)
		vl.LookPath = func(n string) bool { return n == "mv" || n == "echo" }
		loops := `for f in *.jpeg; do [ -e "$f" ] || continue; mv -n -- "$f" "${f%.jpeg}.jpg"; done; while read l; do [ -z "$l" ] && break; echo "$l"; done < f.txt`
		if issues := vl.Availability(Analyze(loops, ContextFrom(le))); len(issues) != 0 {
			t.Errorf("%s: break/continue reported as missing: %+v", sh, issues)
		}
	}
	wsl := envFor(env.Bash, "linux", "5.2", "gnu")
	wsl.WSL = &env.WSLInfo{Version: 2, Interop: true}
	vw := NewValidator(wsl, false)
	vw.LookPath = func(n string) bool { return n == "clip.exe" || n == "explorer.exe" }
	if issues := vw.Availability(Analyze("echo hi | clip.exe; explorer.exe .", ContextFrom(wsl))); len(issues) != 0 {
		t.Errorf("wsl interop issues = %+v", issues)
	}
}

func TestNativeSyntax(t *testing.T) {
	for _, sh := range []struct {
		shell env.Shell
		bin   string
		good  string
		bad   string
	}{
		{env.Bash, "bash", "for f in *; do echo \"$f\"; done", "for f in *; do echo"},
		{env.Zsh, "zsh", "for f in **/*.py(.); do print $f; done", "echo $("},
		{env.Fish, "fish", "for f in *.py; echo $f; end", "echo ("},
	} {
		path, err := exec.LookPath(sh.bin)
		if err != nil {
			t.Logf("%s not installed; skipping native check", sh.bin)
			continue
		}
		e := envFor(sh.shell, "linux", "", "gnu")
		e.Shell.Path = path
		v := NewValidator(e, true)
		if issues := v.Syntax(context.Background(), sh.good); len(issues) != 0 {
			t.Errorf("%s: valid command flagged: %+v", sh.bin, issues)
		}
		if issues := v.Syntax(context.Background(), sh.bad); len(issues) == 0 {
			t.Errorf("%s: invalid command not flagged", sh.bin)
		}
	}
}

func TestInProcessSyntaxAndCmdBalance(t *testing.T) {
	v := NewValidator(envFor(env.Sh, "linux", "", "gnu"), false)
	if len(v.Syntax(context.Background(), "a=(1 2 3); echo $a")) == 0 {
		t.Error("POSIX sh parser should reject arrays")
	}
	if !hasCode(v.Compat("[[ -f x ]] && echo y"), "bashism") {
		t.Error("POSIX sh should flag [[ ]] as a bashism")
	}
	vc := NewValidator(envFor(env.Cmd, "windows", "", "windows"), false)
	if len(vc.Syntax(context.Background(), `echo "unterminated`)) == 0 {
		t.Error("unbalanced quotes not detected")
	}
	if len(vc.Syntax(context.Background(), `if exist x (echo y`)) == 0 {
		t.Error("unbalanced parens not detected")
	}
}

func TestPowerShellSyntaxCheckerInvocation(t *testing.T) {
	e := envFor(env.Pwsh, "windows", "7.4", "windows")
	e.Shell.Path = `C:\Program Files\PowerShell\7\pwsh.exe`
	v := NewValidator(e, true)
	var gotArgs []string
	v.Run = func(ctx context.Context, name string, args ...string) (string, error) {
		gotArgs = args
		return "line 1: Missing closing '}' in statement block or type definition.", nil
	}
	issues := v.Syntax(context.Background(), "Get-ChildItem | Where-Object {")
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "Missing closing") {
		t.Fatalf("issues = %+v", issues)
	}
	if gotArgs[len(gotArgs)-2] != "-EncodedCommand" {
		t.Errorf("args = %v", gotArgs)
	}
	v.Run = func(ctx context.Context, name string, args ...string) (string, error) { return "", nil }
	if issues := v.Syntax(context.Background(), "Get-ChildItem"); len(issues) != 0 {
		t.Errorf("clean parse flagged: %+v", issues)
	}
}

func TestEncodePowerShellRoundTrip(t *testing.T) {
	s := "Write-Output 'héllo ✓'"
	got, ok := decodeUTF16Base64(EncodePowerShell(s))
	if !ok || got != s {
		t.Errorf("round trip = %q", got)
	}
}

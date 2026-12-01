package execute

import (
	"bytes"
	"context"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/nware49/ezsh/internal/env"
)

func shellInfo(t *testing.T, name env.Shell) env.ShellInfo {
	t.Helper()
	bin := string(name)
	if name == env.PowerShell {
		bin = "powershell"
	}
	if name == env.Cmd {
		bin = "cmd.exe"
	}
	p, err := exec.LookPath(bin)
	if err != nil {
		t.Skipf("%s not installed", bin)
	}
	return env.ShellInfo{Name: name, Family: name.Family(), Path: p}
}

func run(t *testing.T, sh env.Shell, command string, o Options) (Result, string) {
	t.Helper()
	var out bytes.Buffer
	o.Shell = shellInfo(t, sh)
	o.OS = runtime.GOOS
	o.Stdout, o.Stderr = &out, &out
	o.Stdin = strings.NewReader("")
	res, err := Run(context.Background(), command, o)
	if err != nil {
		t.Fatalf("Run(%q): %v", command, err)
	}
	return res, out.String()
}

func TestRunPOSIXShells(t *testing.T) {
	for _, sh := range []env.Shell{env.Bash, env.Zsh, env.Fish} {
		res, out := run(t, sh, `echo "hello $USER_X" ; echo done`, Options{})
		if res.ExitCode != 0 || !strings.Contains(out, "hello") || !strings.Contains(out, "done") {
			t.Errorf("%s: res=%+v out=%q", sh, res, out)
		}
		res, _ = run(t, sh, "exit 3", Options{})
		if res.ExitCode != 3 {
			t.Errorf("%s: exit code %d, want 3", sh, res.ExitCode)
		}
	}
}

func TestRunPreservesCwdAndEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EZSH_TEST_VAR", "from-parent")
	sh, command := env.Bash, `pwd -P; echo "$EZSH_TEST_VAR"`
	if runtime.GOOS == "windows" {
		sh, command = env.Cmd, `cd & echo %EZSH_TEST_VAR%`
	}
	_, out := run(t, sh, command, Options{Dir: dir})
	real, _ := filepath.EvalSymlinks(dir)
	if !strings.Contains(strings.ToLower(out), strings.ToLower(real)) && !strings.Contains(strings.ToLower(out), strings.ToLower(dir)) {
		t.Errorf("cwd not preserved (want %s): %q", dir, out)
	}
	if !strings.Contains(out, "from-parent") {
		t.Errorf("env not inherited: %q", out)
	}
}

func TestRunTimeoutKillsTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sleep")
	}
	start := time.Now()
	res, _ := run(t, env.Bash, "sleep 30 & sleep 30; wait", Options{Timeout: 300 * time.Millisecond})
	if !res.TimedOut || res.ExitCode == 0 {
		t.Errorf("res = %+v", res)
	}
	if time.Since(start) > 5*time.Second {
		t.Errorf("timeout took %s", time.Since(start))
	}
}

func TestBuildPowerShellUsesEncodedCommand(t *testing.T) {
	o := Options{Shell: env.ShellInfo{Name: env.Pwsh, Path: "/usr/bin/pwsh"}, OS: "linux"}
	cmd, err := Build(context.Background(), `Write-Output "a ""quoted"" 'value'"`, o)
	if err != nil {
		t.Fatal(err)
	}
	args := cmd.Args
	if args[1] != "-NoLogo" || args[2] != "-NoProfile" || args[3] != "-EncodedCommand" {
		t.Fatalf("args = %v", args)
	}
	b, _ := base64.StdEncoding.DecodeString(args[4])
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i]) | uint16(b[2*i+1])<<8
	}
	script := string(utf16.Decode(u))
	if !strings.Contains(script, `Write-Output "a ""quoted"" 'value'"`) || !strings.Contains(script, "LASTEXITCODE") {
		t.Errorf("script = %q", script)
	}
	o.LoadProfile = true
	cmd, _ = Build(context.Background(), "x", o)
	for _, a := range cmd.Args {
		if a == "-NoProfile" {
			t.Error("-NoProfile with LoadProfile")
		}
	}
}

func TestBuildCmdRequiresWindows(t *testing.T) {
	_, err := Build(context.Background(), "dir", Options{Shell: env.ShellInfo{Name: env.Cmd, Path: "cmd.exe"}, OS: "linux"})
	if err == nil {
		t.Error("expected error running cmd.exe off Windows")
	}
}

func TestRunCmdAndPowerShellOnWindows(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	res, out := run(t, env.Cmd, `echo "quoted & special" && echo ok`, Options{})
	if res.ExitCode != 0 || !strings.Contains(out, `"quoted & special"`) || !strings.Contains(out, "ok") {
		t.Errorf("cmd: res=%+v out=%q", res, out)
	}
	res, _ = run(t, env.Cmd, `exit /b 4`, Options{})
	if res.ExitCode != 4 {
		t.Errorf("cmd exit = %d", res.ExitCode)
	}
	for _, sh := range []env.Shell{env.PowerShell, env.Pwsh} {
		res, out := run(t, sh, `Write-Output "x ""y"" 'z'"; cmd /c "exit 5"`, Options{})
		if res.ExitCode != 5 || !strings.Contains(out, `x "y" 'z'`) {
			t.Errorf("%s: res=%+v out=%q", sh, res, out)
		}
		res, _ = run(t, sh, `Get-Item C:\definitely\missing -ErrorAction SilentlyContinue; Write-Error "boom"`, Options{})
		if res.ExitCode == 0 {
			t.Errorf("%s: failure not reflected in exit code", sh)
		}
	}
}

func TestToBatch(t *testing.T) {
	cases := map[string]string{
		`dir /s /b *.py`:                                       `@dir /s /b *.py`,
		`for %i in (*.txt) do echo %i`:                         `@for %%i in (*.txt) do echo %%i`,
		`for /f "tokens=5" %a in ('netstat -aon') do @echo %a`: `@for /f "tokens=5" %%a in ('netstat -aon') do @echo %%a`,
		`echo %PATH% & echo %USERPROFILE%\x`:                   `@echo %PATH% & echo %USERPROFILE%\x`,
		`echo %PATH:;=,%`:                                      `@echo %PATH:;=,%`,
		`echo 100% done`:                                       `@echo 100%% done`,
		`for %f in (*.log) do echo %~nxf`:                      `@for %%f in (*.log) do echo %%~nxf`,
		"cd src\r\ndir":                                        "@cd src\n@dir",
	}
	for in, want := range cases {
		if got := ToBatch(in); got != want {
			t.Errorf("ToBatch(%q)\n got  %q\n want %q", in, got, want)
		}
	}
}

func TestWriteHandoff(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "h")
	if err := WriteHandoff(p, "cd /tmp && ls", env.Bash, true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if string(b) != "cd /tmp && ls\n" {
		t.Errorf("content = %q", b)
	}
	if _, err := os.Stat(p + ".resume"); err != nil {
		t.Error("resume marker missing")
	}
	if err := WriteHandoff(p, "for %i in (*) do echo %i", env.Cmd, false); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(p)
	if string(b) != "@for %%i in (*) do echo %%i\r\n" {
		t.Errorf("cmd content = %q", b)
	}
	if _, err := os.Stat(p + ".resume"); err == nil {
		t.Error("stale resume marker kept")
	}
}

package shellinit

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestGenerateAllShells(t *testing.T) {
	for _, sh := range Shells {
		s, err := Generate(sh, Options{Bin: "/opt/ez sh/ezsh", Key: "ctrl-g"})
		if err != nil {
			t.Fatalf("%s: %v", sh, err)
		}
		if strings.Contains(s, "@@") {
			t.Errorf("%s: unreplaced placeholder:\n%s", sh, s)
		}
		if !strings.Contains(s, "ez sh") {
			t.Errorf("%s: binary path missing", sh)
		}
	}
	if _, err := Generate("tcsh", Options{}); err == nil {
		t.Error("tcsh accepted")
	}
}

func TestKeyBindings(t *testing.T) {
	k, err := ParseKey("ctrl-g")
	if err != nil || k.Bash() != `\C-g` || k.Zsh() != "^G" || k.Fish() != `\cg` || k.PowerShell() != "Ctrl+g" {
		t.Errorf("ctrl-g: %+v %v", k, err)
	}
	k, _ = ParseKey("Alt+E")
	if k.Bash() != `\ee` || k.Zsh() != "^[e" || k.PowerShell() != "Alt+e" {
		t.Errorf("alt-e: %+v", k)
	}
	if k, err := ParseKey("none"); k != nil || err != nil {
		t.Error("none should disable")
	}
	if _, err := ParseKey("ctrl-shift-x"); err == nil {
		t.Error("invalid key accepted")
	}
	s, _ := Generate("bash", Options{Bin: "/x", Key: "none"})
	if strings.Contains(s, "bind -x") || strings.Contains(s, "__ezsh_widget") {
		t.Error("key binding not removed")
	}
}

func TestQuoting(t *testing.T) {
	if got := quotePOSIX("/a'b"); got != `'/a'\''b'` {
		t.Errorf("posix %s", got)
	}
	if got := quotePowerShell(`C:\it's\ezsh.exe`); got != `'C:\it''s\ezsh.exe'` {
		t.Errorf("ps %s", got)
	}
	if got := quoteFish(`/a'b\c`); got != `'/a\'b\\c'` {
		t.Errorf("fish %s", got)
	}
}

func TestCmdMacro(t *testing.T) {
	m := CmdMacro(`C:\Tools\ezsh.exe`)
	for _, want := range []string{`ezsh="C:\Tools\ezsh.exe" --integration cmd --handoff "%TEMP%\ezsh-handoff.cmd" $*`, "$T if exist", "$T del", "2$Gnul"} {
		if !strings.Contains(m, want) {
			t.Errorf("macro missing %q: %s", want, m)
		}
	}
	if strings.ContainsAny(m, "&|<>") {
		t.Errorf("macro must use $T/$G codes, not raw operators: %s", m)
	}
}

// fakeEzsh writes a script that behaves like `ezsh --handoff FILE`: it
// writes the command given in FAKE_CMD into the handoff file.
func fakeEzsh(t *testing.T, resumeOnce bool) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "fake-ezsh")
	resume := ""
	if resumeOnce {
		resume = `if [ ! -e "$FAKE_STATE" ]; then touch "$FAKE_STATE"; : > "$h.resume"; fi`
	}
	script := `#!/bin/sh
h=""
resumed=0
while [ $# -gt 0 ]; do
  case "$1" in
    --handoff) h="$2"; shift 2;;
    --resume) resumed=1; shift;;
    --last-exit) echo "LAST_EXIT=$2" >> "$FAKE_LOG"; shift 2;;
    *) shift;;
  esac
done
if [ "$resumed" = 1 ]; then echo "RESUMED" >> "$FAKE_LOG"; exit 0; fi
printf '%s' "$FAKE_CMD" > "$h"
` + resume + "\n"
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestIntegrationRunsInCurrentShell(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		if _, err := exec.LookPath(sh); err != nil {
			t.Logf("%s not installed", sh)
			continue
		}
		bin := fakeEzsh(t, true)
		script, err := Generate(sh, Options{Bin: bin, Key: "none"})
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		initFile := filepath.Join(dir, "init")
		os.WriteFile(initFile, []byte(script), 0o600)
		logf := filepath.Join(dir, "log")
		target := filepath.Join(dir, "target")
		os.Mkdir(target, 0o700)
		// The generated command changes directory and sets a variable; both
		// must be visible in the calling shell afterwards.
		var cmdText, probe string
		if sh == "fish" {
			cmdText = "cd " + target + "; set -g EZSH_PROBE hello"
			probe = "source " + initFile + "; ezsh do it; echo PWD=$PWD; echo VAR=$EZSH_PROBE"
		} else {
			cmdText = "cd " + target + " && EZSH_PROBE=hello"
			probe = "source " + initFile + "; ezsh do it; echo PWD=$PWD; echo VAR=$EZSH_PROBE"
		}
		cmd := exec.Command(sh, "-c", probe)
		cmd.Env = append(os.Environ(), "FAKE_CMD="+cmdText, "FAKE_LOG="+logf, "FAKE_STATE="+filepath.Join(dir, "state"), "TMPDIR="+dir)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Errorf("%s: %v\n%s", sh, err, out)
			continue
		}
		realTarget, _ := filepath.EvalSymlinks(target)
		if !strings.Contains(string(out), "PWD="+target) && !strings.Contains(string(out), "PWD="+realTarget) {
			t.Errorf("%s: cd did not persist:\n%s", sh, out)
		}
		if !strings.Contains(string(out), "VAR=hello") {
			t.Errorf("%s: variable did not persist:\n%s", sh, out)
		}
		logb, _ := os.ReadFile(logf)
		if !strings.Contains(string(logb), "RESUMED") || !strings.Contains(string(logb), "LAST_EXIT=0") {
			t.Errorf("%s: REPL was not resumed after running: %q", sh, logb)
		}
		left, _ := filepath.Glob(filepath.Join(dir, "ezsh.*"))
		if len(left) > 0 {
			t.Errorf("%s: temp files left behind: %v", sh, left)
		}
	}
}

func TestIntegrationNothingApproved(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil || runtime.GOOS == "windows" {
		t.Skip("bash required")
	}
	bin := fakeEzsh(t, false)
	script, _ := Generate("bash", Options{Bin: bin})
	dir := t.TempDir()
	initFile := filepath.Join(dir, "init")
	os.WriteFile(initFile, []byte(script), 0o600)
	cmd := exec.Command("bash", "-c", "source "+initFile+"; ezsh x; echo rc=$?")
	cmd.Env = append(os.Environ(), "FAKE_CMD=", "FAKE_LOG="+filepath.Join(dir, "log"), "TMPDIR="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "rc=0") {
		t.Errorf("out=%s err=%v", out, err)
	}
}

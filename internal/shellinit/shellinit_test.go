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
	for _, windows := range []bool{false, true} {
		for _, sh := range Shells {
			s, err := Generate(sh, Options{Bin: "/opt/ez sh/ezsh", Key: "ctrl-g", Windows: windows})
			if err != nil {
				t.Fatalf("%s: %v", sh, err)
			}
			if strings.Contains(s, "@@") {
				t.Errorf("%s: unreplaced placeholder:\n%s", sh, s)
			}
			if !strings.Contains(s, "ez sh") {
				t.Errorf("%s: binary path missing", sh)
			}
			if sh == "bash" && strings.Contains(s, "cat ") {
				t.Errorf("bash must read the handoff file itself, not with cat:\n%s", s)
			}
			if (sh == "bash" || sh == "zsh" || sh == "fish") && windows != strings.Contains(s, "/usr/bin/mktemp") {
				t.Errorf("%s (windows=%v): wrong mktemp:\n%s", sh, windows, s)
			}
		}
	}
	if _, err := Generate("tcsh", Options{}); err == nil {
		t.Error("tcsh accepted")
	}
}

func TestSavedScripts(t *testing.T) {
	for sh, want := range map[string]string{"bash": "init.bash", "zsh": "init.zsh", "fish": "init.fish", "powershell": "init.ps1", "pwsh": "init.ps1"} {
		if got, err := SavedName(sh); got != want || err != nil {
			t.Errorf("SavedName(%s) = %q, %v; want %q", sh, got, err, want)
		}
	}
	if _, err := SavedName("cmd"); err == nil {
		t.Error("cmd has no saved script; --install covers it")
	}
	if p, l := SourceLine("pwsh", `C:\Users\it's\ezsh\init.ps1`); p != "$PROFILE" || l != `. 'C:\Users\it''s\ezsh\init.ps1'` {
		t.Errorf("pwsh: %s %s", p, l)
	}
	if p, l := SourceLine("bash", "/home/u/.local/state/ezsh/init.bash"); p != "~/.bashrc" || l != "source '/home/u/.local/state/ezsh/init.bash'" {
		t.Errorf("bash: %s %s", p, l)
	}
	if _, l := SourceLine("fish", "/x/init.fish"); l != "source '/x/init.fish'" {
		t.Errorf("fish: %s", l)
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

// foreignTools returns a PATH directory whose mktemp, cat and rm work on a
// different folder than the shell, as the tools of a second MSYS2 or Cygwin
// install do: with C:\msys64\usr\bin ahead of Git's own tools on Git Bash's
// PATH, /tmp/ezsh.X is one file for Bash and ezsh.exe and another for them.
// Each call is logged to root/calls.
func foreignTools(t *testing.T) (pathDir, root string) {
	t.Helper()
	real := map[string]string{}
	for _, tool := range []string{"mktemp", "cat", "rm"} {
		p, err := exec.LookPath(tool)
		if err != nil {
			t.Skipf("%s not found", tool)
		}
		real[tool] = p
	}
	pathDir, root = t.TempDir(), t.TempDir()
	log := `echo "$(basename "$0") $*" >> "` + root + `/calls"` + "\n"
	scripts := map[string]string{
		// Creates the file under root, but answers with the name the shell
		// asked for, where no file exists.
		"mktemp": `f=$(` + real["mktemp"] + ` "` + root + `/${1##*/}") || exit 1` + "\n" + `echo "${1%/*}/${f##*/}"`,
		"cat":    `for f; do ` + real["cat"] + ` "` + root + `/${f##*/}"; done`,
		"rm":     `for f; do case $f in -*) ;; *) ` + real["rm"] + ` -f "` + root + `/${f##*/}";; esac; done`,
	}
	for name, body := range scripts {
		if err := os.WriteFile(filepath.Join(pathDir, name), []byte("#!/bin/sh\n"+log+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return pathDir, root
}

// TestIntegrationWithForeignToolsOnPATH: the approved command must run even
// when PATH's mktemp, cat and rm see different files than the shell. In
// Windows mode the scripts must not use them at all, so nothing is left
// behind either.
func TestIntegrationWithForeignToolsOnPATH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	for _, windows := range []bool{false, true} {
		if windows {
			if _, err := os.Stat("/usr/bin/mktemp"); err != nil {
				t.Skip("no /usr/bin/mktemp")
			}
			if _, err := os.Stat("/usr/bin/rm"); err != nil {
				t.Skip("no /usr/bin/rm")
			}
		}
		for _, sh := range []string{"bash", "zsh", "fish"} {
			if _, err := exec.LookPath(sh); err != nil {
				t.Logf("%s not installed", sh)
				continue
			}
			script, err := Generate(sh, Options{Bin: fakeEzsh(t, false), Key: "none", Windows: windows})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			initFile := filepath.Join(dir, "init")
			os.WriteFile(initFile, []byte(script), 0o600)
			target := filepath.Join(dir, "target")
			os.Mkdir(target, 0o700)
			tools, root := foreignTools(t)
			cmd := exec.Command(sh, "-c", "source "+initFile+"; ezsh go; echo PWD=$PWD")
			cmd.Env = append(os.Environ(), "FAKE_CMD=cd "+target, "FAKE_LOG="+filepath.Join(dir, "log"),
				"TMPDIR="+dir, "PATH="+tools+string(os.PathListSeparator)+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			realTarget, _ := filepath.EvalSymlinks(target)
			if err != nil || !strings.Contains(string(out), "PWD="+target) && !strings.Contains(string(out), "PWD="+realTarget) {
				t.Errorf("%s (windows=%v): command did not run: %v\n%s", sh, windows, err, out)
			}
			if !windows {
				continue
			}
			if calls, _ := os.ReadFile(filepath.Join(root, "calls")); len(calls) > 0 {
				t.Errorf("%s: used tools from PATH: %s", sh, calls)
			}
			if left, _ := filepath.Glob(filepath.Join(dir, "ezsh.*")); len(left) > 0 {
				t.Errorf("%s: temp files left behind: %v", sh, left)
			}
		}
	}
}

// TestIntegrationUnreadableHandoff: if the handoff file has content but reads
// back empty, the wrapper must say so and fail, not report success.
func TestIntegrationUnreadableHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		if _, err := exec.LookPath(sh); err != nil {
			t.Logf("%s not installed", sh)
			continue
		}
		script, _ := Generate(sh, Options{Bin: fakeEzsh(t, false), Key: "none"})
		dir := t.TempDir()
		initFile := filepath.Join(dir, "init")
		os.WriteFile(initFile, []byte(script), 0o600)
		probe := "source " + initFile + "; ezsh go; echo rc=$?"
		if sh == "fish" {
			probe = "source " + initFile + "; ezsh go; echo rc=$status"
		}
		cmd := exec.Command(sh, "-c", probe)
		// Only a newline: non-empty on disk, empty once read.
		cmd.Env = append(os.Environ(), "FAKE_CMD=\n", "FAKE_LOG="+filepath.Join(dir, "log"), "TMPDIR="+dir)
		out, _ := cmd.CombinedOutput()
		if !strings.Contains(string(out), "could not read the approved command") || !strings.Contains(string(out), "rc=1") {
			t.Errorf("%s: %s", sh, out)
		}
	}
}

// TestKeyFromScript: a saved script must report the key binding it was
// generated with, so a refresh keeps it.
func TestKeyFromScript(t *testing.T) {
	for _, sh := range []string{"bash", "zsh", "fish", "powershell"} {
		for _, key := range []string{"ctrl-g", "alt-e", "none"} {
			s, err := Generate(sh, Options{Bin: "/x/ezsh", Key: key})
			if err != nil {
				t.Fatal(err)
			}
			if sh == "powershell" {
				s = "\ufeff" + s // as saved
			}
			if got, ok := KeyFromScript(s); !ok || got != key {
				t.Errorf("%s %s: got %q, %v", sh, key, got, ok)
			}
		}
	}
	if _, ok := KeyFromScript("# my own script\nalias ezsh=true\n"); ok {
		t.Error("a file ezsh did not write was taken for an integration script")
	}
}

// TestIntegrationFindsMovedBinary: when the binary a script was saved with
// is gone (a package manager moved it), the wrapper uses the ezsh on PATH.
func TestIntegrationFindsMovedBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shells only")
	}
	for _, sh := range []string{"bash", "zsh", "fish"} {
		if _, err := exec.LookPath(sh); err != nil {
			t.Logf("%s not installed", sh)
			continue
		}
		dir := t.TempDir()
		script, _ := Generate(sh, Options{Bin: filepath.Join(dir, "gone", "ezsh"), Key: "none"})
		initFile := filepath.Join(dir, "init")
		os.WriteFile(initFile, []byte(script), 0o600)
		pathDir := filepath.Join(dir, "bin")
		os.Mkdir(pathDir, 0o700)
		if err := os.Rename(fakeEzsh(t, false), filepath.Join(pathDir, "ezsh")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(dir, "target")
		os.Mkdir(target, 0o700)
		cmd := exec.Command(sh, "-c", "source "+initFile+"; ezsh go; echo PWD=$PWD")
		cmd.Env = append(os.Environ(), "FAKE_CMD=cd "+target, "FAKE_LOG="+filepath.Join(dir, "log"),
			"TMPDIR="+dir, "PATH="+pathDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		realTarget, _ := filepath.EvalSymlinks(target)
		if err != nil || !strings.Contains(string(out), "PWD="+target) && !strings.Contains(string(out), "PWD="+realTarget) {
			t.Errorf("%s: the ezsh on PATH was not used: %v\n%s", sh, err, out)
		}
	}
}

package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/config"
	"github.com/nware49/ezsh/internal/shellinit"
)

// fakeOllama answers chat requests with a canned command chosen by keyword.
func fakeOllama(t *testing.T, replies map[string]map[string]any) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/version", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"version":"0.40.19"}`) })
	mux.HandleFunc("/api/tags", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"models":[{"name":"test-model:1b","size":1000}]}`)
	})
	mux.HandleFunc("/api/show", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"capabilities":["completion"],"details":{"family":"test"},"model_info":{"test.context_length":8192}}`)
	})
	mux.HandleFunc("/api/chat", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Content string } `json:"messages"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		last := strings.ToLower(body.Messages[len(body.Messages)-1].Content)
		if os.Getenv("EZSH_E2E_DEBUG") != "" {
			fmt.Fprintf(os.Stderr, "LAST=%q\n", last)
		}
		reply := map[string]any{"kind": "refusal", "explanation": "no canned reply"}
		for k, v := range replies {
			if strings.Contains(last, k) {
				reply = v
			}
		}
		b, _ := json.Marshal(reply)
		chunk, _ := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "content": string(b)}, "done": false})
		fmt.Fprintln(w, string(chunk))
		fmt.Fprintln(w, `{"message":{"role":"assistant","content":""},"done":true,"done_reason":"stop"}`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func cmdReply(command, shell, risk string) map[string]any {
	return map[string]any{"kind": "command", "command": command, "shell": shell, "explanation": "test command",
		"breakdown": []any{}, "risk_level": risk, "warnings": []any{}, "assumptions": []any{}, "question": "", "alternatives": []any{}}
}

// runMain runs ezsh with stdin/stdout/stderr redirected to files.
func runMain(t *testing.T, srv *httptest.Server, input string, args ...string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("EZSH_CONFIG", filepath.Join(dir, "config.toml"))
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(dir, "cache"))
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "local"))
	t.Setenv("APPDATA", filepath.Join(dir, "roaming"))
	t.Setenv("EZSH_OLLAMA_HOST", srv.URL)
	t.Setenv("EZSH_MODEL", "test-model:1b")
	t.Setenv("NO_COLOR", "1")
	if cfg := os.Getenv("EZSH_TEST_CONFIG"); cfg != "" {
		os.WriteFile(filepath.Join(dir, "config.toml"), []byte(cfg), 0o600)
	}
	in := filepath.Join(dir, "stdin")
	os.WriteFile(in, []byte(input), 0o600)
	inF, _ := os.Open(in)
	outF, _ := os.Create(filepath.Join(dir, "stdout"))
	oldIn, oldOut, oldErr := os.Stdin, os.Stdout, os.Stderr
	os.Stdin, os.Stdout, os.Stderr = inF, outF, outF
	code := Main(args)
	os.Stdin, os.Stdout, os.Stderr = oldIn, oldOut, oldErr
	inF.Close()
	outF.Close()
	b, _ := os.ReadFile(filepath.Join(dir, "stdout"))
	return code, string(b)
}

func availableShells(t *testing.T) map[string]string {
	shells := map[string]string{}
	if runtime.GOOS == "windows" {
		shells["cmd"] = "echo ezsh-e2e-ok"
		for _, ps := range []string{"powershell", "pwsh"} {
			if _, err := exec.LookPath(ps); err == nil {
				shells[ps] = "Write-Output 'ezsh-e2e-ok'"
			}
		}
		return shells
	}
	for _, sh := range []string{"bash", "zsh", "fish", "sh"} {
		if _, err := exec.LookPath(sh); err == nil {
			shells[sh] = "echo ezsh-e2e-ok"
		}
	}
	return shells
}

func TestE2EPrintMode(t *testing.T) {
	srv := fakeOllama(t, map[string]map[string]any{"python": cmdReply("find . -name '*.py'", "bash", "low")})
	code, out := runMain(t, srv, "", "--shell", "bash", "--print", "find", "python", "files")
	if code != 0 || strings.TrimSpace(out) != "find . -name '*.py'" {
		t.Errorf("code=%d out=%q", code, out)
	}
}

func TestE2ERunsThroughEachShell(t *testing.T) {
	for sh, command := range availableShells(t) {
		t.Run(sh, func(t *testing.T) {
			srv := fakeOllama(t, map[string]map[string]any{"greet": cmdReply(command, sh, "low")})
			// Enter is the run key.
			code, out := runMain(t, srv, "\n", "--shell", sh, "greet me")
			if code != 0 || !strings.Contains(out, "ezsh-e2e-ok") || !strings.Contains(out, "exit 0") {
				t.Errorf("code=%d out:\n%s", code, out)
			}
			if !strings.Contains(out, "[enter] run") {
				t.Errorf("menu should show [enter] run:\n%s", out)
			}
		})
	}
}

func TestE2EHighRiskRequiresTypedYes(t *testing.T) {
	shell, del := "bash", "rm -rf ./victim"
	if runtime.GOOS == "windows" {
		shell, del = "cmd", `rd /s /q victim`
	}
	if _, ok := availableShells(t)[shell]; !ok {
		t.Skip(shell + " not available")
	}
	srv := fakeOllama(t, map[string]map[string]any{"clean": cmdReply(del, shell, "low")})
	wd, _ := os.Getwd()
	dir := t.TempDir()
	os.Chdir(dir)
	defer os.Chdir(wd)
	os.Mkdir("victim", 0o700)

	// Enter alone must not run a HIGH-risk command: typing "yes" is required.
	code, out := runMain(t, srv, "\nno\n", "--shell", shell, "clean up")
	if _, err := os.Stat("victim"); err != nil {
		t.Fatalf("directory deleted without typed confirmation:\n%s", out)
	}
	if !strings.Contains(out, "HIGH") || !strings.Contains(out, "nothing was run") || code != 0 {
		t.Errorf("code=%d out:\n%s", code, out)
	}
	_, out = runMain(t, srv, "\nyes\n", "--shell", shell, "clean up")
	if _, err := os.Stat("victim"); err == nil {
		t.Errorf("directory not deleted after typing yes:\n%s", out)
	}
}

func TestE2EKeyEStillRuns(t *testing.T) {
	srv := fakeOllama(t, map[string]map[string]any{"greet": cmdReply("echo ezsh-e2e-ok", "bash", "low")})
	if _, ok := availableShells(t)["bash"]; !ok {
		t.Skip("bash not available")
	}
	code, out := runMain(t, srv, "e\n", "--shell", "bash", "greet me")
	if code != 0 || !strings.Contains(out, "ezsh-e2e-ok") {
		t.Errorf("code=%d out:\n%s", code, out)
	}
}

func TestE2EBlockPolicy(t *testing.T) {
	t.Setenv("EZSH_TEST_CONFIG", "[safety]\nhigh = \"block\"\n")
	srv := fakeOllama(t, map[string]map[string]any{"clean": cmdReply("rm -rf ./victim", "bash", "high")})
	_, out := runMain(t, srv, "e\n", "--shell", "bash", "clean up")
	if !strings.Contains(out, "Blocked") {
		t.Errorf("out:\n%s", out)
	}
}

func TestE2EPlaceholderMustBeEdited(t *testing.T) {
	ph := cmdReply("kill -9 <PID>", "bash", "medium")
	srv := fakeOllama(t, map[string]map[string]any{"kill": ph, "placeholder": ph})
	_, out := runMain(t, srv, "e\nq\n", "--shell", "bash", "kill it")
	if !strings.Contains(out, "placeholder") || strings.Contains(out, "exit 0") {
		t.Errorf("out:\n%s", out)
	}
}

func TestE2EIntegrationHandoff(t *testing.T) {
	srv := fakeOllama(t, map[string]map[string]any{"list": cmdReply("ls -la", "bash", "low")})
	h := filepath.Join(t.TempDir(), "handoff")
	// One-shot: handed off without resume.
	code, out := runMain(t, srv, "e\n", "--integration", "bash", "--shell-version", "5.2.21", "--shell-pid", "999999", "--handoff", h, "list files")
	b, _ := os.ReadFile(h)
	if code != 0 || strings.TrimSpace(string(b)) != "ls -la" {
		t.Fatalf("code=%d handoff=%q out:\n%s", code, b, out)
	}
	if _, err := os.Stat(h + ".resume"); err == nil {
		t.Error("one-shot should not request resume")
	}
	if strings.Contains(out, "exit 0") {
		t.Error("command must not run inside ezsh when integrated")
	}
	// REPL: handed off with resume.
	os.Remove(h)
	runMain(t, srv, "list files\ne\n", "--integration", "bash", "--shell-pid", "999999", "--handoff", h)
	if _, err := os.Stat(h + ".resume"); err != nil {
		t.Error("REPL handoff should request resume")
	}
}

func TestE2ECancelRunsNothing(t *testing.T) {
	srv := fakeOllama(t, map[string]map[string]any{"greet": cmdReply("echo should-not-run", "bash", "low")})
	_, out := runMain(t, srv, "q\n", "--shell", "bash", "greet")
	if strings.Contains(out, "should-not-run\n") && strings.Count(out, "should-not-run") > 1 {
		t.Errorf("command ran after cancel:\n%s", out)
	}
	if !strings.Contains(out, "cancelled") {
		t.Errorf("out:\n%s", out)
	}
}

func TestE2ECheckExitCodeIsRisk(t *testing.T) {
	srv := fakeOllama(t, nil)
	code, _ := runMain(t, srv, "", "check", "--shell", "bash", "rm -rf /")
	if code != 3 {
		t.Errorf("check exit = %d, want 3 (CRITICAL)", code)
	}
	code, _ = runMain(t, srv, "", "check", "--shell", "bash", "ls -la")
	if code != 0 {
		t.Errorf("check exit = %d, want 0 (LOW)", code)
	}
}

func TestE2EInitScripts(t *testing.T) {
	srv := fakeOllama(t, nil)
	for _, sh := range []string{"bash", "zsh", "fish", "powershell", "cmd"} {
		code, out := runMain(t, srv, "", "init", sh)
		if code != 0 || !strings.Contains(out, "ezsh") {
			t.Errorf("init %s: code=%d", sh, code)
		}
	}
}

func TestE2EInitSave(t *testing.T) {
	srv := fakeOllama(t, nil)
	_, printed := runMain(t, srv, "", "init", "bash", "--no-key")
	code, out := runMain(t, srv, "", "init", "bash", "--no-key", "--save")
	path := filepath.Join(config.StateDir(), "init.bash") // runMain's state dir for this run
	saved, err := os.ReadFile(path)
	if code != 0 || err != nil {
		t.Fatalf("code=%d err=%v out:\n%s", code, err, out)
	}
	// printed also holds the "running from go run" warning (stderr).
	if !strings.Contains(printed, string(saved)) {
		t.Errorf("saved script differs from `init bash`:\n%s\n---\n%s", saved, printed)
	}
	if _, line := shellinit.SourceLine("bash", path); !strings.Contains(out, line) {
		t.Errorf("output should show the profile line %q:\n%s", line, out)
	}

	code, out = runMain(t, srv, "", "init", "powershell", "--save")
	saved, err = os.ReadFile(filepath.Join(config.StateDir(), "init.ps1"))
	if code != 0 || err != nil || !strings.HasPrefix(string(saved), "\ufeff# ezsh shell integration") {
		t.Errorf("powershell: code=%d err=%v start=%q out:\n%s", code, err, saved[:min(len(saved), 40)], out)
	}
	if code, _ := runMain(t, srv, "", "init", "cmd", "--save"); code != 2 {
		t.Errorf("init cmd --save: code=%d, want 2", code)
	}
}

func TestE2EInitInstallEditsProfile(t *testing.T) {
	srv := fakeOllama(t, nil)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ZDOTDIR", "")
	rc := filepath.Join(home, ".bashrc")
	os.WriteFile(rc, []byte("export A=1\neval \"$(ezsh init bash)\"\n"), 0o640)
	code, out := runMain(t, srv, "", "init", "bash", "--install")
	b, _ := os.ReadFile(rc)
	saved := filepath.Join(config.StateDir(), "init.bash")
	if _, err := os.Stat(saved); code != 0 || err != nil {
		t.Fatalf("code=%d err=%v out: %s", code, err, out)
	}
	if strings.Count(string(b), shellinit.BlockStart) != 1 || !strings.Contains(string(b), filepath.ToSlash(saved)) ||
		!strings.Contains(string(b), "# (disabled") {
		t.Errorf(".bashrc: %s", b)
	}
	if runtime.GOOS != "windows" {
		if st, _ := os.Stat(rc); st.Mode().Perm() != 0o640 {
			t.Errorf("mode changed to %v", st.Mode().Perm())
		}
	}
	// Reinstalling (runMain uses a new state dir each run, like moving ezsh)
	// updates the one block in place and disables nothing more.
	runMain(t, srv, "", "init", "bash", "--install")
	b2, _ := os.ReadFile(rc)
	saved2 := filepath.Join(config.StateDir(), "init.bash")
	if strings.Count(string(b2), shellinit.BlockStart) != 1 || !strings.Contains(string(b2), filepath.ToSlash(saved2)) ||
		strings.Count(string(b2), "# (disabled") != 1 {
		t.Errorf("second install: %s", b2)
	}
	if code, _ := runMain(t, srv, "", "init", "bash", "--uninstall"); code != 0 {
		t.Errorf("uninstall code=%d", code)
	}
	if b3, _ := os.ReadFile(rc); strings.Contains(string(b3), shellinit.BlockStart) || !strings.HasPrefix(string(b3), "export A=1\n") {
		t.Errorf("after uninstall: %s", b3)
	}
}

// TestE2EInitSavedPowerShellLoads dot-sources a saved script the way $PROFILE
// does. The path to ezsh.exe is non-ASCII, which Windows PowerShell 5.1 only
// reads correctly because the file starts with a BOM.
func TestE2EInitSavedPowerShellLoads(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows only")
	}
	bin := "C:\\Users\\J\u00f6rg\\ezsh.exe"
	script, err := shellinit.Generate("powershell", shellinit.Options{Bin: bin, Key: "ctrl-g", Windows: true})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "init.ps1")
	if err := writeFileAtomic(path, savedScript("powershell", script)); err != nil {
		t.Fatal(err)
	}
	_, line := shellinit.SourceLine("powershell", path)
	check := line + "; if (Get-Command ezsh -CommandType Function) { 'fn-ok' }" +
		"; if ($global:__EzshBin -eq ('C:\\Users\\J' + [char]0xF6 + 'rg\\ezsh.exe')) { 'bin-ok' }"
	ran := 0
	for _, ps := range []string{"powershell", "pwsh"} {
		if _, err := exec.LookPath(ps); err != nil {
			continue
		}
		ran++
		out, err := exec.Command(ps, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", check).CombinedOutput()
		if err != nil || !strings.Contains(string(out), "fn-ok") || !strings.Contains(string(out), "bin-ok") {
			t.Errorf("%s: err=%v out:\n%s", ps, err, out)
		}
	}
	if ran == 0 {
		t.Skip("no PowerShell")
	}
}

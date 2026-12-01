package prompt

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/conversation"
	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/provider"
	"github.com/nware49/ezsh/internal/schema"
)

func testEnv(sh env.Shell, osFam, version, userland string) *env.Environment {
	return &env.Environment{
		OS:           env.OSInfo{Family: osFam, Name: map[string]string{"windows": "Windows 11", "linux": "Ubuntu 24.04", "darwin": "macOS 15.1"}[osFam], Arch: "amd64"},
		Shell:        env.ShellInfo{Name: sh, Family: sh.Family(), Version: version},
		Capabilities: env.Capabilities(sh, version, osFam),
		Userland:     userland,
		CWD:          "/work",
		PathStyle:    "posix",
		Utilities:    []string{"git", "docker"},
	}
}

func TestSystemPromptIsShellSpecific(t *testing.T) {
	cases := []struct {
		e       *env.Environment
		must    []string
		mustNot []string
	}{
		{testEnv(env.PowerShell, "windows", "5.1.19041", "windows"),
			[]string{"Windows PowerShell 5.1", "&& and || do NOT exist", "curl.exe", `"shell": "powershell"`, "Get-ChildItem"},
			[]string{"find . -type f"}},
		{testEnv(env.Pwsh, "windows", "7.4.6", "windows"),
			[]string{"PowerShell 7.4.6", "&& and || are available", "$env:NAME", "Get-NetTCPConnection"},
			[]string{"do NOT exist"}},
		{testEnv(env.Cmd, "windows", "10.0.26100", "windows"),
			[]string{"cmd.exe", "%i", "dir /s /b"},
			[]string{"Get-ChildItem -Recurse -File -Filter"}},
		{testEnv(env.Bash, "darwin", "3.2.57", "bsd"),
			[]string{"Bash 3.2.57", "no associative arrays", "sed -i needs ''", "find . -type f"},
			nil},
		{testEnv(env.Fish, "linux", "3.7.1", "gnu"),
			[]string{"fish syntax", "or $(cmd)", "end"},
			nil},
	}
	for _, c := range cases {
		s := System(c.e)
		for _, m := range c.must {
			if !strings.Contains(s, m) {
				t.Errorf("[%s] prompt missing %q", c.e.Shell.Name, m)
			}
		}
		for _, m := range c.mustNot {
			if strings.Contains(s, m) {
				t.Errorf("[%s] prompt should not contain %q", c.e.Shell.Name, m)
			}
		}
	}
}

func TestWSLAndElevationNotes(t *testing.T) {
	e := testEnv(env.Bash, "linux", "5.2", "gnu")
	e.WSL = &env.WSLInfo{Version: 2, Distro: "Ubuntu", Interop: true}
	e.Elevated = true
	s := System(e)
	for _, m := range []string{"WSL2 (Ubuntu)", "/mnt/c", "do not add sudo"} {
		if !strings.Contains(s, m) {
			t.Errorf("missing %q", m)
		}
	}
}

func TestEnvironmentJSONHasNoSecrets(t *testing.T) {
	e := testEnv(env.Bash, "linux", "5.2", "gnu")
	var m map[string]any
	if err := json.Unmarshal([]byte(EnvironmentJSON(e)), &m); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"os", "shell", "cwd", "utilities"} {
		if _, ok := m[k]; !ok {
			t.Errorf("missing %s", k)
		}
	}
	if strings.Contains(EnvironmentJSON(e), "PATH") {
		t.Error("environment variables must not be sent")
	}
}

func TestExampleMatchesSchema(t *testing.T) {
	for _, sh := range env.AllShells {
		e := testEnv(sh, "linux", "", "gnu")
		ex := example(e)
		js := ex[strings.Index(ex, "{"):]
		r, err := schema.Parse(js)
		if err != nil || r.Kind != schema.KindCommand || r.Shell != string(sh) {
			t.Errorf("%s example invalid: %v %+v", sh, err, r)
		}
	}
}

func TestMessagesIncludeHistoryAndNotes(t *testing.T) {
	conv := conversation.New(5)
	code := 1
	conv.Add(conversation.Turn{Request: "find python files", Response: schema.Compact{Kind: schema.KindCommand, Command: "find . -name '*.py'"},
		Final: "find . -name '*.py' -not -path './venv/*'", Executed: true, ExitCode: &code})
	msgs := Messages(conv, "now only the ones modified this week")
	if len(msgs) != 3 {
		t.Fatalf("len = %d", len(msgs))
	}
	if msgs[0].Role != provider.RoleUser || msgs[1].Role != provider.RoleAssistant || msgs[2].Role != provider.RoleUser {
		t.Errorf("roles: %+v", msgs)
	}
	if !strings.Contains(msgs[1].Content, "venv") {
		t.Errorf("assistant message should carry the edited command: %s", msgs[1].Content)
	}
	if !strings.Contains(msgs[2].Content, "exit code 1") || !strings.HasSuffix(msgs[2].Content, "this week") {
		t.Errorf("last message = %q", msgs[2].Content)
	}
	if got := Messages(nil, "hi"); len(got) != 1 {
		t.Errorf("nil conversation: %+v", got)
	}
}

func TestRepairMessages(t *testing.T) {
	if !strings.Contains(RepairParse(errors.New("invalid JSON")), "ONLY the JSON") {
		t.Error("parse repair")
	}
	if !strings.Contains(RepairIssues(env.PowerShell, []string{"&& unsupported"}), "Windows PowerShell") {
		t.Error("issues repair")
	}
}

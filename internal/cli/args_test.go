package cli

import "testing"

func TestParseArgs(t *testing.T) {
	cases := []struct {
		argv    []string
		sub     string
		request string
		check   func(*Options) bool
	}{
		{[]string{"find", "large", "files"}, "", "find large files", nil},
		{[]string{"init a git repo here"}, "", "init a git repo here", nil},
		{[]string{"--", "init", "a", "repo"}, "", "init a repo", nil},
		{[]string{"init", "bash"}, "init", "bash", nil},
		{[]string{"-p", "codex", "--model=gpt-x", "list", "files"}, "", "list files", func(o *Options) bool { return o.Provider == "codex" && o.Model == "gpt-x" }},
		{[]string{"--integration", "pwsh", "--shell-version", "7.5.0", "--shell-pid", "42", "--handoff", "/tmp/h", "--resume", "--last-exit", "3"}, "", "",
			func(o *Options) bool {
				return o.Integration == "pwsh" && o.ShellPID == 42 && o.Handoff == "/tmp/h" && o.Resume && o.LastExit != nil && *o.LastExit == 3
			}},
		{[]string{"--print", "-s", "bash", "x"}, "", "x", func(o *Options) bool { return o.Print && o.Shell == "bash" }},
		{[]string{"check", "rm", "-rf", "/"}, "check", "rm -rf /", nil},
	}
	for _, c := range cases {
		o, err := ParseArgs(c.argv)
		if err != nil {
			t.Fatalf("%v: %v", c.argv, err)
		}
		if o.Subcommand != c.sub || o.Request() != c.request {
			t.Errorf("%v: sub=%q request=%q", c.argv, o.Subcommand, o.Request())
		}
		if c.check != nil && !c.check(o) {
			t.Errorf("%v: %+v", c.argv, o)
		}
	}
	if _, err := ParseArgs([]string{"--bogus"}); err == nil {
		t.Error("unknown flag accepted")
	}
	if _, err := ParseArgs([]string{"-m"}); err == nil {
		t.Error("missing value accepted")
	}
}

func TestWidgetBufferFromEnv(t *testing.T) {
	t.Setenv("EZSH_WIDGET_BUFFER", "list files by size")
	o, _ := ParseArgs([]string{"--widget", "--handoff", "x"})
	if o.Request() != "list files by size" {
		t.Errorf("request = %q", o.Request())
	}
}

func TestGlobalFlagsAfterSubcommand(t *testing.T) {
	o, _ := ParseArgs([]string{"check", "--shell", "pwsh", "rm", "-rf", "x"})
	if o.Shell != "pwsh" || o.Request() != "rm -rf x" {
		t.Errorf("%+v", o)
	}
	o, _ = ParseArgs([]string{"models", "--provider", "codex", "--set", "m"})
	if o.Provider != "" || len(o.Args) != 4 {
		t.Errorf("models flags should stay with the subcommand: %+v", o)
	}
}

package shellinit

import (
	"strings"
	"testing"
)

func TestInstallBlockAppendsOnceAndReplaces(t *testing.T) {
	b1 := Block("[ -f '/s/init.bash' ] && . '/s/init.bash'")
	out, dis := InstallBlock("export A=1\n", "bash", b1)
	if out != "export A=1\n\n"+b1 || len(dis) != 0 {
		t.Fatalf("append:\n%s", out)
	}
	if again, _ := InstallBlock(out, "bash", b1); again != out {
		t.Errorf("second install changed the file:\n%s", again)
	}
	b2 := Block("[ -f '/t/init.bash' ] && . '/t/init.bash'")
	out2, _ := InstallBlock(out+"alias x=y\n", "bash", b2)
	if strings.Contains(out2, "/s/init.bash") || !strings.Contains(out2, "/t/init.bash") || !strings.HasSuffix(out2, "alias x=y\n") {
		t.Errorf("replace in place:\n%s", out2)
	}
	if strings.Count(out2, BlockStart) != 1 {
		t.Errorf("duplicate block:\n%s", out2)
	}
}

func TestInstallBlockEmptyAndNoTrailingNewline(t *testing.T) {
	b := Block("x")
	if out, _ := InstallBlock("", "zsh", b); out != b {
		t.Errorf("empty: %q", out)
	}
	if out, _ := InstallBlock("a=1", "zsh", b); out != "a=1\n\n"+b {
		t.Errorf("no newline: %q", out)
	}
}

func TestInstallBlockDisablesOldLines(t *testing.T) {
	in := "eval \"$(ezsh init bash)\"\n# eval \"$(ezsh init bash)\" (comment)\nsource '/home/u/.local/state/ezsh/init.bash'\neval \"$(ezsh init zsh)\"\n"
	out, dis := InstallBlock(in, "bash", Block("y"))
	if len(dis) != 2 {
		t.Fatalf("disabled = %q\n%s", dis, out)
	}
	if !strings.Contains(out, disabledPrefix+"eval \"$(ezsh init bash)\"") || strings.Contains(out, disabledPrefix+"eval \"$(ezsh init zsh)\"") {
		t.Errorf("wrong lines disabled:\n%s", out)
	}
	ps := `. "$env:LOCALAPPDATA\ezsh\init.ps1"` + "\r\n" + "Invoke-Expression (& ezsh init powershell | Out-String)\r\n"
	out, dis = InstallBlock(ps, "powershell", Block("z"))
	if len(dis) != 2 || !strings.Contains(out, "\r\n"+BlockStart+"\r\n") {
		t.Errorf("powershell: %q\n%q", dis, out)
	}
}

func TestInstallBlockKeepsBOMFirst(t *testing.T) {
	in := bom + `. "$env:LOCALAPPDATA\ezsh\init.ps1"` + "\r\n"
	out, dis := InstallBlock(in, "powershell", Block("z"))
	if !strings.HasPrefix(out, bom+disabledPrefix) || strings.Count(out, bom) != 1 || len(dis) != 1 {
		t.Errorf("%q %q", out, dis)
	}
	if again, _ := InstallBlock(out, "powershell", Block("z")); again != out {
		t.Errorf("not idempotent with a BOM: %q", again)
	}
}

func TestRemoveBlock(t *testing.T) {
	orig := "export A=1\n"
	installed, _ := InstallBlock(orig, "bash", Block("x"))
	out, found := RemoveBlock(installed + "alias b=c\n")
	if !found || out != orig+"alias b=c\n" {
		t.Errorf("remove: found=%v %q", found, out)
	}
	if _, found := RemoveBlock(orig); found {
		t.Error("found a block that isn't there")
	}
}

func TestGuardedSourceLine(t *testing.T) {
	for sh, want := range map[string]string{
		"bash":       "[ -f '/s/init.bash' ] && . '/s/init.bash'",
		"zsh":        "[ -f '/s/init.zsh' ] && . '/s/init.zsh'",
		"fish":       "test -f '/s/init.fish'; and source '/s/init.fish'",
		"powershell": "if (Test-Path -LiteralPath '/s/init.ps1') { . '/s/init.ps1' }",
	} {
		name, _ := SavedName(sh)
		if got, err := GuardedSourceLine(sh, "/s/"+name); err != nil || got != want {
			t.Errorf("%s: %q %v", sh, got, err)
		}
	}
	if _, err := GuardedSourceLine("cmd", "x"); err == nil {
		t.Error("cmd should be refused")
	}
}

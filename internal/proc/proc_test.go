package proc

import (
	"os"
	"runtime"
	"testing"
)

func TestNormalizeName(t *testing.T) {
	cases := map[string]string{
		`C:\Program Files\PowerShell\7\pwsh.exe`:                    "pwsh",
		`C:\WINDOWS\System32\WindowsPowerShell\v1.0\powershell.exe`: "powershell",
		"/usr/bin/bash": "bash",
		"-zsh":          "zsh",
		"CMD.EXE":       "cmd",
		"fish":          "fish",
	}
	for in, want := range cases {
		if got := NormalizeName(in); got != want {
			t.Errorf("NormalizeName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestGetSelf(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("unsupported platform")
	}
	info, err := Get(os.Getpid())
	if err != nil {
		t.Fatalf("Get(self): %v", err)
	}
	if info.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d", info.PID, os.Getpid())
	}
	if info.PPID != os.Getppid() {
		t.Errorf("PPID = %d, want %d", info.PPID, os.Getppid())
	}
	if info.BaseName() == "" {
		t.Error("empty base name")
	}
}

func TestDescendantsOfParentIncludesSelf(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" && runtime.GOOS != "windows" {
		t.Skip("unsupported platform")
	}
	ds, err := Descendants(os.Getppid())
	if err != nil {
		t.Fatalf("Descendants: %v", err)
	}
	found := false
	for _, d := range ds {
		if d == os.Getpid() {
			found = true
		}
	}
	if !found {
		t.Errorf("own PID not among descendants of parent")
	}
}

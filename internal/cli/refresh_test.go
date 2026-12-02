package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/shellinit"
)

func TestRefreshSavedScripts(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	t.Setenv("LOCALAPPDATA", dir)
	state := filepath.Join(dir, "ezsh")
	windows := runtime.GOOS == "windows"
	oldBin, newBin := filepath.Join(dir, "old", "ezsh"), filepath.Join(dir, "new", "ezsh")

	// bash was saved by an older ezsh elsewhere, with a custom key; fish is
	// already current; zsh's file is not one ezsh wrote.
	old, _ := shellinit.Generate("bash", shellinit.Options{Bin: oldBin, Key: "alt-e", Windows: windows})
	current, _ := shellinit.Generate("fish", shellinit.Options{Bin: newBin, Key: "ctrl-g", Windows: windows})
	foreign := "# not ezsh\n"
	for name, content := range map[string]string{"init.bash": old, "init.fish": current, "init.zsh": foreign} {
		if err := writeFileAtomic(filepath.Join(state, name), []byte(content)); err != nil {
			t.Fatal(err)
		}
	}

	got, err := refreshSavedScripts(newBin)
	if err != nil || len(got) != 1 || filepath.Base(got[0]) != "init.bash" {
		t.Fatalf("refreshed %v, %v; want only init.bash", got, err)
	}
	b, _ := os.ReadFile(filepath.Join(state, "init.bash"))
	want, _ := shellinit.Generate("bash", shellinit.Options{Bin: newBin, Key: "alt-e", Windows: windows})
	if string(b) != want {
		t.Errorf("init.bash not rewritten for the new binary with its key:\n%s", b)
	}
	if b, _ := os.ReadFile(filepath.Join(state, "init.zsh")); string(b) != foreign {
		t.Errorf("a file ezsh did not write was changed: %q", b)
	}
	if _, err := os.Stat(filepath.Join(state, "init.ps1")); err == nil {
		t.Error("a script that was never saved was created")
	}
	if got, _ := refreshSavedScripts(newBin); len(got) != 0 {
		t.Errorf("second run rewrote %v", got)
	}
	// A `go run` or test binary must never take over the saved scripts.
	for _, bin := range []string{filepath.Join(os.TempDir(), "go-build123", "b001", "exe", "ezsh"), filepath.Join(dir, "cli.test"), "ezsh"} {
		if got, _ := refreshSavedScripts(bin); len(got) != 0 {
			t.Errorf("%s rewrote %v", bin, got)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(state, "init.bash")); !strings.Contains(string(b), newBin) {
		t.Error("init.bash lost the installed path")
	}
}

package eval

import (
	"context"
	"os/exec"
	"runtime"
	"testing"

	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/safety"
)

// TestCorpusCommandsPassValidation checks that every expected command is
// accepted by ezsh's validator for its shell and gets the expected risk.
// This guards against false positives (good commands flagged as broken or
// as riskier than they are) as rules evolve.
func TestCorpusCommandsPassValidation(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Cases) < 30 {
		t.Fatalf("corpus too small: %d", len(c.Cases))
	}
	checked := 0
	for _, sh := range Shells {
		e := Environment(sh)
		native := false
		bin := map[env.Shell]string{env.Bash: "bash", env.Zsh: "zsh", env.Fish: "fish", env.Pwsh: "pwsh", env.PowerShell: "powershell"}[sh]
		if p, err := exec.LookPath(bin); err == nil && bin != "" {
			// PowerShell syntax is only checked where it is installed (Windows CI).
			if sh.Family() != env.FamilyPowerShell || runtime.GOOS == "windows" {
				e.Shell.Path, native = p, true
			}
		}
		v := safety.NewValidator(e, native)
		for _, tc := range c.Cases {
			cmd, ok := tc.Command(sh)
			if !ok {
				continue
			}
			checked++
			want, _ := safety.ParseRisk(tc.Risk)
			comp := v.Compat(cmd)
			syn := v.Syntax(context.Background(), cmd)
			a := safety.Analyze(cmd, safety.ContextFrom(e))
			for _, i := range append(comp, syn...) {
				if i.Severity == safety.Error {
					t.Errorf("[%s] %s: %q flagged: %s (%s)", sh, tc.ID, cmd, i.Message, i.Code)
				}
			}
			if ph := safety.FindPlaceholder(cmd, sh); ph != "" {
				t.Errorf("[%s] %s: placeholder %s", sh, tc.ID, ph)
			}
			if a.RuleRisk != want {
				t.Errorf("[%s] %s: %q risk %s, want %s (%v)", sh, tc.ID, cmd, a.RuleRisk, want, a.Reasons())
			}
		}
	}
	t.Logf("checked %d commands across %d shells", checked, len(Shells))
}

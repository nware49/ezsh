// Package safety independently analyses commands and classifies their risk.
//
// The model's self-reported risk is advisory only: the final level is the
// maximum of the model's rating and this package's rule-based rating, so a
// model can raise the level but never lower it. A command is LOW only when
// every part of it is positively known to be read-only; anything ezsh cannot
// verify is at least MEDIUM; code ezsh cannot see (eval of variables, encoded
// commands, computed command names) is HIGH.
//
// This is a safety net for human review, not a sandbox or security boundary.
package safety

import (
	"fmt"
	"sort"
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// Risk is an ordered risk level.
type Risk int

// Risk levels.
const (
	Low Risk = iota
	Medium
	High
	Critical
)

// String returns the upper-case label.
func (r Risk) String() string {
	switch r {
	case Low:
		return "LOW"
	case Medium:
		return "MEDIUM"
	case High:
		return "HIGH"
	case Critical:
		return "CRITICAL"
	}
	return "UNKNOWN"
}

// Key returns the lower-case config key ("low", "medium", ...).
func (r Risk) Key() string { return strings.ToLower(r.String()) }

// ParseRisk parses a model-reported level.
func ParseRisk(s string) (Risk, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "low", "safe", "none", "read-only", "readonly":
		return Low, true
	case "medium", "moderate", "med":
		return Medium, true
	case "high", "dangerous":
		return High, true
	case "critical", "severe", "extreme":
		return Critical, true
	}
	return Low, false
}

// Finding is one reason a command received its risk level.
type Finding struct {
	Rule     string `json:"rule"`
	Risk     Risk   `json:"risk"`
	Reason   string `json:"reason"`
	Fragment string `json:"fragment,omitempty"`
}

// Assessment is the result of analysing one command.
type Assessment struct {
	// Risk is the final level: max(RuleRisk, ModelRisk).
	Risk Risk
	// RuleRisk is ezsh's independent rating.
	RuleRisk Risk
	// ModelRisk is what the model claimed (valid when ModelKnown).
	ModelRisk  Risk
	ModelKnown bool
	// Findings explain RuleRisk, most severe first.
	Findings []Finding
	// ReadOnly is true when every command was verified read-only.
	ReadOnly bool
	// SessionChange is true when the command changes shell state (cd, export,
	// $env:, set ...) that only persists when run in the user's own shell.
	SessionChange bool
	// Commands lists the command names that would run (as written).
	Commands []string
	// CommandFamilies records which shell dialect each command was found in
	// (nested code such as powershell -Command "..." has its own dialect).
	CommandFamilies map[string]env.Family
	// Note explains analysis limits (e.g. a parse problem).
	Note string
}

// Context describes where the command will run.
type Context struct {
	Shell env.Shell
	// OS is "windows", "linux", "darwin", ...
	OS   string
	Cwd  string
	Home string
}

// ContextFrom builds a Context from a detected environment.
func ContextFrom(e *env.Environment) Context {
	return Context{Shell: e.Shell.Name, OS: e.OS.Family, Cwd: e.CWD, Home: e.Home}
}

// WithModel combines an assessment with the model's self-reported level.
func (a Assessment) WithModel(level string) Assessment {
	if r, ok := ParseRisk(level); ok {
		a.ModelRisk, a.ModelKnown = r, true
		if r > a.Risk {
			a.Risk = r
		}
	}
	return a
}

// Reasons returns human-readable reasons, most severe first, de-duplicated.
func (a Assessment) Reasons() []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range a.Findings {
		if seen[f.Reason] {
			continue
		}
		seen[f.Reason] = true
		out = append(out, f.Reason)
	}
	return out
}

// Summary is a short label such as "HIGH — deletes files recursively".
func (a Assessment) Summary() string {
	rs := a.Reasons()
	if len(rs) == 0 {
		if a.ReadOnly {
			return a.Risk.String() + " — read-only"
		}
		return a.Risk.String()
	}
	return fmt.Sprintf("%s — %s", a.Risk, rs[0])
}

func (a *Assessment) finish() {
	sort.SliceStable(a.Findings, func(i, j int) bool { return a.Findings[i].Risk > a.Findings[j].Risk })
	a.RuleRisk = Low
	for _, f := range a.Findings {
		if f.Risk > a.RuleRisk {
			a.RuleRisk = f.Risk
		}
	}
	if !a.ReadOnly && a.RuleRisk < Medium {
		a.RuleRisk = Medium
	}
	a.Risk = a.RuleRisk
	if a.ModelKnown && a.ModelRisk > a.Risk {
		a.Risk = a.ModelRisk
	}
	sort.Strings(a.Commands)
}

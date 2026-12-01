package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestJSONSchemaIsValidJSON(t *testing.T) {
	var v map[string]any
	if err := json.Unmarshal(JSONSchema(), &v); err != nil {
		t.Fatal(err)
	}
	req := v["required"].([]any)
	props := v["properties"].(map[string]any)
	if len(req) != len(props) {
		t.Errorf("strict mode requires every property to be required: %d vs %d", len(req), len(props))
	}
}

func TestParseVariants(t *testing.T) {
	full := `{"kind":"command","command":"Get-ChildItem -Recurse -Filter *.py","shell":"pwsh","explanation":"Finds .py files.","breakdown":[{"part":"-Recurse","meaning":"subfolders"}],"risk_level":"low","warnings":[],"assumptions":[],"question":"","alternatives":[]}`
	cases := map[string]string{
		"plain":          full,
		"fenced":         "```json\n" + full + "\n```",
		"prose around":   "Sure! Here is the command:\n" + full + "\nLet me know if you need more.",
		"bom whitespace": "\ufeff  \n" + full + "\n",
	}
	for name, in := range cases {
		r, err := Parse(in)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if r.Kind != KindCommand || r.Command != "Get-ChildItem -Recurse -Filter *.py" || r.RiskLevel != "low" || len(r.Breakdown) != 1 {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

func TestParseLooseShapes(t *testing.T) {
	r, err := Parse(`{"type":"command","cmd":"ls -la","risk":"LOW","warnings":"none really","alternatives":["ls -l"],"breakdown":"x"}`)
	if err != nil {
		t.Fatal(err)
	}
	if r.Kind != KindCommand || r.Command != "ls -la" || r.RiskLevel != "low" {
		t.Errorf("synonyms not mapped: %+v", r)
	}
	if len(r.Warnings) != 1 || len(r.Alternatives) != 1 || r.Alternatives[0].Command != "ls -l" {
		t.Errorf("loose arrays not repaired: %+v", r)
	}
}

func TestParseCommandAsLines(t *testing.T) {
	r, err := Parse(`{"kind":"command","command":["Get-ChildItem -Recurse -File |","    Where-Object { $_.Length -gt 100MB }"]}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Command, "\n") {
		t.Errorf("lines not joined: %q", r.Command)
	}
}

func TestParseInfersKind(t *testing.T) {
	r, _ := Parse(`{"question":"Which directory?"}`)
	if r == nil || r.Kind != KindClarification {
		t.Errorf("want clarification, got %+v", r)
	}
	r, _ = Parse(`{"kind":"clarification","explanation":"Do you mean files or folders?"}`)
	if r == nil || r.Question != "Do you mean files or folders?" {
		t.Errorf("question not filled from explanation: %+v", r)
	}
}

func TestParseFailures(t *testing.T) {
	for _, in := range []string{"", "just run ls", `{"foo": 1}`, `{"kind": "command", "command": "ls"`} {
		if r, err := Parse(in); err == nil {
			t.Errorf("Parse(%q) succeeded: %+v", in, r)
		}
	}
}

func TestBracesInsideStrings(t *testing.T) {
	in := `Here: {"kind":"command","command":"Get-ChildItem | Where-Object { $_.Length -gt 1MB }","explanation":"a } b"} trailing {`
	r, err := Parse(in)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(r.Command, "1MB }") {
		t.Errorf("command = %q", r.Command)
	}
}

func TestCleanCommand(t *testing.T) {
	cases := map[string]string{
		"```bash\nls -la\n```":         "ls -la",
		"`ls -la`":                     "ls -la",
		"$ ls -la":                     "ls -la",
		`PS C:\Users\dev> Get-Process`: "Get-Process",
		"  git status \n":              "git status",
		"echo `date`":                  "echo `date`",
	}
	for in, want := range cases {
		if got := CleanCommand(in); got != want {
			t.Errorf("CleanCommand(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAlternativesDeduplicated(t *testing.T) {
	r, _ := Parse(`{"kind":"command","command":"ls","alternatives":[{"command":"ls","explanation":"same"},{"command":"","explanation":"empty"},{"command":"dir","explanation":"other"}]}`)
	if len(r.Alternatives) != 1 || r.Alternatives[0].Command != "dir" {
		t.Errorf("alternatives = %+v", r.Alternatives)
	}
}

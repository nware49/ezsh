package env

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nware49/ezsh/internal/proc"
)

type fixtureExpect struct {
	Shell            string          `json:"shell"`
	Variant          *string         `json:"variant"`
	Version          *string         `json:"version"`
	DetectedBy       string          `json:"detected_by"`
	Family           string          `json:"family"`
	Path             string          `json:"path"`
	PID              int             `json:"pid"`
	Integration      string          `json:"integration"`
	OSFamily         string          `json:"os_family"`
	OSName           string          `json:"os_name"`
	Distro           string          `json:"distro"`
	WSLVersion       *int            `json:"wsl_version"`
	WSLInterop       *bool           `json:"wsl_interop"`
	WSLDistro        string          `json:"wsl_distro"`
	Terminal         *string         `json:"terminal"`
	Multiplexer      string          `json:"multiplexer"`
	Userland         string          `json:"userland"`
	PathStyle        string          `json:"path_style"`
	Elevated         *bool           `json:"elevated"`
	UtilitiesInclude []string        `json:"utilities_include"`
	UtilitiesExclude []string        `json:"utilities_exclude"`
	Caps             map[string]bool `json:"caps"`
	RanEmpty         bool            `json:"ran_empty"`
}

type fixture struct {
	Probe   FakeProbe     `json:"probe"`
	Options Options       `json:"options"`
	Expect  fixtureExpect `json:"expect"`
}

func TestDetectFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil || len(files) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	for _, f := range files {
		f := f
		t.Run(strings.TrimSuffix(filepath.Base(f), ".json"), func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx fixture
			dec := json.NewDecoder(strings.NewReader(string(b)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&fx); err != nil {
				t.Fatalf("decode fixture: %v", err)
			}
			e := Detect(context.Background(), &fx.Probe, fx.Options)
			x := fx.Expect
			check := func(name, got, want string) {
				t.Helper()
				if want != "" && got != want {
					t.Errorf("%s = %q, want %q (notes: %v)", name, got, want, e.Notes)
				}
			}
			check("shell", string(e.Shell.Name), x.Shell)
			if x.Variant != nil {
				check("variant", e.Shell.Variant, *x.Variant)
			}
			if x.Version != nil && e.Shell.Version != *x.Version {
				t.Errorf("version = %q, want %q (notes: %v)", e.Shell.Version, *x.Version, e.Notes)
			}
			check("detected_by", e.Shell.DetectedBy, x.DetectedBy)
			check("family", string(e.Shell.Family), x.Family)
			check("path", e.Shell.Path, x.Path)
			check("integration", e.Integration, x.Integration)
			if x.PID != 0 && e.Shell.PID != x.PID {
				t.Errorf("pid = %d, want %d", e.Shell.PID, x.PID)
			}
			check("os_family", e.OS.Family, x.OSFamily)
			check("os_name", e.OS.Name, x.OSName)
			check("distro", e.OS.DistroID, x.Distro)
			if x.WSLVersion != nil {
				got := 0
				if e.WSL != nil {
					got = e.WSL.Version
				}
				if got != *x.WSLVersion {
					t.Errorf("wsl version = %d, want %d", got, *x.WSLVersion)
				}
			}
			if x.WSLInterop != nil && (e.WSL == nil || e.WSL.Interop != *x.WSLInterop) {
				t.Errorf("wsl interop mismatch: %+v", e.WSL)
			}
			if x.WSLDistro != "" && (e.WSL == nil || e.WSL.Distro != x.WSLDistro) {
				t.Errorf("wsl distro mismatch: %+v", e.WSL)
			}
			if x.Terminal != nil && e.Terminal.Name != *x.Terminal {
				t.Errorf("terminal = %q, want %q", e.Terminal.Name, *x.Terminal)
			}
			check("multiplexer", e.Terminal.Multiplexer, x.Multiplexer)
			check("userland", e.Userland, x.Userland)
			check("path_style", e.PathStyle, x.PathStyle)
			if x.Elevated != nil && e.Elevated != *x.Elevated {
				t.Errorf("elevated = %v", e.Elevated)
			}
			for _, u := range x.UtilitiesInclude {
				if !e.HasUtility(u) {
					t.Errorf("utility %q missing from %v", u, e.Utilities)
				}
			}
			for _, u := range x.UtilitiesExclude {
				if e.HasUtility(u) {
					t.Errorf("utility %q should not be listed: %v", u, e.Utilities)
				}
			}
			for k, v := range x.Caps {
				if e.Capabilities[k] != v {
					t.Errorf("capability %s = %v, want %v", k, e.Capabilities[k], v)
				}
			}
			if x.RanEmpty && len(fx.Probe.Ran) > 0 {
				t.Errorf("expected no commands to run, ran %v", fx.Probe.Ran)
			}
		})
	}
}

func TestVersionCacheAvoidsSecondProbe(t *testing.T) {
	p := &FakeProbe{
		OS: "windows", Parent: 50,
		Procs:    []proc.Info{{PID: 50, PPID: 1, Name: "pwsh.exe", Exe: `C:\pwsh\pwsh.exe`}},
		Commands: map[string]string{"pwsh --version": "PowerShell 7.4.1"},
	}
	cache := LoadVersionCache(filepath.Join(t.TempDir(), "v.json"))
	e1 := Detect(context.Background(), p, Options{Cache: cache})
	e2 := Detect(context.Background(), p, Options{Cache: cache})
	if e1.Shell.Version != "7.4.1" || e2.Shell.Version != "7.4.1" {
		t.Fatalf("versions %q %q", e1.Shell.Version, e2.Shell.Version)
	}
	if len(p.Ran) != 1 {
		t.Errorf("expected exactly one version probe, got %v", p.Ran)
	}
}

func TestParseShell(t *testing.T) {
	cases := map[string]Shell{
		"bash": Bash, "ZSH": Zsh, "fish": Fish, "dash": Sh, "pwsh.exe": Pwsh,
		"powershell": PowerShell, "cmd": Cmd, "nu": Unknown,
	}
	for in, want := range cases {
		if got, _ := ParseShell(in); got != want {
			t.Errorf("ParseShell(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestVersionAtLeast(t *testing.T) {
	cases := []struct {
		v     string
		ma    int
		mi    int
		want  bool
		unkwn bool
	}{
		{"7.4.6", 7, 0, true, false},
		{"5.1.19041", 7, 0, false, true},
		{"3.2.57", 4, 0, false, true},
		{"3.10.0", 3, 4, true, false},
		{"", 4, 0, true, true},
		{"", 4, 0, false, false},
	}
	for _, c := range cases {
		if got := VersionAtLeast(c.v, c.ma, c.mi, c.unkwn); got != c.want {
			t.Errorf("VersionAtLeast(%q,%d,%d) = %v", c.v, c.ma, c.mi, got)
		}
	}
}

func TestSummaryLabels(t *testing.T) {
	e := &Environment{
		OS:    OSInfo{Family: "linux", Name: "Ubuntu 24.04.1 LTS"},
		Shell: ShellInfo{Name: Bash, Version: "5.2.21"},
		WSL:   &WSLInfo{Version: 2},
	}
	if got := e.Summary(); got != "bash 5.2 · Ubuntu 24.04.1 LTS (WSL2)" {
		t.Errorf("Summary = %q", got)
	}
}

func TestWSLHostIP(t *testing.T) {
	p := &FakeProbe{Files: map[string]string{"/proc/net/route": "Iface\tDestination\tGateway \tFlags\tRefCnt\tUse\tMetric\tMask\t\tMTU\tWindow\tIRTT\neth0\t00000000\t0100A8C0\t0003\t0\t0\t0\t00000000\t0\t0\t0\neth0\t0000A8C0\t00000000\t0001\t0\t0\t0\t00F0FFFF\t0\t0\t0\n"}}
	if got := WSLHostIP(p); got != "192.168.0.1" {
		t.Errorf("WSLHostIP = %q", got)
	}
	if WSLHostIP(&FakeProbe{}) != "" {
		t.Error("expected empty without route table")
	}
}

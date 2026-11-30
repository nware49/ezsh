package safety

import "strings"

// POSIX-style option helpers. Options end at "--".

// shortFlag reports whether any "-abc" cluster contains one of letters.
func shortFlag(args []string, letters string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if len(a) > 1 && a[0] == '-' && a[1] != '-' && !isNumber(a[1:]) {
			if strings.ContainsAny(a[1:], letters) {
				return true
			}
		}
	}
	return false
}

// longFlag reports "--name" or "--name=value" for any name.
func longFlag(args []string, names ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		if !strings.HasPrefix(a, "--") {
			continue
		}
		n := strings.TrimPrefix(a, "--")
		if i := strings.IndexByte(n, '='); i >= 0 {
			n = n[:i]
		}
		for _, want := range names {
			if n == want {
				return true
			}
		}
	}
	return false
}

func flag(args []string, letters string, longs ...string) bool {
	return shortFlag(args, letters) || longFlag(args, longs...)
}

// exactArg reports an argument equal to one of want (before "--").
func exactArg(args []string, want ...string) bool {
	for _, a := range args {
		if a == "--" {
			return false
		}
		for _, w := range want {
			if a == w {
				return true
			}
		}
	}
	return false
}

// argPrefix reports an argument starting with one of the prefixes.
func argPrefix(args []string, prefixes ...string) bool {
	for _, a := range args {
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				return true
			}
		}
	}
	return false
}

// positionals returns non-option arguments.
func positionals(args []string) []string {
	var out []string
	ended := false
	for _, a := range args {
		if !ended && a == "--" {
			ended = true
			continue
		}
		if !ended && len(a) > 1 && a[0] == '-' && !isNumber(a[1:]) {
			continue
		}
		out = append(out, a)
	}
	return out
}

func firstPositional(args []string) string {
	p := positionals(args)
	if len(p) == 0 {
		return ""
	}
	return p[0]
}

func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}

// valueAfter returns the argument after the first occurrence of any flag.
func valueAfter(args []string, flags ...string) (string, bool) {
	for i, a := range args {
		for _, f := range flags {
			if a == f && i+1 < len(args) {
				return args[i+1], true
			}
			if strings.HasPrefix(a, f+"=") {
				return a[len(f)+1:], true
			}
		}
	}
	return "", false
}

// --- PowerShell parameters ---------------------------------------------------------

// psParam reports a parameter matching name (case-insensitive; PowerShell
// accepts any unambiguous prefix, and we treat every prefix as a match to err
// on the side of caution). Aliases may be given as extra names.
func psParam(args []string, names ...string) bool {
	for _, a := range args {
		if !strings.HasPrefix(a, "-") || len(a) < 2 {
			continue
		}
		p := strings.ToLower(a[1:])
		if i := strings.IndexByte(p, ':'); i >= 0 {
			if strings.EqualFold(p[i+1:], "$false") {
				continue
			}
			p = p[:i]
		}
		for _, n := range names {
			n = strings.ToLower(n)
			if p == n || len(p) >= 1 && strings.HasPrefix(n, p) && len(p) >= minPrefix(n) {
				return true
			}
		}
	}
	return false
}

// minPrefix is how many characters of a parameter we require before treating
// a prefix as a match; one letter for distinctive names, more for common ones.
func minPrefix(n string) int {
	switch n {
	case "force", "filter", "file", "filepath":
		return 2
	}
	return 1
}

// psValue returns the value given to a parameter (-Name value or -Name:value).
func psValue(args []string, names ...string) (string, bool) {
	for i, a := range args {
		if !strings.HasPrefix(a, "-") {
			continue
		}
		p := strings.ToLower(a[1:])
		val := ""
		hasColon := false
		if j := strings.IndexByte(p, ':'); j >= 0 {
			val, p, hasColon = a[j+2:], p[:j], true
		}
		for _, n := range names {
			n = strings.ToLower(n)
			if p == n || strings.HasPrefix(n, p) && len(p) >= 2 {
				if hasColon {
					return val, true
				}
				if i+1 < len(args) {
					return args[i+1], true
				}
				return "", true
			}
		}
	}
	return "", false
}

// psPositionals returns arguments that are not parameters (conservatively
// including values of parameters, which is fine for path checks).
func psPositionals(args []string) []string {
	var out []string
	for _, a := range args {
		if strings.HasPrefix(a, "-") && len(a) > 1 && !isNumber(a[1:]) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// --- CMD switches -------------------------------------------------------------------

// cmdSwitch reports /x or -x (case-insensitive), also /x:value.
func cmdSwitch(args []string, names ...string) bool {
	for _, a := range args {
		if len(a) < 2 || a[0] != '/' && a[0] != '-' {
			continue
		}
		s := strings.ToLower(a[1:])
		if i := strings.IndexByte(s, ':'); i >= 0 {
			s = s[:i]
		}
		for _, n := range names {
			if s == strings.ToLower(n) {
				return true
			}
		}
	}
	return false
}

func cmdPositionals(args []string) []string {
	var out []string
	for _, a := range args {
		if len(a) >= 2 && a[0] == '/' && !strings.Contains(a[1:], "/") && !strings.Contains(a[1:], `\`) && len(a) <= 12 {
			continue
		}
		out = append(out, a)
	}
	return out
}

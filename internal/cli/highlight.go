package cli

import (
	"strings"

	"github.com/nware49/ezsh/internal/env"
)

// highlight colors a shell command using only the 16 standard ANSI colors,
// so it follows the user's terminal theme (light or dark). It understands
// the lexical basics of each dialect: command position, flags, strings,
// variables, operators and comments. It is deliberately small; it never
// changes the text, only wraps parts in color codes.
func highlight(src string, sh env.Shell, style func(code, s string) string) string {
	fam := sh.Family()
	var out strings.Builder
	cmdPos := true // next word is a command name
	// Within a PowerShell hashtable, a new entry starts with a key, not a
	// command. A nested script block or array expression has its own context.
	var psGroups []byte // '@' for a hashtable, '{' or '(' for a nested group
	inHashtable := func() bool { return len(psGroups) > 0 && psGroups[len(psGroups)-1] == '@' }
	i := 0
	emit := func(code, s string) {
		if code == "" {
			out.WriteString(s)
		} else {
			out.WriteString(style(code, s))
		}
	}
	isSpace := func(c byte) bool { return c == ' ' || c == '\t' || c == '\r' }
	for i < len(src) {
		c := src[i]
		switch {
		case c == '\n':
			out.WriteByte(c)
			i++
			if !inHashtable() && (fam != env.FamilyPowerShell || !strings.HasSuffix(strings.TrimRight(out.String(), " \n"), "|")) {
				cmdPos = true
			}
		case isSpace(c):
			out.WriteByte(c)
			i++
		case c == '#' && fam != env.FamilyCmd && (i == 0 || isSpace(src[i-1]) || src[i-1] == '\n'):
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = len(src) - i
			}
			emit("2", src[i:i+j])
			i += j
		case fam == env.FamilyCmd && cmdPos && (strings.HasPrefix(strings.ToLower(src[i:]), "rem ") || strings.HasPrefix(src[i:], "::")):
			j := strings.IndexByte(src[i:], '\n')
			if j < 0 {
				j = len(src) - i
			}
			emit("2", src[i:i+j])
			i += j
		case c == '|' || c == ';' || c == '&' || (c == '>' || c == '<') || (c >= '0' && c <= '9' && i+1 < len(src) && src[i+1] == '>' && (i == 0 || isSpace(src[i-1]))):
			j := i + 1
			for j < len(src) && strings.IndexByte("|&;<>0123456789", src[j]) >= 0 && j-i < 4 {
				if src[j] >= '0' && src[j] <= '9' && src[j-1] != '&' && src[j-1] != '>' {
					break
				}
				j++
			}
			op := src[i:j]
			emit("33", op)
			i = j
			if !strings.ContainsAny(op, "<>") {
				cmdPos = op != ";" || !inHashtable()
			}
		case fam == env.FamilyPowerShell && psGroupOpener(src, i):
			open := src[i+1]
			out.WriteString(src[i : i+2])
			i += 2
			if open == '{' {
				psGroups = append(psGroups, '@')
			} else if len(psGroups) > 0 {
				psGroups = append(psGroups, open)
			}
			cmdPos = open == '('
		case c == '(' || c == ')' || c == '{' || c == '}':
			out.WriteByte(c)
			i++
			if c == '(' || c == '{' {
				cmdPos = true
				if len(psGroups) > 0 {
					psGroups = append(psGroups, c)
				}
			} else if n := len(psGroups); n > 0 {
				open := psGroups[n-1]
				if c == ')' && open == '(' || c == '}' && (open == '{' || open == '@') {
					psGroups = psGroups[:n-1]
				}
			}
		default:
			j, word := readWord(src, i, fam)
			switch {
			case cmdPos:
				code := "1;34"
				if fam == env.FamilyPowerShell && strings.Contains(word, "-") && !strings.HasPrefix(word, "-") {
					code = "1;36"
				}
				if strings.HasPrefix(word, "$") || strings.HasPrefix(word, "%") || strings.HasPrefix(word, "\"") || strings.HasPrefix(word, "'") || strings.HasPrefix(word, "[") {
					emitWord(&out, word, fam, style)
				} else {
					emit(code, word)
				}
				lw := strings.ToLower(word)
				// keywords that are followed by another command
				cmdPos = lw == "sudo" || lw == "then" || lw == "do" || lw == "else" || lw == "time" || lw == "nohup" || lw == "exec" ||
					lw == "if" && fam != env.FamilyPowerShell || lw == "not" || lw == "and" || lw == "or" || lw == "call" || lw == "@echo"
			default:
				emitWord(&out, word, fam, style)
			}
			i = j
		}
	}
	return out.String()
}

func psGroupOpener(src string, i int) bool {
	return src[i] == '@' && i+1 < len(src) && (src[i+1] == '{' || src[i+1] == '(')
}

// readWord returns the end of the word starting at i (respecting quotes).
func readWord(src string, i int, fam env.Family) (int, string) {
	j := i
	for j < len(src) {
		c := src[j]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '|' || c == ';' || c == '&' || c == '>' || c == '<' || c == ')' || c == '}' {
			break
		}
		// Split off an array or hashtable opener after an assignment or comma.
		if fam == env.FamilyPowerShell && j > i && (src[j-1] == '=' || src[j-1] == ',') && psGroupOpener(src, j) {
			break
		}
		if c == '(' || c == '{' {
			if j == i {
				break
			}
			if fam != env.FamilyCmd && src[j-1] != '$' && src[j-1] != '@' {
				break
			}
		}
		switch {
		case c == '"' || c == '\'' && fam != env.FamilyCmd:
			q := c
			j++
			for j < len(src) && src[j] != q {
				if (src[j] == '\\' && fam != env.FamilyPowerShell && fam != env.FamilyCmd || src[j] == '`' && fam == env.FamilyPowerShell) && q == '"' {
					j++
				}
				j++
			}
			if j < len(src) {
				j++
			}
			continue
		case c == '\\' && fam != env.FamilyCmd && fam != env.FamilyPowerShell && j+1 < len(src):
			j += 2
			continue
		case c == '$' && j+1 < len(src) && (src[j+1] == '(' || src[j+1] == '{'):
			// $(...) / ${...}: include the balanced group
			open, close := src[j+1], byte(')')
			if open == '{' {
				close = '}'
			}
			depth := 0
			j++
			for j < len(src) {
				if src[j] == open {
					depth++
				} else if src[j] == close {
					depth--
					if depth == 0 {
						j++
						break
					}
				}
				j++
			}
			continue
		}
		j++
	}
	if j == i {
		j = i + 1
	}
	return j, src[i:j]
}

// emitWord colors an argument: flags, strings, variables.
func emitWord(out *strings.Builder, w string, fam env.Family, style func(code, s string) string) {
	switch {
	case strings.HasPrefix(w, "-") && len(w) > 1 || fam == env.FamilyCmd && strings.HasPrefix(w, "/") && len(w) <= 12 && !strings.Contains(w[1:], "/"):
		out.WriteString(style("36", w))
	case strings.HasPrefix(w, "'") || strings.HasPrefix(w, "\""):
		out.WriteString(style("32", w))
	case strings.HasPrefix(w, "$") || fam == env.FamilyCmd && (strings.HasPrefix(w, "%") || strings.HasPrefix(w, "!")):
		out.WriteString(style("35", w))
	default:
		// color embedded variables inside plain words
		if idx := strings.IndexAny(w, "$%"); idx > 0 && (w[idx] == '$' || fam == env.FamilyCmd) {
			out.WriteString(w[:idx])
			out.WriteString(style("35", w[idx:]))
			return
		}
		out.WriteString(w)
	}
}

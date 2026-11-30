package cli

import (
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode/utf16"
)

// CopyToClipboard copies text using the best mechanism for the platform and
// returns a short description of how it was copied.
//
//   - Windows: the Win32 clipboard API (Unicode).
//   - WSL: clip.exe, fed UTF-16LE with a BOM so non-ASCII text survives.
//   - macOS: pbcopy.  Linux: wl-copy, xclip or xsel.
//   - Otherwise (e.g. over SSH): the OSC 52 terminal escape sequence.
func CopyToClipboard(text string, inWSL bool, termOut io.Writer) (string, error) {
	if runtime.GOOS == "windows" {
		if err := winClipboard(text); err == nil {
			return "clipboard", nil
		}
	}
	if inWSL {
		if path, err := exec.LookPath("clip.exe"); err == nil {
			u := utf16.Encode([]rune(text))
			b := []byte{0xFF, 0xFE}
			for _, c := range u {
				b = append(b, byte(c), byte(c>>8))
			}
			if runWithInput(path, nil, b) == nil {
				return "Windows clipboard", nil
			}
		}
	}
	if runtime.GOOS == "darwin" {
		if runWithInput("pbcopy", nil, []byte(text)) == nil {
			return "clipboard", nil
		}
	}
	if runtime.GOOS != "windows" && os.Getenv("SSH_CONNECTION") == "" {
		type tool struct {
			name string
			args []string
			need string
		}
		for _, t := range []tool{
			{"wl-copy", nil, "WAYLAND_DISPLAY"},
			{"xclip", []string{"-selection", "clipboard"}, "DISPLAY"},
			{"xsel", []string{"--clipboard", "--input"}, "DISPLAY"},
		} {
			if os.Getenv(t.need) == "" {
				continue
			}
			if _, err := exec.LookPath(t.name); err == nil && runWithInput(t.name, t.args, []byte(text)) == nil {
				return "clipboard", nil
			}
		}
	}
	if termOut != nil {
		seq := "\x1b]52;c;" + base64.StdEncoding.EncodeToString([]byte(text)) + "\a"
		if os.Getenv("TMUX") != "" {
			seq = "\x1bPtmux;\x1b" + strings.ReplaceAll(seq, "\x1b", "\x1b\x1b") + "\x1b\\"
		}
		if _, err := fmt.Fprint(termOut, seq); err == nil {
			return "terminal clipboard (OSC 52; your terminal must allow it)", nil
		}
	}
	return "", errors.New("no clipboard is available")
}

func runWithInput(name string, args []string, input []byte) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(string(input))
	return cmd.Run()
}

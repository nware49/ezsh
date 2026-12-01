package cli

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ergochat/readline"
	"golang.org/x/term"
)

// UI handles all terminal interaction. With a TTY it uses a line editor and
// single-key menus; without one (pipes, tests) it falls back to plain lines.
type UI struct {
	in          *os.File
	out         io.Writer
	errw        io.Writer
	color       bool
	unicode     bool
	interactive bool
	stderrTTY   bool

	rl      *readline.Instance
	plain   *bufio.Reader
	history string
	prompt  string
	mu      sync.Mutex
}

// NewUI configures the terminal. colorMode is auto|always|never.
func NewUI(colorMode string, historyFile string) *UI {
	u := &UI{in: os.Stdin, out: os.Stdout, errw: os.Stderr, history: historyFile}
	u.interactive = term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
	u.stderrTTY = term.IsTerminal(int(os.Stderr.Fd()))
	vt := enableVT()
	switch colorMode {
	case "always":
		u.color = true
	case "never":
		u.color = false
	default:
		u.color = vt && u.interactive && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
	}
	if os.Getenv("NO_COLOR") != "" && colorMode != "always" {
		u.color = false
	}
	u.unicode = supportsUnicode()
	return u
}

// Interactive reports whether stdin and stdout are terminals.
func (u *UI) Interactive() bool { return u.interactive }

// Printf writes to stdout.
func (u *UI) Printf(format string, args ...any) { fmt.Fprintf(u.out, format, args...) }

// Println writes a line to stdout.
func (u *UI) Println(args ...any) { fmt.Fprintln(u.out, args...) }

// Errorf writes to stderr.
func (u *UI) Errorf(format string, args ...any) { fmt.Fprintf(u.errw, format, args...) }

// --- styles ------------------------------------------------------------------------

func (u *UI) style(code, s string) string {
	if !u.color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *UI) Bold(s string) string    { return u.style("1", s) }
func (u *UI) Dim(s string) string     { return u.style("2", s) }
func (u *UI) Red(s string) string     { return u.style("31", s) }
func (u *UI) Green(s string) string   { return u.style("32", s) }
func (u *UI) Yellow(s string) string  { return u.style("33", s) }
func (u *UI) Blue(s string) string    { return u.style("34", s) }
func (u *UI) Magenta(s string) string { return u.style("35", s) }
func (u *UI) Cyan(s string) string    { return u.style("36", s) }
func (u *UI) BoldRed(s string) string { return u.style("1;31", s) }

// Sym returns a Unicode symbol, or its ASCII fallback on legacy consoles.
func (u *UI) Sym(unicode, ascii string) string {
	if u.unicode {
		return unicode
	}
	return ascii
}

// --- line input ------------------------------------------------------------------------

var slashCommands = []string{"/help", "/model", "/models", "/provider", "/shell", "/env", "/history", "/clear", "/config", "/copy", "/run", "/exit", "/quit"}

func (u *UI) readlineInstance() (*readline.Instance, error) {
	if u.rl != nil {
		return u.rl, nil
	}
	items := make([]*readline.PrefixCompleter, 0, len(slashCommands))
	for _, c := range slashCommands {
		items = append(items, readline.PcItem(c))
	}
	rl, err := readline.NewFromConfig(&readline.Config{
		Prompt:            u.prompt,
		HistoryFile:       u.history,
		HistoryLimit:      500,
		HistorySearchFold: true,
		AutoComplete:      readline.NewPrefixCompleter(items...),
		InterruptPrompt:   "^C",
		EOFPrompt:         "\n",
	})
	if err != nil {
		return nil, err
	}
	u.rl = rl
	return rl, nil
}

// ErrInterrupt is returned when the user presses Ctrl-C at a prompt.
var ErrInterrupt = errors.New("interrupted")

// ReadLine reads a line with history and editing (or a plain line).
func (u *UI) ReadLine(prompt string) (string, error) {
	if !u.interactive {
		u.Printf("%s", prompt)
		return u.plainLine()
	}
	rl, err := u.readlineInstance()
	if err != nil {
		return "", err
	}
	rl.SetPrompt(prompt)
	line, err := rl.ReadLine()
	if errors.Is(err, readline.ErrInterrupt) {
		return line, ErrInterrupt
	}
	return line, err
}

// EditLine lets the user edit text in place (prefilled), without recording
// it in the request history.
func (u *UI) EditLine(prompt, text string) (string, error) {
	if !u.interactive {
		u.Printf("%s", prompt)
		line, err := u.plainLine()
		if err == nil && strings.TrimSpace(line) == "" {
			return text, nil
		}
		return line, err
	}
	rl, err := u.readlineInstance()
	if err != nil {
		return "", err
	}
	rl.SetPrompt(prompt)
	rl.DisableHistory()
	defer rl.EnableHistory()
	line, err := rl.ReadLineWithDefault(text)
	if errors.Is(err, readline.ErrInterrupt) {
		return text, ErrInterrupt
	}
	return line, err
}

func (u *UI) plainLine() (string, error) {
	if u.plain == nil {
		u.plain = bufio.NewReader(u.in)
	}
	line, err := u.plain.ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimRight(line, "\r\n"), nil
}

// Confirm asks a yes/no question (default no).
func (u *UI) Confirm(question string) bool {
	k, err := u.ReadKey(question + " [y/N] ")
	u.Println()
	return err == nil && (k == 'y' || k == 'Y')
}

// TypeConfirm requires typing a word (e.g. "yes").
func (u *UI) TypeConfirm(question, word string) bool {
	line, err := u.ReadLine(question)
	return err == nil && strings.EqualFold(strings.TrimSpace(line), word)
}

// ReadKey reads one key press (raw mode). Without a TTY it reads a line and
// returns its first character. Ctrl-C and Esc return 'q'; Enter returns '\r'.
//
// Keys typed before the prompt appears (e.g. an impatient Enter while the
// model was still working) are discarded first, so they can never act on a
// menu the user has not seen.
func (u *UI) ReadKey(prompt string) (rune, error) {
	if u.interactive {
		discardTypeahead(u.in)
	}
	u.Printf("%s", prompt)
	if !u.interactive {
		line, err := u.plainLine()
		if err != nil {
			return 0, err
		}
		line = strings.TrimSpace(line)
		if line == "" {
			return '\r', nil
		}
		return []rune(line)[0], nil
	}
	fd := int(u.in.Fd())
	state, err := term.MakeRaw(fd)
	if err != nil {
		return 0, err
	}
	defer term.Restore(fd, state)
	buf := make([]byte, 16)
	for {
		n, err := u.in.Read(buf)
		if err != nil {
			return 0, err
		}
		if n == 0 {
			continue
		}
		b := buf[:n]
		switch {
		case b[0] == 3 || b[0] == 4: // Ctrl-C, Ctrl-D
			return 'q', nil
		case b[0] == 27 && n == 1: // Esc alone
			return 'q', nil
		case b[0] == 27:
			continue // ignore arrow keys and other escape sequences
		case b[0] == '\r' || b[0] == '\n':
			return '\r', nil
		}
		r := []rune(string(b))
		if len(r) > 0 {
			return r[0], nil
		}
	}
}

// Close releases the line editor.
func (u *UI) Close() {
	if u.rl != nil {
		_ = u.rl.Close()
	}
}

// --- spinner ---------------------------------------------------------------------------

// Spinner shows progress on stderr while the model works.
type Spinner struct {
	u      *UI
	mu     sync.Mutex
	msg    string
	start  time.Time
	stop   chan struct{}
	done   chan struct{}
	active bool
}

// StartSpinner begins animating msg (no-op without a terminal).
func (u *UI) StartSpinner(msg string) *Spinner {
	s := &Spinner{u: u, msg: msg, start: time.Now(), stop: make(chan struct{}), done: make(chan struct{})}
	if !u.stderrTTY {
		close(s.done)
		return s
	}
	s.active = true
	frames := []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}
	if !u.unicode {
		frames = []string{"-", "\\", "|", "/"}
	}
	go func() {
		defer close(s.done)
		t := time.NewTicker(90 * time.Millisecond)
		defer t.Stop()
		i := 0
		for {
			s.mu.Lock()
			line := fmt.Sprintf("\r\x1b[K%s %s %s", u.Cyan(frames[i%len(frames)]), s.msg, u.Dim(fmt.Sprintf("%.0fs", time.Since(s.start).Seconds())))
			s.mu.Unlock()
			fmt.Fprint(u.errw, line)
			i++
			select {
			case <-s.stop:
				fmt.Fprint(u.errw, "\r\x1b[K")
				return
			case <-t.C:
			}
		}
	}()
	return s
}

// Update changes the message.
func (s *Spinner) Update(msg string) {
	s.mu.Lock()
	s.msg = msg
	s.mu.Unlock()
}

// Stop clears the spinner line.
func (s *Spinner) Stop() {
	if s.active {
		select {
		case <-s.stop:
		default:
			close(s.stop)
		}
	}
	<-s.done
}

// supportsUnicode guesses whether the terminal font renders symbols.
func supportsUnicode() bool {
	if os.Getenv("EZSH_ASCII") != "" {
		return false
	}
	if isWindows() {
		return os.Getenv("WT_SESSION") != "" || os.Getenv("TERM_PROGRAM") != "" || os.Getenv("ConEmuPID") != ""
	}
	lang := strings.ToUpper(os.Getenv("LC_ALL") + os.Getenv("LC_CTYPE") + os.Getenv("LANG"))
	return lang == "" || strings.Contains(lang, "UTF")
}

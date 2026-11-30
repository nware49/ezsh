// Package execute runs approved commands through the detected shell, or hands
// them to the user's own shell session via the integration handoff file.
package execute

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strings"
	"time"

	"github.com/nware49/ezsh/internal/env"
	"github.com/nware49/ezsh/internal/proc"
	"github.com/nware49/ezsh/internal/safety"
)

// Options control how a command runs.
type Options struct {
	Shell env.ShellInfo
	// OS is the operating system family ("windows", "linux", ...).
	OS  string
	Dir string
	// Timeout kills the command (and its children) after this long; 0 = none.
	Timeout time.Duration
	// LoadProfile loads the user's PowerShell profile (off by default).
	LoadProfile bool
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
}

// Result describes a finished command.
type Result struct {
	ExitCode    int
	Duration    time.Duration
	TimedOut    bool
	Interrupted bool
}

// Build returns the *exec.Cmd that runs command with the target shell. It
// never goes through another shell: PowerShell gets -EncodedCommand (no
// quoting pitfalls), cmd.exe gets an exact command line, POSIX shells get -c.
func Build(ctx context.Context, command string, o Options) (*exec.Cmd, error) {
	path := o.Shell.Path
	name := o.Shell.Name
	if path == "" {
		bin := string(name)
		if name == env.Sh && o.Shell.Variant != "" {
			bin = o.Shell.Variant
		}
		if name == env.Cmd {
			bin = "cmd.exe"
		}
		p, err := exec.LookPath(bin)
		if err != nil {
			return nil, fmt.Errorf("cannot find %s to run the command: %w", name.DisplayName(), err)
		}
		path = p
	}
	var cmd *exec.Cmd
	switch name.Family() {
	case env.FamilyPowerShell:
		args := []string{"-NoLogo"}
		if !o.LoadProfile {
			args = append(args, "-NoProfile")
		}
		args = append(args, "-EncodedCommand", safety.EncodePowerShell(PowerShellWrapper(command)))
		cmd = exec.CommandContext(ctx, path, args...)
	case env.FamilyCmd:
		if o.OS != "windows" {
			return nil, errors.New("cmd.exe commands can only run on Windows")
		}
		cmd = exec.CommandContext(ctx, path)
		setCmdLine(cmd, path, command)
	default:
		cmd = exec.CommandContext(ctx, path, "-c", command)
	}
	cmd.Dir = o.Dir
	cmd.Env = os.Environ()
	cmd.Stdin, cmd.Stdout, cmd.Stderr = o.Stdin, o.Stdout, o.Stderr
	if cmd.Stdin == nil {
		cmd.Stdin = os.Stdin
	}
	if cmd.Stdout == nil {
		cmd.Stdout = os.Stdout
	}
	if cmd.Stderr == nil {
		cmd.Stderr = os.Stderr
	}
	return cmd, nil
}

// PowerShellWrapper makes PowerShell's exit status reflect failures of the
// last native command or cmdlet.
func PowerShellWrapper(command string) string {
	return "$ErrorActionPreference = 'Continue'\n" + command + "\n" +
		"if (-not $?) { if ($global:LASTEXITCODE) { exit $global:LASTEXITCODE } else { exit 1 } }\n" +
		"if ($global:LASTEXITCODE) { exit $global:LASTEXITCODE }\n"
}

// Run executes command, streaming output directly to the terminal (it is
// not captured or stored). Ctrl-C reaches the command; ezsh itself keeps
// running and reports the result.
func Run(ctx context.Context, command string, o Options) (Result, error) {
	var res Result
	runCtx := ctx
	var cancel context.CancelFunc
	if o.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, o.Timeout)
		defer cancel()
	}
	cmd, err := Build(runCtx, command, o)
	if err != nil {
		return res, err
	}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return proc.KillTree(cmd.Process.Pid)
	}
	cmd.WaitDelay = 3 * time.Second

	// While the child runs, Ctrl-C is delivered to it by the terminal; ezsh
	// catches (not ignores — ignoring would be inherited) the signal so it
	// survives and can report.
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, os.Interrupt)
	defer signal.Stop(sigs)
	done := make(chan struct{})
	interrupted := false
	go func() {
		select {
		case <-sigs:
			interrupted = true
		case <-done:
		}
	}()

	start := time.Now()
	err = cmd.Start()
	if err != nil {
		close(done)
		return res, fmt.Errorf("starting %s: %w", o.Shell.Name.DisplayName(), err)
	}
	err = cmd.Wait()
	close(done)
	res.Duration = time.Since(start)
	res.Interrupted = interrupted
	if runCtx.Err() == context.DeadlineExceeded {
		res.TimedOut = true
	}
	if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) && !res.TimedOut && !errors.Is(err, exec.ErrWaitDelay) {
		return res, err
	}
	if res.ExitCode == -1 && (res.TimedOut || res.Interrupted) {
		res.ExitCode = 130
		if res.TimedOut {
			res.ExitCode = 124
		}
	}
	return res, nil
}

// --- handoff to the parent shell -------------------------------------------------

// WriteHandoff writes an approved command for the shell integration wrapper
// to run in the user's own session. resume asks the wrapper to restart the
// REPL afterwards.
func WriteHandoff(path string, command string, sh env.Shell, resume bool) error {
	content := command
	if sh == env.Cmd {
		content = ToBatch(command)
	}
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	if sh == env.Cmd {
		content = strings.ReplaceAll(strings.ReplaceAll(content, "\r\n", "\n"), "\n", "\r\n")
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("writing handoff file: %w", err)
	}
	if resume {
		return os.WriteFile(path+".resume", nil, 0o600)
	}
	_ = os.Remove(path + ".resume")
	return nil
}

var cmdEnvRefRe = regexp.MustCompile(`^%[A-Za-z_][A-Za-z0-9_#$'()*+,\-.?@\[\]` + "`" + `{}~]*(:[^%\r\n]*)?%`)

// ToBatch converts a command typed for the interactive cmd.exe prompt into
// batch-file syntax, which the CMD integration runs with CALL. In batch
// files FOR variables and literal percent signs must be doubled (%i -> %%i),
// while environment references (%PATH%, %X:a=b%) stay as they are. Each line
// is prefixed with @ so it is not echoed.
func ToBatch(command string) string {
	var out strings.Builder
	lines := strings.Split(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	for li, line := range lines {
		if li > 0 {
			out.WriteByte('\n')
		}
		trimmed := strings.TrimLeft(line, " \t")
		if trimmed == "" {
			continue
		}
		if !strings.HasPrefix(trimmed, "@") {
			out.WriteString(line[:len(line)-len(trimmed)])
			out.WriteByte('@')
			line = trimmed
		}
		for i := 0; i < len(line); i++ {
			c := line[i]
			if c != '%' {
				out.WriteByte(c)
				continue
			}
			if m := cmdEnvRefRe.FindString(line[i:]); m != "" && !forVarAhead(line[i:]) {
				out.WriteString(m)
				i += len(m) - 1
				continue
			}
			if i+1 < len(line) && line[i+1] == '%' {
				out.WriteString("%%")
				i++
				continue
			}
			out.WriteString("%%")
		}
	}
	return out.String()
}

// forVarAhead detects "%i in (" / "%~nxi" FOR variables that the env-ref
// regex could otherwise swallow (e.g. "%a in (*.txt) do echo %a").
func forVarAhead(s string) bool {
	if len(s) < 2 {
		return false
	}
	if s[1] == '~' {
		return true
	}
	if len(s) >= 3 && isLetter(s[1]) && !isIdent(s[2]) {
		return true
	}
	return false
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isIdent(c byte) bool  { return isLetter(c) || c >= '0' && c <= '9' || c == '_' }

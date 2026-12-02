package cli

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Options are the parsed command-line arguments.
type Options struct {
	Provider   string
	Model      string
	Shell      string
	ConfigPath string
	NoColor    bool
	Debug      bool
	Print      bool
	Help       bool
	Version    bool

	// Shell integration (passed by `ezsh init` wrappers).
	Integration  string
	ShellVersion string
	ShellPID     int
	Handoff      string
	Widget       bool
	Resume       bool
	LastExit     *int

	Subcommand string
	Args       []string // subcommand arguments, or the request words
}

// Subcommands recognised as the first word. A quoted multi-word request
// ("init a git repo") never matches, and `ezsh -- init ...` forces a request.
var subcommands = map[string]bool{
	"init": true, "env": true, "models": true, "config": true, "doctor": true, "check": true, "help": true, "version": true,
}

// ParseArgs parses argv (without the program name).
func ParseArgs(argv []string) (*Options, error) {
	o := &Options{}
	i := 0
	value := func(name string) (string, error) {
		if i+1 >= len(argv) {
			return "", fmt.Errorf("%s needs a value", name)
		}
		i++
		return argv[i], nil
	}
	forced := false
	for ; i < len(argv); i++ {
		a := argv[i]
		if a == "--" {
			forced = true
			i++
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		name, inline, hasInline := strings.Cut(a, "=")
		get := func() (string, error) {
			if hasInline {
				return inline, nil
			}
			return value(name)
		}
		var err error
		switch name {
		case "-p", "--provider":
			o.Provider, err = get()
		case "-m", "--model":
			o.Model, err = get()
		case "-s", "--shell":
			o.Shell, err = get()
		case "-c", "--config":
			o.ConfigPath, err = get()
		case "--no-color":
			o.NoColor = true
		case "--debug":
			o.Debug = true
		case "--print", "-P":
			o.Print = true
		case "-h", "--help":
			o.Help = true
		case "-V", "--version":
			o.Version = true
		case "--integration":
			o.Integration, err = get()
		case "--shell-version":
			o.ShellVersion, err = get()
		case "--shell-pid":
			var v string
			if v, err = get(); err == nil {
				o.ShellPID, _ = strconv.Atoi(v)
			}
		case "--handoff":
			o.Handoff, err = get()
		case "--widget":
			o.Widget = true
		case "--resume":
			o.Resume = true
		case "--last-exit":
			var v string
			if v, err = get(); err == nil {
				if n, perr := strconv.Atoi(v); perr == nil {
					o.LastExit = &n
				}
			}
		default:
			return nil, fmt.Errorf("unknown option %s (see `ezsh --help`)", a)
		}
		if err != nil {
			return nil, err
		}
	}
	rest := argv[i:]
	if !forced && len(rest) > 0 && subcommands[rest[0]] {
		o.Subcommand = rest[0]
		rest = parseGlobalAfterSubcommand(o, rest[1:])
	}
	o.Args = rest
	if o.Widget && len(o.Args) == 0 {
		if b := os.Getenv("EZSH_WIDGET_BUFFER"); b != "" {
			o.Args = []string{b}
		}
	}
	return o, nil
}

// parseGlobalAfterSubcommand accepts global options placed after the
// subcommand (`ezsh check --shell pwsh ...`). It stops at the first argument
// that is not a global option, leaving subcommand flags in place.
func parseGlobalAfterSubcommand(o *Options, args []string) []string {
	for len(args) > 0 {
		name, inline, hasInline := strings.Cut(args[0], "=")
		takes := map[string]*string{"-s": &o.Shell, "--shell": &o.Shell, "-p": &o.Provider, "--provider": &o.Provider,
			"-m": &o.Model, "--model": &o.Model, "-c": &o.ConfigPath, "--config": &o.ConfigPath}
		if dst, ok := takes[name]; ok {
			// `models --provider x` is handled by the subcommand itself.
			if o.Subcommand == "models" && (name == "--provider" || name == "-p") {
				return args
			}
			if hasInline {
				*dst = inline
				args = args[1:]
				continue
			}
			if len(args) < 2 {
				return args
			}
			*dst = args[1]
			args = args[2:]
			continue
		}
		switch name {
		case "--no-color":
			o.NoColor = true
		case "--debug":
			o.Debug = true
		default:
			return args
		}
		args = args[1:]
	}
	return args
}

// Request returns the natural-language request from the arguments.
func (o *Options) Request() string { return strings.TrimSpace(strings.Join(o.Args, " ")) }

const usage = `ezsh — turn plain English into commands for the shell you are using.

Usage:
  ezsh                         start an interactive session
  ezsh <request>               generate one command, review it, then run/copy/edit it
  ezsh --print <request>       print only the command (never runs anything)
  ezsh <subcommand> [args]

Examples:
  ezsh find all python files modified this week
  ezsh "kill whatever is using port 3000"
  ezsh -p codex "show the 10 largest files here"

Subcommands:
  init <shell>       print shell integration (bash, zsh, fish, powershell, cmd);
                     --save writes it to a file for your profile to load;
                     --install also adds it to your profile (the installers
                     do this for you); --uninstall removes it
  models             list models for the current provider (--provider, --set NAME);
                     --pull [NAME] downloads one with Ollama (default: the
                     recommended model, Gemma 4 E4B)
  env                show the detected environment (--json)
  config             config path | show | edit | init | get KEY | set KEY VALUE | keys
  check <command>    analyse a command's risk without a model (--shell NAME)
  doctor             check providers, shell detection and integration
  version            print the version

Options:
  -p, --provider NAME   ollama, codex, claude or openai
  -m, --model NAME      model to use for this run
  -s, --shell NAME      target shell: pwsh, powershell, cmd, bash, zsh, fish, sh
  -c, --config PATH     use another config file
      --no-color        disable colors (NO_COLOR is also respected)
      --debug           log prompts and responses to the log file
  -h, --help            show this help
  -V, --version         show the version

Interactive commands: /help, /model, /models, /provider, /shell, /env, /history, /clear, /copy, /run, /config, /exit
Docs: https://github.com/nware49/ezsh
`

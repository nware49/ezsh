# ezsh — Architecture Proposal

Status: **implemented** — the proposal was approved on 2026-11-30 and built as
described. Differences between the plan and the result are listed in
[§13](#13-implementation-status).

ezsh turns a natural-language request into a command for the shell you are
actually running. It shows the command, explains it, rates its risk, and runs it
only after you confirm.

This document covers the language choice, project layout, provider design,
environment detection, the safety and execution design, the risks (especially
around Codex), and the phased plan.

---

## 1. Language and rationale

**Recommendation: Go (1.26).**

| Criterion | Go | Python | Rust |
|---|---|---|---|
| Distribution | One static binary per OS/arch; cross-compiles to Windows/macOS/Linux from any host | Needs a Python runtime (`pipx`/`uv tool`); PyInstaller binaries start slowly | One static binary; cross-compiling to Windows/macOS takes more setup |
| Startup time | ~5 ms | 150–400 ms with rich/prompt_toolkit/pydantic | ~2 ms |
| Windows process and console APIs | `x/sys/windows`; `exec.Cmd` has `SysProcAttr.CmdLine` for exact `cmd.exe` quoting | psutil works; quoting for `cmd.exe` is awkward | Good (`windows-sys`) |
| Shell parsing for safety analysis | **`mvdan.cc/sh/v3`**: a full parser for Bash, POSIX sh, mksh and zsh (the engine behind `shfmt`) | `bashlex` (partial, unmaintained) | `tree-sitter-bash` (heavier) |
| Development speed and maintainability | High; simple language, fast tests | Highest | Lower; slower to iterate |
| Terminal UI libraries | chroma, readline, x/term | prompt_toolkit, rich (best in class) | reedline, syntect |

Why Go wins for this tool:

1. **Startup cost matters.** Shell integration runs `ezsh init` on every new
   shell. Typing `ezsh` should feel instant. A Python interpreter adds
   noticeable delay to both.
2. **No runtime dependency on Windows.** Many PowerShell and CMD users have no
   Python installed. A single `ezsh.exe` can be installed with `winget`,
   `scoop`, or by copying one file.
3. **`mvdan.cc/sh` is a real shell parser.** It lets the safety layer inspect a
   syntax tree instead of guessing with regexes for Bash, sh and zsh. It sees
   `sudo xargs rm -rf`, commands inside `$(…)`, `bash -c '…'` strings and pipe
   chains. Python and Rust have nothing as mature.
4. **Precise process control.** Go gives us context timeouts, signal handling
   and, on Windows, `SysProcAttr.CmdLine`. That last one is the documented way
   to pass an exact command line to `cmd.exe`, which does not follow normal
   argument-quoting rules.

Python was the runner-up. Its terminal libraries are better, but the runtime
dependency and startup cost work against a daily-use shell tool.

### Dependencies

Each one is justified; there is no CLI framework or TUI framework.

| Module | Purpose |
|---|---|
| `mvdan.cc/sh/v3` | Parse Bash, sh and zsh for risk analysis and syntax checks |
| `github.com/ergochat/readline` | Line editor: history, Ctrl-R search, prefilled editing (`ReadLineWithDefault`), Windows support. Actively maintained fork of `chzyer/readline` |
| `github.com/pelletier/go-toml/v2` | Config file |
| `golang.org/x/term`, `golang.org/x/sys` | Raw-mode single-key menus, TTY detection, Windows APIs |

Subcommands use a small dispatcher on the standard `flag` package. ezsh has
about six subcommands, so cobra would add weight without benefit.

---

## 2. Project structure

```
ezsh/
├── cmd/ezsh/main.go           # entry point: dispatch subcommands / REPL / one-shot
├── internal/
│   ├── cli/                   # REPL, one-shot mode, review menu, slash commands,
│   │                          # rendering (chroma), spinner, clipboard
│   ├── env/                   # environment detection (see §4)
│   │   ├── detect.go          #   orchestrates probes → Environment
│   │   ├── probe.go           #   Probe interface (getenv, process tree, files, exec, PATH)
│   │   ├── proc_{linux,windows,darwin}.go   # parent-process walk per OS
│   │   ├── shell.go os.go wsl.go terminal.go utils.go cache.go
│   ├── provider/              # provider interface + registry
│   │   ├── ollama/            #   local Ollama HTTP API
│   │   ├── codex/             #   Codex CLI (exec + app-server model listing)
│   │   └── openai/            #   any OpenAI-compatible /v1/chat/completions endpoint
│   ├── prompt/                # system prompt, per-shell guidance, conversation history
│   ├── engine/                # generate → parse → validate → (repair) → Result
│   ├── safety/                # independent validator + risk classifier (see §6)
│   │   ├── posix.go           #   AST rules via mvdan.cc/sh (bash/zsh/sh)
│   │   ├── powershell.go      #   tokenizer + alias normalisation + rules
│   │   ├── cmd.go fish.go     #   tokenizers + rules
│   │   ├── compat.go          #   "wrong shell" detection (bash-isms in PowerShell, …)
│   │   └── syntax.go          #   native syntax check (bash -n, zsh -n, fish -n, PS parser)
│   ├── execute/               # run with the detected shell; timeouts; cancellation
│   ├── shellinit/             # `ezsh init <shell>` scripts (embedded files)
│   └── config/                # TOML config, defaults, paths, validation
├── testdata/
│   ├── corpus/                # natural-language → expected command per shell
│   └── env/                   # captured environment fixtures (Windows PS 5.1, WSL1/2, macOS …)
├── docs/ARCHITECTURE.md  docs/USER_GUIDE.md  docs/DEVELOPMENT.md
└── README.md
```

Every package under `internal/` takes its dependencies as interfaces or values,
so each one can be tested without a real OS, shell or model.

---

## 3. Provider architecture

```go
type Provider interface {
    ID() string                                   // "ollama", "codex", "openai"
    Status(ctx context.Context) Status            // reachable? authenticated? version
    ListModels(ctx context.Context) ([]Model, error)
    Generate(ctx context.Context, req Request) (*Response, error)
}

type Request struct {
    Model       string
    System      string
    Messages    []Message         // conversation history + current user turn
    Schema      json.RawMessage   // JSON Schema for structured output
    Temperature *float64
    MaxTokens   int
    OnProgress  func(Progress)    // optional: streaming tokens / "thinking" / status
}

type Response struct {
    Text  string                  // raw model text (JSON expected)
    Model string
    Usage Usage
}

type Model struct {
    ID, Name, Provider string
    ContextLength      int
    Capabilities       Capabilities // StructuredOutput, Thinking, Streaming …
    Default            bool
}
```

- Providers only move text. Parsing, validation and repair live in `engine`,
  so no provider-specific logic leaks into command generation.
- Errors are typed: `ErrUnavailable`, `ErrAuth`, `ErrModelNotFound`,
  `ErrTimeout` and `ErrBadResponse`. The UI maps each one to a specific,
  actionable message.
- A registry keyed by provider ID makes switching at runtime trivial
  (`/provider codex`, `/model gpt-oss:20b`). A new provider means one package
  plus one registry line.

### 3.1 Ollama (local, first-class)

This is checked against the Ollama v0.40.19 Go API types.

- **Endpoint:** from config, then the `OLLAMA_HOST` environment variable, then
  `http://localhost:11434`. Ollama-style host values like `0.0.0.0:11434` are
  normalised.
- **Health check:** `GET /api/version`.
- **Model discovery:** `GET /api/tags` lists models, and `POST /api/show`
  returns each model's `capabilities` (`completion`, `tools`, `thinking`,
  `vision`, …), `thinking.values` and `thinking.default`, and the context
  length from `model_info` (`<arch>.context_length`). Results are cached for
  the session. Nothing is hardcoded, so custom tags like
  `gemma4-31b-it:q4-16k` just work.
- **Generation:** `POST /api/chat` with `stream:true` and `format:<JSON schema>`
  (grammar-constrained decoding). `options` carries `temperature`,
  `num_predict` and `num_ctx`; `keep_alive` is configurable.
- **Thinking models:** if the model advertises `thinking`, ezsh sends the
  configured `think` level. The default is the lowest supported value: `"low"`
  for gpt-oss, `false` for models that accept a boolean. `message.thinking` is
  shown as spinner status only and never parsed as the answer.
- **No structured output:** models without it, such as Ollama cloud-proxied
  models (`remote_host` set), get schema-in-prompt instructions plus lenient
  JSON extraction. The engine then runs one repair retry.
- **Timeouts:** a connect timeout of 3 s; a first-token timeout covering model
  load (default 120 s, since a 20–31 B model can take tens of seconds on a cold
  load); and an idle-stream timeout. Ctrl-C cancels the request at once.
- **WSL2:** if `localhost` fails while ezsh is running inside WSL2, ezsh probes
  the Windows host (the default-gateway IP). If that fails too, it explains
  mirrored networking or `OLLAMA_HOST=0.0.0.0`.
- **Errors:** connection refused means "Ollama is not running (`ollama serve`)".
  A 404 with `model '…' not found` lists the installed models and the
  `ollama pull` command.

### 3.2 Codex (cloud models through your existing Codex sign-in)

Findings from inspecting the installed Codex CLI 0.172.0 directly:

| Interface | Status | What it gives us |
|---|---|---|
| `codex exec` (non-interactive) | Documented for scripts and CI; reuses the CLI's saved sign-in (ChatGPT or API key) by default | `--output-schema <file>` (final message must match a JSON Schema), `-o <file>` (final message to a file), `--json` (JSONL events: `thread.started`, `turn.started`, `item.completed`, `turn.completed`, `turn.failed`, `error`), `--ephemeral`, `--sandbox read-only`, `--skip-git-repo-check`, `--ignore-rules`, `-m <model>`, `-c key=value` |
| `codex login status` | Stable | Exit code 0 when signed in, 1 when not ("Not logged in") |
| `codex app-server` (JSON-RPC 2.0 over stdio) | Documented, used by the IDE extensions; marked **[experimental]** in CLI help | `initialize` → `model/list` (returns the model catalogue: `id`, `displayName`, `isDefault`, `hidden`, reasoning efforts), `account/read` (auth type and plan), `thread/start` (`baseInstructions`, `ephemeral`, `sandbox`), `turn/start` (`outputSchema`, `effort`, `model`) |
| `~/.codex/auth.json`, `chatgpt.com/backend-api` | Internal | **Not used.** ezsh never reads, copies or forwards Codex credentials |

**Design:**

- **Generation** uses `codex exec`, the documented automation surface. Codex
  itself owns authentication, so ezsh never sees a token.
- ezsh runs it as:
  `codex exec --ephemeral --skip-git-repo-check --sandbox read-only --ignore-rules --color never --json --output-schema <tmp>/schema.json -o <tmp>/out.json -C <empty tmp dir> -m <model> -c model_reasoning_effort="low" -`
  with the prompt on stdin.
  - The empty working directory keeps Codex from reading your repository or its
    `AGENTS.md`.
  - The read-only sandbox means that even if the agent decides to run a tool,
    it cannot change anything.
  - The prompt tells it to answer directly without using tools.
- JSONL events drive the spinner. `turn.failed` and `error` events are mapped
  to typed errors; for example, "not logged in" or a 401 becomes `ErrAuth`
  with the hint `codex login`.
- **Model discovery** uses `codex app-server`: `initialize`, then `model/list`
  (paginated), with a 10 s timeout and a 24 h cache. Because that interface is
  marked experimental, any failure falls back to the `models` list in ezsh's
  config plus "Codex default", which omits `-m` so Codex uses its own
  configured model. ezsh always works even if the app-server protocol changes.
- **Status:** `codex login status`, or `account/read` when app-server is
  available. Only the account type and plan are kept; the account email is
  never displayed or stored.
- **Optional later transport:** a persistent `app-server` session (`thread/start`
  with ezsh's `baseInstructions`, then `turn/start` with `outputSchema`). This
  cuts per-request latency in the REPL and replaces Codex's coding-agent
  instructions with ezsh's. It would be opt-in (`codex.transport = "app-server"`)
  until that protocol stops being experimental.

### 3.3 OpenAI-compatible (covers the "future providers" list)

One provider for any `/v1/chat/completions` endpoint: the OpenAI API,
OpenRouter, LM Studio, vLLM, llama.cpp server, Groq and others.

- It reads the API key from an environment variable named in config
  (`api_key_env = "OPENAI_API_KEY"`). Keys never live in the config file.
- It uses `response_format: {type: "json_schema"}` where supported, and the
  schema-in-prompt fallback otherwise.
- Model list: `GET /v1/models`.

Native Anthropic and Gemini providers can be added later as separate packages
behind the same interface.

---

## 4. Environment detection

Detection asks the most reliable source first and records how it decided
(`detected_by`). That makes `ezsh env` explainable and debuggable.

**Shell (most to least reliable):**

1. **Explicit:** `--shell` flag or `shell.override` in config.
2. **Shell integration:** the `ezsh init <shell>` wrapper passes
   `--integration pwsh --shell-version $PSVersionTable.PSVersion`.
   - This is exact and costs nothing.
   - It is passed as **arguments**, not environment variables. An environment
     variable would leak into child shells; for example, running `pwsh` from
     `cmd` would inherit `EZSH_SHELL=cmd`.
3. **Process-tree walk:** start from ezsh's parent and walk up, skipping
   wrappers (`sudo`, `env`, `time`, `npx`, `uv`, `winpty`, `ezsh.cmd` shims,
   `script`, …) until a known shell executable is found.
   - Linux and WSL: `/proc/<pid>/exe` and `/proc/<pid>/stat`.
   - macOS: `sysctl kern.proc.pid` via `x/sys/unix`.
   - Windows: a `CreateToolhelp32Snapshot` walk plus
     `QueryFullProcessImageName`.
   - This correctly sees PowerShell 5.1 (`powershell.exe`) vs 7
     (`pwsh.exe`) vs `cmd.exe` under Windows Terminal, and `bash` inside
     `zsh` inside `tmux`.
4. **Environment heuristics, last resort:**
   - PowerShell: the `PSModulePath` layout (5.1 vs 7 paths).
   - `$SHELL`: this is the *login* shell, not the current one, so it is only
     used as a final fallback.
   - `ComSpec` on Windows.

**Shell version:**

- Taken from the integration arguments when present.
- Otherwise the shell is queried once:
  - `bash -c 'echo $BASH_VERSION'`
  - `zsh --version`
  - `fish --version`
  - `pwsh -NoProfile -NonInteractive -Command $PSVersionTable.PSVersion.ToString()`
  - `cmd /c ver`
- The result is cached in the user cache directory, keyed by the executable's
  path, size and modification time. Starting PowerShell costs 0.3–1 s, so this
  is paid once per shell upgrade, not per request.

**Shell capabilities:**

- A table derived from shell family and version, sent to the model and used by
  the compatibility checker. Examples:
  - `pipeline_chain_operators` (`&&`/`||`): PowerShell 7.0+, CMD, Bash, zsh,
    fish 3.0+.
  - `ternary_operator`, `null_coalescing`: PowerShell 7.0+.
  - `curl_is_alias_for_invoke_webrequest`: Windows PowerShell 5.1.
  - `posix_parameter_expansion`.
  - `process_substitution`.
  - `associative_arrays`: Bash 4.0+ (macOS ships Bash 3.2).
  - `globstar`.

**Operating system and distribution:**

- `runtime.GOOS` and `GOARCH`.
- Linux: `/etc/os-release` (`ID`, `VERSION_ID`, `PRETTY_NAME`, `ID_LIKE`).
- macOS: `sw_vers` (or the `kern.osproductversion` sysctl).
- Windows: `RtlGetVersion` (build number and edition).

**WSL:**

- WSL at all: `/proc/sys/kernel/osrelease` contains `microsoft`/`Microsoft`,
  confirmed by `WSL_DISTRO_NAME` or `/proc/sys/fs/binfmt_misc/WSLInterop`.
- WSL2 vs WSL1: WSL2 kernels are `*-microsoft-standard-WSL2`; WSL1 reports
  `4.4.0-<build>-Microsoft`. WSL2 also has `WSL_INTEROP` and `/run/WSL`.
- Distribution: `WSL_DISTRO_NAME` plus `/etc/os-release`.
- Windows interop available: `cmd.exe`/`powershell.exe`/`clip.exe` on PATH.

**Terminal (reported separately from the shell):**

- Windows Terminal (`WT_SESSION`), VS Code (`TERM_PROGRAM=vscode`), iTerm2,
  Apple Terminal, WezTerm, Ghostty, kitty, Alacritty, ConEmu, conhost.
- Multiplexers: tmux and screen.
- Windows Terminal is reported only as the terminal; the shell it hosts is
  detected separately.

**Utilities:**

- `exec.LookPath` (honours `PATHEXT` on Windows) over a curated list of about
  60 tools: VCS, containers, language toolchains, package managers (`winget`,
  `scoop`, `choco`, `brew`, `apt`, `dnf`, `pacman`, …), `rg`, `fd`, `jq`,
  `lsof`, `ss`, `fuser` and others.
- It only stats files and never runs them, so it takes about 1 ms.

**Userland:**

- GNU vs BSD vs BusyBox coreutils, from the OS plus `ls --version`. This is
  cached.
- It matters for `sed -i`, `find -printf`, `stat` flags and `date -d`.
- On macOS, Homebrew `gsed`, `gfind` and `gdate` are detected too.

**Privileges:** root/Administrator (so ezsh doesn't suggest `sudo` to root, and
can warn about elevated sessions).

### Context sent to the model (every request)

```json
{
  "os": {"family": "windows", "name": "Windows 11 Pro", "version": "10.0.26100", "arch": "amd64"},
  "shell": {"name": "pwsh", "family": "powershell", "version": "7.5.0",
            "path": "C:\\Program Files\\PowerShell\\7\\pwsh.exe", "detected_by": "integration"},
  "shell_capabilities": {"pipeline_chain_operators": true, "ternary_operator": true},
  "terminal": {"name": "windows_terminal", "multiplexer": null},
  "wsl": null,
  "distro": null,
  "userland": "windows",
  "cwd": "C:\\Users\\dev\\Projects",
  "path_style": "windows",
  "is_elevated": false,
  "utilities": ["git", "docker", "python", "node", "winget"]
}
```

Fields that hold no useful signal are omitted to save tokens. No environment
variable *values* are sent apart from a few safe, named ones (`TERM_PROGRAM`,
`WSL_DISTRO_NAME`).

---

## 5. Generation engine and response schema

**Pipeline:**

1. Build the prompt: the system prompt, a per-shell guidance pack, the
   environment JSON, the last N turns of history and the request.
2. Call the provider.
3. Parse the response strictly. If that fails, extract leniently: strip
   ```` ``` ```` fences, find the first balanced `{…}` and unmarshal it.
4. Check the shape.
5. Check shell compatibility, run the native syntax check and look up
   utilities.
6. On a hard failure, one **repair round-trip** sends the specific errors back
   to the model. Examples: malformed JSON, a Bash-only construct in
   PowerShell, a parser error.
7. Run independent risk classification.
8. Return a `Result`.

The per-shell guidance packs are short, curated prompt sections. They state
rules like:

- PowerShell: always use full cmdlet names, never aliases (`rm`, `ls`, `curl`
  differ by version); no `&&` on 5.1; use `$env:VAR`.
- CMD: `%VAR%`, `^` escaping, `dir /s /b`, `findstr`; `%i` (not `%%i`) at the
  interactive prompt.
- Bash, zsh and fish: quoting rules, GNU vs BSD flags.

Guidance is selected by the detected shell, so the model is never asked for
"a shell command" in the abstract.

**Response schema (v1).** Every property is required, with empty values where
nothing applies. OpenAI strict structured outputs (used by Codex) need that,
and it keeps small local models consistent.

```json
{
  "kind": "command | clarification | refusal",
  "command": "Get-ChildItem -Recurse -File -Filter *.py",
  "shell": "pwsh",
  "explanation": "Recursively lists .py files under the current directory.",
  "breakdown": [{"part": "-Recurse", "meaning": "include subdirectories"}],
  "risk_level": "low | medium | high | critical",
  "warnings": [],
  "assumptions": ["'this directory' means the current directory"],
  "question": "",
  "alternatives": [{"command": "…", "explanation": "…"}]
}
```

- `kind: "clarification"` is how the model asks a question when a request is
  ambiguous. The REPL shows the question and folds your answer into the next
  turn.
- `kind: "refusal"` covers requests it should not do.
- `shell` must equal the target shell; a mismatch fails compatibility.
- Unknown fields are ignored, so the schema can grow without breaking older
  parsers. A `schema_version` constant gates future breaking changes.

---

## 6. Safety: independent validation and risk classification

The model's `risk_level` is **advisory only**. The final risk is the
**maximum** of the model's rating and the rule engine's rating. The model can
raise the risk but never lower it.

### 6.1 Rule engine

| Shell | Analysis |
|---|---|
| Bash / sh / zsh | Full syntax tree via `mvdan.cc/sh`. Walks every simple command, including inside pipelines, `$(…)`, subshells, functions, `if` and loops. Follows wrappers (`sudo`, `doas`, `env`, `nice`, `nohup`, `xargs`, `find -exec`, `timeout`, `watch`) and **re-parses string arguments** of `bash -c`, `sh -c`, `eval` and `ssh host '…'`. Inspects redirection targets. |
| PowerShell | Tokenizer aware of quotes, here-strings, `{}` script blocks and `$()` subexpressions. Normalises aliases (`rm`/`del`/`ri`→`Remove-Item`, `iex`→`Invoke-Expression`, `iwr`/`curl`/`wget`→`Invoke-WebRequest`, …). Matches cmdlets and parameters case-insensitively, including PowerShell's unambiguous parameter prefixes (`-Rec`, `-r`, `-fo`). |
| CMD | Tokenizer aware of `^` escapes, quotes, `&`/`&&`/`||`/`|` and redirection; recurses into `cmd /c` and `powershell -Command`. |
| fish | Tokenizer plus the same rule tables as the POSIX shells. |

**How a level is assigned:**

- **LOW requires positive evidence.** Every command in the line must be on a
  read-only allowlist (`ls`, `find` without `-delete`/`-exec`, `grep`,
  `Get-*`, `git status/log/diff`, `docker ps`, …), with no output redirection
  to files.
- **Anything unrecognised is MEDIUM at least.** A command the rules don't know
  cannot be rated LOW, even if the model says LOW.
- **Dynamic or opaque code is HIGH.** That includes `eval` or `iex` of
  non-literal strings, `powershell -EncodedCommand`, base64 decoded into a
  shell, and a variable used as the command name. ezsh cannot see what will
  run, so it does not pretend to.

**Examples of HIGH and CRITICAL rules** (all with tests):

| Category | Examples |
|---|---|
| Recursive or forced deletion | `rm -r`/`-rf` (HIGH), on `/`, `~`, `$HOME`, `/*`, `.`, system paths or with `--no-preserve-root` (CRITICAL); `Remove-Item -Recurse` (HIGH), on `C:\`, `$env:USERPROFILE`, `$env:SystemRoot` (CRITICAL); `rd /s`, `del /s /q`; `find -delete`; `git clean -fdx` |
| Disks and partitions | `dd of=/dev/…`, `mkfs*`, `fdisk`, `parted`, `wipefs`, `shred`; `format`, `diskpart`, `Format-Volume`, `Clear-Disk`, `Remove-Partition`, `Initialize-Disk`; `cipher /w`; `bcdedit`; redirect to `/dev/sd*` or `/dev/nvme*` |
| Privilege escalation | `sudo`, `doas`, `su`, `pkexec`, `runas`, `Start-Process -Verb RunAs`, `gsudo` (the inner command is analysed too) |
| Remote code execution | `curl … \| sh`, `wget -O- \| bash`, `bash <(curl …)`, `sh -c "$(curl …)"`, `iwr … \| iex`, `iex (irm …)`, `Invoke-Expression (New-Object Net.WebClient).DownloadString(…)`, `certutil -urlcache`, `bitsadmin /transfer` |
| System configuration | writes or redirects to `/etc`, `/boot`, `/usr`, `/sys`; `systemctl stop/disable/mask`; `sysctl -w`; `iptables`/`ufw`/`nft`; `chmod -R`/`chown -R`; `chmod 777`; `reg add/delete`; `Set-ItemProperty HKLM:`; `Set-ExecutionPolicy`; `setx PATH` (truncates to 1024 characters); `bcdedit`; `sc config/delete`; user and group changes; `crontab -r` |
| Credentials and secrets | reading `~/.ssh/id_*`, `~/.aws/credentials`, `.env`, `/etc/shadow`, `~/.netrc`, `~/.docker/config.json`, `~/.kube/config`, `~/.git-credentials`, `~/.codex/auth.json`; `security find-generic-password`; `cmdkey /list`; `Get-Credential` export; dumping environment variables (`env`, `printenv`, `Get-ChildItem env:`, `set`: MEDIUM with a "may print secrets" warning); sending files with `curl -d @file`/`-F` (CRITICAL when combined with credential paths) |
| Security tooling | `Set-MpPreference -Disable*`, `setenforce 0`, disabling firewalls (CRITICAL) |
| Destructive VCS and container operations | `git push --force`, `git reset --hard`, `git branch -D`, `git checkout -- .`, `git stash clear`; `docker system prune -a`, `docker volume rm/prune`, `docker run --privileged` or `-v /:/…`; `kubectl delete` |
| System state | `shutdown`, `reboot`, `Stop-Computer`, `kill -9 -1`, fork bombs, `taskkill /f` on system processes |

Each finding carries the rule ID, the level, a human-readable reason and the
offending fragment. The UI shows all of them.

### 6.2 Other validation layers

- **Shell compatibility:** detects constructs from the wrong shell.
  - Bash-isms in PowerShell or CMD: `export`, `VAR=x cmd`, `2>/dev/null`,
    `$(…)` in CMD, `&&` on PowerShell 5.1, `rm -rf`, `grep`, a trailing `\`
    line continuation.
  - PowerShell or CMD syntax in POSIX shells: `$env:`, `%VAR%`, cmdlets.
  - A detected mismatch triggers the repair round-trip. If it persists, the
    command is shown with a blocking warning.
- **Native syntax check:** used when available, with a 3 s timeout. It never
  executes anything.
  - Bash: `bash -n`. zsh: `zsh -n`. fish: `fish --no-execute`.
  - PowerShell:
    `[System.Management.Automation.Language.Parser]::ParseInput(...)` run in
    `pwsh`/`powershell -NoProfile`.
  - Bash and zsh are also checked in-process by `mvdan.cc/sh`.
  - CMD has no parser; the tokenizer does basic quote and paren balance checks.
- **Utility availability:** command names not on PATH (and not builtins,
  cmdlets or functions known from the environment) produce a warning such as
  "`docker` is not installed".

### 6.3 Policies

The defaults never execute anything without confirmation.

```toml
[safety]
low      = "confirm"   # press E / Enter
medium   = "confirm"
high     = "type"      # must type "yes"
critical = "type"      # "type" or "block"
auto_execute = "never" # opt-in: "low" auto-runs only rule-verified LOW commands
```

Sandboxing: ezsh does **not** claim to sandbox anything. Parsing text is not
isolation. Real isolation would mean bubblewrap or Landlock on Linux, Windows
Sandbox or AppContainer, or the macOS sandbox. That is out of scope for now and
documented as a possible future opt-in.

---

## 7. Execution and shell integration

### 7.1 Two execution modes

**A. Integrated mode (recommended).** The installers, or
`ezsh init <shell> --install`, save the integration script and add a marked
block that loads it to the shell's profile:

| Shell | What loads it |
|---|---|
| Bash, zsh, fish | A block in `~/.bashrc`, `~/.zshrc` or `config.fish` that sources `init.bash`, `init.zsh` or `init.fish` from the state directory. `eval "$(ezsh init bash)"` also works, but starts ezsh in every new shell. |
| PowerShell | A block in the profile(s) that dot-sources `%LOCALAPPDATA%\ezsh\init.ps1` |
| CMD | `ezsh init cmd --install` registers a `doskey` macro file through the `HKCU\Software\Microsoft\Command Processor\AutoRun` key (asks first) |

Each time ezsh runs, it rewrites saved scripts that no longer match the
running build (after an update, or when it has moved), keeping their key
binding. A saved script whose ezsh path no longer exists falls back to the
`ezsh` on PATH. So no install method, including package managers, needs a
step after an update.

Running `ezsh init` from the profile starts ezsh in every new shell. That is
cheap on Linux and macOS, but on Windows antivirus can delay each start of an
unsigned `ezsh.exe` by seconds. So PowerShell loads a saved script, and
`--save` works for every shell (Git Bash too). Bash, zsh and fish wrappers
read the handoff file with shell builtins and, on Windows, call
`/usr/bin/mktemp` and `/usr/bin/rm` directly. In Git Bash, a second MSYS2 or
Cygwin install earlier on PATH maps `/tmp` to a different folder, so its
`cat` would read a different, empty file.

How it works:

1. The init script defines an `ezsh` shell function. The function calls the
   binary with `--integration <shell> --shell-version … --handoff <tempfile>`.
2. You review and approve the command in the binary.
3. The binary writes the approved command to the handoff file and exits.
4. The **function then runs the command inside your current shell session**
   with `eval`, `Invoke-Expression`, or `call` on a handoff batch file for
   CMD.
5. It adds the command to your shell history (`history -s`, `print -s`,
   `PSConsoleReadLine.AddToHistory`).

Effects:

- `cd`, `export`/`$env:`, `pushd`, `set` and so on persist in the session.
  Aliases, functions and session variables are available to the command.
- The command shows up in shell history as if you had typed it.

The init scripts also install an optional **key binding widget** (Bash
`bind -x`, zsh ZLE, fish `bind`, PSReadLine `Set-PSReadLineKeyHandler`):

1. Type a natural-language request at your normal prompt.
2. Press the key; the default is `Ctrl+G` and it is configurable.
3. The line is **replaced in place** by the generated command.
4. You run it with Enter.

That is the most native experience, and execution stays in your hands.

**B. Standalone mode** (no integration, or `ezsh "…"` from a script):

- ezsh runs the command in a **child process of the detected shell**, in the
  current working directory, with the full inherited environment:
  - Bash: `bash -c`. zsh: `zsh -c`. fish: `fish -c`.
  - PowerShell: `pwsh` or `powershell -NoProfile -EncodedCommand <UTF-16LE base64>`.
    Encoding avoids every quoting pitfall on 5.1.
  - CMD: `cmd.exe /d /s /c "<cmd>"` built through `SysProcAttr.CmdLine`.
- If the command changes session state (`cd`, `export`, `set`, `$env:`,
  `Set-Location`), ezsh warns that the change won't persist and suggests
  integrated mode.

### 7.2 Run-time behaviour

- stdin, stdout and stderr are **inherited**, not captured. Interactive
  programs (`less`, `sudo` password prompts, `vim`), colours and progress bars
  work normally.
  - ezsh shows the exit code and duration afterwards.
  - Output is not stored, which satisfies "don't retain sensitive output".
  - Only the exit code goes into the conversation history.
- **Ctrl-C** reaches the running command (same console and foreground process
  group). ezsh itself ignores it while a child is running, then returns to the
  REPL.
- **Timeouts** are configurable (`execution.timeout`, off by default because
  commands may be interactive).
  - Unix: SIGTERM, then SIGKILL after a grace period.
  - Windows: a Job Object kills the whole process tree.

### 7.3 Known fidelity limits (documented, not hidden)

- PowerShell: the wrapper function runs the command in function scope.
  `Set-Location`, `$env:` changes and side effects persist; *new PowerShell
  variables* (`$x = …`) are scoped to the function unless written as
  `$global:x`. The key binding widget has no such limit.
- fish: the same for `set` without `-g`.
- CMD: the handoff batch file converts interactive syntax to batch syntax
  (`%i` → `%%i` for `FOR` variables, with `%VAR%` references preserved).
  Tests cover this conversion.

---

## 8. Terminal experience

```
PS C:\Users\dev\Projects> ezsh
ezsh · pwsh 7.5 · Windows 11 · ollama/gpt-oss:20b
❯ find all files larger than 100MB
⠼ generating… (gpt-oss:20b, thinking)

  Get-ChildItem -Recurse -File |
      Where-Object { $_.Length -gt 100MB } |
      Select-Object FullName, Length

  Lists every file under the current directory larger than 100 MB.
  Risk: LOW (read-only)

  [E]xecute  [C]opy  [M]odify  [X]plain  [R]efine  [Q]uit
```

- **Modify:** opens the command in a line editor prefilled with the text. It
  supports multi-line commands, and the edited command is re-validated.
- **Explain:** shows the per-part breakdown.
- **Refine:** a follow-up instruction ("only .log files") that keeps
  conversation context.
- **REPL commands:** `/model`, `/models`, `/provider`, `/env`, `/history`,
  `/clear`, `/shell`, `/config`, `/help`, `/exit`.
- **One-shot:** `ezsh "kill whatever is on port 3000"` (prints, then asks).
- **Script-friendly:** `ezsh --print "…"` prints only the command to stdout
  and never executes.
- Colours via chroma, respecting `NO_COLOR`, the terminal's capabilities and
  `--no-color`. The spinner goes to stderr only when stderr is a TTY.

### Conversation context

- A bounded, in-memory ring holds the last 6 turns (configurable). It stores
  request, response JSON, the final edited command and the exit code. Command
  **output is never stored**.
- "Now run it" and "sort those by size" resolve against the previous turn.
- `/clear` resets it. Nothing is written to disk unless
  `history.persist = true`, which keeps commands only, never output, in the
  user state directory.

---

## 9. Configuration

TOML in the OS config directory:

- Windows: `%APPDATA%\ezsh\config.toml`
- macOS and Linux: `$XDG_CONFIG_HOME/ezsh/config.toml`, falling back to
  `~/.config/ezsh/config.toml`

`ezsh config path|show|edit|set key value` manages it. All keys are optional,
and a missing file means defaults.

```toml
provider = "ollama"            # ollama | codex | openai
model    = "gpt-oss:20b"       # per-provider defaults below override this

[ollama]
host = "http://localhost:11434"
keep_alive = "10m"
think = "low"                  # low|medium|high|true|false|"" (model default)
num_ctx = 8192

[codex]
binary = "codex"
model = ""                     # "" = Codex's own default
reasoning_effort = "low"
models = []                    # fallback list if app-server listing is unavailable

[openai]
base_url = "https://api.openai.com/v1"
api_key_env = "OPENAI_API_KEY"
model = "gpt-5.5"

[generation]
temperature = 0.1
max_tokens = 1024
timeout = "120s"

[shell]
override = ""                  # force a shell; "" = detect
syntax_check = true

[execution]
timeout = "0s"                 # 0 = none

[safety]
low = "confirm"
medium = "confirm"
high = "type"
critical = "type"
auto_execute = "never"

[history]
turns = 6
persist = false

[ui]
color = "auto"
keybinding = "ctrl-g"

[log]
level = "warn"                 # logs go to the state dir; prompts are logged only at "debug"
```

Each value can also be overridden by an environment variable:
`EZSH_PROVIDER`, `EZSH_MODEL`, `EZSH_OLLAMA_HOST`, …

---

## 10. Testing strategy

| Area | How |
|---|---|
| Environment detection | `Probe` is an interface. Fixtures in `testdata/env/*.json` describe a process tree, environment variables, files and command outputs for Windows PS 5.1, PS 7 under Windows Terminal, CMD, Ubuntu Bash, WSL1 and WSL2 Ubuntu, macOS zsh and Bash 3.2, Git Bash, and fish. The detector must produce the expected `Environment` for each. |
| Providers | `httptest` servers emulate Ollama: down, no models, multiple models, model 404, slow load (timeout), malformed or truncated stream, thinking stream. A fake `codex` executable (a Go test helper binary) emulates logged out, auth failure, JSONL success, `turn.failed`, hang and app-server `model/list`. The OpenAI provider gets the same treatment. |
| Engine | Fake provider returning fixed outputs: fenced JSON, wrong shell (checks the repair round-trip), clarification and refusal responses, and a model saying LOW for `rm -rf /` (the final level must be CRITICAL). |
| Safety | Table-driven tests with several hundred cases per shell family: `rm -rf`, `Remove-Item -Recurse`, `format`, `diskpart`, `dd`, `sudo`, `chmod`, `curl \| sh`, `iwr \| iex`, credential paths, obfuscation (aliases, parameter prefixes, `bash -c` nesting, `xargs`), plus false-positive guards (`grep rm file`, `echo "rm -rf /"` is LOW). |
| Command corpus | `testdata/corpus/*.yaml`: about 40 requests (list files, search contents, large files, port owner, kill process, mkdir, copy/move, Git history, Docker, Python venv, package install, log search). Each has an expected command for pwsh, powershell 5.1, cmd, bash, zsh and fish. Offline tests check that every expected command passes the compatibility check and native syntax for its shell and gets the right risk. An opt-in **live evaluation** (`go test -tags live ./eval/...` or `ezsh eval`) runs the corpus against your real Ollama or Codex models and scores shell correctness, syntax validity and risk agreement. |
| Execution | Real child processes for whichever shells exist on the test host. CMD and PowerShell tests run on Windows CI. |
| CI | GitHub Actions matrix: `ubuntu-latest` (Bash, plus zsh and fish installed), `windows-latest` (pwsh 7, Windows PowerShell 5.1, CMD), `macos-latest` (zsh, Bash 3.2). The Windows- and macOS-specific code runs for real there. |

---

## 11. Risks and limitations

1. **Codex app-server is marked experimental.** It is used only for model
   listing, behind a fallback, so a protocol change degrades to "configured
   models plus Codex default" instead of breaking generation.
2. **Codex is an agent, not a raw completion API.**
   - `codex exec` wraps ezsh's prompt in Codex's own coding-agent
     instructions.
   - Temperature and max-tokens cannot be set; only model and reasoning effort
     map across.
   - Each call has startup and agent-loop overhead, typically a few seconds
     more than a direct API call.
   - Calls count against your ChatGPT plan's Codex usage limits.
   - Mitigations: low reasoning effort, `--ephemeral`, an empty working
     directory, the read-only sandbox, and the optional app-server transport
     later (persistent process, ezsh's own `baseInstructions`).
3. **No direct use of Codex credentials.** Reading `~/.codex/auth.json` and
   calling the ChatGPT backend would be faster, but it is an internal,
   unsupported interface and would mean handling your tokens. ezsh won't do
   it. If you want direct cloud access with full control over parameters, the
   OpenAI-compatible provider with a normal API key is the supported route.
4. **Verification gap in this build environment.**
   - This container is Linux with Bash only. Windows (PowerShell 5.1 and 7,
     CMD, the Toolhelp32 process walk, Job Objects, `cmd.exe` quoting) and
     macOS code is cross-compiled and unit-tested against fixtures, but it
     first runs for real on the GitHub Actions Windows and macOS runners.
   - The Ollama and OpenAI hosts are unreachable from here, so provider tests
     use faithful fakes built from the Ollama v0.40.19 API types and the
     Codex 0.172.0 protocol schema.
   - Real model quality needs the live evaluation on your machine.
5. **Text-based risk analysis is heuristic.**
   - Determined obfuscation can defeat rules. Mitigations: LOW requires
     positive evidence; dynamic code is HIGH; and every command is reviewed
     before execution.
   - The rules are a safety net, not a security boundary.
6. **Small local models plus structured output.**
   - Quality varies. Grammar-constrained decoding guarantees valid JSON, not
     a correct command.
   - Thinking models add latency; ezsh defaults to the lowest thinking level.
7. **Parent-shell fidelity limits** in PowerShell, fish and CMD (§7.3).
8. **WSL2 to Windows-host Ollama networking** needs mirrored mode or
   `OLLAMA_HOST=0.0.0.0` on Windows. ezsh detects this case and explains it.
9. **PowerShell syntax check and version probe cost 0.3–1 s** to start
   PowerShell. Both are skipped when integration supplies the version, cached,
   and run concurrently with rendering.

---

## 12. Phased implementation plan

| Phase | Deliverables | Exit criteria |
|---|---|---|
| **1. Research and architecture** | This document | Approved |
| **2. MVP** | Go module and CLI skeleton; config; environment detector (Windows: PS 5.1, PS 7, CMD, Windows Terminal; WSL1/2 Ubuntu; Linux Bash); Ollama provider (discovery, `/api/show` capabilities, streaming, schema `format`, think levels, timeouts); prompt builder with PowerShell, CMD and Bash guidance; engine (parse, lenient extraction, repair retry); REPL and one-shot modes; review menu (execute, copy, modify, cancel); standalone execution through the detected shell; first safety pass (minimal rules) | `go test ./...` green; cross-compiles for windows/amd64, windows/arm64, linux/amd64, linux/arm64, darwin/arm64; manual REPL session against a fake Ollama |
| **3. Cloud providers** | Codex provider (exec plus app-server model listing, auth status, JSONL progress, typed errors); OpenAI-compatible provider; `/provider` and `/model` switching; `ezsh models` | Provider test matrix green, including auth failure, timeouts and malformed output |
| **4. Safety and reliability** | Full rule engine (POSIX AST, PowerShell, CMD, fish); compatibility checker; native syntax checks; policies (confirm/type/block); execution timeouts and cancellation; Job Objects; corpus and safety suites | Safety suite green; "model says LOW" bypass tests prove the final level escalates |
| **5. Platform and UX** | `ezsh init` for Bash, zsh, fish, PowerShell and CMD (handoff plus key binding widgets); macOS (sysctl process walk, BSD userland); fish; history and refinement polish; `ezsh doctor`; README with Windows, WSL and Linux examples; user guide; developer docs; GitHub Actions CI matrix; release build script | CI green on all three OSes; documentation complete |

Each phase lands as its own commit(s) on `claude/ezsh-nlp-shell-commands-15pcd5`.

---

## 13. Implementation status

All five phases are done. These are the places where the result differs from
the plan above, and the limits that remain.

**Changes from the plan:**

- **Distribution (v1.0).** Instead of winget and Scoop manifests, ezsh ships:
  - one-line install scripts (`scripts/install.sh` for `curl | sh`,
    `scripts/install.ps1` for `irm | iex`) that download the release for the
    computer, check `SHA256SUMS` and set up shell integration. Files fetched
    by `curl` and `Invoke-WebRequest` carry no Mark of the Web or quarantine
    flag, so the unsigned binary runs without SmartScreen or Gatekeeper
    prompts, the same as a local build; CI checks this;
  - npm packages: one per platform (`@ezsh/<os>-<cpu>`) plus `ezsh`, whose
    small Node launcher starts the matching binary. Shell detection skips
    `node`/`npx` parents, and on Windows looks past the `sh` that npm's
    launcher leaves between Git Bash and node;
  - `go install` and building from source, as before.
- **First-run model download.** With Ollama and no models, ezsh offers to
  pull the recommended model (Gemma 4 E4B from Hugging Face,
  `hf.co/ggml-org/gemma-4-E4B-it-GGUF`) through `/api/pull`, and
  `ezsh models --pull` does it on request.

- **No chroma, no atotto/clipboard.**
  - Highlighting uses a small built-in, shell-aware highlighter in the 16 ANSI
    colors, so it follows the terminal's light or dark theme. Removing chroma
    cut startup from about 19 ms to about 4 ms (`ezsh init` runs in every new
    shell) and the binary from about 13 MB to under 9 MB.
  - The clipboard uses the Win32 API directly; `clip.exe` (UTF-16) on WSL;
    `pbcopy`, `wl-copy`, `xclip` or `xsel` elsewhere; and OSC 52 as the
    fallback.
- **Typed `yes` for HIGH/CRITICAL** is the policy value `type`.
  `safety.critical` cannot be set to `confirm`.
- **Enter is the run key** (`e` still works). Keys typed while a command is
  being generated are discarded before the menu appears, so an early Enter
  can't run an unseen command; HIGH/CRITICAL still require typing `yes`.
- **Placeholders** (`<PID>`, `/path/to/...`) are a repairable validation
  error, and ezsh will not run a command until they're edited out.
- **Conversation continuity is per terminal.** It's keyed by the shell's
  process ID, with a 30-minute TTL, and stores requests and commands only.
  Follow-ups therefore work across separate `ezsh` invocations, not just
  inside the REPL.
- **REPL resume after integrated execution.** The shell wrapper restarts
  ezsh with `--resume --last-exit N`, so an interactive session survives
  commands that ran in the user's own shell (Bash, zsh, fish, PowerShell).
- **`ezsh check`** analyses any command without a model and exits with the
  risk level.
- **The model corpus** is JSON (`testdata/corpus/corpus.json`), not YAML, to
  avoid a dependency. The live evaluation is
  `go test -tags live ./internal/eval`.

**Known limits:**

- **CMD:**
  - There is no automatic REPL resume after a handed-off command (doskey
    macros can't loop); run `ezsh` again and the conversation continues.
  - There is no key-binding widget, because `cmd.exe` has no line-editor
    hooks.
- **PowerShell and fish integration:** new variables created by a handed-off
  command are scoped to the wrapper function (§7.3). The key binding has no
  such limit.
- **Codex** model listing depends on the app-server interface, which Codex
  marks experimental; it falls back to `codex.models`. Generation uses the
  documented `codex exec`.
- **Not verified on real hardware during development:**
  - Ollama with real models: provider tests use faithful fakes. Run the live
    evaluation on your machine to measure real model quality.
  - The Windows-specific code paths (process tree, console, clipboard,
    registry, `cmd.exe` quoting, PowerShell encoding, PowerShell parser
    checks) run on the GitHub Actions Windows runner, not on a
    developer's desktop.
- **No sandbox.** Safety analysis is text-based; deliberate obfuscation can
  defeat it. That is why LOW requires positive evidence and every command
  needs explicit approval.

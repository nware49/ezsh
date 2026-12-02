# ezsh user guide

- [Ways to use ezsh](#ways-to-use-ezsh)
- [The review screen](#the-review-screen)
- [Interactive session commands](#interactive-session-commands)
- [Subcommands](#subcommands)
- [Conversations and follow-ups](#conversations-and-follow-ups)
- [Risk levels and policies](#risk-levels-and-policies)
- [Shell detection](#shell-detection)
- [Shell integration in detail](#shell-integration-in-detail)
- [Providers](#providers)
- [Configuration reference](#configuration-reference)
- [Environment variables](#environment-variables)
- [Files and privacy](#files-and-privacy)

---

## Ways to use ezsh

| Mode | How | What happens |
|---|---|---|
| Interactive session | `ezsh` | A prompt (`ezsh ❯`) where each request is reviewed and run, with follow-ups. |
| One-shot | `ezsh <request>` | Generate one command, review it, then exit. Quote the request if it contains shell characters: `ezsh "files bigger than 1GB & older than a year"`. |
| Print only | `ezsh --print <request>` | Prints just the command on stdout and never runs anything. Clarifying questions go to stderr with exit code 3, refusals with exit code 4. |
| Key binding | type on your normal prompt, press **Ctrl+G** | The prompt line is replaced by the command, and you press Enter yourself. Requires [shell integration](#shell-integration-in-detail). |

**Subcommands vs. requests:** a request whose first word is a subcommand name
(`init`, `env`, `models`, `config`, `check`, `doctor`, `help`, `version`) would
be treated as that subcommand. Quote the request (`ezsh "init a repo here"`)
or put `--` first (`ezsh -- init a repo here`).

### Global options

| Option | Meaning |
|---|---|
| `-p, --provider NAME` | `ollama`, `codex`, `claude` or `openai`, for this run only. |
| `-m, --model NAME` | The model for this run. |
| `-s, --shell NAME` | Target shell: `pwsh`, `powershell` (5.1), `cmd`, `bash`, `zsh`, `fish`, `sh`. |
| `-c, --config PATH` | Use another config file. |
| `--no-color` | Plain output. `NO_COLOR` is also respected. |
| `--debug` | Log prompts and model replies to the log file. |

---

## The review screen

```text
  find . -type f -name '*.log' -mtime +30 -delete

  Deletes .log files older than 30 days under the current directory.
  ↳ Assuming "old" means older than 30 days
  ⚠ Deleted files cannot be recovered
  Risk: HIGH · deletes every matching file (find -delete)
        (the model rated this MEDIUM; ezsh's own checks raised it)

  [enter] run  [c] copy  [m] modify  [x] explain  [1] alternative  [q] cancel
```

| Key | Action |
|---|---|
| `Enter` (or `e`) | Run the command, after any confirmation the [risk policy](#risk-levels-and-policies) requires. With integration, the label reads *run in shell* and the command runs in your own session. |
| `c` | Copy the command to the clipboard. |
| `m` | Edit the command inline. Multi-line commands open in `$VISUAL` / `$EDITOR` (Notepad on Windows). Edited commands are checked again. |
| `x` | Show the breakdown (what each part does) and any alternatives. |
| `1`–`9` | Switch to an alternative command. |
| `q`, `Esc`, `Ctrl+C` | Cancel. Nothing is run. |

Keys you type while the command is still being generated are discarded
before the menu appears, so an impatient extra Enter can't run a command you
haven't seen. HIGH and CRITICAL commands still require typing `yes` (by
default), so Enter alone never runs them.

In key-binding mode, `Enter` *inserts* the command into your prompt instead;
nothing is executed until you press Enter again in your shell.

### What ezsh shows

- **Assumptions (↳):** what the model assumed when the request was ambiguous.
- **Warnings (⚠):** side effects, plus problems ezsh found itself. Examples:
  a tool that isn't installed, a change that won't persist without
  integration, or a placeholder such as `<PID>`.
- **Problems (✗):** the command probably won't work as written. Examples:
  wrong-shell syntax, or a parse error from the shell's own parser.
  - Before you see a problem, ezsh has already asked the model once to fix
    it (`generation.max_repairs`).
  - If you still choose to run the command, ezsh asks you to confirm.
- **Risk:** the final level and the reasons for it.
  - If the model rated the command lower than ezsh's rules did, the screen
    says so.

---

## Interactive session commands

| Command | Action |
|---|---|
| `/model` | Pick a model from the list (asks whether to save it as the default). |
| `/model NAME [--default]` | Switch model; `--default` saves it to the config. |
| `/models` | List models for the current provider. |
| `/provider [NAME] [--default]` | Show or switch provider. |
| `/shell [NAME]` | Show or change the target shell. Commands then run through that shell's executable, not your session. |
| `/env` | Show the detected environment. |
| `/history` | Show this conversation, including exit codes. |
| `/clear` | Forget the conversation (also deletes this terminal's saved session). |
| `/copy` | Copy the last command. |
| `/run` or "now run it" | Review and run the last command again. |
| `/config` | Show where the config file is and the current settings. |
| `/exit`, `Ctrl+D` | Quit. |

---

## Subcommands

### `ezsh init <shell> [--key KEY | --no-key] [--save | --install | --uninstall]`

Prints the integration script for `bash`, `zsh`, `fish`, `powershell` (both
editions) or `cmd`.

`--save` writes the script to a file instead and prints the line that loads
it from your profile. The file is `init.ps1`, `init.bash`, `init.zsh` or
`init.fish` in `%LOCALAPPDATA%\ezsh` on Windows, otherwise in
`$XDG_STATE_HOME/ezsh` (by default `~/.local/state/ezsh`).
Loading a saved file means opening a shell doesn't start ezsh. That matters on
Windows, where antivirus can make each start of `ezsh.exe` slow, and it is
the setup the README recommends for PowerShell. The file holds the path to
the ezsh executable and the key binding:

- Whenever ezsh runs, it rewrites saved scripts that no longer match it,
  for example after an update or when it has moved, keeping each one's key
  binding. The Command Prompt macro file is kept up to date the same way.
- If the saved path no longer exists, the script falls back to the `ezsh` on
  your PATH, which then rewrites the script.
- After you change `ui.keybinding`, run `--save` (or `--install`) again.

`--install` saves the script as `--save` does, then adds a marked block that
loads it to the shell's profile. The install scripts (`install.sh`,
`install.ps1`, `build.ps1`) run this for you; after `npm install -g @nware49/ezsh` or
`go install`, run it yourself.

| Shell | Profile it edits |
|---|---|
| bash | `~/.bashrc` (macOS: also `~/.bash_profile` if that file doesn't load `~/.bashrc`; Git Bash: creates a `~/.bash_profile` that loads `~/.bashrc` if there is no login profile) |
| zsh | `$ZDOTDIR/.zshrc` (default `~/.zshrc`) |
| fish | `$XDG_CONFIG_HOME/fish/config.fish` (default `~/.config/fish/config.fish`) |
| powershell, pwsh | Windows: `Documents\WindowsPowerShell\Microsoft.PowerShell_profile.ps1`, and `Documents\PowerShell\...` if PowerShell 7 is installed. Elsewhere: `~/.config/powershell/Microsoft.PowerShell_profile.ps1` |

- The block sits between `# >>> ezsh shell integration >>>` and
  `# <<< ezsh shell integration <<<`. Running `--install` again replaces it,
  so you never get duplicates.
- Lines elsewhere in the profile that already load ezsh integration for that
  shell (`eval "$(ezsh init bash)"`, or a line that sources a saved script) are
  commented out, so it isn't loaded twice.
- The block skips loading quietly if the saved script is missing.
- Symlinked profiles (dotfile managers) are edited through the link, and file
  permissions are kept.
- `--uninstall` removes the block and the saved script.

For CMD:

- `ezsh init cmd --install` loads the macro in every new `cmd.exe` window.
  It asks first, then adds `doskey /macrofile=...` to
  `HKCU\Software\Microsoft\Command Processor\AutoRun`, keeping whatever was
  there.
- `--uninstall` removes it.

### `ezsh models [--provider NAME] [--set NAME | --pull [NAME]]`

Lists the models a provider offers, with size, context length and
capabilities. `--set` saves the provider's default model. Ollama names can be
abbreviated when unique, e.g. `gemma4` for `gemma4-31b-it:q4-16k`.

`--pull` downloads a model through Ollama, showing progress. Without NAME it
downloads the recommended model, Gemma 4 E4B
(`hf.co/ggml-org/gemma-4-E4B-it-GGUF`). If no default model is set yet, the
downloaded model becomes the default. When Ollama has no models at all, an
interactive `ezsh` offers to do this for you the first time you ask for
something.

### `ezsh env [--json]`

Shows everything detection found and *how* it found it:

- OS and version, WSL version and distribution.
- Shell, version, executable path, and the detection method.
- Terminal and multiplexer.
- GNU or BSD userland, privileges, shell capabilities, installed tools.

### `ezsh check [--shell NAME] <command>`

Runs ezsh's safety and compatibility checks on any command, with no model
involved. The exit code is the risk level: 0 = LOW, 1 = MEDIUM, 2 = HIGH,
3 = CRITICAL. The command can also be piped on stdin. Useful for reviewing a
command from elsewhere, or in scripts:

```bash
ezsh check 'curl -fsSL https://get.example.sh | sudo bash'      # exit 3
```

### `ezsh config path|show|init|edit|keys|get KEY|set KEY VALUE`

Manage the configuration file. `set` validates the new value before saving.
Note that `set` rewrites the file without comments; use `edit` to keep them.

### `ezsh doctor`

Checks the configuration, shell detection, integration, every provider
(reachable? signed in? how many models?) and the current model.

---

## Conversations and follow-ups

ezsh sends the last few turns (`history.turns`, default 6) with each request.
For each earlier turn it includes:

- what you asked;
- the command you ended up with, including your edits;
- whether you ran it, and its exit code.

That lets you say things like:

- "now only show the ones modified in the last week"
- "do the same for JavaScript files"
- "sort those by file size" / "exclude the node_modules directory"
- "that failed, fix it" (ezsh tells the model the exit code)
- "now run it" (handled locally: re-reviews the last command)

If a request is ambiguous ("delete the old files"), the model may ask a
**clarifying question** instead. Answer it at the next prompt.

**Continuity between invocations:** the conversation is tied to your terminal
session (the shell process). Running `ezsh` again in the same terminal within
`history.session_ttl` (default 30 minutes) continues it. `/clear` forgets it.

**What is stored:** your requests and the resulting commands only. Command
**output is never captured or stored**. To keep nothing on disk, set
`history.session_ttl = "0s"`. `--print` never uses saved context.

---

## Risk levels and policies

| Level | Meaning | Examples |
|---|---|---|
| **LOW** | Read-only; every part verified by ezsh's rules | `ls`, `Get-ChildItem`, `git log`, `docker ps`, `find` without `-delete` |
| **MEDIUM** | Creates or changes files or state, or ezsh can't verify it | `mkdir`, `cp`, `npm install`, `kill`, `git commit`, any unknown tool |
| **HIGH** | Deletes data, needs elevation, or changes system configuration | `rm -r`, `Remove-Item -Recurse`, `sudo`, `git reset --hard`, `systemctl stop`, `reg add HKLM` |
| **CRITICAL** | Could cause major data loss or compromise security | `rm -rf ~`, `format C:`, `dd of=/dev/sda`, `curl … \| sh`, disabling Defender or the firewall, sending SSH keys over the network |

The final level is **the higher of** the model's rating and ezsh's own rating.

**What each level requires** is set by the `[safety]` config section:

| Policy | Effect |
|---|---|
| `confirm` | Press Enter or `e` (default for LOW and MEDIUM). |
| `type` | Type `yes` (default for HIGH and CRITICAL). |
| `block` | Never run. You can still copy the command. CRITICAL cannot be set to `confirm`. |

`safety.auto_execute = "low"` runs commands immediately when **ezsh's rules**
(not the model) verify them as read-only, with no warnings or placeholders.
The default is `never`.

**What the rules analyse.** For Bash and zsh this uses a real shell parser.
They look inside:

- pipelines and `$(...)` / `<(...)` substitutions;
- `bash -c '...'`, `sh -c`, `eval`, `ssh host '...'`;
- `powershell -Command`, `-EncodedCommand` (decoded) and `cmd /c`;
- `find -exec`, `xargs` and `sudo`;
- PowerShell script blocks and subexpressions;
- CMD `FOR /F` loops.

They also check redirection targets: overwriting `/etc/hosts` is CRITICAL;
appending to `~/.bashrc` gets a warning.

Text-based analysis can be fooled by deliberate obfuscation. It is a safety
net for your review, not a security boundary.

---

## Shell detection

ezsh uses the first of these that works:

1. **`--shell` / `shell.override`.**
2. **Shell integration.** The wrapper passes the exact shell, version and
   process ID.
3. **The process tree.** ezsh walks up from its parent to the first known
   shell, skipping wrappers like `sudo`, `npx` and `env`. It stops at
   terminals like Windows Terminal, which is reported as the *terminal*,
   never as the shell.
4. **Environment variables, as a last resort.**
   - PowerShell: the layout of `PSModulePath`.
   - CMD: `PROMPT`.
   - Others: `$SHELL`, which is your *login* shell and not necessarily the
     current one.

**Shell versions** are probed once and cached per executable (path, size and
modification time). Starting PowerShell just to read its version takes a
noticeable fraction of a second; with integration, no probe is needed.

---

## Shell integration in detail

`ezsh init <shell>` defines an `ezsh` function. When you approve a command:

1. ezsh writes the command to a private temporary file and exits.
2. The function runs the command **in your shell**:
   - Bash, zsh, fish: `eval`.
   - PowerShell: `Invoke-Expression`.
   - CMD: `CALL` on a batch file, with `%` signs converted for batch syntax.
3. It adds the command to your history.
4. If you were in an interactive session, it starts ezsh again with the exit
   code, and the conversation continues.

**Limitations:**

- **PowerShell:** the command runs inside the `ezsh` function's scope.
  - `Set-Location`, `$env:` changes, imported modules and side effects
    persist.
  - New `$variables` don't, unless written as `$global:name`.
  - The Ctrl+G key binding has no such limit, because you run the command
    yourself.
- **fish:** the same applies to `set` without `-g`.
- **CMD:**
  - There is no automatic return to the interactive session; run `ezsh`
    again (the conversation continues).
  - The key binding isn't available, because `cmd.exe` has no line-editor
    hooks.

---

## Providers

### Ollama

| Setting | Default |
|---|---|
| `ollama.host` | `$OLLAMA_HOST`, else `http://localhost:11434`. Values like `0.0.0.0:11434` are fine. |
| `ollama.model` | Picked on first use from your installed models. Recommended: Gemma 4 E4B, installed with `ollama pull hf.co/ggml-org/gemma-4-E4B-it-GGUF`. |
| `ollama.think` | Lowest level the model supports. `gpt-oss` accepts `low`/`medium`/`high`; others take `true`/`false`. |
| `ollama.num_ctx` | 8192 |
| `ollama.load_timeout` | 3 minutes for the first token. Large models can take a while to load. |
| `ollama.keep_alive` | `10m` keeps the model loaded between requests. |

**Discovery.** ezsh discovers models with `/api/tags` and reads each model's
capabilities from `/api/show`. Embedding-only models are hidden. Cloud models
proxied by Ollama are marked, and are prompted without grammar-constrained
output, which those models don't support.

**WSL2.** If `localhost` doesn't answer and no host is configured, ezsh also
tries the Windows host's address.

### Codex

| Setting | Default |
|---|---|
| `codex.binary` | `codex` |
| `codex.model` | Empty: Codex's own default. |
| `codex.reasoning_effort` | `low` |
| `codex.profile` | Optional Codex config profile. |
| `codex.models` | Fallback model list if `codex app-server` can't list models. |

How ezsh calls Codex:

- **Generation:** `codex exec`, with:
  - `--json --output-schema --sandbox read-only --ephemeral --ignore-rules
    --skip-git-repo-check`;
  - an empty temporary working directory, so Codex never reads your project;
  - the prompt on stdin.
- **Flag compatibility:** flags your Codex version doesn't support are
  detected from `codex exec --help` and left out.
- **Model list:** from `codex app-server`, cached for 24 hours per Codex
  version.
- **Credentials:** Codex uses its own saved sign-in. ezsh never reads it.

### OpenAI-compatible

| Setting | Default |
|---|---|
| `openai.base_url` | `https://api.openai.com/v1`. Also works with OpenRouter, LM Studio (`http://localhost:1234/v1`), vLLM, llama.cpp server, and others. |
| `openai.api_key_env` | `OPENAI_API_KEY`. The *name* of the variable holding the key; keys are never written to the config. Local endpoints need no key. |
| `openai.model` | — |

ezsh requests strict JSON-schema output. If the server rejects that, or
rejects `temperature` or `max_tokens`, ezsh retries without them.

---

## Configuration reference

The file lives at `%APPDATA%\ezsh\config.toml` (Windows) or
`$XDG_CONFIG_HOME/ezsh/config.toml`, i.e. `~/.config/ezsh/config.toml` (Linux,
macOS, WSL). `EZSH_CONFIG` overrides the location. `ezsh config init` writes a
commented copy of every setting.

| Key | Default | Description |
|---|---|---|
| `provider` | `ollama` | `ollama`, `codex`, `claude` or `openai` |
| `ollama.host` | `""` | Server URL. Empty means `$OLLAMA_HOST`, else localhost. |
| `ollama.model` | `""` | Default model. Empty means ask on first use. |
| `ollama.keep_alive` | `10m` | How long Ollama keeps the model loaded |
| `ollama.think` | `""` | `low`, `medium`, `high`, `max`, `true`, `false`, or empty for the lowest supported |
| `ollama.num_ctx` | `8192` | Context window (0 = model default) |
| `ollama.load_timeout` | `3m0s` | Maximum wait for the first token |
| `codex.binary` | `codex` | Codex CLI executable |
| `codex.model` | `""` | Empty means Codex's default |
| `codex.reasoning_effort` | `low` | Passed as `model_reasoning_effort` |
| `codex.profile` | `""` | Codex `-p` profile |
| `codex.models` | `[]` | Fallback model list |
| `openai.base_url` | `https://api.openai.com/v1` | Any OpenAI-compatible endpoint |
| `openai.api_key_env` | `OPENAI_API_KEY` | Name of the variable holding the key |
| `openai.model` | `""` | Model name |
| `generation.temperature` | `0.1` | Sampling temperature |
| `generation.max_tokens` | `1024` | Answer token budget; thinking models get extra |
| `generation.timeout` | `4m0s` | Overall time limit per request |
| `generation.max_repairs` | `1` | Automatic correction round-trips (0–3) |
| `shell.override` | `""` | Force a target shell |
| `shell.syntax_check` | `true` | Check commands with the shell's own parser |
| `shell.probe_version` | `true` | Run the shell once to learn its version (cached) |
| `execution.timeout` | `0s` | Kill commands after this long; 0 = no limit |
| `execution.load_profile` | `false` | Load your PowerShell profile when ezsh runs a command itself |
| `safety.low` / `safety.medium` | `confirm` | `confirm`, `type` or `block` |
| `safety.high` / `safety.critical` | `type` | `type` or `block` (`critical` can't be `confirm`) |
| `safety.auto_execute` | `never` | `low` to auto-run rule-verified read-only commands |
| `history.turns` | `6` | Turns sent as context (0–50) |
| `history.session_ttl` | `30m0s` | Keep the conversation per terminal for this long; `0s` disables |
| `history.save_input` | `false` | Remember typed requests for up-arrow across sessions |
| `ui.color` | `auto` | `auto`, `always` or `never` |
| `ui.keybinding` | `ctrl-g` | Key for the prompt-line widget (`ctrl-x`, `alt-x`, `none`) |
| `ui.theme` | `auto` | Reserved for future palettes; highlighting uses your terminal's 16 colors |
| `log.level` | `warn` | `off`, `error`, `warn`, `info` or `debug` (debug includes prompts) |

---

## Environment variables

| Variable | Effect |
|---|---|
| `EZSH_CONFIG` | Path of the config file |
| `EZSH_PROVIDER`, `EZSH_MODEL` | Override the provider, and the current provider's model |
| `EZSH_OLLAMA_HOST` | Override `ollama.host` |
| `OLLAMA_HOST` | Used when `ollama.host` is empty |
| `EZSH_SHELL` | Override the target shell |
| `EZSH_LOG_LEVEL` | Override `log.level` |
| `NO_COLOR` | Disable colors |
| `EZSH_ASCII` | ASCII symbols only, for legacy console fonts |
| `VISUAL`, `EDITOR` | Editor for multi-line edits and `ezsh config edit` |

---

## Files and privacy

| What | Windows | Linux / macOS / WSL |
|---|---|---|
| Config | `%APPDATA%\ezsh\config.toml` | `~/.config/ezsh/config.toml` |
| Log | `%LOCALAPPDATA%\ezsh\ezsh.log` | `~/.local/state/ezsh/ezsh.log` |
| Per-terminal sessions | `%LOCALAPPDATA%\ezsh\sessions\` | `~/.local/state/ezsh/sessions/` |
| Input history (opt-in) | `%LOCALAPPDATA%\ezsh\history` | `~/.local/state/ezsh/history` |
| Caches (model lists, shell versions) | `%LOCALAPPDATA%\ezsh\cache\` | `~/.cache/ezsh/` (macOS: `~/Library/Caches/ezsh`) |

- **Permissions:** files are created readable by your user only.
- **What reaches the model:** only what is needed to generate a command:
  - your request and the recent conversation;
  - OS, shell and version;
  - current directory;
  - the names of installed tools.
- **What never reaches the model:** environment-variable values and command
  output.

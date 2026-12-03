# ezsh

[![Release](https://img.shields.io/github/v/release/nware49/ezsh?sort=semver)](https://github.com/nware49/ezsh/releases/latest)
[![CI](https://github.com/nware49/ezsh/actions/workflows/ci.yml/badge.svg)](https://github.com/nware49/ezsh/actions/workflows/ci.yml)
[![npm](https://img.shields.io/npm/v/@nware49/ezsh)](https://www.npmjs.com/package/@nware49/ezsh)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**Describe what you want; get the right command for the shell you're actually in.**

![ezsh in PowerShell and Git Bash: finding large files, freeing port 3000, and flagging curl | sudo bash as critical](docs/media/demo.gif)

<sub>Recorded with the Claude provider; the wait for the model is sped up.</sub>

ezsh turns plain English into a command for your exact shell and OS:
PowerShell 7 or Windows PowerShell 5.1, Command Prompt, Bash, zsh, fish, or WSL.
For each command it does three things before anything can run:

- **Explains** what the command does.
- **Rates its risk** with its own independent rules.
- **Asks you first**: you review the command and run, copy, edit or cancel it.

It works with local models through [Ollama](https://ollama.com) (we recommend
[Gemma 4 E4B](https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF)), with cloud
models through your existing [Codex](https://developers.openai.com/codex) or
[Claude Code](https://code.claude.com) sign-in, or with any OpenAI-compatible API.

```text
PS C:\Users\dev\Projects> ezsh find all files larger than 100MB

  Get-ChildItem -Recurse -File -ErrorAction SilentlyContinue |
      Where-Object { $_.Length -gt 100MB } |
      Select-Object FullName, Length

  Lists every file under the current folder that is larger than 100 MB.
  Risk: LOW · read-only

  [enter] run in shell  [c] copy  [m] modify  [x] explain  [q] cancel
```

The same request in WSL produces `find . -type f -size +100M -exec ls -lh {} +`.
In Command Prompt it uses `dir`/`forfiles`, or calls PowerShell explicitly.
ezsh never sends a Bash command to PowerShell.

---

## Install

**macOS, Linux and WSL:**

```bash
curl -fsSL https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.sh | sh
```

**Windows (PowerShell):**

```powershell
irm https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.ps1 | iex
```

The installer picks the build for your computer, checks it against the
release's checksums, installs it for your user only (no administrator
rights) and sets up [shell integration](#shell-integration-recommended).
Then open a new terminal (on Windows, `ezsh` already works in the same
window) and ask for something:

```bash
ezsh show me the ten largest files here
```

You can also install with `npm install -g @nware49/ezsh`, with `go install`, or by
building from source: see [More ways to install](#more-ways-to-install).

---

## Contents

- [Install](#install)
- [Quick start](#quick-start)
- [More ways to install](#more-ways-to-install)
- [Shell integration](#shell-integration-recommended)
- [Examples: Windows, WSL, Linux, macOS](#examples)
- [Models and providers](#models-and-providers)
- [Safety](#safety)
- [Configuration](#configuration)
- [Troubleshooting](#troubleshooting)
- [Documentation](#documentation)
- [License](#license)

---

## Quick start

1. **Install** ezsh with the command [above](#install).

2. **Choose a model.**
   - **Local (the default):** install [Ollama](https://ollama.com/download).
     The first time you ask ezsh something, it offers to download the
     recommended model, Gemma 4 E4B
     ([`ggml-org/gemma-4-E4B-it-GGUF`](https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF)).
     It's small and quick, which suits short, frequent requests. To download
     it yourself, run `ezsh models --pull`, or
     `ollama pull hf.co/ggml-org/gemma-4-E4B-it-GGUF`.
   - **Cloud, through a sign-in you already have:**
     [Codex](#codex-cloud-models-through-your-existing-sign-in) or
     [Claude](#claude-your-claude-plan-through-claude-code). Run
     `ezsh config set provider codex` (or `claude`).

3. **Check that everything is found:**

   ```bash
   ezsh doctor
   ```

4. **Ask for something**, either one-shot or in an interactive session:

   ```bash
   ezsh show me the ten largest files here
   ezsh
   ```

   Or type a request at your normal prompt and press **Ctrl+G**.

If you have several Ollama models, ezsh asks which one to use the first time.
Change it later with `ezsh models --set NAME`, or `/model` in a session.

---

## More ways to install

### What the install scripts do

- They download the latest [release](https://github.com/nware49/ezsh/releases)
  for your OS and CPU (x64 or ARM64) and check it against the release's
  `SHA256SUMS`. Nothing is installed if the check fails.
- They install it for your user: `~/.local/bin/ezsh`, or
  `%LOCALAPPDATA%\Programs\ezsh\ezsh.exe`, which is added to your user PATH.
- They set up [shell integration](#shell-integration-recommended).
- **No SmartScreen or Gatekeeper prompt.** Windows SmartScreen and macOS
  Gatekeeper ask before running an unsigned program that carries the
  "downloaded from the internet" mark: the Mark of the Web on Windows, the
  quarantine flag on macOS. Browsers add that mark; `curl` and PowerShell's
  `Invoke-WebRequest` don't. CI checks this on every change.

Options:

| | macOS, Linux, WSL | Windows (set before `irm ... \| iex`) |
|---|---|---|
| A specific version | `curl ... \| sh -s -- --version v1.0.0` | `$env:EZSH_VERSION = 'v1.0.0'` |
| Don't edit shell profiles | `curl ... \| sh -s -- --no-shell-setup` | `$env:EZSH_NO_SHELL_SETUP = '1'` |
| Install somewhere else | `curl ... \| PREFIX=/opt/ezsh sh` (installs into `/opt/ezsh/bin`) | `$env:EZSH_INSTALL_DIR = 'C:\Tools\ezsh'` |
| Leave PATH alone | (it's never changed) | `$env:EZSH_NO_PATH = '1'` |

**To read the script before running it:**

```bash
curl -fsSLO https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.sh
less install.sh
sh install.sh
```

```powershell
irm https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.ps1 -OutFile install.ps1
notepad install.ps1
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

**Updating:** run the install command again (or `npm update -g @nware49/ezsh`). ezsh
keeps its saved shell-integration scripts up to date by itself.

**Uninstalling:** run `ezsh init <shell> --uninstall` for each shell you set
up (`ezsh init cmd --uninstall` for Command Prompt), then delete the
program. Your settings are in `~/.config/ezsh` (`%APPDATA%\ezsh` on Windows).

### npm

```bash
npm install -g @nware49/ezsh
ezsh init bash --install      # your shell: bash, zsh, fish or powershell
```

- The package is `@nware49/ezsh` (npm doesn't accept the plain name `ezsh`);
  the command it installs is `ezsh`.
- npm installs only the build for your computer, from one of the package's
  optional dependencies (`ezsh-linux-x64`, `ezsh-win32-x64`, and so on).
  Installing with optional dependencies turned off (`--omit=optional`) leaves
  the program out.
- npm doesn't run setup scripts, so set up
  [shell integration](#shell-integration-recommended) with the second
  command. For Command Prompt, run `ezsh init cmd --install`.

### Go

```bash
go install github.com/nware49/ezsh/cmd/ezsh@latest
ezsh init bash --install      # your shell
```

This installs into `$(go env GOPATH)/bin` and needs Go 1.26 or newer.

### Build from source

A program you compile yourself never carries the download mark either. You
need [Go 1.26 or newer](https://go.dev/dl/) and Git.

**Windows (PowerShell):**

```powershell
winget install GoLang.Go Git.Git        # if you don't have them; then open a new terminal
git clone https://github.com/nware49/ezsh.git
cd ezsh
powershell -ExecutionPolicy Bypass -File .\scripts\build.ps1
```

`build.ps1` compiles `ezsh.exe` into `%LOCALAPPDATA%\Programs\ezsh`, adds that
folder to your user PATH, and sets up shell integration for PowerShell (and
for Git Bash, if Git for Windows is installed). Pass `-NoShellSetup` to leave
your profiles alone.

**Linux, WSL and macOS:**

```bash
git clone https://github.com/nware49/ezsh.git
cd ezsh
./scripts/install.sh            # builds this clone into ~/.local/bin
```

Run from a clone, `install.sh` builds that clone instead of downloading a
release (`--download` makes it download anyway).

> **WSL:** install ezsh *inside* WSL to get the Linux program. The Windows
> `ezsh.exe` and the Linux `ezsh` are separate, and you can have both.

**Locked-down corporate machines:**

- AppLocker or Windows Defender Application Control (WDAC) may still refuse
  unsigned programs in user-writable folders, however they got there. Ask IT
  to allow-list the program or sign it with your organisation's certificate.
- If `go` can't download modules through your proxy, set `GOPROXY` (for
  example `go env -w GOPROXY=direct`) or ask IT for the company Go proxy.

### Download a binary yourself

Each [release](https://github.com/nware49/ezsh/releases) has the program for
every platform, with `SHA256SUMS` to check it (`sha256sum -c SHA256SUMS
--ignore-missing`). A copy you download with a browser carries the download
mark, so SmartScreen or Gatekeeper asks before its first run. Put it on your
PATH and run `ezsh init <shell> --install`.

---

## Shell integration (recommended)

Shell integration makes approved commands run **in your current shell
session**, and adds the Ctrl+G key binding. **The installers set it up for
you**, so there's nothing to add by hand:

- `install.ps1` and `build.ps1` (Windows): PowerShell 7 and Windows
  PowerShell profiles, plus `~/.bashrc` for Git Bash when Git for Windows is
  installed.
- `install.sh` (Linux, macOS, WSL): your login shell (`$SHELL`), plus any other
  bash, zsh or fish whose profile already exists.
- With npm or `go install`, run `ezsh init <shell> --install` once yourself.

Each one saves the integration script and adds a marked block that loads it
to the shell's profile:

```bash
# >>> ezsh shell integration >>>
# Added by the ezsh installer. Remove with `ezsh init <shell> --uninstall`.
[ -f '/home/you/.local/state/ezsh/init.bash' ] && . '/home/you/.local/state/ezsh/init.bash'
# <<< ezsh shell integration <<<
```

- Running the installer again updates the block instead of adding another
  one.
- An older `eval "$(ezsh init bash)"` (or similar) line in the same profile is
  commented out, so the integration isn't loaded twice.
- To set it up for another shell yourself: `ezsh init <shell> --install`
  (bash, zsh, fish, powershell). To remove it: `ezsh init <shell> --uninstall`.
- **Command Prompt** is not set up automatically. Run `ezsh init cmd --install`
  once; it asks first, then adds a `doskey` macro through the per-user AutoRun
  registry value.

**Why a saved script?** Profiles load a saved file instead of running
`ezsh init` in every new shell. On Windows, antivirus can hold up each launch
of `ezsh.exe` for seconds, so ezsh.exe starts only when you use it.

- ezsh rewrites the saved script itself whenever it has been updated or
  moved, so updating through npm or any other way needs no extra step.
- If the saved script points at an ezsh that no longer exists, it uses the
  `ezsh` on your PATH instead.
- After you change `ui.keybinding`, run `ezsh init <shell> --install` again.

**What changes with integration:**

- `cd`, `export` / `$env:` / `set`, aliases and functions **persist** after
  the command runs.
- The command is added to your **shell history**, as if you had typed it.
- In an interactive `ezsh` session, you return to the `ezsh ❯` prompt
  afterwards, and the conversation continues.
- **Key binding:** type a request on your normal prompt and press **Ctrl+G**.
  The line is replaced by the generated command, and you press Enter to run it.
  To change the key, set `ui.keybinding` (e.g. `alt-e`) or pass
  `ezsh init <shell> --key alt-e`. To disable it, use `--no-key`.

**Without integration,** ezsh runs the command itself, using a child process
of your detected shell in the current directory with your environment. Changes
to the directory or variables end with that process. ezsh warns you when a
command would make such a change.

---

## Examples

### Windows PowerShell / PowerShell 7

```text
PS> ezsh kill whatever is using port 3000
  Get-NetTCPConnection -LocalPort 3000 -State Listen |
      ForEach-Object { Stop-Process -Id $_.OwningProcess -Force }
  Risk: MEDIUM · stops running processes

PS> ezsh create a folder test-project and make it a git repo
  New-Item -ItemType Directory -Name test-project; Set-Location test-project; git init
```

In Windows PowerShell 5.1, ezsh knows that `&&` doesn't exist and that `curl`
is an alias for `Invoke-WebRequest`. If a model gets either wrong, ezsh catches
it and asks the model to fix it.

### Command Prompt

```text
C:\src> ezsh show which process is listening on port 8080
  netstat -ano | findstr :8080

C:\src> ezsh delete all .tmp files in this folder and below
  del /s /q *.tmp
  Risk: HIGH · recursively deletes without confirmation (no Recycle Bin)
  Type yes to run it:
```

### WSL (Ubuntu)

```text
$ ezsh open this folder in Windows Explorer
  explorer.exe .

$ ezsh copy the last command's output to the Windows clipboard
  ... | clip.exe
```

ezsh knows when it's in WSL1 or WSL2 and which distribution, and that Windows
drives are under `/mnt/c`. In WSL2, if Ollama runs on the Windows side, ezsh
also tries the Windows host's address (see [Troubleshooting](#troubleshooting)).

### Linux (Bash)

```text
$ ezsh find all git branches already merged into main
  git branch --merged main

$ ezsh now delete them except main
  git branch --merged main | grep -v '^\*\|main' | xargs -r git branch -d
  Risk: MEDIUM · deletes branches
```

### macOS (zsh)

```text
% ezsh replace foo with bar in config.yaml
  sed -i '' 's/foo/bar/g' config.yaml        # BSD sed syntax, not GNU
```

**Conversations:** follow-ups refine the previous command. For example, "now
only the ones modified this week", "sort those by size", "exclude
node_modules" or "now run it". The context lasts across `ezsh` calls in the
same terminal for 30 minutes (configurable).

---

## Models and providers

| Provider | What it uses | Setup |
|---|---|---|
| `ollama` (default) | Your locally installed Ollama models, discovered automatically | `ollama pull hf.co/ggml-org/gemma-4-E4B-it-GGUF` (recommended), or any other model |
| `codex` | Cloud models through your **existing Codex CLI sign-in** | `codex login` |
| `claude` | Claude models through your **existing Claude Code sign-in** (counts toward your Claude plan's usage, not API billing) | Sign in once by running `claude` |
| `openai` | Any OpenAI-compatible `/v1/chat/completions` API (OpenAI, OpenRouter, LM Studio, vLLM, llama.cpp server, ...) | Set `OPENAI_API_KEY`, or the variable named in `openai.api_key_env` |

- **Switch providers and models:**
  - One run: `ezsh -p codex -m <model> ...`
  - In a session: `/provider codex` or `/model`
  - Permanently: `ezsh models --set NAME` or `ezsh config set provider codex`
- **List models:** `ezsh models` (current provider) or
  `ezsh models --provider codex`.

### Codex: cloud models through your existing sign-in

ezsh uses only the Codex CLI's documented interfaces:

- **Generation:** `codex exec` in non-interactive mode, with structured output
  (`--output-schema`), a read-only sandbox, an ephemeral session and an empty
  working directory.
- **Sign-in status:** `codex login status`.
- **Model list:** `codex app-server` → `model/list`. Codex marks this interface
  as experimental, so if it fails ezsh falls back to `codex.models` in the
  config.

ezsh **never reads, copies or forwards your Codex credentials**. Codex handles
authentication itself, exactly as when you use it directly. Requests count
toward your plan's Codex usage limits.

Expect each request to take a few seconds longer than with a direct API.
Lowering `codex.reasoning_effort` helps.

### Claude: your Claude plan through Claude Code

ezsh runs `claude -p` (print mode) with structured output (`--json-schema`),
**every tool disabled** (`--tools ""`), no MCP servers, no settings files, no
saved session and an empty working directory. Claude Code signs in by itself;
ezsh never reads its credentials.

- Requests count toward your Claude Pro/Max/Team **plan usage limits**.
- `claude.subscription_only = true` (the default) hides `ANTHROPIC_API_KEY`
  and `ANTHROPIC_AUTH_TOKEN` from the CLI, so it can't switch to pay-per-token
  API billing behind your back.
- The default model is `haiku`, which is the fastest and uses the least of your
  limits. Use `ezsh models --provider claude` to see `sonnet` and `opus`.
- `ezsh doctor` shows which plan you're signed in with.

```bash
ezsh config set provider claude
ezsh models --set haiku          # or sonnet / opus
```

### Local models

- **Recommended model:** Gemma 4 E4B from
  [`ggml-org/gemma-4-E4B-it-GGUF`](https://huggingface.co/ggml-org/gemma-4-E4B-it-GGUF).
  Ollama pulls it straight from Hugging Face with
  `ollama pull hf.co/ggml-org/gemma-4-E4B-it-GGUF` and lists it as
  `hf.co/ggml-org/gemma-4-E4B-it-GGUF:latest`.
- **Without Ollama:** run the same model with llama.cpp's server and point the
  `openai` provider at it (local servers need no API key):

  ```bash
  llama-server -hf ggml-org/gemma-4-E4B-it-GGUF        # serves on port 8080
  ezsh config set provider openai
  ezsh config set openai.base_url http://localhost:8080/v1
  ```

- **Thinking models** (e.g. `gpt-oss`): ezsh uses the lowest thinking level
  the model supports, for speed. Change it with `ollama.think`.
- **Structured output:** ezsh asks Ollama to constrain the reply to its JSON
  schema. If a model still produces something unusable or for the wrong shell,
  ezsh sends one automatic correction request.
- **Score your models:** to see how well a model does on your shells, run the
  [live evaluation](docs/DEVELOPMENT.md#live-model-evaluation).

---

## Safety

- **Nothing runs without your explicit action.**
  - **LOW / MEDIUM:** press Enter (or `e`). Keys typed while the command is
    still being generated are discarded, so an early Enter can't run a
    command you haven't seen.
  - **HIGH / CRITICAL:** you must type `yes`.
  - Every level can be set to `block` instead.
- **ezsh rates risk itself.** The model's own risk label can only *raise* the
  level, never lower it.
  - A command is **LOW** only if every part of it is known to be read-only.
  - Anything ezsh can't verify is at least **MEDIUM**.
  - Code ezsh can't see (`eval $var`, `iex`, encoded commands) is **HIGH**.
- **What the rules recognise:** for Bash and zsh, ezsh uses a real shell
  parser; PowerShell, CMD and fish use dedicated tokenizers. They recognise:
  - Recursive and root deletion: `rm -rf`, `Remove-Item -Recurse`,
    `rd /s`, `del /s`.
  - Disk tools: `format`, `diskpart`, `dd`, `mkfs`.
  - Privilege escalation: `sudo`, `Start-Process -Verb RunAs`, `runas`.
  - Remote scripts piped into a shell: `curl ... | sh`, `iwr ... | iex`.
  - System configuration changes and credential/secret files.
  - Destructive `git`, `docker`, `kubectl` and `terraform` operations.
- **Try it on any command:** `ezsh check 'curl https://x.sh | sudo bash'`.
- **Other checks before you see a command:**
  - Shell syntax, using the shell's own parser where available (`bash -n`,
    `zsh -n`, `fish --no-execute`, the PowerShell parser).
  - Placeholders like `<PID>`.
  - Tools that aren't installed.

ezsh is a safety net for **your** review, not a sandbox. Read commands before
you run them.

---

## Configuration

The config file is optional; every key has a sensible default.

- **Location:** `%APPDATA%\ezsh\config.toml` on Windows,
  `~/.config/ezsh/config.toml` elsewhere.
- **Managing it:**

  ```bash
  ezsh config init            # write a commented config file
  ezsh config edit
  ezsh config set ollama.model hf.co/ggml-org/gemma-4-E4B-it-GGUF
  ezsh config set safety.critical block
  ezsh config keys            # list every setting
  ```

All settings are described in the [user guide](docs/USER_GUIDE.md#configuration-reference).

---

## Troubleshooting

| Problem | Fix |
|---|---|
| `cannot reach Ollama` | Start Ollama (`ollama serve` or the app). Using a non-default address? Set `ollama.host` or `OLLAMA_HOST`. |
| WSL2 can't reach Ollama running on Windows | Turn on WSL [mirrored networking](https://learn.microsoft.com/windows/wsl/networking#mirrored-mode-networking), or set `OLLAMA_HOST=0.0.0.0` for the Windows Ollama app. ezsh tries the Windows host address automatically. |
| `Codex is not signed in` | Run `codex login`; check with `codex login status`. |
| The wrong shell is detected | Run `ezsh env` to see how it was detected. Override with `--shell pwsh` or `shell.override`, or enable [shell integration](#shell-integration-recommended), which reports the shell exactly. |
| PowerShell says running scripts is disabled (your profile, `install.ps1` or `build.ps1`) | The execution policy is `Restricted` or `AllSigned`. `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned` allows scripts you write or install yourself; `powershell -ExecutionPolicy Bypass -File <script>` runs one script once. |
| `the ezsh program for <platform> is not installed` (npm) | npm left out the optional dependency that holds the program. Reinstall without `--omit=optional`: `npm install -g @nware49/ezsh`. |
| `no models are available from ollama` | Run `ezsh models --pull` to download the recommended model, or `ollama pull <model>`. |
| `cd` from ezsh didn't stick | Enable [shell integration](#shell-integration-recommended). |
| New terminal windows open slowly | If your profile runs `ezsh init ...`, load a [saved script](#shell-integration-recommended) instead. If `Measure-Command { ezsh.exe --version }` takes more than a fraction of a second, something on the machine is delaying each start of `ezsh.exe`, usually antivirus scanning it, and every ezsh request pays that cost too. Ask whoever manages the machine. |
| Colors look wrong / odd symbols | `--no-color`, `NO_COLOR=1`, or `EZSH_ASCII=1` for ASCII-only symbols. |

`ezsh doctor` checks most of these in one go. Logs are in
`%LOCALAPPDATA%\ezsh\ezsh.log` (Windows) or `~/.local/state/ezsh/ezsh.log`. Use
`--debug` to include prompts and replies.

---

## Documentation

- [User guide](docs/USER_GUIDE.md): every mode, key, command and setting.
- [Architecture](docs/ARCHITECTURE.md): design and rationale.
- [Development](docs/DEVELOPMENT.md): building, testing, adding providers,
  shells and safety rules.

The project status and its known limits are listed in the
[architecture document](docs/ARCHITECTURE.md#13-implementation-status).

---

## License

ezsh is released under the [MIT License](LICENSE).

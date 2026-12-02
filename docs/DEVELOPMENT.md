# Developing ezsh

## Layout

```
cmd/ezsh/                 entry point (calls cli.Main)
internal/
  cli/                    UI, REPL, one-shot/print/widget modes, review menu,
                          subcommands, clipboard, highlighter
  env/                    environment detection behind a mockable Probe;
                          testdata/*.json platform fixtures
  proc/                   cross-platform process inspection and tree killing
  config/                 TOML config, defaults (default.toml), validation, set/get
  provider/               Provider interface, typed errors, registry
    ollama/  codex/  claude/  openai/
  schema/                 response JSON Schema and lenient parser
  prompt/                 system prompt and shell rules, message building
  conversation/           bounded history and per-terminal persistence
  engine/                 generate → parse → validate → repair → classify
  safety/                 risk analysis and validation (see below)
  execute/                run through the detected shell; handoff files
  shellinit/              `ezsh init` scripts (scripts/*) and key bindings
  eval/                   corpus loader, offline corpus test, live model evaluation
testdata/corpus/          natural-language requests with correct commands per shell
scripts/                  install.sh and install.ps1 (download a release, or build
                          a clone with install.sh), build.ps1 (build on Windows)
npm/                      npm packaging: build.mjs and the @nware49/ezsh launcher
docs/                     architecture, user guide, this file
```

Dependencies are deliberately few:

| Module | Purpose |
|---|---|
| `mvdan.cc/sh/v3` | Bash/sh/zsh parser |
| `github.com/ergochat/readline` | Line editor |
| `github.com/pelletier/go-toml/v2` | Config file |
| `golang.org/x/sys`, `golang.org/x/term` | OS APIs and raw terminal mode |

## Building

```bash
go build ./cmd/ezsh          # or: make build / ./scripts/install.sh / scripts\build.ps1
make cross                   # all six release targets into dist/
```

- **Go version:** 1.26+. An older `go` downloads the right toolchain
  automatically (`GOTOOLCHAIN=auto`).
- **Version string:** set at build time with
  `-ldflags "-X github.com/nware49/ezsh/internal/cli.Version=v1.2.3"`.
  Without it, ezsh reports `dev+<commit>`.

## Releasing

Push an annotated version tag from `main`:

```bash
git tag -a v1.2.3 -m v1.2.3 && git push origin v1.2.3
```

`.github/workflows/release.yml` then does the rest:

1. **Tests:** vet and the full test suite on Ubuntu, Windows and macOS. A
   failure stops the release.
2. **Build:** all six targets (`windows`, `linux`, `darwin` × `amd64`,
   `arm64`), static (`CGO_ENABLED=0`), with the tag stamped in as the version,
   named `ezsh-<tag>-<os>-<arch>[.exe]`, plus `SHA256SUMS`. A smoke test checks
   that the Linux binary reports the tag.
3. **Release:** creates the GitHub Release with an install section and
   GitHub's generated change list. Tags with a hyphen (`v1.2.3-rc1`) become
   pre-releases.
4. **npm:** builds the packages with `npm/build.mjs` (one per platform,
   `ezsh-<os>-<cpu>`, holding its binary, then `@nware49/ezsh`, which lists them as
   optional dependencies and starts the matching one), installs the Linux one
   as a smoke test, and publishes them with
   [provenance](https://docs.npmjs.com/generating-provenance-statements),
   platform packages first. Pre-releases get the `next` dist-tag. Versions
   already on npm are skipped, so rerunning is safe. Versions npm stages
   for approval are listed in a warning (see below).
5. **Verify:** runs `install.sh` and `install.ps1` on Ubuntu, macOS and
   Windows, as the README shows them, and checks they install the new tag.

**npm setup (once):** the npm job only warns until it has a token.

1. On npmjs.com, sign in to the account that will own the packages: `ezsh`
   and the six platform packages, `ezsh-linux-x64`, `ezsh-linux-arm64`,
   `ezsh-darwin-x64`, `ezsh-darwin-arm64`, `ezsh-win32-x64` and
   `ezsh-win32-arm64`. They are unscoped, so no organization is needed (the
   `ezsh` organization name belongs to someone else).
2. Create a granular access token with read and write access to all
   packages (the packages don't exist until the first publish, so a token
   limited to selected packages can't create them).
3. Add it to the repository as the Actions secret `NPM_TOKEN`
   (Settings → Secrets and variables → Actions).

**Two-factor authentication and staged publishing.** CI can't type a
one-time password, so what happens on publish depends on the token:

- **Token with "bypass two-factor authentication":** CI publishes directly.
- **Token without it:** npm *stages* each package: it is uploaded but stays
  hidden (the registry shows a `0.0.0-stage` placeholder for a new package)
  until you approve it. The npm job lists the staged versions in a warning.
  Approve them with npm 12 or later:

  ```bash
  npm login
  npm stage list                  # the staged versions and their ids
  npm stage approve <id>          # asks for your one-time password; once per package
  ```

  Approve the platform packages before `@nware49/ezsh`.

Once the packages exist, npm's
[trusted publishing](https://docs.npmjs.com/trusted-publishers) can replace
the token: for each package, run
`npm trust github <package> --file release.yml --repo nware49/ezsh --allow-publish`,
then delete the `NPM_TOKEN` secret. The job already requests the
`id-token: write` permission this needs.

To use your own notes, replace the generated ones afterwards with
`gh release edit v1.2.3 --notes-file notes.md`. If a release for the tag
already exists, the workflow keeps its notes and only uploads the binaries,
replacing any with the same name. To rebuild the assets for an existing tag,
run the workflow by hand (Actions → release → Run workflow) and enter the tag.

### What CI checks in the installers and packages

CI checks the distribution on Linux, macOS and Windows on every push:

- **installers:** runs `install.sh` from a clone (builds it) and piped into
  `sh` (downloads the latest release), and `install.ps1` through
  `Invoke-Expression` in Windows PowerShell 5.1 and again in PowerShell 7.
  It fails if the installed program carries the macOS quarantine flag or the
  Windows Mark of the Web.
- **npm package:** builds the packages for the runner's platform with
  `node npm/build.mjs --tag v0.0.0-ci --allow-missing`, installs them with
  npm, and runs `ezsh` through npm's shims in bash, PowerShell 7 and Command
  Prompt. ezsh must still detect the right shell behind node.

## Testing

```bash
go test ./...                # everything below except the live evaluation
go vet ./...
GOOS=windows go vet ./...    # Windows-only files compile-checked from any OS
GOOS=darwin go vet ./...
```

| Suite | What it covers |
|---|---|
| `internal/env` | 17 JSON fixtures of complete machines: Windows PowerShell 5.1 under conhost, PowerShell 7 under Windows Terminal, CMD, PowerShell started via `npx`, Explorer fallback, Git Bash, Ubuntu, WSL1, WSL2, macOS zsh and Bash 3.2, fish in tmux, `sudo` wrappers, Alpine/BusyBox, overrides, environment fallback. Add a case by dropping a JSON file into `internal/env/testdata/`. |
| `internal/safety` | ~250 risk cases across Bash, zsh, fish, PowerShell 7/5.1 and CMD. Covers: proof that a model saying "low" can't lower the result; session-change detection; compatibility checks (alias flags, PS 5.1 `&&`, GNU vs BSD, Bash 3.2, fish, POSIX sh); placeholders; availability; native syntax checks via the real `bash`/`zsh`/`fish` when installed. |
| `internal/eval` (offline) | Every command in `testdata/corpus/corpus.json` (36 requests × up to 6 shells = 214 commands) must pass validation for its shell and get the expected risk. On Windows CI the PowerShell commands are also checked by PowerShell's own parser. |
| `internal/provider/*` | `httptest` fakes of the Ollama and OpenAI APIs. The test binary doubles as a fake `codex` executable (see `TestMain` in `codex_test.go`), covering signed-out, rate-limited, bad model, timeout, older CLI and app-server JSON-RPC. |
| `internal/execute` | Real execution through every installed shell: exit codes, cwd and environment inheritance, timeouts killing the whole process tree. On Windows: CMD quoting, PowerShell `-EncodedCommand` and exit-code propagation. |
| `internal/shellinit` | Runs the generated Bash/zsh/fish integration in real shells and verifies that `cd` and variables persist in the calling shell, the REPL resumes, and no temporary files are left behind. |
| `internal/cli` | End-to-end runs of `Main` against a fake Ollama: print mode, execution through every installed shell, typed `yes` for HIGH risk, block policy, placeholders, integration handoff, `check` exit codes. |

CI (`.github/workflows/ci.yml`) runs all of this on Ubuntu (with zsh and
fish), Windows (PowerShell 5.1, PowerShell 7, CMD, Git Bash) and macOS. It
also cross-compiles every release target.

### Live model evaluation

The opt-in live evaluation sends each corpus request to a real model for each
shell environment. It scores four things:

- whether the model produced a command;
- whether the command passes validation;
- whether it contains the expected parts;
- whether its final risk is at least the expected level.

```bash
EZSH_EVAL_PROVIDER=ollama EZSH_EVAL_MODEL=hf.co/ggml-org/gemma-4-E4B-it-GGUF \
  go test -tags live -run Live -v -timeout 2h ./internal/eval

# narrow it down:
EZSH_EVAL_SHELLS=pwsh,cmd EZSH_EVAL_CASES=kill-port,find-python ...
# other providers:
EZSH_EVAL_PROVIDER=codex  EZSH_EVAL_MODEL=<model or empty> ...
EZSH_EVAL_PROVIDER=openai EZSH_EVAL_MODEL=gpt-5.5 EZSH_EVAL_OPENAI_BASE_URL=... ...
```

Use it to compare models, or to check that a prompt change helps.

## How a request flows

1. **`cli`** parses arguments, loads config, and calls `env.Detect`. It
   registers the providers and builds an `engine.Engine` for the current
   provider and model.
2. **`engine.Generate`**:
   1. `prompt.System` builds the shell-specific instructions, the
      environment JSON and an example; `prompt.Messages` adds history.
   2. `provider.Generate` returns raw text, with streaming progress shown by
      the spinner.
   3. `schema.Parse` decodes it leniently.
   4. `safety.Validator.Validate` runs the risk analysis plus compatibility,
      syntax, placeholder and availability checks.
   5. On error-level issues or unparseable output, the specific problems are
      sent back once for a repair.
   6. The model's risk is combined as `max(rules, model)`.
3. **`cli.review`** shows the result and waits for a key. Execution goes
   through the policy gate (`approve`). It then either writes the handoff
   file (integration) or calls `execute.Run`.

## Adding a provider

1. Create `internal/provider/<name>/` implementing `provider.Provider`:
   `ID`, `Status`, `ListModels`, `Generate`.
2. Return typed errors with actionable hints: `provider.ErrUnavailable`,
   `ErrAuth`, `ErrModelNotFound`, `ErrTimeout`, `ErrBadResponse`, `ErrNoModel`.
3. Honour `Request.Schema`, using structured output when the backend supports
   it. Engine-level parsing and repair cover backends that don't.
4. Register it in `cli/app.go` (`registerProviders`). Add a config section in
   `config.Config`, `default.toml` (the template test keeps them in sync) and
   `config.Providers`.
5. Test it with an `httptest` fake.

## Adding or changing safety rules

- **Where rules live:**
  - `rules_posix.go`: POSIX utilities and wrappers.
  - `rules_common.go`: git, docker, kubectl, package managers, read-only
    allowlists.
  - `rules_win.go`: CMD built-ins and Windows executables.
  - `rules_powershell.go`: cmdlets.
- **Rule functions** receive an `rc` (command, args, pipeline position). They
  call one of:
  - `r.add(rule, level, reason)` for findings;
  - `r.readOnly()` when the command is verified read-only;
  - `r.inner(args, nil)` to evaluate a wrapped command.
- **Unknown commands** become MEDIUM automatically. Only add something to a
  read-only list if it really never modifies anything.
- **Before committing:** add cases to `safety_test.go`, and run the corpus
  test to make sure no correct command became a false positive.
- **Parsers:**
  - `parse_posix.go` (mvdan.cc/sh AST);
  - `parse_powershell.go`, `parse_cmd.go`, `parse_fish.go` (tokenizers).
  - They all produce the same `cmd`/`pipeline` structures, so one rule can
    serve every shell.

## Adding a shell

1. Add the `env.Shell` constant and update `ParseShell`, `Family` and
   `Capabilities`. Add a version probe in `shellVersion`.
2. Add fixtures in `internal/env/testdata/`.
3. Add shell rules and an example in `prompt/prompt.go`.
4. Add the execution invocation in `execute.Build`.
5. Add a parser for the safety analysis, or map the shell to an existing
   family.
6. Add an integration script in `shellinit/scripts/`.
7. Add corpus commands.

## Design notes

- **Providers move text only.** Parsing, validation and repair happen once,
  in the engine, so every provider behaves the same.
- **Safety is positive-evidence based.** LOW requires every command to be on
  a read-only allowlist; computed or opaque code is HIGH. Text analysis is a
  review aid, not a sandbox.
- **Execution never goes through an extra shell.**
  - PowerShell gets `-EncodedCommand` (UTF-16LE base64), avoiding the 5.1
    quoting bugs.
  - `cmd.exe` gets an exact command line via `SysProcAttr.CmdLine`.
  - POSIX shells get `-c`.
- **Integration uses a handoff file, not stdout.** The binary keeps the
  terminal for its UI, and the shell function reads the approved command from
  a private temp file. This avoids every console-encoding issue on Windows.
- **Ctrl-C** while a command runs is delivered to the command. ezsh catches
  the signal itself (rather than ignoring it, which children would inherit),
  survives, and reports the exit status.

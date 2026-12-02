# ezsh

**Describe what you want; get the right command for the shell you're actually in.**

ezsh turns plain English into a command for your exact shell and OS:
PowerShell 7 or Windows PowerShell 5.1, Command Prompt, Bash, zsh, fish, or WSL.
It explains each command, rates its risk with its own rules, and asks you
before anything runs.

```bash
npm install -g @nware49/ezsh
ezsh init bash --install     # or zsh, fish, powershell; `ezsh init cmd --install` for Command Prompt
ezsh doctor
ezsh find all files larger than 100MB
```

`ezsh init <shell> --install` sets up shell integration, so approved commands
run in your own shell session (`cd` and variables stick) and Ctrl+G turns the
text on your prompt into a command. npm doesn't run install scripts for you,
so run it once yourself.

ezsh works with local models through [Ollama](https://ollama.com) (it offers
to download the recommended one, Gemma 4 E4B), with your existing Codex or
Claude Code sign-in, or with any OpenAI-compatible API.

This package starts the ezsh program for your computer, which npm installs
from one of its optional dependencies (`ezsh-linux-x64`, `ezsh-win32-x64`,
and so on). Installing with optional dependencies turned off leaves it out.

Full documentation: https://github.com/nware49/ezsh

MIT License.

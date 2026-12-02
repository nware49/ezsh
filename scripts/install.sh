#!/bin/sh
# Build ezsh from source and install it for the current user.
# Works on Linux, macOS and WSL. Needs Go 1.26+ (https://go.dev/dl/).
#
#   ./scripts/install.sh                     # installs to ~/.local/bin
#   PREFIX=/usr/local ./scripts/install.sh   # installs to /usr/local/bin
#   ./scripts/install.sh --no-shell-setup    # don't edit shell profiles
#                                            # (or EZSH_NO_SHELL_SETUP=1)
#
# Shell integration is set up for you: the integration script is saved and a
# marked block that loads it is added to the profile of your login shell
# ($SHELL) and of any other installed shell (bash, zsh, fish) whose profile
# already exists. Running this again updates that block instead of adding
# another; `ezsh init <shell> --uninstall` removes it.
set -eu

shell_setup=1
for arg in "$@"; do
  case "$arg" in
    --no-shell-setup) shell_setup=0 ;;
    -h|--help) sed -n '2,14p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $arg" >&2; exit 2 ;;
  esac
done
[ "${EZSH_NO_SHELL_SETUP:-}" = "1" ] && shell_setup=0

cd "$(dirname "$0")/.."
if ! command -v go >/dev/null 2>&1; then
  echo "Go is not installed. Get it from https://go.dev/dl/ (or your package manager), then re-run." >&2
  exit 1
fi

bindir="${PREFIX:-$HOME/.local}/bin"
mkdir -p "$bindir"
version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
ezsh="$bindir/ezsh"

echo "Building ezsh $version ..."
go build -trimpath -ldflags "-s -w -X github.com/nware49/ezsh/internal/cli.Version=$version" -o "$ezsh" ./cmd/ezsh
echo "Installed $ezsh"

path_note=""
case ":$PATH:" in
  *":$bindir:"*) ;;
  *) path_note="export PATH=\"$bindir:\$PATH\"" ;;
esac

# Which shells to set up: the login shell, plus any installed shell whose
# profile already exists (so we never create a profile for an unused shell).
login_shell="$(basename "${SHELL:-}")"
state_dir="${XDG_STATE_HOME:-$HOME/.local/state}/ezsh"
profile_for() {
  case "$1" in
    bash) echo "$HOME/.bashrc" ;;
    zsh)  echo "${ZDOTDIR:-$HOME}/.zshrc" ;;
    fish) echo "${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish" ;;
  esac
}

echo
for sh in bash zsh fish; do
  command -v "$sh" >/dev/null 2>&1 || continue
  if [ "$shell_setup" = 1 ] && { [ "$sh" = "$login_shell" ] || [ -f "$(profile_for "$sh")" ]; }; then
    echo "Setting up $sh integration ..."
    if out="$("$ezsh" init "$sh" --install 2>&1)"; then
      printf '%s\n' "$out" | sed 's/^/  /'
    else
      printf '%s\n' "$out" | sed 's/^/  /' >&2
      echo "  Could not set up $sh. Run this later:  ezsh init $sh --install" >&2
    fi
  elif [ -f "$state_dir/init.$sh" ]; then
    # Saved scripts hold the path to ezsh: refresh them for this build.
    "$ezsh" init "$sh" --save >/dev/null && echo "Refreshed the saved $sh integration script"
  fi
done

# The integration calls ezsh by its full path, but other tools and scripts
# need its folder on PATH.
if [ -n "$path_note" ]; then
  echo
  echo "Note: $bindir is not on your PATH. Add this line to your shell profile:"
  echo "  $path_note"
fi

echo
echo "Next steps:"
echo "  1. Open a new terminal and run:  ezsh doctor"
echo "  2. Type a request at your prompt and press Ctrl+G, or run:  ezsh <request>"
if [ "$shell_setup" = 0 ]; then
  echo "  Shell integration was not set up. To add it:  ezsh init ${login_shell:-bash} --install"
fi

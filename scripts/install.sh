#!/bin/sh
# Build ezsh from source and install it for the current user.
# Works on Linux, macOS and WSL. Needs Go 1.26+ (https://go.dev/dl/).
#
#   ./scripts/install.sh                     # installs to ~/.local/bin
#   PREFIX=/usr/local ./scripts/install.sh   # installs to /usr/local/bin
set -eu

cd "$(dirname "$0")/.."
if ! command -v go >/dev/null 2>&1; then
  echo "Go is not installed. Get it from https://go.dev/dl/ (or your package manager), then re-run." >&2
  exit 1
fi

bindir="${PREFIX:-$HOME/.local}/bin"
mkdir -p "$bindir"
version="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"

echo "Building ezsh $version ..."
go build -trimpath -ldflags "-s -w -X github.com/nware49/ezsh/internal/cli.Version=$version" -o "$bindir/ezsh" ./cmd/ezsh
echo "Installed $bindir/ezsh"

case ":$PATH:" in
  *":$bindir:"*) ;;
  *) echo "Note: $bindir is not on your PATH. Add this to your shell profile:"
     echo "  export PATH=\"$bindir:\$PATH\"" ;;
esac

shell_name="$(basename "${SHELL:-bash}")"
echo
echo "Next steps:"
echo "  1. Enable shell integration (recommended):"
case "$shell_name" in
  zsh)  echo "       echo 'eval \"\$(ezsh init zsh)\"' >> ~/.zshrc" ;;
  fish) echo "       echo 'ezsh init fish | source' >> ~/.config/fish/config.fish" ;;
  *)    echo "       echo 'eval \"\$(ezsh init bash)\"' >> ~/.bashrc" ;;
esac
echo "  2. Open a new terminal and run: ezsh doctor"

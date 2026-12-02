#!/bin/sh
# Install ezsh for the current user on Linux, macOS or WSL:
#
#   curl -fsSL https://raw.githubusercontent.com/nware49/ezsh/main/scripts/install.sh | sh
#
# This downloads the latest release for this computer, checks it against the
# release's SHA256SUMS, installs it into ~/.local/bin and sets up shell
# integration. Run from a clone of the repository (./scripts/install.sh), it
# builds that source with Go instead.
#
# Options (when piping, pass them after `sh -s --`):
#   --version vX.Y.Z   install that release instead of the latest (or EZSH_VERSION)
#   --download         download a release even when run from a clone
#   --from-source      build the clone this script is in (needs Go 1.26+)
#   --no-shell-setup   don't edit shell profiles (or EZSH_NO_SHELL_SETUP=1)
#   PREFIX=/usr/local  install into $PREFIX/bin instead of ~/.local/bin
#
# Shell integration: the integration script is saved and a marked block that
# loads it is added to the profile of your login shell ($SHELL) and of any
# other installed shell (bash, zsh, fish) whose profile already exists.
# Running this again updates that block instead of adding another;
# `ezsh init <shell> --uninstall` removes it.
#
# Everything runs from main() at the end, so a download cut off halfway
# through runs nothing.
set -eu

repo="nware49/ezsh"

say() { printf '%s\n' "$*"; }
die() { printf 'ezsh install: %s\n' "$*" >&2; exit 1; }
has() { command -v "$1" >/dev/null 2>&1; }

# fetch URL FILE
fetch() {
  if has curl; then
    curl -fsSL --retry 3 --proto '=https' --tlsv1.2 -o "$2" "$1"
  elif has wget; then
    wget -q -O "$2" "$1"
  else
    die "curl or wget is needed to download ezsh"
  fi
}

# latest_tag prints the tag of the newest release, e.g. v1.0.0.
latest_tag() {
  if has curl; then
    # github.com/<repo>/releases/latest redirects to .../releases/tag/<tag>;
    # unlike the API, this has no rate limit.
    url="$(curl -fsSLI --retry 3 -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest")" || return 1
    tag="${url##*/}"
  else
    tag="$(wget -q -O - "https://api.github.com/repos/$repo/releases/latest" |
      sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n 1)"
  fi
  case "$tag" in
    v[0-9]*) printf '%s\n' "$tag" ;;
    *) return 1 ;;
  esac
}

sha256_of() {
  if has sha256sum; then
    sha256sum "$1" | awk '{print $1}'
  elif has shasum; then
    shasum -a 256 "$1" | awk '{print $1}'
  elif has openssl; then
    openssl dgst -sha256 "$1" | awk '{print $NF}'
  else
    return 1
  fi
}

platform() {
  case "$(uname -s)" in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    MINGW* | MSYS* | CYGWIN*)
      die "on Windows, install from PowerShell instead:
  irm https://raw.githubusercontent.com/$repo/main/scripts/install.ps1 | iex" ;;
    *) die "there is no prebuilt ezsh for $(uname -s); build it from source: https://github.com/$repo#build-from-source" ;;
  esac
  case "$(uname -m)" in
    x86_64 | amd64) arch=amd64 ;;
    aarch64 | arm64) arch=arm64 ;;
    *) die "there is no prebuilt ezsh for $(uname -m); build it from source: https://github.com/$repo#build-from-source" ;;
  esac
  # A shell running under Rosetta reports x86_64 on Apple silicon.
  if [ "$os" = darwin ] && [ "$arch" = amd64 ] && [ "$(sysctl -n sysctl.proc_translated 2>/dev/null || true)" = 1 ]; then
    arch=arm64
  fi
}

# download_release installs the release binary as $ezsh.
download_release() {
  platform
  tag="${version:-}"
  if [ -z "$tag" ]; then
    tag="$(latest_tag)" || die "could not find the latest release of $repo (is github.com reachable?)"
  fi
  case "$tag" in v*) ;; *) tag="v$tag" ;; esac
  asset="ezsh-$tag-$os-$arch"
  base="https://github.com/$repo/releases/download/$tag"

  tmp="$(mktemp -d 2>/dev/null || mktemp -d -t ezsh)"
  trap 'rm -rf "$tmp"' EXIT
  say "Downloading ezsh $tag for $os/$arch ..."
  fetch "$base/$asset" "$tmp/$asset" || die "could not download $base/$asset"
  fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "could not download $base/SHA256SUMS"
  want="$(awk -v f="$asset" '$2 == f || $2 == "*" f {print $1}' "$tmp/SHA256SUMS")"
  [ -n "$want" ] || die "$asset is not listed in the release's SHA256SUMS"
  got="$(sha256_of "$tmp/$asset")" || die "sha256sum, shasum or openssl is needed to check the download"
  [ "$got" = "$want" ] || die "checksum mismatch for $asset (expected $want, got $got); nothing was installed"
  say "Checksum OK"
  chmod 755 "$tmp/$asset"
  "$tmp/$asset" --version >/dev/null 2>&1 || die "the downloaded ezsh does not run on this computer"

  # Copy next to the target, then rename: replacing a running ezsh works,
  # and nothing ever sees a half-written file.
  mkdir -p "$bindir"
  cp "$tmp/$asset" "$bindir/.ezsh.new.$$"
  mv -f "$bindir/.ezsh.new.$$" "$ezsh"
  say "Installed $ezsh ($tag)"
}

# build_source builds the clone at $src as $ezsh.
build_source() {
  has go || die "Go is not installed. Get it from https://go.dev/dl/ (or your package manager), or run with --download."
  cd "$src"
  v="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
  mkdir -p "$bindir"
  say "Building ezsh $v ..."
  go build -trimpath -ldflags "-s -w -X github.com/nware49/ezsh/internal/cli.Version=$v" -o "$ezsh" ./cmd/ezsh
  say "Installed $ezsh"
}

profile_for() {
  case "$1" in
    bash) echo "$HOME/.bashrc" ;;
    zsh) echo "${ZDOTDIR:-$HOME}/.zshrc" ;;
    fish) echo "${XDG_CONFIG_HOME:-$HOME/.config}/fish/config.fish" ;;
  esac
}

# setup_shells adds integration for the login shell, plus any installed
# shell whose profile already exists (so no profile is created for a shell
# you don't use). Saved scripts of other shells are refreshed by ezsh itself.
setup_shells() {
  login_shell="$(basename "${SHELL:-}")"
  say ""
  for sh in bash zsh fish; do
    has "$sh" || continue
    if [ "$sh" = "$login_shell" ] || [ -f "$(profile_for "$sh")" ]; then
      say "Setting up $sh integration ..."
      if out="$("$ezsh" init "$sh" --install 2>&1)"; then
        printf '%s\n' "$out" | sed 's/^/  /'
      else
        printf '%s\n' "$out" | sed 's/^/  /' >&2
        say "  Could not set up $sh. Run this later:  ezsh init $sh --install" >&2
      fi
    fi
  done
}

main() {
  shell_setup=1
  mode=auto
  version="${EZSH_VERSION:-}"
  while [ $# -gt 0 ]; do
    case "$1" in
      --no-shell-setup) shell_setup=0 ;;
      --download) mode=download ;;
      --from-source) mode=source ;;
      --version)
        [ $# -ge 2 ] || die "--version needs a value, e.g. --version v1.0.0"
        version="$2"
        shift ;;
      --version=*) version="${1#--version=}" ;;
      -h | --help)
        if [ -f "$0" ]; then sed -n '2,25p' "$0" | sed 's/^# \{0,1\}//'; else say "Options: --version vX.Y.Z, --download, --from-source, --no-shell-setup; see https://github.com/$repo/blob/main/scripts/install.sh"; fi
        exit 0 ;;
      *) die "unknown option: $1 (see --help)" ;;
    esac
    shift
  done
  [ "${EZSH_NO_SHELL_SETUP:-}" = "1" ] && shell_setup=0

  # Run as a file from a clone, build that clone; piped from curl, download.
  src=""
  case "$0" in
    */install.sh)
      d="$(cd "$(dirname "$0")/.." 2>/dev/null && pwd)" || d=""
      if [ -n "$d" ] && [ -f "$d/go.mod" ] && [ -d "$d/cmd/ezsh" ]; then src="$d"; fi ;;
  esac
  if [ "$mode" = auto ]; then
    if [ -n "$src" ] && [ -z "$version" ]; then
      if has go; then
        mode=source
      else
        say "Go is not installed, so downloading the latest release instead of building this clone."
        mode=download
      fi
    else
      mode=download
    fi
  fi
  [ "$mode" = source ] && [ -z "$src" ] && die "--from-source needs a clone: git clone https://github.com/$repo && ./ezsh/scripts/install.sh"

  bindir="${PREFIX:-$HOME/.local}/bin"
  ezsh="$bindir/ezsh"
  if [ "$mode" = source ]; then build_source; else download_release; fi

  if [ "$shell_setup" = 1 ]; then setup_shells; fi

  path_note=""
  case ":$PATH:" in
    *":$bindir:"*) ;;
    *) path_note="export PATH=\"$bindir:\$PATH\"" ;;
  esac
  if [ -n "$path_note" ]; then
    say ""
    say "Note: $bindir is not on your PATH. Add this line to your shell profile:"
    say "  $path_note"
  fi

  say ""
  say "Next steps:"
  say "  1. Open a new terminal and run:  ezsh doctor"
  say "  2. Type a request at your prompt and press Ctrl+G, or run:  ezsh <request>"
  if ! has ollama; then
    say "  For local models, install Ollama (https://ollama.com/download); ezsh offers to"
    say "  download the recommended model the first time. Or use your Codex or Claude"
    say "  sign-in:  ezsh config set provider codex   (or claude)"
  fi
  if [ "$shell_setup" = 0 ]; then
    say "  Shell integration was not set up. To add it:  ezsh init $(basename "${SHELL:-bash}") --install"
  fi
}

main "$@"

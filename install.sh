#!/usr/bin/env bash
# wawow installer: installs dependencies, builds from source, then runs `wawow setup`
# (pair via a QR in your browser, start the background collector, register with Claude).
#
#   curl -fsSL https://raw.githubusercontent.com/aysakaysa/wawow/main/install.sh | bash
#
# Re-run it any time to update. Environment overrides:
#   WAWOW_SRC=<dir>      where the source is cloned   (default ~/.local/share/wawow/src)
#   WAWOW_PREFIX=<dir>   where the binary is installed (default ~/.local/bin)
#   WAWOW_REF=<branch>   git branch or tag to build    (default main)
#   WAWOW_NO_SETUP=1     build + install only; skip pairing and Claude registration
set -euo pipefail

REPO="https://github.com/aysakaysa/wawow.git"
SRC="${WAWOW_SRC:-$HOME/.local/share/wawow/src}"
PREFIX="${WAWOW_PREFIX:-$HOME/.local/bin}"
REF="${WAWOW_REF:-main}"

say()  { printf '\033[1m==>\033[0m %s\n' "$*"; }
die()  { printf '\033[31merror:\033[0m %s\n' "$*" >&2; exit 1; }

[ "$(uname -s)" = "Darwin" ] || die "wawow runs on macOS only (it uses the macOS Keychain and launchd)."

# 1. Xcode Command Line Tools (compiler + git)
if ! xcode-select -p >/dev/null 2>&1; then
  say "Installing the Xcode Command Line Tools (a system dialog will open)…"
  xcode-select --install || true
  die "Finish the Command Line Tools install, then run this installer again."
fi

# 2. Homebrew
if ! command -v brew >/dev/null 2>&1; then
  for b in /opt/homebrew/bin/brew /usr/local/bin/brew; do
    [ -x "$b" ] && eval "$("$b" shellenv)" && break
  done
fi
command -v brew >/dev/null 2>&1 || die "Homebrew is required. Install it from https://brew.sh, then run this installer again:
  /bin/bash -c \"\$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)\""

# 3. Go + SQLCipher
need=()
command -v go >/dev/null 2>&1 || need+=(go)
brew list --formula sqlcipher >/dev/null 2>&1 || need+=(sqlcipher)
if [ ${#need[@]} -gt 0 ]; then
  say "brew install ${need[*]}"
  brew install "${need[@]}"
fi
export GOTOOLCHAIN="${GOTOOLCHAIN:-auto}"   # fetches the Go version go.mod asks for, if newer

# 4. Source: use this checkout if run from one, else clone/update
# (only when run as a file, e.g. ./install.sh; under `curl | bash` there is no script path)
here=""
if [ -n "${BASH_SOURCE[0]:-}" ] && [ -f "${BASH_SOURCE[0]}" ]; then
  here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
fi
if [ -n "$here" ] && [ -f "$here/go.mod" ] && grep -q 'module github.com/aysakaysa/wawow' "$here/go.mod"; then
  SRC="$here"
  say "Building from this checkout: $SRC"
elif [ -d "$SRC/.git" ]; then
  say "Updating $SRC"
  git -C "$SRC" fetch --quiet --tags origin
  git -C "$SRC" checkout --quiet "$REF"
  git -C "$SRC" pull --quiet --ff-only origin "$REF" 2>/dev/null \
    || say "note: could not fast-forward $REF (local changes or a tag); building what is checked out"
else
  say "Cloning into $SRC"
  mkdir -p "$(dirname "$SRC")"
  git clone --quiet --branch "$REF" "$REPO" "$SRC"
fi

# 5. Build + install
say "Building (first build downloads Go modules; ~1 min)…"
make -C "$SRC" install PREFIX="$PREFIX"

# 6. PATH
case ":$PATH:" in
  *":$PREFIX:"*) ;;
  *)
    rc="$HOME/.zshrc"; [ "${SHELL##*/}" = "bash" ] && rc="$HOME/.bash_profile"
    if ! grep -qs "$PREFIX" "$rc"; then
      printf '\n# added by the wawow installer\nexport PATH="%s:$PATH"\n' "$PREFIX" >> "$rc"
      say "Added $PREFIX to PATH in $rc (open a new terminal to pick it up)"
    fi
    export PATH="$PREFIX:$PATH"
    ;;
esac

# 7. Pair + collector + Claude
if [ "${WAWOW_NO_SETUP:-}" = "1" ]; then
  say "Installed $PREFIX/wawow. Run \`wawow setup\` when you're ready to link WhatsApp."
  exit 0
fi
if (: < /dev/tty) 2>/dev/null; then
  "$PREFIX/wawow" setup < /dev/tty
else
  "$PREFIX/wawow" setup
fi

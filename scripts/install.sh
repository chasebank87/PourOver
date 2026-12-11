#!/usr/bin/env bash
# PourOver installer — brew-style one-liner:
#   /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/chasebank87/PourOver/main/scripts/install.sh)"
set -euo pipefail

REPO="chasebank87/PourOver"
BINARY="pourover"
BREW_INSTALL_URL="https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh"

die() {
  echo "error: $*" >&2
  exit 1
}

need_cmd() {
  command -v "$1" >/dev/null 2>&1 || die "required command not found: $1"
}

ohai() {
  echo "==> $*"
}

need_cmd curl
need_cmd tar
need_cmd uname
need_cmd mktemp
need_cmd shasum
need_cmd awk

OS="$(uname -s)"
ARCH="$(uname -m)"
[[ "$OS" == "Darwin" ]] || die "PourOver currently supports macOS only (got $OS)"

case "$ARCH" in
  arm64|aarch64) GOARCH="arm64" ;;
  x86_64|amd64)  GOARCH="amd64" ;;
  *) die "unsupported architecture: $ARCH" ;;
esac

ensure_brew() {
  if command -v brew >/dev/null 2>&1; then
    ohai "Homebrew already installed: $(command -v brew)"
    return
  fi

  # Common post-install locations when brew isn't on PATH yet in this shell.
  for candidate in /opt/homebrew/bin/brew /usr/local/bin/brew; do
    if [[ -x "$candidate" ]]; then
      # shellcheck disable=SC1091
      eval "$("$candidate" shellenv)"
      ohai "Found Homebrew at $candidate"
      return
    fi
  done

  ohai "Homebrew not found; installing via official installer..."
  ohai "You may be prompted for your macOS password (Homebrew needs sudo once to create /opt/homebrew or /usr/local)."
  need_cmd bash
  # Do NOT set NONINTERACTIVE=1: that mode cannot prompt for sudo and fails even for
  # Administrator accounts with the misleading "needs to be an Administrator" error.
  /bin/bash -c "$(curl -fsSL "${BREW_INSTALL_URL}")" || die "Homebrew install failed"

  for candidate in /opt/homebrew/bin/brew /usr/local/bin/brew; do
    if [[ -x "$candidate" ]]; then
      # shellcheck disable=SC1091
      eval "$("$candidate" shellenv)"
      break
    fi
  done

  command -v brew >/dev/null 2>&1 || die "Homebrew installed but brew is still not on PATH; open a new terminal and re-run"
  ohai "Homebrew installed: $(command -v brew)"
}

# Prefer Homebrew prefix bin when writable, else /usr/local/bin, else ~/.local/bin
install_dir() {
  local brew_prefix=""
  if command -v brew >/dev/null 2>&1; then
    brew_prefix="$(brew --prefix 2>/dev/null || true)"
  fi
  for d in "${brew_prefix:+$brew_prefix/bin}" /opt/homebrew/bin /usr/local/bin "$HOME/.local/bin"; do
    [[ -n "$d" ]] || continue
    if [[ -d "$d" && -w "$d" ]]; then
      echo "$d"
      return
    fi
    if mkdir -p "$d" 2>/dev/null && [[ -w "$d" ]]; then
      echo "$d"
      return
    fi
  done
  die "could not find a writable install directory"
}

# A Homebrew-installed pourover lives in the Cellar and is linked into
# $(brew --prefix)/bin. Writing over that link would break Homebrew's record,
# so leave updates to brew.
exit_if_brew_managed() {
  if brew list --formula "${BINARY}" >/dev/null 2>&1; then
    ohai "PourOver is managed by Homebrew; this installer will not overwrite it."
    echo "Update it with: brew upgrade ${BINARY}"
    exit 0
  fi
}

ensure_brew
exit_if_brew_managed

ohai "Fetching latest PourOver release..."
API="https://api.github.com/repos/${REPO}/releases/latest"
RELEASE_JSON="$(curl -fsSL "$API")" || die "failed to fetch latest release (create a GitHub Release first)"

TAG="$(printf '%s\n' "$RELEASE_JSON" | sed -n 's/.*"tag_name":[[:space:]]*"\([^"]*\)".*/\1/p' | head -1)"
[[ -n "$TAG" ]] || die "could not parse release tag"

# GoReleaser archive name_template: {{ .ProjectName }}_{{ .Version }}_darwin_{{ .Arch }}
# (.Version is the tag without its leading "v"), so match that exact file name.
VERSION="${TAG#v}"
ASSET_NAME="${BINARY}_${VERSION}_darwin_${GOARCH}.tar.gz"
ASSET_URL="$(printf '%s\n' "$RELEASE_JSON" | tr ',' '\n' \
  | sed -n 's/.*"browser_download_url":[[:space:]]*"\([^"]*\)".*/\1/p' \
  | awk -v n="$ASSET_NAME" '{ f = $0; sub(/.*\//, "", f); if (f == n) { print; exit } }')"
[[ -n "$ASSET_URL" ]] || die "release ${TAG} has no ${ASSET_NAME} archive"
CHECKSUMS_URL="$(printf '%s\n' "$RELEASE_JSON" | sed -n 's/.*"browser_download_url":[[:space:]]*"\([^"]*\/checksums\.txt\)".*/\1/p' | head -1)"
[[ -n "$CHECKSUMS_URL" ]] || die "release ${TAG} has no checksums.txt; refusing to install an unverified binary"

TMP="$(mktemp -d)"
STAGED=""
cleanup() {
  rm -rf "$TMP"
  if [[ -n "$STAGED" ]]; then
    rm -f "$STAGED"
  fi
}
trap cleanup EXIT

ARCHIVE="$TMP/pourover.tar.gz"
ohai "Downloading ${ASSET_URL}..."
curl -fsSL -o "$ARCHIVE" "$ASSET_URL" || die "download failed"
curl -fsSL -o "$TMP/checksums.txt" "$CHECKSUMS_URL" || die "checksums.txt download failed"

ohai "Verifying SHA-256 checksum..."
EXPECTED="$(awk -v n="$ASSET_NAME" '$2 == n || $2 == "*" n { print tolower($1); exit }' "$TMP/checksums.txt")"
[[ -n "$EXPECTED" ]] || die "checksums.txt has no entry for ${ASSET_NAME}; refusing to install an unverified binary"
ACTUAL="$(shasum -a 256 "$ARCHIVE" | awk '{ print tolower($1) }')"
[[ "$ACTUAL" == "$EXPECTED" ]] || die "checksum mismatch for ${ASSET_NAME}: got ${ACTUAL}, want ${EXPECTED}"

tar -xzf "$ARCHIVE" -C "$TMP"
BIN_PATH="$(find "$TMP" -type f -name "$BINARY" | head -1)"
[[ -n "$BIN_PATH" && -x "$BIN_PATH" ]] || die "archive did not contain an executable named ${BINARY}"

DEST="$(install_dir)"
ohai "Installing ${BINARY} to ${DEST}/..."
# Stage beside the destination and rename so the install is atomic: a running
# pourover keeps its old inode and an interrupted copy never leaves a partial binary.
STAGED="$(mktemp "${DEST}/.${BINARY}.XXXXXX")" || die "could not create a temp file in ${DEST}"
cp "$BIN_PATH" "$STAGED" || die "copy to ${DEST} failed"
chmod 755 "$STAGED"
mv -f "$STAGED" "${DEST}/${BINARY}" || die "could not replace ${DEST}/${BINARY}"
STAGED=""
ln -sfn "${BINARY}" "${DEST}/pour"

echo
echo "Installed PourOver ${TAG} -> ${DEST}/${BINARY}"
echo "Alias: ${DEST}/pour -> ${BINARY}"
if ! command -v "$BINARY" >/dev/null 2>&1; then
  echo "Note: ${DEST} is not on your PATH. Add it, for example:"
  echo "  export PATH=\"${DEST}:\$PATH\""
  if command -v brew >/dev/null 2>&1; then
    echo "  eval \"\$(brew shellenv)\""
  fi
fi
echo
echo "Next steps:"
echo "  pour init    # or: pourover init"
echo "  pour doctor"
echo "  pour plan"

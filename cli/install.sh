#!/bin/sh
# CodyPaste CLI installer: one static binary, no package manager, no runtime.
#
#   curl -fsSL https://codypaste.link/install.sh | sh
#
# Downloads from GitHub Releases by default, verifies the published SHA-256,
# and installs into ~/.local/bin.
#
# Environment:
#   CODYPASTE_VERSION       install a specific tag (default: latest release)
#   CODYPASTE_REPO          owner/name (default: thesubh213/codypaste)
#   CODYPASTE_RELEASE_BASE  asset base URL (mirrors/self-hosting)
#   CODYPASTE_INSTALL_DIR   install directory (default: ~/.local/bin)
set -eu

REPO="${CODYPASTE_REPO:-thesubh213/codypaste}"
BASE="${CODYPASTE_RELEASE_BASE:-https://github.com/$REPO/releases/download}"
INSTALL_DIR="${CODYPASTE_INSTALL_DIR:-$HOME/.local/bin}"

need() { command -v "$1" >/dev/null 2>&1 || { echo "error: $1 is required" >&2; exit 1; }; }
need uname
if command -v curl >/dev/null 2>&1; then
  fetch() { curl -fsSL "$1"; }
  download() { curl -fsSL "$1" -o "$2"; }
elif command -v wget >/dev/null 2>&1; then
  fetch() { wget -qO- "$1"; }
  download() { wget -qO "$2" "$1"; }
else
  echo "error: curl or wget is required" >&2
  exit 1
fi

os=$(uname -s | tr '[:upper:]' '[:lower:]')
case "$os" in
  linux) ;;
  darwin) ;;
  mingw*|msys*|cygwin*) echo "error: on Windows run install.ps1 in PowerShell" >&2; exit 1 ;;
  *) echo "error: unsupported OS $os; on Windows use install.ps1" >&2; exit 1 ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv6l|armv7l|armv8l) arch=arm ;;
  *) echo "error: unsupported architecture $arch" >&2; exit 1 ;;
esac
if [ "$os" = "darwin" ] && [ "$arch" = "arm" ]; then
  echo "error: macOS armv7 is not a supported target; use arm64" >&2
  exit 1
fi

tag="${CODYPASTE_VERSION:-}"
if [ -z "$tag" ]; then
  echo "resolving the latest release..."
  tag=$(fetch "https://api.github.com/repos/$REPO/releases/latest" \
    | sed -n 's/.*"tag_name"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' | head -n 1)
  [ -n "$tag" ] || { echo "error: could not resolve the latest release" >&2; exit 1; }
fi

name="codypaste_${os}_${arch}"
url="$BASE/$tag/$name"
tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT INT TERM

echo "downloading $name $tag"
download "$url" "$tmpdir/$name"

# Verify the SHA-256 published with the release. A mismatch is fatal.
if download "$BASE/$tag/checksums.txt" "$tmpdir/checksums.txt" 2>/dev/null; then
  expected=$(awk -v n="$name" '$2==n || $2=="*"n {print $1; exit}' "$tmpdir/checksums.txt")
  if [ -n "$expected" ]; then
    if command -v sha256sum >/dev/null 2>&1; then
      actual=$(sha256sum "$tmpdir/$name" | awk '{print $1}')
    else
      actual=$(shasum -a 256 "$tmpdir/$name" | awk '{print $1}')
    fi
    if [ "$expected" != "$actual" ]; then
      echo "error: sha256 mismatch; refusing to install" >&2
      exit 1
    fi
    echo "checksum verified"
  else
    echo "warning: checksums.txt does not list $name" >&2
  fi
else
  echo "warning: no checksums.txt for $tag; continuing over HTTPS" >&2
fi

# Optional Ed25519 signature over checksums.txt. OpenSSL 3 verifies Ed25519
# without -rawin (that flag only applies to digest-based keys).
if command -v openssl >/dev/null 2>&1 \
   && download "$BASE/$tag/key.pub" "$tmpdir/key.pub" 2>/dev/null \
   && download "$BASE/$tag/checksums.txt.sig" "$tmpdir/checksums.txt.sig" 2>/dev/null; then
  if openssl pkeyutl -verify -pubin -inkey "$tmpdir/key.pub" \
      -in "$tmpdir/checksums.txt" -sigfile "$tmpdir/checksums.txt.sig" >/dev/null 2>&1; then
    echo "signature verified"
  else
    echo "error: checksums signature does not verify; refusing to install" >&2
    exit 1
  fi
fi

mkdir -p "$INSTALL_DIR"
chmod +x "$tmpdir/$name"
mv "$tmpdir/$name" "$INSTALL_DIR/codypaste"
if [ "$os" = "darwin" ]; then
  # The binaries are unsigned; clear the quarantine flag so Gatekeeper does not
  # refuse a file downloaded by the shell.
  xattr -d com.apple.quarantine "$INSTALL_DIR/codypaste" 2>/dev/null || true
fi
echo "installed $INSTALL_DIR/codypaste ($tag)"
"$INSTALL_DIR/codypaste" version
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "note: add $INSTALL_DIR to PATH" ;;
esac

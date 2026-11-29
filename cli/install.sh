#!/bin/sh
# CodyPaste CLI installer: one static binary, no package manager.
#
#   curl -fsSL https://get.codypaste.dev | sh
#
# Environment:
#   CODYPASTE_VERSION       install a specific version (default: latest)
#   CODYPASTE_RELEASE_BASE  artifact base (default: https://get.codypaste.dev/releases)
#   CODYPASTE_INSTALL_DIR   install directory (default: ~/.local/bin)
#   CODYPASTE_NO_VERIFY=1   skip signature verification (not recommended)
set -eu

BASE="${CODYPASTE_RELEASE_BASE:-https://get.codypaste.dev/releases}"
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
  *) echo "error: unsupported OS $os; on Windows use install.ps1" >&2; exit 1 ;;
esac

arch=$(uname -m)
case "$arch" in
  x86_64|amd64) arch=amd64 ;;
  aarch64|arm64) arch=arm64 ;;
  armv6l|armv7l|armv8l) arch=arm ;;
  *) echo "error: unsupported architecture $arch" >&2; exit 1 ;;
esac

version="${CODYPASTE_VERSION:-}"
tmpdir=$(mktemp -d)
trap 'rm -rf "$tmpdir"' EXIT INT TERM

if [ -z "$version" ]; then
  echo "resolving the latest release..."
  fetch "$BASE/latest.json" > "$tmpdir/latest.json"
  version=$(sed -n 's/.*"version"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' "$tmpdir/latest.json" | head -n 1)
  [ -n "$version" ] || { echo "error: could not read the latest version" >&2; exit 1; }
fi

name="codypaste_${os}_${arch}"
url="$BASE/$version/$name"
echo "downloading $name $version"

download "$url" "$tmpdir/$name"
download "$BASE/$version/checksums.txt" "$tmpdir/checksums.txt" || true
download "$BASE/$version/checksums.txt.sig" "$tmpdir/checksums.txt.sig" || true

if [ "${CODYPASTE_NO_VERIFY:-0}" != "1" ] && [ -s "$tmpdir/checksums.txt" ] && [ -s "$tmpdir/checksums.txt.sig" ]; then
  if command -v openssl >/dev/null 2>&1; then
    if download "$BASE/key.pub" "$tmpdir/key.pub" 2>/dev/null; then
      if openssl pkeyutl -verify -pubin -inkey "$tmpdir/key.pub" -rawin \
          -in "$tmpdir/checksums.txt" -sigfile "$tmpdir/checksums.txt.sig" >/dev/null 2>&1; then
        echo "signature verified"
      else
        echo "error: checksums signature does not verify; refusing to install" >&2
        exit 1
      fi
    else
      echo "warning: no published key; skipping signature verification" >&2
    fi
  else
    echo "warning: openssl is unavailable; skipping signature verification" >&2
  fi
fi

if [ -s "$tmpdir/checksums.txt" ]; then
  expected=$(grep "  ${name}$" "$tmpdir/checksums.txt" | awk '{print $1}')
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
  fi
fi

mkdir -p "$INSTALL_DIR"
chmod +x "$tmpdir/$name"
mv "$tmpdir/$name" "$INSTALL_DIR/codypaste"
echo "installed $INSTALL_DIR/codypaste ($version)"
"$INSTALL_DIR/codypaste" version
case ":$PATH:" in
  *":$INSTALL_DIR:"*) ;;
  *) echo "note: add $INSTALL_DIR to PATH" ;;
esac

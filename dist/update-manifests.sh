#!/usr/bin/env bash
# Fill the package manifests (Homebrew, Scoop, winget) with the versions and
# SHA-256 values from a published release.
#
# Usage:
#   ./dist/update-manifests.sh v1.0.4 [path/to/checksums.txt]
#
# With no checksums file it downloads checksums.txt from the GitHub release.
# This is run by .github/workflows/release.yml after the release is published,
# and can be run by hand to prepare a tap/scoop/winget update.
set -euo pipefail

die() { echo "error: $*" >&2; exit 1; }

TAG="${1:-}"
[ -n "$TAG" ] || die "usage: $0 <tag> [checksums.txt]"
VERSION="${TAG#v}"
ROOT="$(cd "$(dirname "$0")/.." && pwd)"
DIST="$ROOT/dist"
REPO="${CODYPASTE_REPO:-thesubh213/codypaste}"
RELEASE_BASE="${RELEASE_BASE:-https://github.com/$REPO/releases/download}"

TMP=""
if [ -n "${2:-}" ]; then
  CHECKSUMS="$2"
else
  TMP="$(mktemp)"
  trap 'rm -f "$TMP"' EXIT INT TERM
  URL="$RELEASE_BASE/$TAG/checksums.txt"
  echo "downloading $URL"
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$URL" -o "$TMP" || die "cannot download $URL"
  else
    wget -qO "$TMP" "$URL" || die "cannot download $URL"
  fi
  CHECKSUMS="$TMP"
fi
[ -f "$CHECKSUMS" ] || die "missing checksums file: $CHECKSUMS"

sha_for() {
  local name="$1"
  local value
  value=$(awk -v n="$name" '$2==n || $2=="*"n {print $1; exit}' "$CHECKSUMS")
  [ -n "$value" ] || { echo "error: checksums.txt has no entry for $name" >&2; exit 1; }
  echo "$value"
}

# Windows assets carry the .exe suffix.
SHA_WIN_AMD64="$(sha_for codypaste_windows_amd64.exe)"
SHA_WIN_ARM64="$(sha_for codypaste_windows_arm64.exe)"

echo "release $TAG ($VERSION)"

# Homebrew
formula="$DIST/homebrew/codypaste.rb"
if [ -f "$formula" ]; then
  # Replace the placeholder on the first run and a previously filled hash on
  # later runs, so bumping from one tag to the next is a single command.
  python3 - "$formula" "$VERSION" \
    "$(sha_for codypaste_darwin_arm64)" \
    "$(sha_for codypaste_darwin_amd64)" \
    "$(sha_for codypaste_linux_arm64)" \
    "$(sha_for codypaste_linux_arm)" \
    "$(sha_for codypaste_linux_amd64)" <<'PY'
import re, sys
path, version = sys.argv[1], sys.argv[2]
hashes = {
    "codypaste_darwin_arm64": sys.argv[3],
    "codypaste_darwin_amd64": sys.argv[4],
    "codypaste_linux_arm64": sys.argv[5],
    "codypaste_linux_arm": sys.argv[6],
    "codypaste_linux_amd64": sys.argv[7],
}
text = open(path, encoding="utf-8").read()
text = re.sub(r'^  version "[^"]*"', f'  version "{version}"', text, flags=re.M)
lines = text.split("\n")
for i, line in enumerate(lines):
    if not re.match(r'\s*sha256 "', line):
        continue
    for j in range(i - 1, -1, -1):
        if "releases/download/" not in lines[j]:
            continue
        asset = lines[j].rstrip('"').split("/")[-1]
        if asset in hashes:
            indent = line[: len(line) - len(line.lstrip())]
            lines[i] = f'{indent}sha256 "{hashes[asset]}"'
        break
open(path, "w", encoding="utf-8").write("\n".join(lines))
PY
  echo "  updated $formula"
fi

# Scoop
scoop="$DIST/scoop/codypaste.json"
if [ -f "$scoop" ]; then
  python3 - "$scoop" "$VERSION" "$SHA_WIN_AMD64" "$SHA_WIN_ARM64" <<'PY'
import json, sys
path, version, x64, arm64 = sys.argv[1:5]
with open(path, "r", encoding="utf-8") as fh:
    data = json.load(fh)
data["version"] = version
for arch in ("64bit", "arm64"):
    # Only the installed artifact URLs change; the autoupdate block must keep
    # its `v$version` template so Scoop can bump itself later.
    url = data["architecture"][arch]["url"]
    data["architecture"][arch]["url"] = url.replace(
        url.split("/releases/download/")[1].split("/")[0], f"v{version}"
    )
data["architecture"]["64bit"]["hash"] = x64
data["architecture"]["arm64"]["hash"] = arm64
with open(path, "w", encoding="utf-8") as fh:
    json.dump(data, fh, indent=2)
    fh.write("\n")
PY
  echo "  updated $scoop"
fi

# winget
for manifest in "$DIST"/winget/*.yaml; do
  [ -f "$manifest" ] || continue
  python3 - "$manifest" "$VERSION" "$SHA_WIN_AMD64" "$SHA_WIN_ARM64" <<'PY'
import re, sys
path, version, x64, arm64 = sys.argv[1:5]
text = open(path, encoding="utf-8").read()
text = re.sub(r"^PackageVersion: .*", f"PackageVersion: {version}", text, flags=re.M)
text = re.sub(
    r"(/download/)v[^/]+(/codypaste_windows_(?:amd64|arm64)\.exe)",
    rf"\1v{version}\2",
    text,
)
# Replace a placeholder or a previously filled hash on the next release.
lines = text.split("\n")
for i, line in enumerate(lines):
    if not line.startswith("    InstallerSha256:"):
        continue
    for j in range(i - 1, -1, -1):
        if "releases/download/" not in lines[j]:
            continue
        lines[i] = "    InstallerSha256: " + (x64 if "amd64" in lines[j] else arm64)
        break
open(path, "w", encoding="utf-8").write("\n".join(lines))
PY
  echo "  updated $manifest"
done

echo "done. Commit dist/ and open the tap/Scoop/winget updates."

#!/usr/bin/env bash
# Cross-compile the CLI, produce checksums, an optional Ed25519 signature,
# latest.json for `codypaste update`, and a minimal SPDX SBOM.
#
# Usage:
#   ./scripts/release.sh [version]
#
# The version is the git tag (for example v1.0.0). Artifacts are named
# codypaste_<os>_<arch>[.exe] and uploaded to the GitHub release by CI.
#
# Signing (optional; without it `codypaste update --check` works but installing
# refuses to proceed):
#   RELEASE_SIGNING_KEY=/path/to/ed25519-private.pem
#   RELEASE_PUBLIC_KEY=<base64 Ed25519 public key>
#   RELEASE_BASE=https://github.com/<owner>/<repo>/releases/download
#   PLAN_VERIFY_KEY=<base64 Ed25519 lease publisher public key (or JSON kid map)>
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
OUT="dist"
RELEASE_BASE="${RELEASE_BASE:-https://github.com/thesubh213/codypaste/releases/download}"

rm -rf "$OUT"
mkdir -p "$OUT"

# Linux, Windows, and macOS are the release targets. The macOS binaries are
# unsigned (see the Gatekeeper note in latest.json and the README) because a
# paid Apple Developer certificate is out of scope for a free, self-hosted tool.
# Each entry is os/arch, so the loop stays one word per target under POSIX sh.
TARGETS="linux/amd64 linux/arm64 linux/arm windows/amd64 windows/arm64 darwin/amd64 darwin/arm64"

LDFLAGS="-s -w -X github.com/thesubh213/codypaste/cli/internal/buildinfo.Version=${VERSION} -X github.com/thesubh213/codypaste/cli/internal/buildinfo.Commit=${COMMIT} -X github.com/thesubh213/codypaste/cli/internal/buildinfo.Date=${DATE}"
if [ -n "${PLAN_VERIFY_KEY:-}" ]; then
  LDFLAGS="${LDFLAGS} -X github.com/thesubh213/codypaste/cli/internal/entitlements.DefaultPublisherKey=${PLAN_VERIFY_KEY}"
fi
# Compile the release signing public key into the binary: `codypaste update`
# trusts only this key (or CODYPASTE_UPDATE_PUBKEY), never the manifest's.
if [ -n "${RELEASE_PUBLIC_KEY:-}" ]; then
  LDFLAGS="${LDFLAGS} -X github.com/thesubh213/codypaste/cli/internal/buildinfo.UpdateSigningKey=${RELEASE_PUBLIC_KEY}"
fi

echo "building ${VERSION} (${COMMIT})"
for target in $TARGETS; do
  os="${target%%/*}"
  arch="${target##*/}"
  name="codypaste_${os}_${arch}"
  if [ "$os" = "windows" ]; then
    name="${name}.exe"
  fi
  echo "  ${name}"
  GOARM=""
  if [ "$arch" = "arm" ]; then
    GOARM=7
  fi
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOARM="$GOARM" GOTOOLCHAIN=local \
    go build -trimpath -buildvcs=true -ldflags "$LDFLAGS" -o "${OUT}/${name}" .
  size=$(wc -c < "${OUT}/${name}")
  if [ "$size" -gt 16777216 ]; then
    echo "ERROR: ${name} is ${size} bytes, above the 16 MB budget" >&2
    exit 1
  fi
done

echo "checksums"
(cd "$OUT" && sha256sum codypaste_* > checksums.txt)

echo "static-link assertion (linux)"
for target in $TARGETS; do
  os="${target%%/*}"
  arch="${target##*/}"
  [ "$os" = "linux" ] || continue
  go run scripts/checkstatic.go "$OUT/codypaste_linux_$arch"
done

if [ -n "${RELEASE_SIGNING_KEY:-}" ]; then
  echo "signing checksums.txt"
  # OpenSSL 3 verifies and signs Ed25519 without -rawin.
  openssl pkeyutl -sign -inkey "$RELEASE_SIGNING_KEY" \
    -in "$OUT/checksums.txt" -out "$OUT/checksums.txt.sig"
  openssl pkey -in "$RELEASE_SIGNING_KEY" -pubout -out "$OUT/key.pub"
else
  echo "warning: RELEASE_SIGNING_KEY is unset; no signature produced (update fails closed)" >&2
fi

echo "latest.json"
{
  echo "{"
  echo "  \"version\": \"${VERSION}\","
  echo "  \"minimum_supported\": \"1.0.0\","
  if [ -n "${RELEASE_PUBLIC_KEY:-}" ]; then
    echo "  \"publicKey\": \"${RELEASE_PUBLIC_KEY}\","
  fi
  echo "  \"checksumsUrl\": \"${RELEASE_BASE}/${VERSION}/checksums.txt\","
  if [ -n "${RELEASE_SIGNING_KEY:-}" ]; then
    echo "  \"signatureUrl\": \"${RELEASE_BASE}/${VERSION}/checksums.txt.sig\","
  else
    echo "  \"signatureUrl\": \"\","
  fi
  echo "  \"notes\": {"
  echo "    \"darwin\": \"Unsigned. Right-click the binary, choose Open, or run: xattr -d com.apple.quarantine codypaste\""
  echo "  },"
  echo "  \"platforms\": {"
  first=1
  for target in $TARGETS; do
    os="${target%%/*}"
    arch="${target##*/}"
    name="codypaste_${os}_${arch}"
    if [ "$os" = "windows" ]; then
      name="${name}.exe"
    fi
    sha=$(awk -v n="$name" '$2==n || $2=="*"n {print $1; exit}' "$OUT/checksums.txt")
    if [ -z "$sha" ]; then
      echo "ERROR: checksums.txt has no entry for ${name}" >&2
      exit 1
    fi
    [ $first -eq 1 ] || echo ","
    first=0
    printf '    "%s_%s": { "url": "%s/%s/%s", "sha256": "%s" }' "$os" "$arch" "$RELEASE_BASE" "$VERSION" "$name" "$sha"
  done
  echo ""
  echo "  }"
  echo "}"
} > "$OUT/latest.json"

echo "SBOM"
{
  echo '{'
  echo '  "spdxVersion": "SPDX-2.3",'
  echo '  "dataLicense": "CC0-1.0",'
  echo '  "name": "codypaste-cli",'
  printf '  "documentNamespace": "https://codypaste.link/sbom/%s/%s",\n' "$VERSION" "$COMMIT"
  echo '  "packages": ['
  first=1
  go list -m -f '{{if not .Main}}{{.Path}} {{.Version}}{{end}}' all | while read -r path ver; do
    [ -z "$path" ] && continue
    [ $first -eq 1 ] || echo ","
    first=0
    printf '    { "name": "%s", "versionInfo": "%s" }' "$path" "$ver"
  done
  echo ""
  echo '  ]'
  echo '}'
} > "$OUT/sbom.spdx.json"

echo "done: ${OUT}/"
ls -lh "$OUT"

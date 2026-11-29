#!/usr/bin/env bash
# Cross-compile the CLI for every documented target, produce checksums, an
# optional Ed25519 signature, latest.json, and a minimal SPDX SBOM.
#
# Usage:
#   ./scripts/release.sh [version]
#
# Signing (optional but required for `codypaste update` to trust a release):
#   RELEASE_SIGNING_KEY=/path/to/ed25519-private.pem
#   RELEASE_PUBLIC_KEY=<base64 Ed25519 public key>
set -euo pipefail

cd "$(dirname "$0")/.."

VERSION="${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
COMMIT="$(git rev-parse --short HEAD 2>/dev/null || echo none)"
DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
OUT="dist"
RELEASE_BASE="${RELEASE_BASE:-https://get.codypaste.dev/releases}"

rm -rf "$OUT"
mkdir -p "$OUT"

TARGETS="
linux amd64
linux arm64
linux arm
windows amd64
windows arm64
darwin amd64
darwin arm64
"

LDFLAGS="-s -w -X github.com/codypaste/cli/internal/buildinfo.Version=${VERSION} -X github.com/codypaste/cli/internal/buildinfo.Commit=${COMMIT} -X github.com/codypaste/cli/internal/buildinfo.Date=${DATE}"

echo "building ${VERSION} (${COMMIT}) for all targets"
for target in $TARGETS; do
  set -- $target
  os="$1"
  arch="$2"
  name="codypaste_${os}_${arch}"
  [ "$os" = "windows" ] && name="${name}.exe"
  echo "  ${name}"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" GOTOOLCHAIN=local \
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
  set -- $target
  [ "$1" = "linux" ] || continue
  go run scripts/checkstatic.go "$OUT/codypaste_linux_$2"
done

if [ -n "${RELEASE_SIGNING_KEY:-}" ]; then
  echo "signing checksums.txt"
  openssl pkeyutl -sign -inkey "$RELEASE_SIGNING_KEY" -rawin \
    -in "$OUT/checksums.txt" -out "$OUT/checksums.txt.sig"
else
  echo "warning: RELEASE_SIGNING_KEY is unset; no signature produced (update fails closed)" >&2
  : > "$OUT/checksums.txt.sig"
fi

echo "latest.json"
{
  echo "{"
  echo "  \"version\": \"${VERSION}\","
  echo "  \"minimum_supported\": \"0.1.0\","
  if [ -n "${RELEASE_PUBLIC_KEY:-}" ]; then
    echo "  \"publicKey\": \"${RELEASE_PUBLIC_KEY}\","
  fi
  echo "  \"checksumsUrl\": \"${RELEASE_BASE}/${VERSION}/checksums.txt\","
  echo "  \"signatureUrl\": \"${RELEASE_BASE}/${VERSION}/checksums.txt.sig\","
  echo "  \"platforms\": {"
  first=1
  for target in $TARGETS; do
    set -- $target
    os="$1"; arch="$2"; name="codypaste_${os}_${arch}"
    [ "$os" = "windows" ] && name="${name}.exe"
    sha=$(grep "  ${name}$" "$OUT/checksums.txt" | awk '{print $1}')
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
  printf '  "documentNamespace": "https://codypaste.dev/sbom/%s/%s",\n' "$VERSION" "$COMMIT"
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

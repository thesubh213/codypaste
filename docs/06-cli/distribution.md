# CLI Distribution and Supply Chain

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** CLI, Platform
**Related:** [spec](./spec.md) · [ADR-0008](../02-decisions/0008-cli-runtime.md) · [security § 10](../03-operations/security.md#10-secure-development) · [costs § 3](../03-operations/costs.md#3-unit-economics)
**Requirements:** FR-CLI-18..24, NFR-CLI-01..04

The CLI must be **free, a single file, and work on any Linux distribution without a package manager**. That constraint drives the whole build and release design.

---

## 1. The hard constraint

A user should be able to do this and nothing else:

```bash
./codypaste connect main.go
```

On any of: Ubuntu, Debian, Fedora, Arch, Alpine, openSUSE, RHEL, Rocky, Amazon Linux, WSL, Raspberry Pi OS, old CentOS still in the field. Plus Windows 10/11 and macOS.

That rules out:

| Approach | Why it fails the constraint |
|---|---|
| Node/Deno/Bun bundle | 90–110 MB, needs a runtime or a fragile bundle |
| glibc-linked binary | Breaks on Alpine/musl and on older glibc |
| `.deb` / `.rpm` / AUR / snap | Requires a package manager and per-distro work |
| Docker-only | Requires Docker; the whole point is a direct binary |
| Python/Java | Runtime dependency |
| Static Go binary | **Passes** — one file, zero dependencies |

**Decision:** Go, `CGO_ENABLED=0`, fully static, with no runtime files of any kind.

---

## 2. Build matrix

```bash
# One command builds every target from a Linux or macOS host.
make release          # scripts/release.sh, driven by goreleaser

GOOS=linux   GOARCH=amd64
GOOS=linux   GOARCH=arm64     # ARM servers, Raspberry Pi 4/5, Graviton
GOOS=linux   GOARCH=arm       # 32-bit ARMv6/7: Pi Zero, older boards
GOOS=windows GOARCH=amd64
GOOS=windows GOARCH=arm64
GOOS=darwin  GOARCH=amd64
GOOS=darwin  GOARCH=arm64
```

Build flags that matter:

| Flag | Reason |
|---|---|
| `CGO_ENABLED=0` | True static linking — no glibc/musl dependency at all |
| `-trimpath` | Reproducible builds; no local paths in the binary |
| `-ldflags "-s -w -X main.version=… -X main.commit=… -X main.date=…"` | Strip symbols, inject version |
| `-buildvcs=true` | Embed the commit for provenance |
| `GOTOOLCHAIN=local` | Pin the toolchain so builds are repeatable |

Expected sizes: **12–16 MB** per binary, **≈5 MB** compressed. Compare with a Node SEA at ~100 MB.

Linux compatibility notes:

- Static Go binaries run on **glibc and musl** systems alike, so Alpine and distroless images work.
- Avoid `os/user` lookups that need cgo (use `os.Getenv`/`os.Getuid` instead) — this is a common accidental CGO dependency.
- Do not use `net` features requiring the system resolver in a way that forces dynamic linking; build with `netgo` tag.
- Test on the **oldest kernel you intend to support** (2.6.32 is enough for Go 1.22+ on amd64; be pragmatic and test on CentOS 7-era kernels).

---

## 3. Artifacts

Per release (`v0.1.0`):

| Artifact | Contents |
|---|---|
| `codypaste_<os>_<arch>[.exe]` | The binary, nothing else |
| `checksums.txt` | SHA-256 of every artifact |
| `checksums.txt.sig` | Ed25519 signature over the checksums file |
| `codypaste_<os>_<arch>.tar.gz` / `.zip` | Binary + LICENSE + README (for package managers) |
| `latest.json` | Version, per-platform URL, sha256, minimum-supported version |
| SBOM (`sbom.spdx.json`) | Dependency inventory |

`checksums.txt` is the trust root; everything else is convenient packaging.

---

## 4. Verifying a download

Documented in-product and on the site, because a user who cannot verify has no reason to trust a binary:

```bash
# 1. Download binary + checksums + signature
curl -LO https://github.com/codypaste/cli/releases/download/v0.1.0/codypaste_linux_amd64
curl -LO https://github.com/codypaste/cli/releases/download/v0.1.0/checksums.txt{,.sig}

# 2. Verify the signature (public key published at get.codypaste.dev/key.pub)
openssl pkeyutl -verify -pubin -inkey key.pub -rawin \
  -in checksums.txt -sigfile checksums.txt.sig

# 3. Verify the binary against the signed checksums
sha256sum -c --ignore-missing checksums.txt

# 4. Run it
chmod +x codypaste_linux_amd64 && ./codypaste_linux_amd64 version
```

On Windows:

```powershell
Get-FileHash .\codypaste_windows_amd64.exe -Algorithm SHA256
# compare against checksums.txt
# optional: Get-AuthenticodeSignature if we later sign with a code-signing cert
```

**Honest limitation:** without an EV code-signing certificate (~$200–400/yr), Windows SmartScreen will warn on first run ("unrecognized app"). That is expected for an unsigned open-source binary. The signature-verification path above is the real trust mechanism; a code-signing certificate is a Phase 5 purchase, not a launch blocker.

---

## 5. Install methods

Ranked by effort for the user, all free to us:

| Method | Command | Works where |
|---|---|---|
| **Direct download** | link to the single file | Everywhere; the baseline |
| **Install script** | `curl -fsSL https://get.codypaste.dev \| sh` | Linux/macOS; detects OS+arch, verifies signature, installs to `~/.local/bin` |
| **PowerShell script** | `irm https://get.codypaste.dev/install.ps1 \| iex` | Windows |
| **GitHub Releases** | manual download | Everywhere; canonical host |
| **Homebrew** | `brew install codypaste/tap/codypaste` | macOS/Linux (small tap, not core) |
| **Scoop** | `scoop install codypaste` | Windows |
| **Winget** | `winget install CodyPaste.CLI` | Windows |
| **AUR** | `yay -S codypaste-bin` | Arch |
| **Static tarball** | `tar -xzf` | Air-gapped / scripted |
| **Docker image** | `docker run --rm -it -v $PWD:/w codypaste/cli` | CI, or where a binary cannot be placed |
| **npm wrapper** | `npx codypaste-cli` | Node users; downloads the right binary postinstall |

### 5.1 Install script design

`get.codypaste.dev` should be a **static text file**, not a dynamic endpoint, so it is auditable and cacheable:

1. Detect `uname -s`/`uname -m` (and `WSL_DISTRO_NAME`) → pick the artifact.
2. Download the binary + `checksums.txt` + `.sig` from the latest GitHub release.
3. Verify the Ed25519 signature **and** the SHA-256 before placing anything.
4. Install to `~/.local/bin` (or `/usr/local/bin` with `sudo` if writable and requested).
5. Print the resolved version and the verification result. Never `curl | sudo sh` silently.

The script must work with `sh` (not bash-only), on BusyBox, and with no `jq` (parse `latest.json` with `sed`/`grep` or just use fixed release URLs).

### 5.2 npm wrapper (optional, convenient)

```json
{ "name": "codypaste-cli", "version": "0.1.0",
  "bin": { "codypaste": "./bin/codypaste.js" },
  "scripts": { "postinstall": "node ./install.js" } }
```

Downloads the right binary on install and proxies to it. Costs us nothing, reaches Node users where they already are — but it is a **convenience layer**, never the primary path.

---

## 6. Auto-update

Self-update is a security-sensitive feature; it must be verifiable and refusable.

- `codypaste update` checks `latest.json` (HTTPS, 5 s timeout).
- Downloads to a temp file **next to the current executable** (same filesystem, so rename is atomic).
- Verifies the **Ed25519 signature over `checksums.txt`** and the binary's SHA-256.
- Refuses to replace a binary whose signature does not verify. **Fails closed.**
- Replaces via atomic rename; keeps the previous binary as `codypaste.old` for one version.
- `--check` reports available versions without installing; `CODYPASTE_NO_UPDATE=1` disables the check entirely.
- On Windows, replacing a running `.exe` fails — it writes `codypaste.new.exe` and completes the swap on next start.
- **No silent background updates.** Update checks are opt-out and never occur during an active sync session.

---

## 7. Release automation

```mermaid
flowchart LR
    T[git tag v*] --> CI[GitHub Actions]
    CI --> L[Lint + unit + e2e]
    L --> X[Cross-compile matrix]
    X --> S[Generate SBOM]
    S --> SG[Sign checksums.txt with Ed25519]
    SG --> GH[Publish GitHub Release]
    GH --> PKG[Update Homebrew tap, Scoop, Winget, AUR]
    GH --> NPM[Publish npm wrapper]
```

Gates (must all pass or the release does not publish):

1. Unit + integration tests green on Linux, macOS, Windows runners.
2. Static-binary assertion: `file codypaste_linux_amd64` reports **statically linked**; `ldd` reports "not a dynamic executable".
3. Smoke test on **Alpine** and on **Debian slim** containers — proves musl and glibc.
4. `codypaste version` in every artifact matches the tag.
5. Checksums + signature verify in a fresh container using only published artifacts.
6. Install script runs end-to-end on a clean Ubuntu and a clean Alpine.

---

## 8. Versioning and compatibility

- **SemVer** for the CLI. The wire protocol carries its own `contractVersion` ([lan-mode § 4.1](../01-architecture/lan-mode.md#41-lease-claims-normative)); the CLI reports `protocol` in `version`.
- The CLI supports the **current and previous minor** API version. On mismatch: exit **8** with an upgrade hint, never a silent partial sync.
- `latest.json` includes `minimum_supported`; the CLI warns when it is below it, and `connect` refuses if the protocol cannot be negotiated.
- Deprecations get ≥ 90 days, matching the API policy ([api § 1](../01-architecture/api.md#1-conventions)).

---

## 9. Cost

| Item | Cost |
|---|---|
| Builds | GitHub Actions free minutes; ~8 platform builds per release |
| Hosting | GitHub Releases (free), static install script on Cloudflare Pages (free) |
| Signing | Ed25519 keypair, self-managed (free) |
| Code signing (Windows/macOS) | **Not purchased.** ~$200–400/yr + Apple $99/yr — Phase 5 decision |
| CDN | Cloudflare, free |
| **Total marginal** | **$0** |

The CLI adds no infrastructure. Its only real cost is engineering and support time, the same trade-off as the LAN relay.

---

## 10. Open questions

1. macOS notarisation: without it, Gatekeeper blocks the binary until the user right-closes. `xattr -d com.apple.quarantine` is a poor UX. Buying the $99 Apple Developer account may be worth it before a macOS launch.
2. Windows Authenticode: unsigned binaries trigger SmartScreen. Decide whether the certificate cost is justified by the beta audience.
3. Whether `codypaste-cli` on npm is worth maintaining versus pointing Node users at the direct download.
4. Static binaries and very old kernels: confirm the minimum supported kernel and test it, rather than assuming.

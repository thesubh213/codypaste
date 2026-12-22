# CLI Distribution and Supply Chain

**Status:** v1.0.0 (2026-11-30) · Linux + Windows
**Owners:** CLI, Platform
**Related:** [spec](./spec.md) · [LAN mode](../01-architecture/lan-mode.md)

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
# One command builds every v1.0 target from a Linux or macOS host.
make release          # scripts/release.sh

GOOS=linux   GOARCH=amd64
GOOS=linux   GOARCH=arm64     # ARM servers, Raspberry Pi 4/5, Graviton
GOOS=linux   GOARCH=arm       # 32-bit ARMv7: Pi Zero/2, older boards
GOOS=windows GOARCH=amd64
GOOS=windows GOARCH=arm64
```

macOS (`darwin/amd64`, `darwin/arm64`) is intentionally deferred until the
binaries are built and smoke-tested on a Mac; the Go source already compiles for
it. GitHub Actions builds and publishes the v1.0 targets on every `v*` tag
(`.github/workflows/release.yml`).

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

Per release (`v1.0.0`):

| Artifact | Contents |
|---|---|
| `codypaste_<os>_<arch>[.exe]` | The binary, nothing else |
| `checksums.txt` | SHA-256 of every artifact |
| `latest.json` | Version, per-platform URL, sha256, minimum-supported version |
| `key.pub` + `checksums.txt.sig` | Ed25519 signature over the checksums file (when a signing key is configured) |
| SBOM (`sbom.spdx.json`) | Dependency inventory |

`checksums.txt` is the trust root; everything else is convenient packaging.

---

## 4. Verifying a download

Documented in-product and on the site, because a user who cannot verify has no reason to trust a binary:

```bash
# 1. Download binary + checksums + signature
curl -LO https://github.com/thesubh213/codypaste/releases/download/v1.0.0/codypaste_linux_amd64
curl -LO https://github.com/thesubh213/codypaste/releases/download/v1.0.0/checksums.txt{,.sig}
curl -LO https://github.com/thesubh213/codypaste/releases/download/v1.0.0/key.pub

# 2. Verify the signature (OpenSSL 3 verifies Ed25519 without -rawin)
openssl pkeyutl -verify -pubin -inkey key.pub \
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
| **Install script** *(soon)* | `curl -fsSL https://codypaste.link/install.sh \| sh` | Linux/macOS (`codypaste.link` coming soon); resolves the latest GitHub release, verifies SHA-256, installs to `~/.local/bin` |
| **PowerShell script** *(soon)* | `irm https://codypaste.link/install.ps1 \| iex` | Windows (`codypaste.link` coming soon); verifies SHA-256, installs to `%LOCALAPPDATA%\CodyPaste\bin` |
| **GitHub Releases** | manual download | Everywhere; canonical host |

### 5.1 Install script design

The scripts are static text (auditable, cacheable) and resolve releases through
the GitHub API, so no custom release server is required:

1. Detect `uname -s`/`uname -m` (or `PROCESSOR_ARCHITECTURE` on Windows) → pick
   `codypaste_<os>_<arch>[.exe]`.
2. Read `tag_name` from `https://api.github.com/repos/thesubh213/codypaste/releases/latest`
   (or use `CODYPASTE_VERSION`).
3. Download the binary and `checksums.txt` from the release assets.
4. Verify the SHA-256 before placing anything; an Ed25519 signature is checked
   too when `key.pub` and `checksums.txt.sig` are published.
5. Install to `~/.local/bin` (Windows: `%LOCALAPPDATA%\CodyPaste\bin`), add the
   directory to `PATH`, and print the resolved version. Never `curl | sudo sh`
   silently.

The scripts work with POSIX `sh`, BusyBox, and no `jq` (the tag is parsed with
`sed`). `CODYPASTE_RELEASE_BASE` points them at a mirror.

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

- `codypaste update` checks `latest.json` from the latest GitHub release
  (`https://github.com/thesubh213/codypaste/releases/latest/download/latest.json`,
  HTTPS, 5 s timeout). `CODYPASTE_UPDATE_BASE` points at a mirror.
- Downloads to a temp file **next to the current executable** (same filesystem, so rename is atomic).
- Verifies the **Ed25519 signature over `checksums.txt`** and the binary's SHA-256. The signing key is trusted only from `CODYPASTE_UPDATE_PUBKEY` or the key compiled into the binary at release time (`buildinfo.UpdateSigningKey`, injected from `RELEASE_PUBLIC_KEY`); a `publicKey` field inside `latest.json` itself is never trusted, because that would let whoever serves the manifest nominate their own signer.
- Refuses to replace a binary whose signature does not verify. **Fails closed** — including when no trusted key is configured at all.
- Replaces via atomic rename; keeps the previous binary as `<exe>.old` for one version (on Windows the running executable is renamed aside first, then the new binary is renamed into place).
- `--check` reports available versions without installing; `CODYPASTE_NO_UPDATE=1` disables the check entirely.
- **No silent background updates.** Update checks are opt-out and never occur during an active sync session.

---

## 7. Release automation

```mermaid
flowchart LR
    T[git tag v*] --> CI[GitHub Actions]
    CI --> L[Lint + unit + integration]
    L --> X[Cross-compile Linux + Windows]
    X --> S[Generate SBOM + latest.json]
    S --> SG[Sign checksums.txt when a key is configured]
    SG --> GH[Publish GitHub Release with assets]
```

Gates (must all pass or the release does not publish):

1. Unit + integration tests green on Linux and Windows runners.
2. `go vet ./...` clean and `gofmt -l .` empty.
3. Static-binary assertion: `file codypaste_linux_amd64` reports **statically linked**; `ldd` reports "not a dynamic executable".
4. `codypaste version` in every artifact matches the tag.
5. Checksums verify in a fresh container using only published artifacts.
6. The install script runs end-to-end against the release.

---

## 8. Versioning and compatibility

- **SemVer** for the CLI. The wire protocol carries its own `contractVersion` ([lan-mode § 4.1](../01-architecture/lan-mode.md#41-lease-claims-normative)); the CLI reports `protocol` in `version`.
- The CLI supports the **current and previous minor** API version. On mismatch: exit **8** with an upgrade hint, never a silent partial sync.
- `latest.json` includes `minimum_supported`; the CLI warns when it is below it, and `connect` refuses if the protocol cannot be negotiated.
- Deprecations get ≥ 90 days.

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

# CodyPaste

**Real-time collaborative editing from your terminal.** A single static Go
binary that binds a local file to a live session, hosts rooms over the LAN or
fully offline, pairs devices directly, and lets everyone keep their own editor.

> **Start here:** [GUIDE.md](./GUIDE.md) — build and install the CLI, run a
> two-machine LAN walkthrough, pair devices, enable TLS, recover after a crash,
> use history, and troubleshoot.

> **Status:** CLI **v1.0.4** · source in [`cli/`](./cli/README.md) · binaries on
> [GitHub Releases](https://github.com/thesubh213/codypaste/releases). This
> repository publishes the CLI, its documentation, and the distribution
> manifests. The hosted API, browser editor, and website source are not part of
> this repository; cloud commands exit 4 until an API is reachable.

## Install

```bash
# Linux
curl -fsSL https://codypaste.link/install.sh | sh
```

```powershell
# Windows
irm https://codypaste.link/install.ps1 | iex
```

Both installers resolve the latest GitHub release and verify its SHA-256.
Direct binaries are on the [releases page](https://github.com/thesubh213/codypaste/releases).

## Sixty-second demo (no account, no internet)

```bash
codypaste serve lesson.py --offline        # prints a 6-character code + PIN
codypaste discover                         # lists nearby rooms and their codes
codypaste join ABC-DEF --pin 4821 --file lesson.py --take-remote
```

Open the URL the host prints in a browser for a mobile-friendly join page with
the code, live peer count, a QR for phones, and copy-ready commands.

## What the CLI does

- **LAN and offline collaboration.** `serve` hosts a file; `connect`, `join`,
  and `--device` bind local files. `--offline` makes no cloud calls at all.
- **Short join codes and discovery.** Every host prints a 6-character code
  (`ABC-DEF`). `codypaste discover` finds nearby sessions over mDNS/DNS-SD,
  with a local index fallback for networks that block multicast.
- **Browser join page.** A responsive page with the code, live status, QR,
  translations, and a PIN-gated command builder — no app install needed to see
  how to join.
- **Device pairing.** PIN or one-time token pairing, key pinning, and device
  management. A changed host key fails loudly instead of silently re-trusting.
- **TLS on the LAN.** A self-signed relay certificate with an explicit CA trust
  anchor; there is deliberately no skip-verify switch.
- **Crash recovery.** `--spill` rebuilds the exact CRDT history and file after a
  host crash up to 1 GB.
- **History and export.** Snapshots, history, diff, restore, import, and an
  export that is never gated.
- **Local execution.** `codypaste run file.py` streams output into the session;
  interpreter selection by extension and a timeout. It runs with your local
  permissions, not as a sandbox.
- **File fidelity.** UTF-8 and UTF-16 LE/BE text with BOM, line-ending,
  final-newline, and POSIX-mode round-trip; atomic writes; binary files
  refused with a named format.
- **Translations.** English, Spanish, French, German, Hindi, Japanese,
  Portuguese, and Chinese for the terminal and the join page.
- **Firewall help.** The host offers the exact inbound rule for TCP (relay) and
  UDP 5353 (discovery), and adds it automatically when privileged. Ports
  reserved by Hyper-V/WSL are detected and skipped.
- **Verifiable releases.** SHA-256 checksums, an optional Ed25519 signature,
  an SPDX SBOM, and GitHub build provenance for every artifact.

## Build from source

Requires Go 1.26 or newer (`cli/go.mod` pins the minimum).

```bash
cd cli
make build          # static binary at cli/dist/codypaste
make test           # go test ./... -count=1
make vet            # go vet
```

Nothing in this path needs a database, Node, or a container runtime.

## Documentation

| Document | Covers |
|---|---|
| [GUIDE.md](./GUIDE.md) | Practical build, install, LAN, pairing, TLS, spill, history, configuration, and troubleshooting |
| [cli/README.md](./cli/README.md) | CLI reference, file bridge, discovery, transport, tests |
| [docs/06-cli/spec.md](./docs/06-cli/spec.md) | Commands, flags, sync loop, pairing, gating, limits |
| [docs/06-cli/distribution.md](./docs/06-cli/distribution.md) | Static builds, artifacts, verification, install, auto-update |
| [docs/01-architecture/lan-mode.md](./docs/01-architecture/lan-mode.md) | LAN relay, discovery, leases, outage behavior, trust model |
| [SECURITY.md](./SECURITY.md) | Vulnerability reporting and the CLI's security guarantees |
| [CONTRIBUTING.md](./CONTRIBUTING.md) | Build, tests, commits, and pull requests |
| [CHANGELOG.md](./CHANGELOG.md) | Release history |

## Honest limitations

- **Cloud mode needs the hosted API.** The server is not in this repository, so
  `auth`, `create`, `connect` (cloud), cloud `join`, `publish`, `ls`, `open`,
  and `invite --email` exit 4 until it is running. LAN/offline/device modes are
  fully self-contained.
- **Online LAN leases need keys.** Set `CODYPASTE_LEASE_VERIFY_KEYS` to run with
  cloud authority; otherwise the CLI uses host authority and says so.
- **Premium commands are plan-gated.** `diff`, `restore`, `import`, `watch`, and
  `run --sandbox` exit 9 in a free/offline setup. `export` is never gated.
- **Binaries are not code-signed.** Windows SmartScreen and macOS Gatekeeper
  warn on first run; checksums, signatures when published, and GitHub build
  provenance are the trust mechanism.
- **Auto-update fails closed.** `update --check` works from published
  `latest.json`, but installing refuses until a signing key is published.
- **Discovery needs multicast.** mDNS uses UDP 5353; the local index still
  serves same-machine discovery, and URLs/QRs work everywhere.

## License

[AGPL-3.0](./LICENSE). See [CODE_OF_CONDUCT.md](./CODE_OF_CONDUCT.md) for
community expectations.

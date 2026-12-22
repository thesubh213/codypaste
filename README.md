# CodyPaste

**Real-time collaborative editing from your terminal.** A single static Go
binary that binds a local file to a live session, hosts rooms over the LAN or
fully offline, pairs devices directly, and lets everyone keep their own editor.

> **Start here:** [GUIDE.md](./GUIDE.md) — build and install the CLI, run a
> two-machine LAN walkthrough, pair devices, enable TLS, recover after a crash,
> use history, and troubleshoot.

> **Status:** CLI **v1.0.4** · source in [`cli/`](./cli/README.md) · hosted auth/lease/billing API in [`api/`](./api/cmd/server/main.go) · binaries on
> [GitHub Releases](https://github.com/thesubh213/codypaste/releases). This
> repository publishes the CLI, the hosted auth/lease/billing API service (`api/`),
> its documentation, and distribution manifests. Cloud pad/workspace sync routes
> (`/v1/pads`, `/v1/workspaces`, etc.) and the browser editor are not yet implemented,
> so cloud pad commands keep exiting 4 until added.

## Install

> **Website note:** `https://codypaste.link` (soon) is not live yet. Until it
> launches, download binaries directly from the
> [releases page](https://github.com/thesubh213/codypaste/releases).

```bash
# Linux (codypaste.link coming soon)
curl -fsSL https://codypaste.link/install.sh | sh
```

```powershell
# Windows (codypaste.link coming soon)
irm https://codypaste.link/install.ps1 | iex
```

Both installers (once `codypaste.link` is live) resolve the latest GitHub
release and verify its SHA-256. Direct binaries are on the
[releases page](https://github.com/thesubh213/codypaste/releases).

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
  with a local index fallback for networks that block multicast, and
  `discover --watch` streams newly appeared rooms until you stop it.
- **Browser join page.** A responsive page with the code, live status, QR,
  translations, and a PIN-gated command builder — no app install needed to see
  how to join.
- **Device pairing & live revocation.** PIN or one-time token pairing,
  Ed25519 key pinning, `codypaste host devices`, and `codypaste host revoke`
  (dropping paired peers mid-session). A changed host key fails loudly instead
  of silently re-trusting.
- **Fingerprint-pinned TLS + sealed `/sync`.** LAN relays default to TLS using
  self-signed certs keyed by the relay's Ed25519 identity fingerprint
  (`--tls=false` opts out explicitly; `CODYPASTE_RELAY_CA` remains a secondary path).
  Over `/sync`, host and peer negotiate ephemeral X25519 keys with separate
  directional AES-256-GCM keys and monotonic sequence checks (`--allow-plaintext`
  for serve-only debugging). HTTP routes (`/download`, `/preview`, `/chat`) rely
  on pinned TLS + auth.
- **OS-backed secrets + signed plan leases.** Credentials use keychain / DPAPI
  with an honest plaintext `secrets-fallback.json` fallback surfaced via
  `storageProtected`. Offline Pro features verify Ed25519-signed device leases
  (`codypaste lease status/refresh`) against compiled/configured publisher keys.
- **Crash recovery.** `--spill` rebuilds the exact CRDT history and file after a
  host crash up to 1 GB. Room chat (last 200 messages) persists beside the
  spill logs and is restored on restart.
- **Fair sync.** Each peer's sync frames are rate-limited, so one flooding
  client cannot burn relay CPU for everyone. Authorized `GET /relay-info`
  responses include cumulative traffic counters in `stats`.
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

And to run or build the hosted auth/lease/billing API (`api/`):

```bash
cd api
go test ./... -count=1
CGO_ENABLED=0 go build -trimpath ./cmd/server
```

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

- **Cloud pad routes are not yet in `api/`.** The in-repo [`api/`](./api/cmd/server/main.go)
  implements CLI authentication, `/v1/me`, signed plan leases/JWKS, and Stripe
  billing; cloud pad/workspace/snapshot sync routes (`/v1/pads`, etc.) are not
  present yet, so `create`, cloud `connect`, cloud `join`, `publish`, `ls`,
  `open`, and `invite --email` still exit 4 against `api/`. LAN/offline/device
  modes are fully self-contained.
- **Publisher keys for offline leases.** Releases embed `PLAN_VERIFY_KEY`;
  local source builds without it require `CODYPASTE_PLAN_VERIFY_KEYS` to trust
  `api/` leases. `/v1/keys` (JWKS) is announcement-only; the CLI never
  auto-trusts keys fetched over the network.
- **AGPL source vs. local gates.** Because the CLI source is open under AGPL-3.0,
  a modified binary can bypass local plan checks; server authority (leases,
  Stripe billing, future cloud routes) is the actual enforcement boundary.
- **Premium commands are plan-gated.** `diff`, `restore`, `import`, `watch`, and
  `run --sandbox` exit 9 in a free/offline setup. `export` is never gated.
- **Host-memory revocation and Linux file fallback.** `host revoke` state is
  held in the host process memory and clears on restart. On Linux hosts without
  Secret Service (`CODYPASTE_NO_KEYCHAIN=1`), credentials fall back to a
  mode-0600 plaintext file (`storageProtected: false`).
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

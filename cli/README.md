# CodyPaste CLI

A single static Go binary that binds a **local file** to a **live collaborative
session**, hosts sessions for the people in the same room, and pairs directly
with another developer's machine. Keep your editor; the binary handles the rest.

```bash
codypaste connect src/server.ts        # bind a file, share a link
codypaste serve  src/server.ts --lan   # host it for the room
codypaste discover                     # find nearby rooms and codes
codypaste join AW4-80M --pin 4821      # join by short code
codypaste connect --device ayesha --file ./lesson.py
codypaste inspect src/server.ts        # encoding, BOM, endings, size, fingerprint
codypaste convert lesson.py --to utf-16le --dry-run
```

This directory is the implementation of [`docs/06-cli/spec.md`](../docs/06-cli/spec.md)
and [`docs/06-cli/distribution.md`](../docs/06-cli/distribution.md). It shares
no code with the server: it speaks the documented Yjs sync protocol and HTTP
API only.

> New to the CLI? Read the [practical guide](../GUIDE.md) for a build/install
> walkthrough, a two-machine LAN tutorial, pairing, TLS, spill recovery,
> history, configuration, and troubleshooting.

## Build

Requires Go 1.24+ (the module builds with Go 1.26 too).

```bash
cd cli
make build            # -> dist/codypaste
make test             # unit + integration tests
make vet              # go vet
make static           # prove a CGO-free static Linux binary
make release          # cross-compile the Linux, Windows, and macOS targets
```

Build flags that matter and are used by the Makefile/release script:

```
CGO_ENABLED=0
-trimpath -buildvcs=true
-ldflags "-s -w -X .../buildinfo.Version=… -X ...Commit=… -X ...Date=…"
```

Release targets: `linux/{amd64,arm64,arm}`, `windows/{amd64,arm64}`, and
`darwin/{amd64,arm64}`. Expected size is ~12–16 MB uncompressed. The macOS
binaries are unsigned (see the Gatekeeper note below) and every artifact is
attested with GitHub build provenance on release.

## Quick start

### Same room, no account, no internet

```bash
# Host (prints a URL, a 6-character code, and a 4-digit PIN)
codypaste serve lesson.py --offline --name "Physics 101"

# Peer, in another terminal or on another machine
codypaste discover
codypaste join AW4-80M --pin 4821 --file ./lesson.py --take-remote --name Ayesha

# Or pair once and reuse the device
codypaste device add ayesha --host 192.168.1.42:7331 --code 4821
codypaste connect --device ayesha --file ./lesson.py
```

`serve --offline` starts a new local session with the host machine as the sole
authority. It is labeled `OFFLINE · host authority` in every status line. With
`--spill <dir>` the replica survives a host restart (`kill -9`) up to 1 GB: the
log is keyed by the bound file, starts with a full-state Yjs snapshot, and is
replayed on the next `serve` of that file so peers resume against the same
CRDT history rather than a re-seeded one.

`--lan` without cloud lease keys behaves the same way and says so explicitly:
without `CODYPASTE_LEASE_VERIFY_KEYS` there is no way to verify a server-signed
lease, so the CLI refuses to pretend it is online.

Without `--spill`, a restarted host seeds a fresh CRDT history from the file;
long-lived peers should rejoin rather than rely on transparent reconnect. With
`--spill`, the same binding rebuilds the exact history, so reconnecting peers
merge incrementally with no duplication.

### Cloud mode

```bash
codypaste auth login
codypaste connect src/server.ts            # creates a pad and prints a share link
codypaste join https://codypaste.link/p/7FQ2K9XW3MBT --file ./server.ts  # codypaste.link (soon)
```

Auth (`auth login/whoami/logout`), plan lease (`lease status/refresh`), and billing
endpoints are implemented in [`../api/`](../api/cmd/server/main.go). The
`https://codypaste.link` website (soon) and cloud pad sync routes (`/v1/pads`,
etc.) are not live yet, so cloud pad commands keep exiting 4 until added. Plaintext HTTP is accepted only for loopback with
`--insecure-localhost`; certificate errors are fatal and there is no
skip-verify flag.

## Command surface

| Command | Purpose | Notes |
|---|---|---|
| `connect [file]` | Create/join a session bound to a file | cloud by default, `--lan`/`--offline`/`--device` |
| `create [file]` | Create a session and print the link | cloud |
| `join <url\|code\|id>` | Join a cloud session, a LAN relay URL, or a short code | display-only without `--file` |
| `serve [file]` | Host on the LAN / offline | private binds only by default |
| `discover` | List nearby sessions (mDNS + local index) | `--json`, `--no-mdns`, `--timeout`, `--watch` |
| `lang list\|set\|show` | UI language and translations | terminal + browser catalog |
| `relay` | Run a relay with no file binding | same engine as `serve` |
| `device add\|pair\|list\|remove\|rename\|ping` | Pairing and device management | PIN or one-time token, key pinning |
| `status [--watch]` | Sessions, peers, sync state, entitlements | `--json` |
| `ls` | Local sessions + cloud workspaces | |
| `open <url\|id>` | Open in the browser | |
| `run [file] [-- args]` | Execute locally, stream output into the session | local is free; `--sandbox` is server-gated; `--env-file` for dotenv-style files |
| `snapshot`, `history`, `diff`, `restore` | History controls | `diff`/`restore` are Pro |
| `export <path>` | Export your own data | **never gated**, zip or JSON |
| `import <path>` | Import an export | Pro |
| `watch <glob>` | Multi-file binding | Pro |
| `chat`, `invite`, `members`, `role`, `leave`, `kick` | Collaboration controls | local control endpoint or cloud API |
| `auth login\|logout\|whoami` | Browser device flow | tokens in keychain or 0600 file |
| `config get\|set\|unset\|list\|edit` | Configuration | shows the source of every value |
| `doctor [--net] [--firewall] [--fs path]` | Diagnostics | never prints tokens |
| `update [--check]` | Self-update | verifies Ed25519 signature, fails closed |
| `version [--json]` | Build/protocol information | |
| `publish` | Offline session → cloud | explicit action |

Global flags: `--json`, `--quiet`, `--verbose`, `--no-color`, `--api`,
`--profile`, `--insecure-localhost`, `--timeout`, `--config`, `--lang`,
`--no-update-check`, `--telemetry=on|off`.

## Terminal UX

The default is line-oriented so it composes with pipes, CI, SSH, and tmux. On a
real TTY a single footer line is redrawn in place with the live state, byte
counters, peer count, mode, and role; log lines momentarily clear it, print,
and redraw. `--json`, `--quiet`, `NO_COLOR`, `TERM=dumb`, and non-TTY streams
disable the footer entirely. `status` prints an aligned panel, and
`status --watch` redraws it without flicker on a TTY.

![CodyPaste banner and live footer captured from a real 110-column PTY](docs/tui-preview.png)

![codypaste status --watch captured from a real 110-column PTY](docs/status-preview.png)

Both images show screen content captured from the real binary in a Windows
ConPTY, rendered in a terminal frame for presentation — not mockups.
The design follows the conventions shared by the better terminal dashboards
(lazygit, btop, k9s): a glyph plus color for every state, dim labels with
aligned values, semantic accents, and a single footer surface. The footer is
width-aware: at 80 columns it keeps the clock and counters, at 60 it drops the
timing fields, at 40 it keeps `state · peers · mode`, and below that it
truncates with an ellipsis. A refresh therefore never wraps or leaves duplicate
lines, and `status --watch` truncates long paths to the terminal width too.
See [TUI design notes](docs/tui-design-notes.md) for the references and the
real-PTY verification method.

## Discovery and short codes

Every host generates a 6-character code from Crockford's Base32 alphabet
(`0-9A-Z` without I, L, O, U) and prints it in the banner, `status`, JSON, and
the browser page. Codes are normalized (`O→0`, `I/L→1`, dashes/spaces ignored),
so `AW480M`, `aw4-80m`, and `AW4-80M` all address the same room.

- `codypaste discover` merges **mDNS/DNS-SD** (`_codypaste._tcp.local`) with a
  local index written under `<config>/discovered/<CODE>.json`. The index keeps
  discovery working where multicast is blocked.
- `codypaste join <CODE>` verifies `/relay-info` for the index entry, then falls
  back to a fresh mDNS browse, then reports a precise error.
- `codypaste discover --watch` rescans on the `--timeout` cadence and prints
  only newly appeared or changed sessions until interrupted. JSON batches
  carry `watch: true` plus the total live `count`.
- `codypaste serve --no-discover` keeps a session off both sources; the URL still
  works.
- `--name "Physics 101"` sets the room/participant name used by the banner,
  `discover`, peer lists, and the browser page instead of the machine hostname.
- Discovery advertises only the session name, code, file name, language, mode,
  and PIN-required flag. It never advertises the PIN or file contents.

The mDNS implementation is dependency-free (`internal/discovery`): it speaks
RFC 6762/6763 wire format, handles compressed names, announces with TTL 120,
refreshes every 90 s, and sends goodbye packets with TTL 0 on stop.

## Browser join page

`GET /` (and `/j/<code>`) on the relay serves a responsive join page:

- large session code with copy-to-clipboard;
- live peer count and expiry countdown refreshed from `/relay-info`;
- file, language, mode, PIN state, and TLS state;
- a PIN field that verifies against `/join` (same 5/minute lockout) and only
  then reveals the ready-to-paste command with the PIN filled in;
- a QR code (`/qr.png`) for phones, and install/join steps;
- the text-only file rule (UTF-8/UTF-16) stated in every language;
- a language selector covering every shipped translation (`?lang=hi`);
- the exact host firewall command when a peer cannot connect.

The page is rendered with `html/template`, uses no external assets or CDNs, sets
a strict CSP, and never embeds the PIN or file contents.

![Browser join page captured from the real relay renderer](docs/join-page-preview.png)

![Hindi browser join page captured from the real relay renderer](docs/join-page-hi-preview.png)

Both images are headless-Chromium screenshots of the relay's real join-page
renderer, not mockups: session code, live stats, working QR, PIN gate, install
steps, firewall note, and the translated page.

## Languages

`internal/i18n` ships English, Spanish, French, German, Hindi, Japanese,
Portuguese, and Chinese. The terminal and the join page share one catalog, so a
translation gap falls back to English instead of an empty string. User-facing
labels, banners, discovery output, and the join page are translated; low-level
diagnostics and long-form error details stay in English.

```bash
codypaste lang list
codypaste lang set hi          # persisted in config.toml
codypaste --lang ja serve lesson.py --offline
CODYPASTE_LANG=es codypaste discover
```

## Firewall handling

`serve`/`relay` accept `--firewall auto|on|off` (default `auto`). In `auto` the
host adds a Private-profile inbound rule for the relay TCP port and UDP 5353
when it is already privileged, and otherwise prints the exact `New-NetFirewallRule`
/ `ufw` / `firewall-cmd` command. `on` refuses to start if the rule cannot be
ensured (exit 5) instead of serving a port peers may not reach; `off` skips
handling entirely. `doctor --firewall` reports the current state. Nothing ever
disables a firewall or widens an existing rule.

Windows sometimes reserves the default port (Hyper-V/WSL). The relay detects a
failed bind and automatically tries the next free port, warning with both
numbers; `--port` pins one when needed.

## How the file bridge works

The invariants are enforced in `internal/syncfile` and covered by tests:

- **Differential saves.** A local save is diffed against `lastSyncedText` and
  applied as one Yjs transaction, never a whole-file replacement
  (`internal/document`).
- **Dirty hold.** A remote update is never written while the disk holds bytes
  the user has not seen synced. It is held in memory (bounded at 4 MB) and
  applied after the next save.
- **Echo suppression.** Content equality, a 300 ms apply window matched by
  `(path, hash, mtime)`, and an empty-diff no-op. All three are required.
- **Atomic writes.** Write to a temp file in the same directory, `fsync`,
  rename; retries on Windows sharing violations. `SIGINT` mid-write leaves the
  old or the new file, never a fragment.
- **Encoding round-trip.** UTF-8 (BOM optional) and UTF-16 LE/BE (BOM detected;
  BOM-less ASCII detected; force with `--encoding`) are converted to canonical
  UTF-8 text and restored byte-for-byte on write. CRLF files are canonicalized
  to LF in the document and restored; BOM, final-newline presence, and POSIX
  mode are preserved. Binary/oversize files are refused with exit 7 and a
  named format.
- **Watcher.** `fsnotify` on the parent directory (so atomic-save inode changes
  are caught), backup-file ignores, a debounce window, and a 1 s polling
  fallback for missed events.

The CRDT is a byte-compatible Go Yjs implementation
([`reearth/ygo`](https://github.com/reearth/ygo)); updates, state vectors, and
the `y-protocols` sync handshake interoperate with the JS reference.

## Transport and pairing

- WebSocket binary frames: `sync` (step1/step2/update), `awareness`, plus CLI
  `ping`/`pong`, `control`, `chat`, `run`, and `rtt` messages, carried inside an
  app-layer sealed `/sync` channel by default (`cli/internal/seal`: ephemeral
  X25519 + Ed25519 signatures, directional `c2h`/`h2c` AES-256-GCM keys, seq AAD,
  strict ordering; `--allow-plaintext` is serve-only debugging). HTTP data routes
  (`/download`, `/preview`, `/chat`) rely on pinned TLS + auth.
- The relay binds private interfaces only by default. `0.0.0.0`, a public IP,
  or `public` requires `--i-know-this-is-public` and prints a warning.
- PIN attempts are limited to 5 per minute, then a 10-minute lockout per
  address. Sync frames are rate-limited per peer (burst 300, then 150/second);
  floods are disconnected. Authorized `/relay-info` carries cumulative `stats`
  counters. One-time pairing tokens are single-use and expire in 10 minutes.
  Device keys are pinned; a changed key forces a re-pair (exit 10). `host revoke`
  drops paired WebSocket peers in host memory (clears on restart).
- Online LAN mode verifies server-signed Ed25519 leases when
  `CODYPASTE_LEASE_VERIFY_KEYS` is set (JSON object of `kid` → base64 public
  key). Signed plan leases (`plan.lease`) verify against `PLAN_VERIFY_KEY` /
  `CODYPASTE_PLAN_VERIFY_KEYS`. Offline mode never accepts a missing PIN on data
  routes or `/join`+`/sync`.
- Paired-device tokens are issued by the host, single-use at pairing time, and
  kept in secure storage; a room PIN is an additional factor, not a substitute
  for an online lease.
- TLS defaults to on (`serve.tls = true`) using a self-signed cert carrying the
  relay's Ed25519 identity key; clients pin that identity fingerprint directly
  (`--tls=false` opts out explicitly; `CODYPASTE_RELAY_CA` remains a secondary
  PEM path for non-pinned HTTP/WS callers).

## Configuration

`%APPDATA%\codypaste\config.toml` on Windows, `$XDG_CONFIG_HOME/codypaste/config.toml`
or `~/.config/codypaste/config.toml` elsewhere. `CODYPASTE_CONFIG` and
`--config` override the path.

Precedence: **flag > `CODYPASTE_*` environment > profile > default**.
`config list` prints every effective value and whether it came from a flag,
environment, profile, file, or default.

Secrets (API token, device credentials) use 3-tier storage (`OS keychain -> Windows DPAPI -> plaintext base64 secrets-fallback.json mode 0600`). They never
appear in `--json`, logs, or process arguments. `CODYPASTE_NO_KEYCHAIN=1` forces
the plaintext file fallback (`storageProtected: false` in `codypaste status --json`).

## Exit codes

| Code | Meaning |
|---|---|
| 0 | success |
| 1 | generic runtime error |
| 2 | usage error (bad flag/argument) |
| 3 | authentication required or expired |
| 4 | network/transport failure after retries |
| 5 | refused: dirty file, permission, unresolved conflict |
| 6 | not found (session, file, snapshot, device) |
| 7 | constraint unsatisfied (size, encoding) |
| 8 | version/contract incompatible |
| 9 | premium required (carries the upgrade URL) |
| 10 | pairing failed (bad PIN, expired token, key mismatch) |
| 11 | lease invalid or expired |

`--json` emits versioned NDJSON (`"schema":1`) on stdout and logs on stderr,
including `code` and `message` on errors.

## Tests

```bash
go test ./... -count=1
# Go's race detector needs a C toolchain. On Windows, point CC at a MinGW gcc.
GOARCH=amd64 CGO_ENABLED=1 CC=gcc go test -race ./... -count=1
```

The suite is 300 test functions across 27 packages; the full race-detector run is
clean. In-process integration tests cover a live serve session, the multi-file
watch host, serve/relay auto-stop, device add/pair/ping/rename/remove, the
browser device-login flow, the signed update check, short-code discovery/join,
port fallback, the browser join page, firewall policy construction, translations,
and the live control-plane commands (status, members, chat, snapshot, history,
diff, export, restore, role, kick, leave).

Coverage highlights:

- sync loop: local diff → update, remote apply → atomic write, no echo
- dirty hold and post-save drain, plus auto-drain of updates queued inside the
  echo window
- join-with-file never touches disk before conflict resolution (`--take-local`,
  `--take-remote`, `--conflict`, or exit 5 without a TTY)
- CRLF/no-final-newline/BOM round trip, UTF-16 LE/BE and BOM-less round trip,
  binary/oversize refusal with format-named errors
- `--no-write` and `--read-only` never write or transmit
- atomic write leaves no temp file; a missing file warns once
- two and three real peers converge through a relay, and the bound file is written
- RTT probes, presence beacons, and browser editing lines surface in `status`
- the redrawn status footer clears and redraws around log lines, and is disabled
  for `--json`, `--quiet`, `NO_COLOR`, and non-TTY output
- recursive `**` multi-file binding through `watch`
- PIN lockout after five failures over real HTTP, pairing tokens single-use
- lease signature/expiry/scope/clock-skew/TTL rejection
- spill recovery rebuilds the exact CRDT history and the file after `kill -9`
- entitlement staleness fails closed, unknown features deny
- updater rejects tampered artifacts and leaves the old binary intact
- config precedence, source reporting, `--config`, and `--profile`
- diff correctness including final-newline changes
- lossless JSON/zip export → import round trip, including snapshots
- sandbox runs against a fake `/v1/runs` API, with streamed chunks
- a full binary end-to-end test: offline serve, pair by PIN and by one-time
  token, one-shot and live bidirectional sync, conflict refusal, history,
  restore, export, gating, local run, TLS with CA trust, recursive watch,
  relay TTL, spill recovery, and graceful leave
- short-code normalization and collision checks, local-index lifecycle, DNS
  wire round trips including compressed names, `discover` → `join CODE`, and
  automatic port fallback when the default port is busy
- every translation catalog keeps the join-page keys, browser strings render in
  the negotiated language, and the page omits the PIN until `/join` verifies it
- firewall policy: `off` never shells out, `auto` falls back to printed
  guidance, and `on` fails when the rule cannot be added

## Honest limitations

- **Cloud pad routes are not yet in `api/`.** [`../api/`](../api/cmd/server/main.go)
  implements CLI auth, `/v1/me`, leases/JWKS, and Stripe billing, while cloud
  pad sync routes remain absent so cloud pad commands exit 4 until added.
  LAN/offline/device modes are fully self-contained.
- **Online LAN & plan leases need keys.** Set `CODYPASTE_LEASE_VERIFY_KEYS` for
  online LAN relay leases and `CODYPASTE_PLAN_VERIFY_KEYS` (if `PLAN_VERIFY_KEY`
  is not compiled in) for plan leases; `/v1/keys` JWKS is announcement-only.
- **AGPL source vs. local gates.** Because the source is AGPL-3.0, local plan
  checks can be bypassed in modified builds; server authority (`api/`) is the
  enforcement boundary.
- **`watch` is Pro; sandbox execution is server-authoritative.** The CLI fails
  `watch` early for UX with exit 9. `run --sandbox` calls the documented
  `/v1/runs` API: free plans get WASM, Pro gets containers, and a 402 from the
  server becomes exit 9. Local `run` is always free.
- **Fingerprint-pinned TLS by default.** Relays default to TLS (`serve.tls=true`)
  and verify the relay's Ed25519 identity key (`--tls=false` opts out explicitly;
  there is deliberately no skip-verify switch).
- **Auto-update needs a signed release feed.** `latest.json` and checksums are
  published with every GitHub release, so `update --check` works; installing
  refuses until a trusted Ed25519 key is configured (`CODYPASTE_UPDATE_PUBKEY`
  or a release-compiled key) and signs the checksums. The key inside
  `latest.json` itself is never trusted. A tampered artifact is always refused.
- **Chat persistence follows spill.** The last 200 room messages persist beside
  the spill logs (`chat-<session>.jsonl`) and survive host restarts only when
  `--spill` is enabled; otherwise chat is in memory for the process lifetime.
- **No code signing certificates.** Windows SmartScreen and macOS Gatekeeper
  warnings are expected for unsigned binaries; checksums and GitHub build
  provenance are the trust mechanism today. On macOS, clear the download flag
  once with `xattr -d com.apple.quarantine /path/to/codypaste` or right-click →
  Open.
- **Package managers are a convenience layer.** Homebrew, Scoop, and winget
  manifests live in `../dist/` and install the same signed, checksummed binary;
  `dist/update-manifests.sh` fills their versions and hashes from a release's
  `checksums.txt`.
- **Telemetry is opt-out but inert without an endpoint.** Nothing is sent
  unless `CODYPASTE_TELEMETRY_URL` is configured; `--telemetry=off` and
  `CODYPASTE_TELEMETRY=off` always disable it.
- **Discovery needs multicast.** mDNS uses UDP 5353; some guest Wi-Fi and
  container networks block it. The local index still serves same-machine
  discovery, and URLs/QRs work everywhere. `--no-discover` disables advertising.

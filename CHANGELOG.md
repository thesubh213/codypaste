# Changelog

All notable changes to CodyPaste are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/) and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- `codypaste run --env-file <path>` (repeatable) loads `KEY=VAL` pairs from
  dotenv-style files for local runs. Blank lines and `#` comments are skipped,
  an `export ` prefix is allowed, and matching surrounding quotes are
  stripped. `--env` wins over file values for the same key, and combining
  `--env-file` with `--sandbox` is a usage error.
- `codypaste discover --watch` keeps scanning on the `--timeout` cadence and
  prints only newly appeared or changed sessions until interrupted. JSON
  batches carry `watch: true` and the total live `count`.
- Persistent room chat with spill durability: the last 200 chat messages are
  stored in `chat-<session>.jsonl` beside the spill logs and restored on
  restart. Without `--spill`, chat remains process-local as before.
- Per-peer sync rate limiting on the relay (burst 300 frames, then
  150/second sustained). Floods receive a control error and are disconnected.
  Authorized `/relay-info` responses now include cumulative `stats` counters
  (frames in, sync frames in, step-1 replies served, rate-limit rejections,
  chat messages, chat persist errors); anonymous responses hide them.
- Presence timestamps: `members` now reports each peer's `joinedAt` and
  `lastSeen` (the protocol field existed but the relay never populated it).
- API expired-data cleanup: the hosted API deletes expired login states,
  authorization codes, and sessions at startup and hourly thereafter, backed
  by expiry indexes (migration `0002`). A CI race-detector job now runs for
  both Go modules on Ubuntu.
- `codypaste inspect <file>`: reports the encoding, byte order, BOM, line
  endings, final newline, size against the cap, language, mode, line count, and
  SHA-256 of the canonical text, and names binary formats. `doctor --fs` uses the
  same engine, so its answer cannot disagree with a real binding.
- `codypaste convert <file> --to utf-8|utf-16le|utf-16be`: atomic re-encoding
  with `--bom`, `--line-endings`, `--out`, and `--dry-run`; mode is preserved.
- Content fingerprints: `status --json` and the room page carry a SHA-256 of the
  synced text so peers can verify they hold the same file without sending it.
- Conflicts now print a unified diff before asking `--take-local` /
  `--take-remote`, so the choice is informed instead of binary.
- `watch` honors `.codypasteignore`, skips generated directories
  (`node_modules`, `.git`, `dist`, `build`, `vendor`, `__pycache__`, …) and
  binary files by default, and `--strict` fails on a binary instead of skipping
  it. `--include-ignored` disables the defaults.
- `export --format markdown|html` alongside zip and JSON. The HTML export is one
  self-contained file with no scripts.
- `codypaste host pin|extend|rename|stop|info`: rotate the room PIN, push the
  auto-stop deadline, rename the room, stop the session, or summarize it, over
  the existing loopback control endpoint.
- The relay join page is now a real client: a per-file table (name, language,
  size, lines, fingerprint, command), PIN-gated `GET /download` that serves the
  bound file in its original encoding, `GET /preview` for the first lines,
  a live members list (`GET /members`), room chat over the existing chat
  protocol (`POST /chat`, `GET /chat/messages`), and a print-only room card
  with the code and QR but never the PIN.
- `serve`/`connect` accept `--preview N` to print the first N lines in the host
  banner.
- macOS binaries (`darwin/amd64`, `darwin/arm64`, unsigned) complete the desktop
  story; the installer clears the quarantine flag and `latest.json` carries the
  Gatekeeper note.
- Optional package-manager manifests in `dist/`: Homebrew formula, Scoop
  manifest, and winget manifests, plus `dist/update-manifests.sh` to fill their
  versions and hashes from a published `checksums.txt`.
- Every release artifact is now covered by GitHub build provenance
  (`actions/attest-build-provenance`) alongside the existing SHA-256 checksums,
  Ed25519 signature, and SPDX SBOM.
- CLI file support: UTF-16 LE/BE text now syncs with byte-order, BOM, line-ending,
  and emoji round-trip. `--encoding` accepts `auto` (default), `utf-8`, `utf-16`,
  `utf-16le`, and `utf-16be`; ASCII-heavy BOM-less UTF-16 is detected. Binary
  refusals now name the detected format (PNG, PDF, ZIP, executable, …) and point
  at display mode.
- Language detection covers more project files (PowerShell, batch, Dockerfile,
  Makefile, CMake, Lua, Dart, Elixir, HCL, Vue/Svelte/Astro, Zig, and others).
- The browser join page now states the text-only file rule; Portuguese and
  Chinese catalogs are complete for every join-page string instead of falling
  back to English. A catalog test enforces that every shipped language has every
  page key.

### Changed

- `host extend` can only ever push the auto-stop deadline out: the duration is
  measured from the later of now and the current deadline, so a short extension
  no longer shortens a long session.
- The browser join page now uses the same visual language as the website
  (warm-paper/ink palette, signal-orange brand mark, square panels, serif
  headings, mono labels, dark code blocks, light/dark support) while keeping its
  CSP, PIN gate, i18n, QR, live polling, and zero-third-party-asset behavior.

### Fixed

- Self-update no longer trusts the signing key inside the release manifest.
  The trusted key now comes from `CODYPASTE_UPDATE_PUBKEY` or a release-build
  compiled key (`buildinfo.UpdateSigningKey`, injected from
  `RELEASE_PUBLIC_KEY`); release builds without a configured key keep failing
  closed. Oversized manifest/checksum/binary downloads are now rejected
  explicitly instead of being silently truncated.
- Relay chat spoofing: relayed chat now always carries the relay-verified
  sender name and `chat` kind, run output is re-encoded in sanitized form,
  and browser chat can no longer forge `host` or `system` messages.
- The primary document on multi-document relays is now the first configured
  document deterministically (previously random map iteration order), and
  document lists in `/relay-info` follow configuration order.
- Scopeless relay leases (no `docs`) now cover no documents instead of every
  document. Room PIN reads no longer race with PIN rotation, and PIN
  comparisons are constant-time.
- Consumed API login states can no longer be resurrected or rebound by
  re-registering them; accounts are keyed by normalized (lowercased) email so
  case variants cannot mint duplicates; device fingerprints must be
  `fp1:` + 64 hex characters.
- `codypaste logout` for one profile no longer deletes the shared credentials
  file used by other profiles. Corrupt credential/secret files now refuse
  writes instead of being treated as empty, and a corrupt keychain entry
  fails loudly instead of silently downgrading tiers.
- Profile names containing path separators or traversal segments are rejected
  at config load time. Restoring a snapshot now stops when the pre-restore
  safety snapshot cannot be saved. Killed `run` commands exit with the generic
  failure code instead of −1. Pairing now fails loudly when the device token
  cannot be stored securely. Stray loopback callbacks no longer abort a CLI
  login in progress.
- The unauthenticated relay `/healthz` probe no longer leaks the session ID.
  Name and filename truncation is rune-safe, outbound queue accounting cannot
  overshoot under concurrency, and the API HTTP server gained read/write/idle
  timeouts plus graceful shutdown on SIGINT/SIGTERM.

## [1.0.4] — 2026-11-30

### Fixed

- The browser join page's CSP now allows the same-origin `/qr.png` image
  (`img-src 'self' data:`); the QR code renders instead of showing a broken
  image. The QR box keeps a square aspect ratio and the stats/QR panels align
  to their content.
- Firewall guidance names the actual protocol: the discovery rule now says
  "UDP 5353" instead of "TCP 5353" (all translations updated).

## [1.0.3] — 2026-11-30

### Added

- `--name` on `serve`, `relay`, `connect`, and `join` sets the room/participant
  name used by the banner, `discover`, peer lists, and the browser join page.
  It avoids publishing the machine hostname and makes the join page friendlier.

## [1.0.2] — 2026-11-30

### Fixed

- `--firewall on` is now fail-closed at the session level: when the inbound
  rule cannot be ensured, the relay stops and the command exits 5 instead of
  serving a port peers may not be able to reach. `auto` remains advisory and
  prints the exact rule; `off` still skips firewall handling entirely.
- Added a session-level regression test that starts a relay with
  `--firewall on` and asserts the listener is stopped when the rule cannot be
  added.

## [1.0.1] — 2026-11-30

### Fixed

- Discovery only probes http(s) URLs on private, loopback, or `.local` hosts;
  the public cloud-metadata address is rejected explicitly, so a hostile mDNS
  advertisement cannot redirect the CLI at an internal endpoint.
- Short codes are only generated for hosts. A cloud or device client no longer
  prints a made-up local code; LAN joins show the host's real code.
- The negotiated role from a PIN join is applied to the session and the client,
  and `--read-only`/`--no-write` bindings display as viewers.
- `run` reports a clear constraint error when `python`, `node`, or `bun` is
  missing instead of failing with an empty executable name.
- The live status footer includes the session code.
- `install.sh` explains that macOS binaries are not published in v1.0 instead of
  attempting a 404 download.
- Discovery tests cover URL probing, short-id encoding of empty input, and the
  normalised short-id contract.

## [1.0.0] — 2026-11-30

The first public release: one static binary, Linux and Windows.

### Added

- **LAN and offline collaboration.** `serve` hosts a file for the room;
  `connect`, `join`, and `--device` bind local files; edits merge through a
  byte-compatible Yjs CRDT. `--offline` makes no cloud calls at all.
- **Short join codes.** Every host prints a 6-character Crockford-Base32 code
  (`AW4-80M`). `codypaste join AW4-80M` resolves it; codes are normalized for
  case, dashes, and `O/0`, `I/L` confusion.
- **Discovery.** `codypaste discover` merges mDNS/DNS-SD advertisements
  (`_codypaste._tcp.local`) with a local index, and verifies `/relay-info` before
  listing a room. Works on networks that block multicast via the index.
- **Browser join page.** The relay serves a responsive page with the session
  code, live peers, expiry countdown, QR (`/qr.png`), PIN-gated command builder,
  install steps, firewall guidance, and a language selector. `/j/<code>` links
  validate the code. No external assets, strict CSP, no PIN in HTML.
- **Translations.** English, Spanish, French, German, Hindi, Japanese,
  Portuguese, and Chinese for the terminal and the join page. `codypaste lang
  list|set|show`, `--lang`, `CODYPASTE_LANG`, and a `language` config key.
- **Firewall handling.** `--firewall auto|on|off` adds a Private-profile inbound
  rule for the relay TCP port and UDP 5353 when privileged, and prints the exact
  OS command otherwise. `doctor --firewall` reports both rules.
- **Automatic port fallback.** A busy or Windows-reserved port (Hyper-V/WSL)
  moves the relay to the next free one, with a warning and a corrected URL.
- **Pairing and security.** PIN pairing, one-time tokens (single-use, 10 min),
  key pinning, PIN rate limiting (5/min, 10-minute lockout), self-signed TLS
  with an explicit CA trust anchor.
- **Crash recovery and history.** `--spill` rebuilds the exact CRDT history and
  file after `kill -9`; snapshots, history, export/import, diff, and restore.
- **Local execution.** `codypaste run <file>` streams output into the session;
  interpreter detection by extension and a timeout.
- **Terminal UX.** Line-oriented by default, a width-aware live footer on a TTY,
  `status --watch`, NDJSON (`--json`) with a stable schema.
- **Distribution.** GitHub Actions CI (Linux + Windows, vet, gofmt, tests,
  govulncheck) and a tag-driven release workflow producing binaries,
  `checksums.txt`, `latest.json`, `key.pub` (when signing), and an SPDX SBOM.
  Installers for Linux (`install.sh`) and Windows (`install.ps1`) verify SHA-256.

### Changed

- The project domain is **codypaste.link** (API `api.codypaste.link`). Legacy
  `.app`/`.dev` links still parse as cloud links.
- Self-update reads `latest.json` from the latest GitHub release; installs fail
  closed until a signing key is published.
- Firefox-style CSP, `nosniff`, and `no-referrer` headers on the join page.

### Fixed

- `fsutil.Token` now rejection-samples its alphabet, removing modulo bias from
  session ids, PIN-free tokens, and peer ids.
- Cloud host classification requires an exact or dot-suffixed domain, so
  `evilcodypaste.link` cannot be mistaken for a first-party link.
- The relay join page no longer prints a device name or host without a port;
  commands are built from the real short code, address, and file.
- Firewall probes run asynchronously and never delay the banner or control
  endpoint.
- `install.sh` verifies Ed25519 signatures without the OpenSSL `-rawin` flag,
  which Ed25519 keys reject; `release.sh` now publishes the matching `key.pub`.

[1.0.4]: https://github.com/thesubh213/codypaste/releases/tag/v1.0.4
[1.0.3]: https://github.com/thesubh213/codypaste/releases/tag/v1.0.3
[1.0.2]: https://github.com/thesubh213/codypaste/releases/tag/v1.0.2
[1.0.1]: https://github.com/thesubh213/codypaste/releases/tag/v1.0.1
[1.0.0]: https://github.com/thesubh213/codypaste/releases/tag/v1.0.0

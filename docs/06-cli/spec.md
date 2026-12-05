# CodyPaste CLI

**Status:** Draft `v0.2` · 2026-11-20
**Owners:** CLI, Realtime
**Related:** [distribution](./distribution.md) · [ADR-0008](../02-decisions/0008-cli-runtime.md) · [ADR-0009](../02-decisions/0009-device-pairing.md) · [entitlements](../00-product/entitlements.md) · [realtime](../01-architecture/realtime.md) · [lan-mode](../01-architecture/lan-mode.md)
**Requirements:** FR-CLI-01..48, FR-DEV-01..14, FR-GATE-01..12, NFR-PERF-11..14

A single static binary that binds a **local file** to a **live collaborative session**, hosts sessions for people in the same room, and pairs directly with another developer's machine. Keep your own editor; the binary handles the rest.

```bash
codypaste connect src/server.ts              # bind a file, share a link
codypaste serve  src/server.ts --lan         # host it for the room
codypaste connect --device ayesha-laptop     # pair with a teammate's machine
```

---

## 1. Why a binary, and why not Node

The backend is Node/TypeScript ([ADR-0003](../02-decisions/0003-backend-runtime.md)). The CLI is a different deliverable with different constraints: "free, one file, no package manager, works on any Linux distribution."

| Constraint | Node SEA / `pkg` | **Go static binary** |
|---|---|---|
| Download size | ~90–110 MB | **~12–16 MB** |
| Cold start | 60–120 ms | **3–8 ms** |
| Runtime required | Bundled, heavyweight | **None** |
| Linux portability | glibc-sensitive | **Static: glibc, musl, Alpine, any distro** |
| Cross-compile | Awkward | `GOOS/GOARCH`, one command |

Full rationale and rejected options: [ADR-0008](../02-decisions/0008-cli-runtime.md). The CLI shares no code with the server — only the wire protocol and the public API.

---

## 2. Install

```bash
# Linux
curl -fsSL https://codypaste.link/install.sh | sh
# Windows (PowerShell)
irm https://codypaste.link/install.ps1 | iex
# Or download a single binary from the GitHub release
# https://github.com/thesubh213/codypaste/releases
```

| Platform | Artifact |
|---|---|
| Windows 10/11 x64 / ARM64 | `codypaste_windows_{amd64,arm64}.exe` |
| Linux x64 / ARM64 / ARMv7 | `codypaste_linux_{amd64,arm64,arm}` |

macOS binaries are deferred until they are built and smoke-tested on a Mac.
No runtime, no admin rights, no Docker. Verify downloads before running ([distribution § 4](./distribution.md#4-verifying-a-download)).

---

## 3. Quick start

```bash
# Bind a file and get a share link (no account needed)
codypaste connect src/server.ts
#   ● session 7FQ2K9XW3MBT · typescript
#   -> https://codypaste.link/p/7FQ2K9XW3MBT
#   watching src/server.ts ... (editor: vim)

# Join someone's link, bound to your own file
codypaste join https://codypaste.link/p/7FQ2K9XW3MBT --file ./server.ts

# Host for the room: LAN relay + file binding in one process
codypaste serve lesson.py --lan --pin 4821

# Pair with a teammate's machine that is already serving
codypaste device add ayesha --host 192.168.1.42 --code 4821
codypaste connect --device ayesha --file ./lesson.py

# See everything that is running
codypaste status
```

`codypaste auth login` upgrades any of these to a persistent workspace.

---

## 4. Collaboration topologies

Four ways two machines can meet. The **protocol is identical** in all four; only the peer changes ([realtime § 3.2](../01-architecture/realtime.md#32-transport-profiles)).

| Mode | Command | Path | Needs internet | Authority |
|---|---|---|---|---|
| **Cloud** (default) | `connect <file>` | you ↔ cloud gateway ↔ them | Yes | Cloud |
| **LAN serve** | `serve <file> --lan` | everyone ↔ your machine ↔ cloud | Once, at start | Cloud, relay replicates |
| **Device pair** | `connect --device <name>` | you ↔ their machine ↔ cloud | Yes (mints a lease) | Cloud, peer relays |
| **Offline pair** | `serve --offline --pin` | you ↔ their machine | **No** | Your machine only, until published |

```mermaid
flowchart LR
    subgraph Cloud
      GW[Gateway]
    end
    A[Dev A<br/>connect] <-->|wss| GW
    B[Dev B<br/>browser] <-->|wss| GW
    subgraph LAN
      C[Dev C<br/>serve --lan] <-->|wss ~2ms| D[Dev D<br/>connect --device]
      C <-->|outbound wss| GW
    end
    subgraph "Air-gapped"
      E[Host<br/>serve --offline] <-->|wss| F[Peer<br/>connect --device]
    end
```

**Hard rule (unchanged):** there is no browser P2P for document content and no relay-to-relay mesh ([ADR-0007](../02-decisions/0007-lan-mode-transport.md)). "Device mode" means *one machine runs the relay*, not "browsers talk directly".

---

## 5. Command reference

### 5.1 Global flags

| Flag | Meaning |
|---|---|
| `--json` | NDJSON events on stdout, logs on stderr, stable versioned schema |
| `--quiet` | Errors only |
| `--verbose` | Protocol/timing diagnostics; never file content or tokens |
| `--no-color` | Disable ANSI (automatic for non-TTY, `NO_COLOR`, `TERM=dumb`) |
| `--api <url>` | Override API endpoint |
| `--profile <name>` | Config profile |
| `--insecure-localhost` | Allow `http://`/`ws://` for loopback only |
| `--timeout <dur>` | Per-operation network timeout (default 15 s) |
| `--config <path>` | Alternate config file |
| `--lang <code>` | UI language (see `codypaste lang list`) |
| `--no-update-check` | Skip the version check for this run |
| `--telemetry=on\|off` | Override `CODYPASTE_TELEMETRY` |

### 5.2 Command index

| Command | Purpose | Plan |
|---|---|---|
| `connect [file]` | Create or join a session bound to a file | Free |
| `create [file]` | Create a session, print link, don't bind | Free |
| `join <url\|code\|id>` | Join a session (display mode unless `--file`) | Free |
| `serve [file]` | Host a session on the LAN / offline | Free |
| `discover` | List nearby sessions via mDNS + the local index | Free |
| `lang list\|set\|show` | UI language and translations | Free |
| `device add\|list\|remove\|rename` | Manage paired devices | Free |
| `status` | Sessions, peers, sync state, entitlements | Free |
| `open <url\|id>` | Open in the browser | Free |
| `ls` | List your sessions/projects | Free |
| `run [file]` | Execute locally, stream into the session | Free (local) / Pro (sandbox) |
| `snapshot [name]` | Named snapshot | Free ≤ 5, then **Pro** |
| `diff`, `restore` | Compare / restore | **Pro** |
| `history` | List snapshots | Free within 7 days |
| `export` | Export your own data | **Free, always** |
| `import` | Import a repo/zip | **Pro** |
| `watch <glob>` | Multi-file binding | **Pro** |
| `chat`, `invite`, `members`, `role` | Collaboration controls | Free / **Pro** extras |
| `relay` | Run a LAN relay (no file binding) | Free |
| `auth`, `config`, `doctor`, `update`, `version` | Utilities | Free |

### 5.3 `connect`

Binds a local file to a document.

```
codypaste connect [file] [flags]

Target
  --join <url|id>        Join an existing session instead of creating
  --device <name>        Connect through a paired device / LAN relay
  --session <id>         Bind to a specific document in a multi-file project

File handling
  --file <path>          Explicit path (positional also accepted)
  --language <lang>      Override extension detection
  --create-if-missing    Create the file if absent
  --encoding <enc>       auto (default) | utf-8 | utf-16 | utf-16le | utf-16be
  --line-endings <lf|crlf|auto>
  --follow-symlinks      Resolve and bind the real path (default on)

Sync policy
  --watch                Stay alive after the session ends (default)
  --once                 Exit after first successful sync
  --read-only            Bind as viewer; never write remotely-sourced edits
  --no-write             Display-only; apply nothing to disk
  --take-local           On first conflict: local content wins
  --take-remote          On first conflict: remote content wins
  --conflict <ask|local|remote|hold>   Default: ask on TTY, hold otherwise
  --debounce <dur>       File-settle window (default 150ms)
  --apply-window <dur>   Echo-suppression window (default 300ms)
  --idle-timeout <dur>   Exit after inactivity (default 0 = never)

Hosting (equivalent to `serve` for the bound session)
  --serve                Accept other peers directly
  --lan                  Advertise on the local network (implies --serve)
  --pin <digits>         Room PIN required to join
  --offline              No cloud; local authority only (implies --serve)
  --listen <addr>        Bind address (default: private interfaces only)
  --port <n>             Port (default 7331)

Output
  --format <text|json>   Output format (same as --json)
  --open                 Open the share link in a browser
  --qr                   Print a QR code for the join URL
```

### 5.4 `serve`

Hosts a session for others. Same relay engine as `codypaste relay`, plus file binding.

```
codypaste serve [file] [flags]

  --lan                  Advertise on the LAN (mDNS best-effort)
  --offline              Air-gapped; no cloud contact at all
  --pin <digits>         4–6 digit room PIN (auto-generated offline)
  --role <editor|viewer> Default role for peers who join
  --max-peers <n>        1–50 (default 25; plan-capped)
  --listen <addr>        Default: RFC1918 interfaces only
  --port <n>             Default 7331; busy/reserved ports fall back automatically
  --tls                  Self-signed TLS; prints fingerprint + CA hint
  --spill <dir>          Opt-in local spill for outages (≤ 1 GB)
  --ttl <dur>            Auto-stop after duration (default 8h, max 8h)
  --qr                   Print join QR
  --print-token          Print a one-time peer code for a specific person
  --no-discover          Do not advertise over mDNS / the local index
  --firewall <mode>      auto|on|off (default auto; on fails closed)
  --name <text>          Room/host display name (default: hostname)
```

Safety defaults, non-negotiable:

1. **Binds to private interfaces only.** `--listen 0.0.0.0` requires `--i-know-this-is-public` and prints a warning; there is no silent public bind.
2. Refuses to start if the bound address is a public IP without that flag.
3. Offline mode **never** mixes with cloud content: it starts a new local session ([§ 5.5](#55-device--pairing)).
4. `--max-peers` is enforced by the relay, not the UI.

### 5.5 `device` and pairing

Two ways to pair:

**A. LAN pair with a code (normal).** The host runs `serve --lan --pin 4821` and reads out its address.

```
codypaste device add <name>  --host <ip[:port]> [--code <pin>] [--save]
codypaste device list
codypaste device remove <name>
codypaste device rename <old> <new>
codypaste device ping <name>          # RTT + version + capabilities
```

**B. Out-of-band pairing token (no shared LAN).** The host prints `--print-token`; the peer enters it.

```
codypaste device pair --token <token>       # one-time, 10-minute expiry
```

Pairing rules:

- A pairing token is single-use, expires in **10 minutes**, and is bound to one peer identity.
- Codes are rate-limited: 5 attempts per minute, then a 10-minute lockout for that PIN.
- The peer stores the device's public key and pins it; a changed key triggers a loud re-pair, never a silent trust.
- `device remove` deletes the pin and any cached session references.

### 5.6 Offline pairing (air-gapped)

`serve --offline --pin 4821` creates a **new local session** with the host machine as sole authority.

This is the honest trade-off, stated in-product:

| | Online LAN serve | Offline serve |
|---|---|---|
| Authorization | Server-signed lease | PIN + LAN presence |
| System of record | Cloud | **Host machine** |
| Survives host exit | Yes | **No** (spill recovers) |
| Max content sensitivity | Any | "Trusted room" only |
| Publish later | n/a | `codypaste publish` when online |

It does **not** violate [FR-LAN-06](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan) ("never more access than the cloud role") because there is no cloud object whose role could be exceeded — the host owns the new session outright. Publishing later creates the cloud object under the host's account ([ADR-0009](../02-decisions/0009-device-pairing.md)).

Offline sessions show `OFFLINE · host authority` in the status line at all times, and every peer sees it too.

### 5.7 `join`

```
codypaste join <url|code|id> [flags]

  --file <path>        Bind to a local file (otherwise display-only)
  --device <name>      Resolve the session through a paired device
  --pin <digits>       Room PIN for an offline / LAN relay
  --name <text>        Display name shown to peers (default: hostname)
  --token <share-token>  For link fragments omitted from a copied URL
  --read-only          Viewer binding
  --password <pw>      For password-protected links (prompted if omitted)
  --language <lang>    Override detection
  --conflict <policy>  ask|local|remote|hold
  --once               Join, sync once, exit
```

A bare `ABC-DEF` argument is a short code: it is normalized (case, dashes,
`O→0`, `I/L→1`), checked against the local discovery index, verified through
`/relay-info`, then resolved over mDNS if the index entry is stale. Cloud pad
IDs longer than 10 characters still take the cloud path.

### 5.8 `status`

```
codypaste status [--json] [--watch]

  ● session 7FQ2K9XW3MBT · src/server.ts · typescript
    role editor · transport cloud (p99 42ms) · plan free
    peers: Ayesha (browser, editing L42), Ravi (cli, idle)
    sync: CLEAN · ↑1.2kB ↓340B · last 14:32:07
    limits: history 7d · snapshots 5/5 used · execution wasm-only
```

`--watch` refreshes in place on a TTY. `--json` emits the same fields as a single object including a `entitlements` block.

### 5.9 `run`

```
codypaste run [file] [flags] [-- <args>]

  --sandbox            Run on the platform (WASM free / containers Pro)
  --stdin              Forward terminal stdin
  --no-share           Do not stream output into the session
  --language <lang>    Override interpreter selection
  --timeout <dur>      Kill after duration
  --env KEY=VAL        Repeatable; local mode only
```

Default is **local execution** with your interpreter: free, no account, no quota. `--sandbox` is the isolated path and is plan-gated ([execution](../01-architecture/execution.md)).

### 5.10 `snapshot` / `diff` / `restore` / `history`

```
codypaste snapshot [name] [--description <text>]
codypaste history [--limit 20] [--json]
codypaste diff [--from <snapshot>] [--to <snapshot|current>] [--file <path>]
codypaste restore <snapshot> [--yes]
```

All of these are **Premium** except reading the list within your retention window ([§ 10](#10-premium-gating)).

### 5.11 `watch` (multi-file binding)

```
codypaste watch <glob> [--ignore <glob>...] [--max-files 50] [--root <dir>]
```

Binds many files in one process. **Premium**: it multiplies session load and is an abuse vector on free ([§ 10](#10-premium-gating)). Free users bind one file per process (they can still run several processes, which is honest and hard to abuse at scale).

### 5.12 Collaboration controls

```
codypaste chat [message]             # send, or open a chat prompt
codypaste invite --role editor [--email addr] [--expires 24h]
codypaste members [--json]
codypaste role <peer> <viewer|commenter|editor>     # owner only
codypaste leave
codypaste kick <peer>                               # host/owner only
```

### 5.13 Discovery, short codes, languages, and the join page

**Short codes.** Every host generates a 6-character Crockford-Base32 code
(`0-9A-Z` minus I, L, O, U). The code is not a secret: the PIN authorizes.
It is emitted in the banner, `status`, `--json` (`shortId`, `shortUrl`), the
relay's `/relay-info`, and the browser page. Codes are normalized on input, so
`AW480M`, `aw4-80m`, and `AW4-80M` are the same room.

```bash
codypaste discover [--timeout 5s] [--no-mdns] [--json]
codypaste join AW4-80M --pin 4821 --file lesson.py --take-remote
```

`discover` merges two sources:

| Source | Transport | Survives multicast-blocked networks |
|---|---|---|
| mDNS/DNS-SD | UDP 5353, `_codypaste._tcp.local` | No |
| Local index | `<config>/discovered/<CODE>.json` | Yes (same machine) |

The mDNS TXT record carries `code`, `name`, `mode`, `file`, `lang`, `ver`,
`url`, `tls`, and `pin` (0/1). It never carries the PIN or file contents.
Announcements use TTL 120 with a 90 s refresh and a TTL-0 goodbye on stop.

**Browser join page.** `GET /` and `/j/<code>` serve a responsive page with:
the session code and copy button; live peers/expiry from `/relay-info`; file,
language, mode, PIN, TLS; a PIN form that verifies through `/join` (the same
5/minute limiter) before revealing the filled-in command; a QR at `/qr.png`;
install/join steps; a language selector (`?lang=hi`); and the host's firewall
command. It is rendered with `html/template`, has no external assets, sets CSP,
and never embeds the PIN.

**Languages.** `--lang`, `CODYPASTE_LANG`, `language` in config, then the ambient
locale. Shipped: `en, es, fr, de, hi, ja, pt, zh`. Terminal and browser share a
catalog; missing strings fall back to English. `--json` event/field names stay
stable English.

**Firewall.** `auto` adds a Private-profile inbound rule for the relay TCP port
and UDP 5353 when privileged; otherwise prints the exact OS command. `on` fails
if the rule cannot be added; `off` never touches the firewall. `doctor --firewall`
reports both rules. A failed bind (including Windows Hyper-V/WSL reserved ranges)
moves the relay to the next free port unless `--port` was explicit.

### 5.14 Utilities

```
codypaste auth login|logout|whoami [--json]
codypaste config get|set|list|edit|unset
codypaste doctor [--json] [--net] [--firewall] [--fs <path>]
codypaste lang list|set|show
codypaste update [--check] [--yes]
codypaste version [--json]
codypaste open <url|id>
codypaste ls [--json]
codypaste export <path> [--format zip|json]
codypaste publish [--workspace <name>]              # offline session -> cloud
```

`doctor` checks: binary version, protocol version, clock skew, DNS/TLS to the API, WebSocket upgrade, keychain availability, config validity, filesystem permissions on the target file, and whether the file exceeds limits. It never prints tokens.

---

## 6. The sync loop

A local file is a **whole-file** artifact; a document is a **stream of edits**. Bridging them safely is the core engineering problem.

```mermaid
flowchart LR
    E[Editor] -->|"atomic write+rename"| F[(Local file)]
    F -->|fsnotify| W[Watcher<br/>debounce 150ms]
    W -->|read| H{changed vs<br/>lastSynced?}
    H -->|no| W
    H -->|yes| D[Diff lastSynced -> new]
    D -->|Yjs update| G[Peer]
    G -->|Yjs update| A[Merge local replica]
    A -->|"disk == lastSynced?"| C{clean?}
    C -->|yes| WR[Atomic write] --> F
    C -->|no| Q[Queue + warn]
```

### 6.1 State machine

| State | Meaning | Remote writes |
|---|---|---|
| `CLEAN` | Disk == last synced text | Applied immediately |
| `DIRTY` | Disk differs, not from us | **Queued, not written** |
| `APPLYING` | Mid-write / inside suppression window | Suppressed |
| `OFFLINE` | Peer unreachable | Buffered, merged on reconnect |

### 6.2 Echo suppression (three independent guards)

1. **Content equality short-circuit:** if the resulting text equals what is on disk, write nothing and emit no event.
2. **Apply window:** ignore watcher events matching `(path, hash, mtime)` for 300 ms after our own write.
3. **Diff no-op check:** a local change producing an empty diff emits nothing.

All three are required. Filesystem mtime granularity is 1–2 s on some filesystems; editors vary; networks reorder.

### 6.3 Atomic writes

```
write(path.tmp-<rand>)   # same directory, same filesystem
fsync(file)
rename(tmp, path)        # POSIX atomic; MoveFileEx on Windows
```

| Editor behavior | Problem | Handling |
|---|---|---|
| Atomic save (temp+rename) | Inode changes; handle goes stale | Watch the **parent directory**, filter by name |
| Truncate+write | Two events, partial content | Debounce, read after settle |
| Backup/swap files | Watcher noise | Ignore patterns (`*~`, `.swp`, `.#*`, `.tmp-*`) |
| Vim `backupcopy=no` | Rename destroys the watched path | Directory watch covers it |
| Windows `EBUSY` | Rename blocked by editor lock | Retry 50/100/200 ms, then report and queue |
| Symlink target | Writing link vs target | Resolve once, write the real path |

Preserve: line endings (detected once, restored), final-newline presence, BOM removal, POSIX mode, and never change the file owner.

### 6.4 Dirty rule

> **Never overwrite bytes the user has not seen synced.**

`DIRTY` + remote update ⇒ hold in memory, print `↑ 1 remote change pending (save to apply)`, apply when the disk returns to `lastSynced`. Pending buffer bounded at 4 MB, then stop reading and warn. `--read-only`/`--no-write` never write at all.

### 6.5 Saves become differential edits

Diff `lastSyncedText → newLocalText` and apply as **one Yjs transaction**. Diffing forward from `lastSyncedText` (not the previous disk state) is what makes concurrency correct: remote edits already merged are inside `lastSyncedText` and can never be reverted by a stale save ([FR-CLI-09](../00-product/requirements.md#22-cli-and-local-development-fr-cli)).

### 6.6 Reconnect

Backoff 0.5→1→2→4→8→15 s capped, with jitter, indefinitely. Offline edits merge via the standard handshake; nothing is lost or duplicated. `--once` exits instead. In **offline-pair** mode there is no upstream at all, so "reconnect" applies only to peers.

---

## 7. Terminal UX

**Line-oriented by default**, not a full-screen TUI: it composes with pipes and CI, works over SSH and in tmux, and does not fight the editor in a split pane. A redrawn single status line appears only on a TTY.

```
● session 7FQ2K9XW3MBT · src/server.ts · typescript
  role editor · cloud (p99 42ms) · free
  ✓ synced 14:32:07 · ↑1.2kB ↓340B · 2 peers
  code AW4-80M · join codypaste join AW4-80M --pin 4821
  ● Ayesha is editing line 42
```

| Event | Line |
|---|---|
| Remote edit applied | `↓ applied 3 changes from Ayesha` |
| Local save synced | `↑ synced src/server.ts` |
| Held (dirty) | `↑ 1 remote change pending (save to apply)` |
| Peer lifecycle | `+ Ravi joined (editor)` / `− Ravi left` |
| Permission change | `! you are now read-only` |
| Reconnect | `~ reconnecting (attempt 2) in 2s…` |
| Premium block | `◆ snapshots are a Pro feature · upgrade or continue` |
| Offline authority | `▲ OFFLINE · this machine is the only copy` |

Never print file content. `--verbose` prints frame **sizes**, never payloads. `NO_COLOR`, `TERM=dumb`, and non-TTY all disable styling. No interactive prompt when stdin is not a TTY — fail with an exit code and a flag suggestion.

---

## 8. Auth, config, identity

**Auth.** `codypaste auth login` runs a browser device flow: it opens `/v1/auth/cli`, which redirects to a loopback listener with a one-time code. No hand-pasted tokens. Anonymous use is the default and requires no login; `auth login` claims the pad ([FR-AUTH-03](../00-product/requirements.md#2-identity-and-accounts-fr-auth)).

**Token storage.** OS keychain where available (Windows Credential Manager, macOS Keychain, libsecret). Fallback: `~/.config/codypaste/credentials.json`, mode `0600`. Never in argv, never in `--json`, never in shell history.

**Config.** `%APPDATA%\codypaste\config.toml` / `~/.config/codypaste/config.toml`, `XDG_CONFIG_HOME` respected.

```toml
default_profile = "work"

[profiles.work]
api = "https://api.codypaste.link"
editor_hint = "code"

[sync]
debounce_ms = 150
apply_window_ms = 300
max_file_bytes = 2097152
conflict = "ask"

[serve]
listen = "private"        # private | specific CIDR | public (requires flag)
port = 7331
max_peers = 25
tls = false

[devices."ayesha-laptop"]
host = "192.168.1.42:7331"
pinned_key = "ed25519:…"

[entitlements]
cache_ttl_s = 300
grace_offline = true
```

Precedence: flag > `CODYPASTE_*` env > profile > default. `config list` prints every effective value **and its source**.

---

## 9. Exit codes

| Code | Meaning |
|---|---|
| 0 | Success |
| 1 | Generic runtime error |
| 2 | Usage error (bad flag/argument) |
| 3 | Authentication required or expired |
| 4 | Network/transport failure after retries |
| 5 | Refused: dirty file, permission denied, unresolved conflict |
| 6 | Not found (session, file, snapshot, device) |
| 7 | Constraint unsatisfied (size, encoding, unsupported) |
| 8 | Version incompatible (protocol/contract) |
| **9** | **Premium required** — see the printed upgrade URL |
| 10 | Pairing failed (bad PIN, expired token, key mismatch) |
| 11 | Lease invalid or expired ([lan-mode](../01-architecture/lan-mode.md)) |

Scripts branch on codes, never on text. `--json` always includes `code` and `message`.

---

## 10. Premium gating

Gating is a **product and server concern**, specified once in [entitlements](../00-product/entitlements.md) and consumed identically by the web app and the CLI.

### 10.1 The non-negotiable rule

> **The CLI never enforces entitlements for security; the server does.** The CLI reads entitlements only to fail early with a good message. Any paid action is re-checked server-side, and a forged client gains nothing.

Consequences:

- `--json` marks gated actions with `"premium": true` so scripts can pre-check.
- Offline, the CLI uses a **cached** entitlement snapshot for at most 24 h and clearly labels it (`entitlements: cached 3h ago`).
- If the cache is stale and the network is down, gated actions **fail closed** (`exit 9`) rather than granting access.
- Nothing about gating is hidden: `status` prints the plan and the relevant limits.

### 10.2 What is gated, and what never is

| Gated (Pro/Team) | **Never gated** |
|---|---|
| `watch` (multi-file binding) | `connect`, `join`, `create` — core collaboration |
| Named `snapshot` creation beyond free count | Reading your own history within retention |
| `restore`, `diff` | **`export` of your own data** |
| `import` from Git | Local `run` |
| `--sandbox` container execution | All security features (`--tls`, keychain, verification) |
| More than 1 concurrent `serve` | Accessibility (plain output, no-color, exit codes) |
| Guest leases, multi-site | `doctor`, `version`, `update` |
| 8 h leases (free: 4 h) | Anonymous use |

The right-hand column is a commitment, not a marketing line: gating data export or accessibility would be indefensible ([entitlements § 6](../00-product/entitlements.md#6-what-is-never-gated)).

### 10.3 UX rules

1. **Fail with the reason and the path forward**, not a wall: `◆ snapshots are a Pro feature · see https://codypaste.link/pricing · this session's 5 free snapshots are full`.
2. **Exit 9**, never 1, so scripts can distinguish "paywall" from "broken".
3. **Never silently degrade.** If a gated flag is passed, say so; do not ignore it.
4. **No nagging.** At most one line per session, no repeat prompts, and `--quiet` suppresses it.
5. **Downgrade never destroys data.** Over-limit content becomes read-only, never deleted ([FR-BILL-03](../00-product/requirements.md#16-billing-and-plans-fr-bill)).
6. **The free tier stays genuinely useful**: full anonymous collaboration, one file, WASM execution, 7-day history, export. See [feature-matrix § 3](../00-product/feature-matrix.md#3-plan-entitlements).

### 10.4 CLI entitlement surface

```
codypaste status --json | jq .entitlements
{
  "plan": "free",
  "source": "server",
  "fetchedAt": "2026-11-20T14:30:00Z",
  "limits": {
    "bind_files": 1, "historyDays": 7, "snapshots": 5,
    "concurrent_serves": 1, "leaseHours": 4, "sandbox": "wasm"
  },
  "features": { "watch": false, "diff": false, "restore": false, "import": false }
}
```

---

## 11. Security

- **TLS only.** Plaintext solely for loopback with `--insecure-localhost`. Certificate errors are fatal; there is no skip-verify flag.
- **Share tokens and pairing tokens never appear in logs or `--json`.**
- **`serve` binds to private interfaces by default** and refuses public binds without an explicit override; it prints the bound address and reachable peers.
- **Offline mode is labeled at all times** and creates a new local session rather than exposing cloud content ([ADR-0009](../02-decisions/0009-device-pairing.md)).
- **Device pinning:** the peer stores the host's public key; a changed key forces a loud re-pair.
- **PIN rate limiting:** 5 attempts/minute, then lockout. PINs are short-lived and single-session.
- **`run` is not a sandbox.** It executes with your local permissions — stated plainly in `--help`. Use `--sandbox` when isolation matters.
- **Telemetry is opt-out** via `CODYPASTE_TELEMETRY=off`, anonymous, aggregate, and never contains file content or tokens.
- **Discovery metadata is explicit.** mDNS and the local index advertise the session name, short code, file name, language, mode, and PIN-required flag — never the PIN or content. `--no-discover` disables it.
- **The browser page embeds no secrets.** The PIN is verified server-side through the rate-limited `/join` endpoint and only then filled into the command text in the browser; a strict CSP and `html/template` escaping block injection.
- **`update` fails closed** on signature mismatch ([distribution § 6](./distribution.md#6-auto-update)).

---

## 12. Limits

| Limit | Value |
|---|---|
| File size | 2 MB default (configurable to 5 MB; [FR-WS-06](../00-product/requirements.md#3-workspaces-projects-and-files-fr-ws)) |
| Encoding | UTF-8 (BOM optional) and UTF-16 LE/BE (BOM optional when unambiguous) |
| Binary files | Refused with format-named guidance; use display mode |
| Bound files per process | 1 (Free) / 50 with `watch` (Pro) |
| Concurrent `serve` | 1 (Free) / 4 (Pro) / 8 (Team) |
| Peers per serve | 25 default, 50 max |
| Pending remote buffer | 4 MB |
| Lease TTL | 4 h (Free) / 8 h (Pro, Team) |
| Offline spill | 1 GB, opt-in |
| Reconnect | Infinite with backoff |

---

## 13. Non-goals (v1)

- A full terminal editor. Use your editor — that is the point.
- A full-screen TUI dashboard (`--tui` is a later, optional add-on).
- Git operations (`git` does git; `export`/`import` cover handoff).
- Running the API or database locally (`docker compose` does that).
- Browser P2P content sync or relay-to-relay mesh.
- Editing binary files.
- Windows service / systemd units (Phase 3).

---

## 14. Testing

| Test | Pass condition |
|---|---|
| Loop prevention: remote → write → watcher | Zero re-upload; event count stable |
| Editor matrix: vim, VS Code, JetBrains, nano, `echo >>` | Every save syncs exactly once |
| Atomic-save inode change | Directory watch catches rename |
| Dirty hold | File untouched, warning printed, applied after save |
| Conflict without TTY | Exit 5 with `--take-local`/`--take-remote` hint |
| CRLF + no-final-newline round trip | Byte-identical |
| UTF-16 LE/BE + BOM round trip | Byte-identical, including emoji and CRLF |
| BOM-less ASCII UTF-16 | Detected, encoded back in place |
| SIGINT mid-write | No partial file |
| Offline 10 min | Merge, no duplication |
| 3 CLI + 2 browser | Byte-identical convergence |
| 2 MB boundary | 2 MB ok; +1 byte exits 7 |
| `serve` public-bind refusal | Refuses without override |
| PIN brute force | Lockout after 5 attempts |
| Device key change | Forced re-pair, not silent trust |
| Offline pair → publish | Content identical after publish |
| Premium action on free | Exit 9, upgrade URL, no partial effect |
| Forged entitlement client | Server rejects; no access |
| Stale entitlement cache offline | Fails closed with exit 9 |
| `--json` schema | Snapshot-tested across versions |
| Certificate error | Fatal, exit 4, no bypass |

# CodyPaste CLI — Practical Guide

This is the day-to-day guide for the Go CLI in [`cli/`](./cli/README.md). It
covers the parts that run **without a server** — offline and LAN collaboration,
device pairing, fingerprint-pinned TLS + sealed `/sync`, spill recovery, history,
local execution — plus authentication and signed plan leases backed by [`api/`](./api/cmd/server/main.go).

> **Status:** CLI v1.0.x + in-repo hosted auth/lease/billing API (`api/`).
> Cloud pad/workspace sync routes are not implemented yet (cloud pad commands
> keep exiting 4). Binaries are published on
> [GitHub Releases](https://github.com/thesubh213/codypaste/releases). The CLI
> never uploads files in offline/LAN mode.

---

## 0. What works right now

| Feature | Status | Needs the cloud API? |
|---|---|---|
| `serve`, `connect --offline`, `join <lan-url>`, `--device` | Working | No |
| Short join codes (`join ABC-DEF`), `discover`, browser join page | Working | No |
| Translations (`codypaste lang list/set`), terminal + browser | Working | No |
| Automatic firewall rules (TCP relay + UDP 5353 discovery) | Working (best effort) | No |
| Local file ↔ session sync, conflict policies, dirty hold | Working | No |
| PIN pairing, one-time tokens, key pinning, `host devices` / `host revoke` | Working | No |
| Default-on TLS relay (Ed25519 fingerprint pinning) + sealed `/sync` | Working | No |
| Spill recovery after a crash or host restart | Working | No |
| `status` (`storageProtected`), `members`, `chat`, `role`, `kick`, `leave` | Working | No |
| `snapshot`, `history`, `export` | Working (Free limits) | No |
| Local `run <file>` with streamed output | Working | No |
| `auth login/whoami/logout`, `lease status/refresh` | Working against [`api/`](./api/cmd/server/main.go) | Yes (`api/`) |
| `diff`, `restore`, `import`, `watch`, `run --sandbox` | Implemented, **Pro-gated** (verified via signed plan lease) | Online or within lease grace |
| `create`, `connect` (cloud), `join <link>`, `publish`, `ls`, `open`, `invite --email` | Exits **4** (pad sync routes not implemented yet) | Yes (future pad routes) |
| `doctor`, `config`, `version`, `completion` | Working | No |
| `update` | Implemented, needs a signed release feed | No (network only) |

Auth and lease commands talk directly to [`api/`](./api/cmd/server/main.go); cloud
pad commands (`create`, cloud `connect`/`join`, `publish`, `ls`, `open`,
`invite --email`) exit **4** because cloud pad routes are not yet in `api/`.

---

## 1. Build and install the binary

### Requirements

- Go **1.24+** (this tree also builds with Go 1.26).
- No database, Node, or container runtime is needed for the CLI.

### Windows (PowerShell)

```powershell
cd cli
go build -trimpath -ldflags "-s -w" -o codypaste.exe .
.\codypaste.exe version
```

Put the folder on your `PATH`, or copy the binary somewhere already on it:

```powershell
$bin = Join-Path $env:LOCALAPPDATA "CodyPaste\bin"
New-Item -ItemType Directory -Force $bin | Out-Null
Copy-Item .\codypaste.exe $bin -Force
$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
[Environment]::SetEnvironmentVariable("Path", "$userPath;$bin", "User")
# open a new terminal, then:
codypaste version
```

### Linux / macOS

```bash
cd cli
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o codypaste .
sudo install -m 0755 codypaste /usr/local/bin/codypaste
codypaste version
```

### One-line install (`codypaste.link` soon)

> **Note:** `https://codypaste.link` (soon) is not live yet. Use the source
> build above or direct downloads from GitHub Releases until the website launches.

```bash
# Linux (codypaste.link coming soon)
curl -fsSL https://codypaste.link/install.sh | sh
```

```powershell
# Windows (codypaste.link coming soon)
irm https://codypaste.link/install.ps1 | iex
```

The installers resolve the latest GitHub release, verify its SHA-256, install
into `~/.local/bin` or `%LOCALAPPDATA%\CodyPaste\bin`, and print `codypaste
version`. Set `CODYPASTE_VERSION` to pin a tag, or `CODYPASTE_RELEASE_BASE` for a
mirror. Releases are currently unsigned; checksums are published with every
release and `codypaste update` fails closed until a signing key is configured.

### Diagnostics

```bash
codypaste doctor                 # config + filesystem + environment
codypaste doctor --net           # API/DNS/TLS/WS reachability (cloud)
codypaste doctor --firewall      # relay TCP + discovery UDP rules
codypaste doctor --fs ./file.py  # permissions/limits for one bound file
```

---

## 2. First run and where state lives

```bash
codypaste config list      # every effective value + where it came from
codypaste status           # running sessions, peers, sync state
codypaste version --json
```

Default state location:

| OS | Path |
|---|---|
| Windows | `%APPDATA%\codypaste\` |
| Linux | `$XDG_CONFIG_HOME/codypaste/` or `~/.config/codypaste/` |
| macOS | `~/.config/codypaste/` |

The folder contains `config.toml`, the non-secret `identity.key` v2 marker
(`{version, storage, fingerprint}` — the Ed25519 identity seed itself lives in
secure storage), session metadata, snapshots, `plan.lease` (mode `0600` signed
public entitlement statement), `secrets-fallback.json` (mode `0600` **plaintext
base64** fallback when keychain/DPAPI is unavailable), and any `relay-ca.pem`
written for TLS compatibility. Override the config directory with `--config <path>`
or `CODYPASTE_CONFIG=<path>`.

Secrets (login tokens and paired device credentials) follow a 3-tier backend:

| Tier | Backend | At-rest protection | `storageProtected` |
|---|---|---|---|
| 1 | macOS Keychain / Linux Secret Service | OS keychain encrypted | `true` |
| 2 | Windows DPAPI (`CryptProtectData`) | User-account encrypted | `true` |
| 3 | `secrets-fallback.json` (mode `0600` or `CODYPASTE_NO_KEYCHAIN=1`) | **Plaintext base64** (file permissions only) | `false` |

`codypaste auth login` warns when using Tier 3, and `codypaste status --json`
reports `"storageProtected": true|false`.

---

## 3. The LAN walkthrough (two machines, no internet)

This is the main mode of the CLI: one machine owns the file, everyone else
connects directly over the local network.

```
   HOST  (192.168.1.42)                     PEER  (192.168.1.57)
   ┌─────────────────────────┐             ┌─────────────────────────┐
   │ codypaste serve lesson.py│  Wi-Fi/LAN  │ codypaste device add ...│
   │ URL + 4-digit PIN        │◀───────────▶│ codypaste connect ...   │
   │ owns the CRDT + file     │             │ owns a local copy       │
   └─────────────────────────┘             └─────────────────────────┘
```

### 3.1 Host: start a session

Pick the file you want to collaborate on and run:

```powershell
codypaste serve .\lesson.py --offline
```

You will see a banner like:

```
  ● CodyPaste  session KVH359RB95WD
  file       C:\work\lesson.py · python
  editor     your editor
  mode       offline
  role       editor
  link       https://192.168.1.42:7331
  code       AW4-80M
  pin        4821
  join       codypaste join AW4-80M --pin 4821 --file lesson.py
  authority  ▲ OFFLINE · this machine is the only copy
```

- `--offline` means **no cloud contact at all**. The host is the authority.
- TLS is **enabled by default** (`https://…` / `wss://…`) using a self-signed
  certificate carrying the host's Ed25519 identity key. Pass `--tls=false` only
  to explicitly opt out on a trusted loopback/LAN setup.
- Sync frames over `/sync` are **app-layer sealed** by default (ephemeral X25519 +
  directional AES-256-GCM). `--allow-plaintext` is a serve-only debug flag and
  never disables TLS or auth.
- `--lan` also works and advertises on the LAN; without lease verification keys
  it explicitly labels itself `OFFLINE · host authority` rather than pretending
  to be cloud-backed.
- `--pin 4821` fixes the PIN; otherwise a 4-digit PIN is generated.
- `--port 7444` changes the port (default `7331`). If the port is busy **or
  reserved by Windows (Hyper-V/WSL)**, the host automatically moves to the next
  free port, warns, and prints the correct URL.
- `--no-discover` keeps the session off mDNS and out of `discover`.
- `--name "Physics 101"` sets the room/participant name shown in the banner,
  `discover`, the browser page, and peer lists (default: hostname).
- `--firewall auto|on|off` controls automatic firewall rules (`auto` adds the
  rule when it has the privilege and prints the exact command otherwise; `on`
  refuses to start when the rule cannot be ensured; `off` skips).
- `--max-peers 10` limits the room (1–50, default 25; plan-capped).
- `--ttl 2h` auto-stops the session (default 8h, max 8h).
- `--role viewer` makes joiner read-only by default; `editor` is the default.
- `--create-if-missing` creates an empty file if it does not exist.
- `--qr` prints a join QR in the terminal; `--print-token` prints a one-time
  peer code for one specific person (see §4).
- `--spill <dir>` enables crash-safe history (see §6).

Keep the terminal open. `Ctrl+C` ends the session gracefully. On a free plan
only **one** serve may run at a time (a second one exits 9).

### 3.2 Peer: pair once, then connect

On the second machine:

```powershell
codypaste device add ayesha --host 192.168.1.42:7331 --code 4821
codypaste connect --device ayesha --file .\lesson.py --take-remote
```

What happened:

1. `device add` reaches `/relay-info` and `/join` on the host, verifies the
   relay contract, pins the host's public key, and stores the device token.
2. `connect --device` joins the host's current document and binds your local
   copy.
3. `--take-remote` tells the first sync which side wins if the files differ
   (the host copy is written over yours). Use `--take-local` to push yours, or
   `--conflict hold` to wait.

If the host restarts a **new** session, a stored device token may no longer be
valid. Either re-pair (`device remove ayesha`, then `device add ...`) or join
ad-hoc with the URL + PIN.

### 3.3 Peer: ad-hoc join (no saved device)

```powershell
codypaste join http://192.168.1.42:7331 --pin 4821 --file .\lesson.py --take-remote
```

- Without `--file`, this is **display-only**: you see edits in the status/chat,
  but no local file is written.
- `--once` joins, syncs once, and exits.
- `--no-write` is an explicit display-only binding.
- `--read-only` binds a local file but never sends remote changes to disk.
- `--conflict local|remote|hold|ask` controls first-sync behavior.
- `--token <token>` supplies a share token that was stripped from a copied
  link; for local relays the PIN is usually enough.

### 3.4 How editing actually syncs

- Edit and **save** the file in any editor (vim, VS Code, JetBrains, …).
  The CLI watches the parent directory, so atomic saves are detected.
- Remote edits are written with an atomic temp-file + rename; a crash leaves
  the old or the new file, never a half-written one.
- If your editor has **unsaved** changes, remote updates are held in memory
  (bounded at 4 MB) until the next save; the status shows the dirty state.
- The CRDT merge is line/character based, not whole-file replacement.
- Line endings: `sync` treats the document as LF; a CRLF file is written back
  as CRLF. BOM, final-newline presence, and POSIX mode are preserved.
- **UTF-8 and UTF-16 LE/BE text** are supported. UTF-16 with a BOM is detected
  automatically; BOM-less ASCII UTF-16 is detected too. Pass `--encoding
  utf-16le` or `utf-16be` when a file is ambiguous. Binary files and files over
  the size limit are refused with exit 7; default max size is **2 MiB**.
- Symlinks are resolved by default (`--follow-symlinks=true`).

### 3.5 Watch the room

```powershell
codypaste status                 # aligned panel, one-shot
codypaste status --watch         # redraw on a TTY
codypaste status --all           # include stored, not-running sessions
codypaste members                # participants in the live session
codypaste chat "chapter 3 starts here"
codypaste invite                 # local invite text (URL/PIN)
```

Host/owner controls:

```powershell
codypaste role ayesha viewer     # viewer | commenter | editor
codypaste kick ayesha            # disconnect a participant
```

When you are done:

```powershell
codypaste leave                  # leave the session; the host keeps serving
Ctrl+C                           # on the host: stop the whole session
```

`status --watch` needs a real TTY. In pipes, CI, `--json`, `--quiet`, or
`NO_COLOR`, use `status --json` or a one-shot `status` instead.

`members --json` reports each peer's `joinedAt` and `lastSeen` timestamps
alongside role, typing state, and editing line, so scripts can tell a stale
presence entry from a live one.

### 3.6 Host IP checklist

- Both machines must be on the **same subnet/VLAN**. Guest Wi-Fi, hotel Wi-Fi,
  and some routers enable **AP/client isolation**; peer-to-peer traffic will
  fail even though both have internet.
- The default bind (`serve.listen=private`) picks the first private IPv4
  address (192.168.x.x, 10.x.x.x, 172.16–31.x.x) and prints it. If you have
  multiple adapters (Wi-Fi + Ethernet + Docker/VPN), pin the right one:

  ```powershell
  codypaste serve .\lesson.py --offline --listen 192.168.1.42
  ```

- If it prints `127.0.0.1`, no private interface was detected. Use
  `--listen <your-LAN-IP>`.
- Reserving the host's IP in your router (DHCP reservation) avoids stale
  device entries after a reboot.
- Windows firewall: allow the binary or TCP port **7331** on the **Private**
  profile (see §12).
- For remote friends over a VPN (Tailscale/WireGuard), bind the VPN interface
  explicitly. VPN ranges such as Tailscale's `100.64.0.0/10` are not considered
  private by the CLI; it will require `--i-know-this-is-public`. Only do that
  when the VPN is encrypted and trusted, and add `--tls`.

---

### 3.7 Join by code, and discover nearby rooms

Typing an IP is the worst part of LAN collaboration. Every host prints a
6-character **session code** (`AW4-80M`) built from an unambiguous alphabet
(no I, L, O, or U). It is not a secret: the PIN still authorizes the join.

```powershell
# On any machine on the same network
codypaste discover
codypaste join AW4-80M --pin 4821 --file .\lesson.py --take-remote
```

`discover` merges two sources:

1. **mDNS/DNS-SD** (`_codypaste._tcp.local`): real-time advertisements from every
   CodyPaste host on the LAN. Safer for shared networks than scanning.
2. **The local index**: hosts write a small record under
   `<config>/discovered/<CODE>.json`, so discovery still works when multicast
   is blocked (guest Wi-Fi, some Windows firewall profiles, containers).

Useful flags:

- `--timeout 5s` listens longer on slow networks.
- `--no-mdns` uses only the local index.
- `--watch` keeps scanning on the `--timeout` cadence and prints each newly
  appeared session as it shows up, until you stop it with Ctrl+C. In `--json`
  mode each batch carries `watch: true`, the newly found `services`, and the
  total live `count`.
- `--json` returns `{services:[…], count}` for scripts.
- `join` accepts the code with or without the dash (`AW480M` or `AW4-80M`).

A join by code verifies `/relay-info` and falls back from a stale index entry to
a fresh mDNS lookup before giving up. The session's code appears in every banner,
`status`, the browser page, and the JSON events.

### 3.8 The browser join page

Open the printed `link` (or pass `--open` to `serve`) on any device:

- Large session code with one-tap copy.
- Live peer count, expiry countdown, file/language/mode, and PIN status
  refreshed from `/relay-info` every few seconds.
- A PIN field that verifies against the relay (rate-limited exactly like the
  CLI) and then reveals the ready-to-paste `codypaste join …` command with the
  PIN already filled in.
- A QR code pointing at the page, so a phone can scan the host's screen.
- A language selector covering all shipped translations.
- The exact firewall command for the host's port if a peer cannot connect.

The page is informational by design: it does not edit files, never embeds the
PIN in HTML, and never puts `?pin=` into polling, download, or preview URLs. When
you enter the PIN, the browser submits it to `/join` to set an `HttpOnly; SameSite=Strict`
session cookie (`codypaste_room`) and sends `X-Codypaste-Pin` on fetch calls;
downloads stream through `fetch()` + blob URLs. Under default TLS, browsers warn
on the self-signed certificate unless you proceed once or switch to CLI pairing.

---

## 4. Pairing without sharing the PIN

### One-time token (recommended for a specific person)

On the host, start with:

```powershell
codypaste serve .\lesson.py --offline --print-token
```

It prints a one-time peer code such as:

```
token     http://192.168.1.42:7331#7FQ2K9XW
```

The peer runs:

```powershell
codypaste device pair --token "http://192.168.1.42:7331#7FQ2K9XW" --name ayesha
codypaste connect --device ayesha --file .\lesson.py --take-remote
```

- The token is **single-use** and expires in **10 minutes**.
- It embeds the host address, so the peer does not need the IP separately.
- Keys are pinned; if the host identity changes, pairing fails with exit 10
  instead of silently trusting a new key.

### Device management and live revocation

```powershell
# On the peer: manage saved host entries
codypaste device list
codypaste device ping ayesha      # RTT, version, capabilities
codypaste device rename ayesha ayesha-laptop
codypaste device remove ayesha-laptop

# On the host: inspect paired devices and revoke mid-session
codypaste host devices
codypaste host revoke ayesha
```

- `host devices` lists paired devices for the active session, including `revoked`
  entries retained until expiry.
- `host revoke <name>` marks the token invalid and drops the live WebSocket
  connection immediately. Revocation state lives in host process memory and
  clears on host restart; ad-hoc PIN/lease peers without a paired device token
  use `codypaste kick` instead.
- Secrets live in OS keychain or Windows DPAPI when available (`storageProtected: true`).
  When unavailable or when `CODYPASTE_NO_KEYCHAIN=1` is set, credentials spill
  to plaintext base64 `secrets-fallback.json` (`0600`) and `status --json`
  reports `"storageProtected": false`.

---

## 5. TLS and sealed sync on the LAN

TLS is **enabled by default** (`serve.tls = true`) for every LAN relay:

```powershell
codypaste serve .\lesson.py --offline
```

The host prints `https://…` alongside its Ed25519 identity fingerprint
(`ed25519:<hex>`) and writes `relay-ca.pem` next to config for secondary tooling:

1. **Identity-pinned TLS:** Clients verify that the relay's TLS certificate
   carries an Ed25519 public key matching the pinned fingerprint. Paired devices
   (`device add` / `device pair`) verify the stored fingerprint strictly and fail
   closed on mismatch. First-contact `join` checks the TLS certificate key
   against the fingerprint announced by `/relay-info`. There is deliberately no
   skip-verify flag (`--insecure` does not exist for relays). `CODYPASTE_RELAY_CA`
   remains supported for secondary non-pinned paths, while pinned relay clients
   authenticate the host fingerprint directly.
2. **App-layer sealed `/sync` frames:** After WebSocket upgrade, host and peer run
   an ephemeral X25519 exchange signed with their Ed25519 identities, deriving
   **separate directional** client-to-host (`c2h`) and host-to-client (`h2c`)
   AES-256-GCM keys and nonces via HKDF-SHA256 (`codypaste-seal2`). Sequence
   numbers bind as AAD, replay/out-of-order frames are refused, and connections
   cap at `2^32 - 1` frames. (`--allow-plaintext` is a serve-only debug flag.)
3. **HTTP data-route boundary:** `/download`, `/preview`, `/members`, `/chat`
   POST, and `/chat/messages` require authorization and rely on pinned TLS for
   confidentiality and integrity rather than app-layer AEAD.
4. **Explicit TLS opt-out:** Only on a trusted private/loopback network where you
   intentionally want plain HTTP, pass `--tls=false` (or `config set serve.tls false`).
   Clients will not downgrade `https://` URLs silently.

---

## 6. Surviving a host crash (`--spill`)

Without spill, a restarted host seeds a fresh CRDT history from the file. With
spill, the replica survives a crash and peers resume against the same history:

```powershell
codypaste serve .\lesson.py --offline --spill .\.codypaste-spill
```

- The log is keyed by the **bound file path**, not the session id.
- It starts with a full-state snapshot, then incremental Yjs updates; on the
  next `serve` of the same file with the same spill directory, the history is
  rebuilt and torn tails are truncated.
- Limit: **1 GB**. Keep the directory private — it contains file contents and
  edit history in plaintext.
- Room chat rides along: with spill enabled, the last 200 chat messages are
  kept in `chat-<session>.jsonl` in the same directory and restored on the
  next start, so a restarted host does not erase the conversation. Without
  `--spill`, chat stays in memory only and clears on restart.
- Restart the host on the same address/port. Peers reconnect and merge
  incrementally instead of duplicating content.
- Because TLS is on by default, the restarted process generates a fresh self-signed
  certificate carrying your persisted `identity.key` Ed25519 fingerprint, so
  paired devices keep trusting the same host key across restarts.

---

## 7. History, snapshots, and export

```powershell
codypaste snapshot before-refactor --description "chapter 3 clean"
codypaste history
codypaste history --session <id> --limit 20
codypaste diff --from <snapshot-id> --to current --session <id>
codypaste restore <snapshot-id> --yes
codypaste export .\backup.zip --format zip
codypaste export .\backup.json --format json
codypaste import .\backup.zip
```

What the current plan allows:

| Action | Free | Pro |
|---|---|---|
| Named snapshots | 5 per session, 7-day history | higher |
| `history` | yes | yes |
| `snapshot` | yes | yes |
| `diff` | **exit 9** | yes |
| `restore` | **exit 9** | yes |
| `import` | **exit 9** | yes |
| `export` | **always free, never gated** | yes |

In a purely offline setup the plan resolves to **Free**, so `diff`, `restore`,
`import`, and `watch` exit 9 by design. `export` is the escape hatch: it writes
the session text, snapshots, and metadata to JSON or zip without a plan check.
Do not edit entitlement files by hand; gated features are meant to be enabled by
the API/plan, and forged caches are not a supported configuration.

---

## 8. Running code locally

```powershell
codypaste run .\lesson.py
codypaste run .\app.js -- --port 3000
codypaste run .\main.go --timeout 30s
codypaste run .\lesson.py --env MODE=test --env DEBUG=1
codypaste run .\lesson.py --env-file .\.env.local
codypaste run .\lesson.py --stdin
codypaste run .\lesson.py --no-share
codypaste run --session <id> .\script.py
```

- Interpreter selection is by extension (`python`, `node`, `go`, `bash`, `sh`,
  `ruby`, `php`, `java`, …), or override with `--language`.
- Local runs are **free** and run on your machine.
- If a session is active, stdout/stderr stream into it so peers see the output;
  `--no-share` keeps it local.
- Program arguments go after `--`.
- `--sandbox` sends the run to the server (`/v1/runs`); free plans get WASM,
  Pro gets containers, and a 402 becomes exit 9. It needs the API.
- A timeout kills the process; environment variables are local-only.
- `--env-file` (repeatable) reads `KEY=VAL` lines from a dotenv-style file:
  blank lines and `#` comments are skipped, an `export ` prefix is allowed,
  and matching surrounding quotes are stripped. A `#` inside a value stays
  part of the value. When the same key appears in a file and in `--env`, the
  `--env` flag wins. `--env-file` with `--sandbox` is refused because
  sandboxed runs execute on the platform, not your machine.

---

## 9. Multi-file binding (`watch`, Pro)

```powershell
codypaste watch "**/*.go" --root . --ignore "vendor/**" --max-files 50
```

- One process, one relay, one control endpoint; each matched file is an
  independent document with its own watcher and dirty-hold state.
- Recursive `**` globs are supported; the default cap is 50 files.
- `watch` is **Pro-gated**: a pure offline Free setup exits 9 before starting.
  With a Pro entitlement loaded, the host prints one session URL and peers can
  bind a specific document with:
  `codypaste connect --join <url> --pin <pin> --session <doc-id> --file <path>`.
- If you only need one file, `serve`/`connect` is the free path.

---

## 10. Auth, leases, and cloud mode (`api/`)

The in-repo [`api/`](./api/cmd/server/main.go) implements CLI authentication,
`/v1/me`, Ed25519-signed plan leases + `/v1/keys` JWKS, and Stripe billing:

```powershell
codypaste auth login         # single-use loopback state+code exchange; auto-refreshes plan lease
codypaste auth whoami
codypaste lease status       # inspect stored signed plan.lease and offline grace
codypaste lease refresh      # fetch + verify a fresh lease from api/
codypaste auth logout        # revokes the API session server-side and clears local token
```

Cloud pad/workspace/snapshot sync routes (`/v1/pads`, etc.) are not yet part of
`api/`, so pad commands keep exiting **4** until implemented:

```powershell
codypaste create .\snippet.ts --language typescript --qr   # exit 4 until pad routes exist
codypaste connect .\server.ts
codypaste join https://codypaste.link/p/7FQ2K9XW3MBT --file .\server.ts  # codypaste.link (soon)
codypaste publish --session <offline-id>
codypaste ls
codypaste open 7FQ2K9XW3MBT
codypaste invite --email teammate@example.com --role editor
codypaste run .\main.go --sandbox
```

- Default API: `https://api.codypaste.link`; override with `--api` or
  `CODYPASTE_API`. For a local `api/` on loopback, allow HTTP with
  `--insecure-localhost`; otherwise TLS verification errors are fatal.
- **Session & lease expiry:** API Bearer sessions expire after 30 days on the
  server. Plan leases (`plan.lease`) last up to 8 hours (Pro) / 4 hours (Free)
  plus 7-day offline check-in grace, guarded by a monotonic clock-rollback
  watermark (`ClockGuard`). When a valid lease nears expiry (< 1 hour) or passes
  check-in while signed in, `Manager.Current` best-effort refreshes it
  automatically.
- **Expired-data cleanup:** the API deletes expired login states, exchange
  codes, and sessions once at startup and then every hour (backed by expiry
  indexes from migration `0002`). Live rows are never touched, so the sweep
  cannot log anyone out early. Operators see `cleanup: removed N expired
  rows` in the server log when a pass removes anything.
- **Trusted lease verification keys:** Official releases embed `PLAN_VERIFY_KEY`
  at build time. For local/self-hosted builds, set `CODYPASTE_PLAN_VERIFY_KEYS`
  (`{"<kid>":"<base64-ed25519-pub>"}`) so `lease refresh` verifies server leases;
  `/v1/keys` is announcement-only and never auto-trusted.

---

## 11. Configuration and environment

```powershell
codypaste config list
codypaste config get serve.port
codypaste config set serve.port 7444
codypaste config unset serve.port
codypaste config edit
codypaste --profile work config list
```

Precedence: **flag > `CODYPASTE_*` environment > selected profile > file >
default**. `config list` shows the source for every value.

Useful defaults:

| Key | Default | Meaning |
|---|---|---|
| `api` | `https://api.codypaste.link` | Cloud API base |
| `app_url` | `https://codypaste.link` | Web app base (links/open; soon) |
| `sync.debounce_ms` | `150` | File-settle window after a save |
| `sync.apply_window_ms` | `300` | Echo-suppression window |
| `sync.max_file_bytes` | `2097152` (2 MiB) | Text file size limit |
| `sync.conflict` | `ask` | `ask` / `local` / `remote` / `hold` |
| `serve.listen` | `private` | First private interface, or an IP/CIDR/localhost |
| `serve.port` | `7331` | Relay port |
| `serve.max_peers` | `25` | Room size (plan-capped) |
| `serve.tls` | `true` | Self-signed TLS carrying the relay's Ed25519 identity key (`--tls=false` opts out) |
| `serve.discover` | `true` | Advertise over mDNS + the local index |
| `serve.firewall` | `auto` | Firewall handling: `auto` / `on` / `off` |
| `language` | ambient locale | `en`, `es`, `fr`, `de`, `hi`, `ja`, `pt`, `zh` |
| `entitlements.cache_ttl_s` | `300` | Plan cache freshness |
| `entitlements.grace_offline` | `true` | Use the last cached plan offline |

Environment variables that matter in practice:

| Variable | Effect |
|---|---|
| `CODYPASTE_CONFIG` | Alternate config file |
| `CODYPASTE_API` | Alternate API base |
| `CODYPASTE_APP_URL` | Alternate web app base |
| `CODYPASTE_PROFILE` | Select a config profile |
| `CODYPASTE_NO_KEYCHAIN=1` | Force the plaintext base64 `secrets-fallback.json` (`0600`) tier (`storageProtected: false`) |
| `CODYPASTE_RELAY_CA` | Secondary PEM trust anchor for non-pinned WebSocket HTTP paths |
| `CODYPASTE_PLAN_VERIFY_KEYS` | JSON `kid → base64` Ed25519 public keys for verifying signed plan leases (`plan.lease`) |
| `CODYPASTE_LEASE_VERIFY_KEYS` | JSON `kid → base64` Ed25519 keys for online LAN relay leases |
| `CODYPASTE_SERVE_LISTEN` | Default listen address |
| `CODYPASTE_SERVE_PORT` | Default port |
| `CODYPASTE_SERVE_DISCOVER=0` | Disable mDNS advertising |
| `CODYPASTE_FIREWALL` | Default firewall mode: `auto`/`on`/`off` |
| `CODYPASTE_LANG` | UI language (`en`, `hi`, …) |
| `CODYPASTE_SYNC_MAX_FILE_BYTES` | Override the text size limit |
| `CODYPASTE_SYNC_CONFLICT` | Default conflict policy |
| `CODYPASTE_NO_UPDATE=1` | Disable update checks |
| `CODYPASTE_TELEMETRY=off` | Disable telemetry (it is inert without a URL anyway) |
| `CODYPASTE_UPDATE_BASE` | Alternate signed release feed (mirror/self-host) |

Telemetry sends nothing unless `CODYPASTE_TELEMETRY_URL` is configured by an
operator. Offline/LAN usage is local.

### Languages

The terminal and the browser join page share one catalog: English, Spanish,
French, German, Hindi, Japanese, Portuguese, and Chinese.

```powershell
codypaste lang                 # active language + the list
codypaste lang list
codypaste lang set hi          # persist in config.toml
codypaste --lang ja discover   # one-off override
$env:CODYPASTE_LANG = "es"     # per-shell override
```

Precedence is `--lang` → `CODYPASTE_LANG` → `language` in config → the ambient
locale (`LANGUAGE`, `LC_ALL`, `LC_MESSAGES`, `LANG`) → English. Unknown values
are a usage error, never a silent English fallback. `--json` output keeps stable
event names and field names in English; only human text is translated. The join
page also negotiates `Accept-Language` and offers a selector. Banners, discovery,
language, firewall labels, and the join page are translated; low-level protocol
diagnostics and detailed error strings remain in English.

---

## 12. Troubleshooting

### “Connection refused” / peer cannot reach the host

1. Confirm both machines are on the same subnet and the router does not have
   client/AP isolation enabled (guest Wi-Fi often does).
2. From the peer, test the exact URL:
   ```powershell
   Test-NetConnection 192.168.1.42 -Port 7331
   curl http://192.168.1.42:7331/relay-info
   ```
   `/relay-info` is public and returns JSON when the relay is reachable.
3. Allow the port/binary through the host firewall:

   **Automatic:** `codypaste serve …` tries to add a Private-profile inbound
   rule for the relay TCP port and UDP 5353 (discovery) when it is running with
   administrator/root privileges. Without privileges it prints the exact rule to
   run. Check the state with `codypaste doctor --firewall`.

   **Windows (admin PowerShell, Private profile only):**
   ```powershell
   New-NetFirewallRule -DisplayName "CodyPaste LAN 7331" `
     -Direction Inbound -Protocol TCP -LocalPort 7331 `
     -Action Allow -Profile Private
   New-NetFirewallRule -DisplayName "CodyPaste discovery" `
     -Direction Inbound -Protocol UDP -LocalPort 5353 `
     -Action Allow -Profile Private
   ```
   Or allow only the binary:
   ```powershell
   New-NetFirewallRule -DisplayName "CodyPaste CLI" `
     -Direction Inbound -Program "C:\path\to\codypaste.exe" `
     -Action Allow -Profile Private
   ```
   **Linux:** `sudo ufw allow 7331/tcp && sudo ufw allow 5353/udp` (or firewalld:
   `sudo firewall-cmd --add-port=7331/tcp --add-port=5353/udp --permanent && sudo firewall-cmd --reload`).
   **macOS:** allow incoming connections for the binary in System Settings →
   Network → Firewall.
4. If the banner prints the wrong adapter, pass `--listen <LAN-IP>`.
5. If the port is busy **or reserved by Hyper-V/WSL**, the host already moves to
   the next free port and prints a warning. To pin one, pass `--port 7444` on
   both sides (the URL and code change too).
6. Peer discovery (`codypaste discover`) needs UDP 5353 and multicast. On
   networks that block it, the host's local index still lets a different process
   on the **same machine** resolve the code; across machines, use the URL. Allow
   UDP 5353, or set `--no-discover` and share the URL.

### “bind: An attempt was made to access a socket in a way forbidden by its access permissions”

Windows reserves port ranges for Hyper-V/WSL (`netsh interface ipv4 show
excludedportrange protocol=tcp`). The default `7331` can fall inside one. The CLI
detects the failed bind and automatically uses the next free port; look for the
`port … unavailable; serving on …` warning. Pass `--port` outside the reserved
ranges to pin a specific port.

### Exit 10 — pairing failed

Wrong PIN, an expired/used one-time token, or the host key changed. Re-pair:
`device remove <name>` then `device add ...`. Do not try to bypass key pinning.
PIN attempts are limited to 5/minute per address, then a 10-minute lockout;
wait it out or restart the host process (the lockout is in-memory).

### Exit 5 — refused (dirty file, conflict, permission)

- Save the file in your editor first.
- If both sides have different content on first join, choose explicitly:
  `--take-remote`, `--take-local`, or `--conflict hold`.
- A prompt needs a TTY; in a pipe/CI, pass a policy or expect exit 5.
- Check that the file and its directory are writable by your user.

### Exit 7 — constraint (encoding/size)

The file is not UTF-8 or UTF-16 text, or it is over `sync.max_file_bytes`
(2 MiB default). The error names the reason. For UTF-16, `--encoding auto` is
the default; force `utf-16le`/`utf-16be` for an ambiguous file, or convert it
to UTF-8. Binary assets are out of scope. Raise the limit only if your plan
allows it.

### Exit 9 — premium required

`diff`, `restore`, `import`, `watch`, and `run --sandbox` are Pro features, and
a second concurrent serve exceeds the Free limit. `export` is never gated.
In an offline-only setup the plan is Free, so these are expected to exit 9.

### Exit 4 — network/API

`auth` and `lease` work against [`api/`](./api/cmd/server/main.go); cloud pad
commands (`create`, cloud `connect`/`join`, `publish`, `ls`, `open`, `invite`)
still exit **4** because cloud pad routes are not yet in `api/`. Use `serve`/`join`
on the LAN, or point `--api` at a running server. `doctor --net` checks the API
path; it does not test your LAN relay.

### TLS fingerprint mismatch or certificate errors

Paired devices pin the relay's Ed25519 identity fingerprint (`ed25519:<hex>`).
If the host replaced its `identity.key`, remove and re-pair the device
(`codypaste device remove <name>` then re-pair); there is no skip-verify flag.
When using non-pinned paths with `CODYPASTE_RELAY_CA=<path>`, ensure the PEM
matches the current host process.

### `serve --lan` says OFFLINE

Expected without `CODYPASTE_LEASE_VERIFY_KEYS`: the CLI will not pretend to be
cloud-backed. Use `--offline` explicitly if you want the simplest local mode.

### Stale sessions in `status`

`status` probes live control endpoints and prunes registrations it cannot reach.
For anything left over, `status --all` shows stored sessions; `doctor` checks
the config/store; a restart of the CLI is safe. `leave` stops a live session you
own.

### Watcher does not see edits

- Save the file; the CLI watches the parent directory and should catch atomic
  saves.
- A 1-second polling fallback covers missed events.
- OneDrive/Dropbox/antivirus can hold locks or rewrite files; pause them if
  saves are being delayed.
- If you replaced the file with a different inode and the event was missed,
  saving again triggers the poll.

### SmartScreen / Gatekeeper warnings

The binaries are not code-signed. Build locally, or verify the signed release
feed when it exists. Do not disable OS security to run the CLI.

---

## 13. Security notes for your setup

- The repository's code is public; usage stays local unless you point it at the
  cloud API.
- `--offline` makes **no cloud calls**. Telemetry is inert unless an operator
  sets `CODYPASTE_TELEMETRY_URL`.
- Discovery advertises the **session name, short code, file name, language, mode,
  and whether a PIN is required** over mDNS (and writes the same record under
  `<config>/discovered/`). It never advertises the PIN or file contents. Use
  `--no-discover` on shared networks where that metadata is sensitive.
- The browser join page is informational and embeds no PIN. Submitting the PIN sets
  an `HttpOnly; SameSite=Strict` cookie and sends `X-Codypaste-Pin` on fetches
  without leaking `?pin=` in URLs; unlock attempts hit the same per-IP rate
  limiter as the CLI (5 failures/min, 10-minute lockout; cleared on host restart).
- LAN relays bind a private interface by default. `0.0.0.0`, a public IP, or
  `public` requires `--i-know-this-is-public` and prints a warning. Do not
  expose a relay to the internet; use a VPN or TLS + a firewall if you must.
- Offline relays without a PIN fail closed on `/join`, `/sync`, `/download`,
  `/preview`, `/members`, and `/chat` POST (and normal `serve` startup generates
  a PIN automatically). Unauthorized and 429 responses use RFC 9457
  `application/problem+json`.
- A room PIN is a shared secret. Prefer one-time pairing tokens for specific
  people; they are single-use and expire in 10 minutes.
- Device keys are pinned. A changed key is a hard failure (exit 10), not a
  silent re-trust. `host revoke` drops paired peers in host memory (cleared on
  restart); ad-hoc PIN/lease peers use `kick`.
- TLS is on by default (`serve.tls = true`) and verifies the relay's Ed25519
  identity fingerprint (`ed25519:<hex>`). There is no skip-verify. `/sync` frames
  also enforce ephemeral X25519 + directional AES-256-GCM sealing; HTTP data
  routes rely on pinned TLS + auth.
- Spill logs contain full file contents and CRDT history in plaintext. Keep the
  spill directory on an encrypted disk and restrict permissions. With spill
  enabled, room chat persists in the same directory (`chat-<session>.jsonl`,
  last 200 messages) and is restored on restart; treat it with the same care.
- Each peer's sync traffic is rate-limited (burst 300 frames, then 150/second
  sustained). A peer that floods past the limit gets a control error and is
  disconnected, so one misbehaving client cannot burn relay CPU answering
  state-vector requests for everyone. Authorized `/relay-info` responses carry
  cumulative `stats` counters (frames in, step-1 replies served, rate-limit
  rejections, chat messages); anonymous responses hide them with the other
  content-derived metadata.
- Secrets live in OS keychain or Windows DPAPI when available; otherwise
  `secrets-fallback.json` (`0600`, plaintext base64) is used and flagged via
  `storageProtected: false`. They are never printed by `--json` or passed as
  process arguments. Plan leases (`plan.lease`, `0600`) contain signed public
  claims verified against `PLAN_VERIFY_KEY` / `CODYPASTE_PLAN_VERIFY_KEYS`.
- `--json` is designed for scripts: client room PINs are not echoed; host
  banners still advertise the PIN so people can join.

---

## 14. Exit-code reference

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

`--json` emits versioned NDJSON (`"schema":1`) on stdout, with logs on stderr
and `code`/`message` fields on errors.

---

## 15. Cheat sheet

```powershell
# Host a file for the room
codypaste serve .\lesson.py --offline

# Find nearby rooms and join one by its 6-character code
codypaste discover
codypaste discover --watch
codypaste join AW4-80M --pin 4821 --file .\lesson.py --take-remote

# Host with a fixed PIN, crash-safe history (TLS + sealed sync are on by default)
codypaste serve .\lesson.py --offline --pin 4821 --spill .\.spill

# Explicitly opt out of TLS on a trusted LAN
codypaste serve .\lesson.py --offline --pin 4821 --tls=false

# Firewall + language
codypaste doctor --firewall
codypaste lang list
codypaste lang set hi

# Peer: pair once, then join
codypaste device add ayesha --host 192.168.1.42:7331 --code 4821
codypaste connect --device ayesha --file .\lesson.py --take-remote

# Host: inspect paired devices and revoke mid-session
codypaste host devices
codypaste host revoke ayesha

# Peer: ad-hoc join (display-only without --file)
codypaste join https://192.168.1.42:7331 --pin 4821 --file .\lesson.py --take-remote

# Plan lease inspection / refresh (requires sign-in + verification key)
codypaste lease status
codypaste lease refresh

# One-time token pairing
codypaste serve .\lesson.py --offline --print-token
codypaste device pair --token "http://192.168.1.42:7331#SECRET" --name ayesha --json
codypaste connect --device ayesha --file .\lesson.py --take-remote

# Observe and collaborate
codypaste status
codypaste status --watch
codypaste members
codypaste chat "starting chapter 3"
codypaste role ayesha viewer
codypaste kick ayesha
codypaste leave

# History and backup (export is never gated)
codypaste snapshot before-refactor
codypaste history
codypaste export .\backup.zip --format zip
codypaste export .\backup.json --format json

# Run code locally and share the output
codypaste run .\lesson.py -- --name Ada
codypaste run .\lesson.py --env-file .\.env.local
codypaste run --session <id> --timeout 30s .\script.py

# Configuration
codypaste config list
codypaste config set serve.port 7444
codypaste doctor --fs .\lesson.py
codypaste version --json
```

For the full design and protocol details, see
[`cli/README.md`](./cli/README.md), [`docs/06-cli/spec.md`](./docs/06-cli/spec.md),
and [`docs/06-cli/distribution.md`](./docs/06-cli/distribution.md). For the LAN
architecture and trust model, see
[`docs/01-architecture/lan-mode.md`](./docs/01-architecture/lan-mode.md).

# LAN Mode: Low-Latency Collaboration on a Local Network

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Realtime, Platform
**Related:** [realtime](./realtime.md) · [stack § 12](./stack.md#12-lan-mode-the-same-stack-locally) · [ADR-0007](../02-decisions/0007-lan-mode-transport.md) · [security § 13](../03-operations/security.md#13-lan-mode-security)
**Requirements:** FR-LAN-01..12, NFR-PERF-09..10, NFR-SEC-10, SLO-11..12

## 1. What LAN mode is (and is not)

**Is:** a transport profile for the existing sync protocol. A small relay runs on a machine in the room, keeps a replica of the workspace, and lets everyone on the same network sync in **single-digit milliseconds** instead of ~150 ms. The cloud stays the system of record; the relay is a replica that also survives a WAN outage.

**Is not:**

- Not a second collaboration engine. Same Yjs documents, same wire protocol, same compaction and history ([realtime](./realtime.md)).
- Not peer-to-peer. Browsers never exchange document content directly (see §11).
- Not a security bypass. Every LAN participant holds a **server-signed lease** (role-scoped, expiring) minted by the cloud before they can join.
- Not an always-on service. It is started for a session, typically with one command, and stopped after.

## 2. Why it exists

| Persona | Situation | Why LAN mode matters |
|---|---|---|
| **Teacher / classroom** | 30 students on one school Wi-Fi | Whole-class edits at LAN latency; works when the school blocks outbound WSS or the uplink is saturated |
| **On-site interview** | Interviewer and candidate in one room, company VPN | No dependence on the office uplink during the interview; sub-20 ms cursors |
| **Pair programming in an office** | Two to six developers on a gigabit switch | Feels local; survives a flaky WAN mid-session |
| **Demo / workshop / hackathon** | Venue Wi-Fi, no reliable internet | Session keeps working; publishes to cloud when the link returns |
| **Multi-site team** | Two offices, same workspace | Each office gets LAN latency; the cloud bridges sites (L2, §3) |

The source report's personas assume a good connection. The honest reading of CodeShare's complaints (downtime, unknown limits) is that a reliable local path is itself a feature.

## 3. Transport profiles

```mermaid
flowchart TB
    subgraph "L0 loopback — one browser"
      T1[Tab A] <-->|BroadcastChannel| T2[Tab B]
    end
    subgraph "L1 LAN relay — one site"
      C1[Client A] <-->|ws, ~1-3 ms| R[LAN relay<br/>replica + app shell]
      C2[Client B] <-->|ws, ~1-3 ms| R
      R <-->|outbound WSS<br/>sync of record| CLOUD[Cloud gateway]
    end
    subgraph "L2 multi-site"
      R1[Office A relay] <--> CLOUD
      R2[Office B relay] <--> CLOUD
      C3[Client C] <--> R2
    end
```

| Profile | What runs | Latency | Survives WAN outage | Cost to us | Phase |
|---|---|---|---|---|---|
| **Cloud** (default) | Nothing local | p99 ≤ 150 ms | No | Existing | 1 |
| **L0 loopback** | Nothing (BroadcastChannel) | < 1 ms | Yes | $0 | 1 |
| **L1 LAN relay** | One container on any machine | p99 ≤ 20 ms | Yes, for lease duration | **$0** (customer-hosted) | 2 |
| **L2 multi-site** | One relay per site | p99 ≤ 20 ms per site; inter-site per WAN | Per site | $0 to us | 3 |
| **L3 browser P2P** | — | — | — | — | **Not offered** (§11) |

Latency targets are provisional and measured, not assumed: wired p99 ≤ 15 ms, Wi-Fi 5 p99 ≤ 25 ms, with power-save outliers excluded only if the relay reports them as a known cause.

## 4. Trust model and leases

The relay must never be able to widen access. It receives only what the cloud already authorized.

```mermaid
sequenceDiagram
    participant O as Owner (signed in)
    participant A as Cloud API
    participant R as LAN relay
    participant G as Guest
    O->>A: POST /v1/workspaces/:id/lan-leases {ttl, role, pin?}
    A->>A: authorize owner + plan, sign Ed25519 lease
    A-->>O: {lease, relayUrl, qr, expiresAt}
    O->>R: open relay (serves app shell)
    G->>R: GET /#lease=<token> (fragment, not logged)
    R->>R: verify signature + exp + role + pin, offline
    G->>R: WSS /sync (same protocol)
    R-->>G: snapshot + updates
    R->>A: outbound WSS /relay-sync (machine credential)
```

### 4.1 Lease claims (normative)

```json
{
  "v": 1,
  "jti": "01J9Z6V7DQ3FK9S0B2M4R8TXKD",
  "iss": "https://codypaste.link",
  "workspaceId": "01J9Z6V7DQ3FK9S0B2M4R8TXKA",
  "docs": ["01J9…B", "01J9…C"],
  "role": "editor",
  "actorBinding": "anon:01J9…",
  "pin": "sha256:…",
  "relaySite": "classroom-4",
  "iat": "2026-11-20T09:00:00Z",
  "exp": "2026-11-20T17:00:00Z",
  "contractVersion": 1
}
```

| Claim | Meaning | Enforcement |
|---|---|---|
| `workspaceId` / `docs` | Exact scope. A relay cannot serve anything else | Relay rejects unknown doc IDs |
| `role` | `editor` \| `commenter` \| `viewer`; guest leases are always ≤ `editor` | Relay applies role to every frame; read-only leases reject updates |
| `actorBinding` | Binds the lease to one identity (optional; off for classroom links) | Prevents lease sharing when enabled |
| `pin` | Optional 4–6 digit room PIN, hashed | Relay challenges before the sync handshake |
| `exp` | Hard expiry, **≤ 8 h** | Relay enforces offline; cloud enforces online |
| `contractVersion` | Protocol compatibility | Relay refuses mismatch and prints the required version |

Signing: Ed25519 with `kid`-rotated keys; the relay image pins the public keys and refreshes them whenever it reaches the cloud. A relay **does not** hold cloud credentials beyond a scoped, revocable machine credential for `/relay-sync` (read + write for the listed workspace only).

### 4.2 Revocation

- Online: cloud pushes a revocation to the relay over `/relay-sync` and the relay disconnects affected clients in ≤ 5 s ([FR-LAN-11](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)).
- Offline: the lease expiry bounds the window. This residual risk is explicit and bounded by `exp`, not hidden.
- Ending a session is one click and revokes all leases for that workspace.

## 5. Discovery and UX

| Mechanism | Use |
|---|---|
| **Short code** | `AW4-80M`; printed by every host, normalized on input, resolved via the local index or mDNS |
| **QR code** | Classroom and in-room onboarding; encodes the relay join page (`http://<ip>:7331/j/<code>`) |
| **Short LAN URL** | `http://codypaste.local:7331` when mDNS resolves; `http://192.168.x.y:7331` otherwise |
| **mDNS advertisement** | `_codypaste._tcp` so `codypaste discover` and OS-level tools find the relay; browsers cannot browse mDNS |
| **Local index** | `<config>/discovered/<CODE>.json`, used when multicast is blocked and for same-machine codes |
| **Browser join page** | Relay-served responsive page: code, live peers/expiry, QR, PIN-gated command builder, translations |

### 5.1 Discovery contract (v1.0)

- Advertisements carry `code`, `name`, `mode`, `file`, `lang`, `ver`, `url`,
  `tls`, and `pin` (0/1) in the TXT record. The PIN and file contents are never
  advertised.
- Announcements use DNS TTL 120, refresh every 90 s, and send a TTL-0 goodbye on
  stop. The implementation is dependency-free (`internal/discovery`) and handles
  compressed names for interop with Avahi/Bonjour.
- `codypaste discover` merges mDNS results with the local index and probes
  `/relay-info` so stale entries are hidden. `codypaste join <code>` resolves in
  the same order (index → mDNS) and verifies the relay before syncing.
- `--no-discover` keeps a session off mDNS and the index; the URL/QR still work.

UX rules:

1. A LAN session is **visibly labeled** with a badge and a `/relay-info` panel (site, expiry, role, TLS mode).
2. The lease travels in the **URL fragment**, never the query string, so it is not sent to the relay in request lines or referrers.
3. Starting a relay is a copy-paste command with a QR rendered in the terminal and a 6-character code in the banner; no account needed on the relay machine.
4. Joining never asks for an account. Claiming later still works, and the merged state is what gets claimed.
5. Ending a session shows what will happen to unsynced content (sync now / keep locally / discard).
6. The browser page never embeds the PIN; it is verified through the same rate-limited `/join` endpoint and only then filled into the copyable command.
7. The host offers the exact inbound firewall rule (TCP relay + UDP 5353) and applies it when privileged; reserved/busy ports fall back automatically and are announced.

## 6. Transport and app delivery

**The relay serves the app shell itself.** This is not cosmetic:

- Same-origin means no CORS and no **Private Network Access** preflight. Chrome's PNA rules make a public `https://codypaste.link` page connecting to a private `ws://192.168.x.y` fragile or blocked. Serving the app from the relay sidesteps the whole class of problems.
- The bundle is the same build artifact as the CDN deployment (one build, two origins), so behavior cannot drift.
- Offline-first still applies: IndexedDB is per-origin, so LAN-origin drafts are separate from cloud-origin drafts. On claim/publish the relay syncs; local drafts are not silently merged across origins — the UI states this when switching origins.

Version compatibility: the lease carries `contractVersion`; the relay compares it to its bundled app and refuses with an actionable message. The relay also reports its version to the cloud on connect; the dashboard shows site version skew against the current release and its age, and stale sites are named in the weekly ops review.

Transport: `ws://` on the LAN by default, with an explicit "trusted network" note and badge. Schools and enterprises can run `--tls` with a generated CA (one-time install), after which the badge shows `TLS` and the fingerprint is pinned in the lease. Honest trade-off documented in [security § 13](../03-operations/security.md#13-lan-mode-security).

## 7. Sync-of-record, outage, and merge

- The **cloud is authoritative** for permissions, plan limits, and the canonical history. The relay is a replica with the same convergence guarantees.
- **Online:** clients ↔ relay at LAN latency; relay ↔ cloud over one outbound WSS. The relay batches upstream updates (default 250 ms), so the WAN is not on the hot path.
- **WAN outage:** clients keep editing; the relay retains the document in memory (optional local spill, capped 1 GB) and continues to serve. On reconnect, Yjs merges relay and cloud state with no duplicates.
- **Relay restart:** clients keep local state and reconnect; the relay reloads its replica from the cloud or its spill file. Zero acknowledged edits lost within the relay's durability window (memory + spill), stated as such.
- **Compaction and snapshots** are owned by the cloud. The relay may hold a latest snapshot; it never makes history decisions.
- **Two sites (L2):** each relay syncs with the cloud; the cloud merges. There is no relay-to-relay link in v1, which keeps the topology a star and avoids split-brain decisions.

## 8. Permissions

- Role comes from the lease, not from the relay's opinion. Relay-side enforcement is mandatory, not advisory.
- Guests from another team get a **guest lease** scoped to listed docs and a role; they cannot enumerate the workspace or see unlisted files ([FR-PERM-06](../00-product/requirements.md#7-permissions-and-sharing-fr-perm), [FR-LAN-12](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)).
- Commenter and viewer leases are enforced at the frame level; UI hiding is never the control.
- A relay compromise is bounded: it can read/write only the docs in active leases, only for the lease duration, and only while its machine credential is valid. The credential can be revoked centrally.

## 9. Performance budgets and measurement

| Stage | Budget | Notes |
|---|---|---|
| Keystroke → local paint | ≤ 16 ms p99 | Client-side, unchanged |
| Client → relay frame | ≤ 2 ms p99 wired | Measured by relay RTT frames |
| Relay merge | ≤ 1 ms p99 for 1 MB docs | Same Yjs merge as cloud |
| Relay → peers broadcast | ≤ 2 ms p99 for 30 peers | Fan-out measurement |
| **End-to-end LAN propagation** | **≤ 20 ms p99** | SLO-11 |
| LAN join (shell + snapshot) | ≤ 800 ms p95 | SLO-12 target component |
| Relay sync lag to cloud | ≤ 2 s p95 online | Not user-visible |
| Wi-Fi power-save outliers | Reported separately | Do not mask SLO misses |

Why this is achievable: the only difference from the cloud path is transport. There is no new merge algorithm, no server-side transform, and no per-keystroke persistence on the hot path. Wi-Fi is the dominant variable, so the relay exposes an RTT probe and the badge shows the observed p50/p99 for the room.

## 10. Capacity sizing (provisional)

| Unit | Provisional capacity | Validate by |
|---|---|---|
| Relay on 2 vCPU / 2 GB mini PC | 50 clients, 20 active docs, p99 ≤ 25 ms over Wi-Fi | Load test in Phase 2 |
| Relay on a laptop (4 cores) | ~200 clients | Same |
| Memory per client | ≈ 0.5 MB + doc share | Soak |
| Memory per 1 MB doc | ≈ 12 MB (same as gateway) | Same test as cloud |
| Spill disk | ≤ 1 GB, opt-in | Outage test |
| Classroom of 30 | 1 relay, no tuning | Pilot |

## 11. Why not browser P2P / WebRTC (L3)

Considered and rejected as the default:

| Reason | Detail |
|---|---|
| Authorization bypass | A direct data channel cannot re-check role per frame the way the gateway can; revocation would be best-effort |
| Browser policy | Private Network Access, mDNS obfuscation, and per-site permission prompts make public→local connections unreliable across browsers |
| No durability | A P2P mesh has no replica that survives all peers leaving; "who has the doc?" has no answer |
| NAT/topology | Even on a LAN, browser ICE is unpredictable across OS firewalls and school networks |
| Abuse | No rate-limiting or audit point inside the room |

The LAN relay provides the same latency benefit with a place to enforce policy. Browser P2P may return later for *presence-only* or *cursor* traffic, never for document content.

## 12. Relay lifecycle

```bash
# Start a session relay (bundle includes the app shell)
docker run --rm -p 7331:7331 \
  -e CODYPASTE_RELAY_TOKEN=<workspace machine credential> \
  codypaste/relay:1

# or, without Docker
npx @codypaste/relay --port 7331
```

| Step | Behavior |
|---|---|
| Start | Verifies credential, prints LAN URL + QR, advertises mDNS, starts on port 7331 |
| Join | Verifies lease signature offline, then serves the app shell and sync |
| Sync | Outbound WSS to the cloud; batches upstream every 250 ms |
| Stop | Flushes upstream, prints a sync summary, exits non-zero if unsynced content remains |
| Update | Image tag change; version compatibility enforced via `contractVersion` |
| Failed start | Prints a single actionable error (port in use, credential invalid, clock skew) |

Clock skew is a real failure mode: the relay refuses leases whose `iat` is in the future by more than 2 minutes and tells the operator to sync NTP.

## 13. Limits

| Limit | Default |
|---|---|
| Lease TTL | ≤ 8 h absolute (owner-selectable; **Free** max 4 h, **Pro** 8 h, default 4 h) |
| Clients per relay | 50 (soft, configurable) |
| Docs per lease | 200 |
| Relay spill | 1 GB, opt-in, purged on session end |
| Concurrent relays per workspace | 4 (L2) |
| LAN sessions per free workspace | 3 per day (abuse control) |
| Supported networks | Any L2 segment; no multicast requirement (mDNS is best-effort) |

## 14. Test obligations

| Test | Pass condition |
|---|---|
| Latency under netem (0.5 ms, 0.1% loss) | p99 ≤ 20 ms; losses healed |
| Latency under harder netem (5 ms, 1% loss, Wi-Fi-like) | p99 ≤ 25 ms; losses healed |
| WAN partition 10 min while editing | No lost edits; merge clean on reconnect |
| Relay kill -9 mid-edit | Clients keep editing; reconnect; zero acked loss |
| Lease expiry while offline | Relay refuses new joins; existing sessions close at `exp` |
| Revocation online | Disconnect ≤ 5 s |
| Read-only lease | All update frames rejected server-side; UI reflects it |
| Version skew | Relay refuses incompatible lease with actionable message |
| Two-site concurrent edit (L2) | Converges identically; no duplicate docs |
| 50 clients, 20 docs, 1 h | Memory stable; p99 target held |
| PNA / cross-origin | No public→private request path exists (app is same-origin) |

## 15. Non-goals

- Relay-to-relay mesh without the cloud in v1.
- Running arbitrary code execution on the relay (execution stays cloud/runner-side; T0 stays in the browser).
- LAN mode as a substitute for permissions or as an anonymous bypass.
- Hosting relays for customers at launch (self-hosted only; a hosted appliance is a later option).

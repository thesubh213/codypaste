# Real-Time Collaboration

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Architecture, Realtime
**Related:** [stack](./stack.md#3-collaboration-engine-yjs-crdt-embedded) · [data model](./data-model.md) · [API](./api.md) · [ADR-0002](../02-decisions/0002-collaboration-engine.md)
**Requirements:** FR-COLLAB-01..08, FR-AWARE-01..05, FR-HIST-01..07, NFR-PERF-01..07

This document specifies how concurrent editing works: document lifecycle, wire protocol, presence, persistence, history compaction, and the failure modes we accept.

## 1. Model

- One **CRDT document per file** (`Y.Doc`), not per project. Isolation keeps memory bounded and stops one hot file from degrading a whole project ([FR-COLLAB-08](../00-product/requirements.md#4-real-time-collaboration-fr-collab)).
- Document content is a single `Y.Text` for v1. Rich text (comments) uses `Y.XmlFragment`/ProseMirror only where needed; code is plain text.
- The server is a **relay plus persistence layer**. It merges updates to maintain an authoritative copy, but it does not generate edits and does not order user intent manually — convergence is guaranteed by the CRDT.
- Clients are **local-first**: they own a copy, apply immediately, and sync when possible ([FR-COLLAB-02](../00-product/requirements.md#4-real-time-collaboration-fr-collab), [FR-COLLAB-04](../00-product/requirements.md#4-real-time-collaboration-fr-collab)).

```mermaid
flowchart LR
    subgraph Client
      ED[CodeMirror 6] <--> BIND[y-codemirror binding]
      BIND <--> YD[(Y.Doc<br/>local)]
      YD <--> STORE[(local persistence<br/>IndexedDB)]
    end
    YD <-->|binary updates<br/>binary awareness| GW[Gateway]
    GW <--> SERVERDOC[(Server Y.Doc<br/>authoritative)]
    SERVERDOC <--> SNAP[(snapshots)]
    SERVERDOC -->|batched| UPDATES[(doc_updates)]
```

## 2. Document lifecycle

| Step | Details |
|---|---|
| **Open** | Client resolves file metadata and role over REST, then opens `wss://…/sync?doc=<docId>` with cookie auth (no token in the URL). |
| **Handshake** | Client sends a sync step 1 (state vector). Server replies with step 1 + missing updates; client sends step 2 if needed. Standard `y-protocols/sync` semantics — no fork. |
| **Live** | Both sides exchange update messages. Server broadcasts to other subscribers of the same doc. |
| **Idle** | If no updates and no awareness for 10 min, the server evicts the in-memory doc (post-flush). Clients keep working locally and re-handshake on the next edit. |
| **Close** | Socket close flushes pending updates. Presence is removed after the awareness timeout. |
| **Evict** | In-memory doc discarded; state remains in `doc_updates`/snapshot. Next open reconstructs it (snapshot + updates). |

Server never assumes it has the only copy. A crash loses **nothing acknowledged**: updates are written before the socket ack (see §4).

## 3. Wire protocol

### 3.1 Message types

| Message type | Direction | Payload | Notes |
|---|---|---|---|
| `sync` | both | `y-protocols/sync` (step1, step2, update) | Standard encoding; do not reimplement |
| `awareness` | both | Yjs awareness update (cursor, selection, user, file) | Droppable under backpressure |
| `ping`/`pong` | both | Empty | 20 s interval; 3 missed → reconnect |
| `relay-rtt` | both | `{seq, t1, t2?}` | LAN latency probe; used for the in-room p50/p99 badge |
| `control` | server → client | JSON: `{type: "permission_changed" \| "doc_compacted" \| "rate_limited" \| "force_reload" \| "lease_expiring", ...}` | JSON only for control |
| `chat` | both | See [api § chat](./api.md#8-chat-and-comments) | Chat uses the same socket when a doc is open |
| `run` | server → client | Chunked output frames for the subscribed run | Only if a `runId` subscription is active |

Encoding rules:

- Doc updates are **binary** (`Y.encodeUpdate`); never JSON-encode CRDT payloads.
- Max frame size 512 KB; larger updates are split by the Yjs update format naturally (updates are small).
- Per-connection outbound buffer cap 4 MB; exceeding it closes the connection with `rate_limited` and the client re-syncs. Awareness is dropped before sync updates.
- Compression: `permessage-deflate` if the proxy supports it; otherwise none (updates are already compact). Phase 2 may enable a custom binary codec.

***Normative example** — handshake identifiers*

```
WSS /sync?doc=01J9Z6V7DQ3FK9S0B2M4R8TXKA
Cookie: __Host-codypaste-session=<opaque, signed>
Origin: https://codypaste.link
```

### 3.2 Transport profiles

The protocol is identical across transports. Only the peer changes ([lan-mode](./lan-mode.md), [ADR-0007](../02-decisions/0007-lan-mode-transport.md)).

| Profile | Peer | Auth | Persistence owner | Hot-path WAN |
|---|---|---|---|---|
| Cloud (default) | Cloud gateway | Session cookie / anonymous identity | Cloud | Yes |
| L0 loopback | `BroadcastChannel` in the same browser | Cookie (same origin) | Cloud via one tab | No |
| L1 LAN relay | Relay on the same L2 network | **Server-signed lease** + optional PIN | Cloud is system of record; relay replicates | **No** |
| L2 multi-site | One relay per site | Same lease model | Cloud bridges sites | No (per site) |

Consequences for this document:

- **Ack semantics are identical.** A LAN relay acks after applying the update to its replica and appending to its own durability log; it does not wait for the cloud. Upstream sync to the cloud is batched (≤ 250 ms) and is not on the user's hot path ([§ 4](#4-persistence-and-durability) applies at both tiers).
- **One writer per doc is preserved.** A doc is owned by exactly one peer at a time: the cloud gateway, or the relay currently holding the leased docs. A relay never serves a doc the cloud has not delegated in a valid lease.
- **Presence is hop-local.** Awareness envelopes are not forwarded upstream; the cloud sees coarse presence only. Classroom cursor traffic never leaves the room.
- **Compaction, snapshots, and history remain cloud-owned.** A relay may cache the latest snapshot to serve fast joins; it does not create or delete history.
- **`control` frames are honoured at the relay**, including `permission_changed` driven by lease revocation, and `doc_compacted` forwarded from the cloud.
- **A relay is not trusted with credentials.** It holds one scoped machine token for `/relay-sync`, limited to the leased workspace and a bounded TTL.

L0 loopback is a real feature, not a testing artifact: multi-tab split views and projector scenarios on a single machine get sub-millisecond sync with no server involved. It uses the same Yjs updates over `BroadcastChannel`, and presence colors are assigned by the same resolver so tabs agree on identity.


## 4. Persistence and durability

The core promise: **an update acknowledged by the server survives a crash** ([NFR-REL-02](../00-product/requirements.md#7-reliability-and-durability-nfr-rel)).

```mermaid
sequenceDiagram
    participant C as Client
    participant G as Gateway
    participant PG as Postgres
    C->>G: update(frame)
    G->>G: merge into server doc
    G->>PG: INSERT doc_updates (append, transactional)
    PG-->>G: ok
    G-->>C: ack(batch)
    G-->>C: broadcast to peers (may precede ack)
```

| Rule | Value |
|---|---|
| Persistence mode | Append-only `doc_updates` rows, grouped per flush |
| Flush interval | 250 ms of activity, or 1 MB of pending updates |
| Ack semantics | Ack after the Postgres transaction commits; client keeps unsent updates until acked |
| Retention of updates | Until compaction (see §5). Bounded by `docs.compacted_at` |
| Startup | Load latest snapshot + updates after snapshot sequence; merge |
| Crash safety | Postgres WAL; no in-memory-only acks |
| Multi-replica | At S1 single gateway writes. At S2, doc ownership is assigned by consistent hash; a non-owner forwards to the owner over an internal channel. Writes for the same doc stay single-writer. |
| Cross-replica fan-out | Stage 2 uses Postgres `LISTEN/NOTIFY` hints, then Redis streams at Stage 3 |

Latency implication: broadcasts happen **once the update is merged**, not after the DB write, so typing latency does not include database latency. Durability is a separate, batched path. If the DB is slow, the connection is marked degraded and the client is told to hold unsent buffers, not blocked per keystroke.

## 5. History: snapshots, compaction, diffs

Yjs gives correct current state but its log grows forever. We bound it.

### 5.1 Snapshot cadence

| Trigger | Snapshot | Owner |
|---|---|---|
| Every 60 s of activity in a doc | Automatic (rolled up per project) | Job worker |
| Session end / all clients gone ≥ 2 min | Automatic | Job worker |
| Manual "Save snapshot" | Named, immutable | User |
| Before restore | Automatic pre-restore safety snapshot | API |
| Export/import | Automatic | API |

### 5.2 Compaction

```mermaid
flowchart LR
    A[doc_updates log] -->|size > 4× snapshot<br/>or age > 24 h| B[Build new snapshot<br/>from server Y.Doc]
    B --> C[Write snapshot + files]
    C --> D[Delete superseded updates]
    D --> E[Update docs.compacted_seq]
```

- Compaction rebuilds the document with a **fresh client ID and history**, which deliberately discards tombstone history.
- The old snapshot remains according to plan retention; the raw update log does **not** ([FR-HIST-06](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)).
- This is the mechanism that satisfies "delete means delete": purged deletions do not survive in a log.

### 5.3 Restore semantics

- Restore **creates a new snapshot** representing the restored content; it never rewrites prior snapshots.
- Restore applies the snapshot as an update to the live doc (replacing the text) and notifies connected clients via `control: force_reload` or an explicit `replace` update.
- Concurrent edits at restore time: last-writer-wins at the document level with a confirmation in the UI. Safer than pretending to merge unrelated histories.

### 5.4 Diffs

- Diff computed server-side between two snapshot states or snapshot ↔ current, per file.
- Output is a structured `DiffHunk[]` (see [api](./api.md#7-history)), computed with a bounded-memory diff library; max 2 MB input per request.
- Cache diffs by content hash pair (`diff_cache`), TTL 7 days.

## 6. Presence and awareness

| Field | Type | Notes |
|---|---|---|
| `userId`/`anonId` | string | Opaque; resolved to display name and color server-side |
| `fileId` | string | Active file for cross-file presence |
| `cursor` | `{anchor, head}` | CodeMirror/Yjs relative positions, not line/column only |
| `selection` | `{from, to}` | Optional; explicit when non-empty |
| `typing` | boolean | Debounced ≤ 1/s |
| `color` | assigned server-side | Deterministic from identity; contrast-checked |
| `mode` | `editor` \| `viewer` \| `presenting` | Drives follow mode |

Presence is **ephemeral** ([FR-AWARE-05](../00-product/requirements.md#5-presence-and-awareness-fr-aware)):

- Stored only in memory while a socket is open, plus a 10 s grace to survive reconnects.
- Never persisted to `doc_updates`, never logged with content, never used for analytics.
- Cursor colors are assigned server-side so clients cannot impersonate another participant's color.
- Blocked users' presence is filtered server-side, not hidden client-side.

**Follow mode** ([FR-AWARE-04](../00-product/requirements.md#5-presence-and-awareness-fr-aware)): viewers may follow a presenter. The presenter's `fileId` and selection are broadcast; followers switch files via normal navigation, and follow mode exits on any manual scroll/keystroke. Follow mode is a UI feature; it grants no additional permissions.

## 7. Backpressure and degradation ladder

Ordered by how user-visible each failure is:

| Level | Condition | Behavior |
|---|---|---|
| L0 | Normal | Full sync + awareness + chat |
| L1 | Gateway CPU > 70% or DB flush p95 > 100 ms | Awareness throttled to 2 Hz; typing indicators dropped |
| L2 | Outbound buffer per conn > 2 MB | Coalesce updates; drop awareness entirely for that connection |
| L3 | Server overloaded / DB unavailable | Clients keep editing locally; updates queued; UI banner "Changes saved locally, syncing…" |
| L4 | Execution runner overloaded | Runs are queued; UI shows position and ETA class, not a fake spinner |
| L5 | Full outage of one replica | Clients reconnect to another replica via LB; edits retained locally; no data loss |

Edge actions: new connections rejected with `Retry-After` (never a blank editor); existing connections **never** dropped before awareness, because keeping the document open matters more than presence.

## 8. Security properties of the channel

- **Authorization is checked on connect and re-checked on every control message**; revocation mid-session downgrades the socket to read-only or closes it within 2 s ([FR-PERM-03](../00-product/requirements.md#7-permissions-and-sharing-fr-perm)).
- Anonymous sessions still get an identity; unauthenticated raw sockets are rejected.
- Origin and CSRF protections on the upgrade handshake; no tokens in query strings (referrer leak).
- Per-document subscription authorization: you can only subscribe to docs your role permits, verified by `assertAccess(doc → workspace → role)`.
- No P2P/WebRTC sync of document content: it would bypass permissions and audit.
- Message size and rate limits per connection; malformed binary closes the connection with a log-safe reason code.

## 9. What we accept (and why)

| Accepted limitation | Rationale | Mitigation |
|---|---|---|
| Yjs metadata/tombstone overhead | Much cheaper than building and validating OT transforms | Per-file docs, compaction, 2 MB per-file cap |
| Client memory for large docs | Local-first implies client holds state | Cap file size; virtualize UI; evict closed docs |
| No "true" semantic merge for restores | Restoring unrelated history cannot merge safely | Explicit confirmation, new snapshot, never silent |
| Awareness is lossy | Presence is cosmetic; correctness is not | Drop awareness first under load |
| Single-writer per doc at S2 | Avoids distributed locking complexity | Ownership routing; only splits when scaling requires it |
| No offline-first for binary/untitled scratch over quota | Storage quotas | Local persistence is bounded; UI communicates it |

## 10. Test obligations

| Test | Where | Gate |
|---|---|---|
| Convergence fuzz: N clients, random ops, shuffled delivery | `packages/collab-testkit` | 10k ops, byte-identical state, CI on every PR |
| Reconnect storm: 100 clients drop/reconnect mid-edit | Load suite | Zero lost acks, p99 reconnect < 3 s |
| Crash durability: kill gateway after ack, restart | Integration | Acked update present |
| Compaction correctness: compact during edits | Integration | State identical before/after; log bounded |
| Permission revocation mid-session | E2E | Write rejected ≤ 2 s |
| Memory soak: 2k docs, 1 MB each | Nightly | < 12 MB/doc, no leak over 6 h |
| Awareness flood | Load | No sync starvation; documented drop order |

See [testing](../03-operations/testing.md#3-realtime-and-convergence-testing).

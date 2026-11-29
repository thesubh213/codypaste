# System Overview

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Architecture
**Related:** [stack](./stack.md) · [realtime](./realtime.md) · [data model](./data-model.md) · [API](./api.md)

This is the C4-style map of CodyPaste: what runs, what each piece owns, and how a request or a keystroke travels. Start here after reading [stack.md](./stack.md).

## 1. Context

```mermaid
flowchart LR
    U[Browser user<br/>anonymous or signed in] -->|HTTPS + WSS| CF[Cloudflare<br/>CDN + WAF]
    CF --> WEB[Static SPA<br/>Cloudflare Pages / R2]
    CF --> APP[CodyPaste app VM<br/>Fastify API + WS gateway]
    APP --> PG[(PostgreSQL)]
    APP --> OBJ[(Object storage R2)]
    APP --> EXT[[Execution runners<br/>gVisor]]
    APP --> MAIL[[Email provider]]
    APP --> STRIPE[[Stripe]]
    APP --> GH[[GitHub API]]
    APP -.optional.-> JITSI[[JaaS video]]
    APP -->|traces/logs| OBS[[Grafana / Loki / Sentry]]
```

Only two first-party stateful services at launch: **Postgres** and **object storage**. Everything else is either vendor-free (static assets via CDN) or optional.

## 2. Containers

```mermaid
flowchart TB
    subgraph Edge
      CF[Cloudflare CDN + WAF]
    end
    subgraph "App VM (Compose)"
      API[API module<br/>REST JSON]
      GW[Sync gateway<br/>WebSocket Yjs]
      SCHED[Job worker<br/>scheduler]
      SPA[Web assets<br/>optional self-host]
    end
    subgraph Data
      PG[(Postgres 16<br/>metadata + docs + jobs + FTS)]
      R2[(R2 object storage<br/>blobs + exports)]
    end
    subgraph Exec
      RUN[Runner daemon<br/>gVisor containers]
    end
    CF --> SPA
    CF --> API
    CF --> GW
    API <--> PG
    GW <--> PG
    SCHED --> PG
    API --> R2
    SCHED --> R2
    GW --> RUN
    API --> RUN
    RUN -.no egress.-> X[blocked]
```

| Container | Responsibility | Scaling unit | Stateful? |
|---|---|---|---|
| Static SPA | All UI, editor, WASM execution Tier 0 | CDN edge | No |
| API | Auth, workspaces, files metadata, history, comments, chat REST, search, billing, admin | Stateless replica | No |
| Sync gateway | WebSocket sessions, Yjs doc lifecycle, presence, op persistence, compaction | Stateless replica (sticky per document) | Doc state in PG |
| Job worker | Snapshots, purge, exports, emails, Git import, webhooks, compaction | Single worker at S0–S1, N at S2+ | No |
| Runner daemon | T1/T2 container execution, quotas, output streaming | Per-VM concurrency | Ephemeral |
| **LAN relay** | Same gateway module + app shell for one room/site | **Customer-hosted, one per session/site** | Replica in memory (+ optional spill) |
| Postgres | Source of truth for all metadata, documents, jobs, audit | Vertical first, then replica/shard | Yes |
| R2 | Binary assets, exports, run artifacts | Managed | Yes |

The LAN relay is the only container in this table we do not operate. It reuses the gateway module, is authorized by server-signed leases, and is a replica — not a second source of truth ([lan-mode](./lan-mode.md)).

## 3. Modules and ownership

| Module | Owns tables | Public interface | Depends on |
|---|---|---|---|
| `auth` | `users`, `sessions`, `identities`, `oauth_accounts` | `resolveActor()`, `issueAnonymous()`, `revoke()` | platform |
| `workspaces` | `workspaces`, `projects`, `files`, `folders`, `assets`, `invites`, `memberships` | CRUD + `assertAccess(actor, resource, action)` | auth, platform |
| `collab` | `docs`, `doc_updates`, `doc_snapshots`, `presence_events` (ephemeral) | `openDoc()`, `applyUpdate()`, `subscribe()` | workspaces, history |
| `history` | `snapshots`, `snapshot_files`, `diff_cache` | `createSnapshot()`, `list()`, `restore()`, `purge()` | collab, workspaces |
| `comments` | `threads`, `comments`, `comment_anchors` | CRUD + `reanchor()` | workspaces, notifications |
| `chat` | `chat_messages`, `chat_reads` | `send()`, `page()`, `subscribe()` | workspaces |
| `execution` | `runs`, `run_chunks`, `quotas`, `runtime_images` | `submitRun()`, `streamOutput()`, `cancel()` | workspaces, billing |
| `git` | `git_links`, `git_imports` | `importRepo()`, `exportZip()`, `commit()` | workspaces, platform |
| `search` | `search_documents` (virtual/materialized) | `query(actor, q)` | workspaces |
| `notifications` | `notifications`, `notification_prefs`, `webhooks`, `webhook_deliveries` | `notify()`, `dispatch()` | platform |
| `billing` | `plans`, `subscriptions`, `entitlements`, `usage_meters` | `entitlements(actor)`, `meter()` | platform |
| `admin` | `reports`, `moderation_actions`, `audit_log` | `report()`, `quarantine()`, `audit()` | all (read-only) |
| `platform` | `jobs`, `config`, `feature_flags`, `rate_limits` | `enqueue()`, `storage()`, `logger`, `metrics` | — |

Import rules: only `platform` may be imported freely; module-to-module calls go through the public interface and are recorded in the [`contracts/`](./api.md#13-contracts-package) package for client use. Enforcement is a lint rule plus a CI dependency-graph check ([NFR-MAINT-01](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).

## 4. Data flows

### 4.1 Open and edit (the hot path)

```mermaid
sequenceDiagram
    participant A as Browser A
    participant S as SPA
    participant G as Gateway
    participant P as Postgres
    A->>S: open /w/:id/:file
    S->>G: GET /v1/files/:id (metadata, role)
    G->>P: authorization + file row
    S->>G: WSS /sync?doc=:docId (cookie auth)
    G->>P: load latest snapshot + pending updates
    G-->>S: sync step 1 (state vector), step 2 (updates)
    S-->>A: editor ready (local edit allowed immediately)
    A->>S: keystroke
    S->>S: apply to local Y.Doc (optimistic)
    S->>G: update (binary, idempotent)
    G->>G: merge into server Y.Doc
    G->>P: append update (batched ≤250 ms)
    G-->>S: broadcast to other clients
    S-->>A: remote cursors via awareness
```

Key properties:

- The **keystroke never waits for the network**. Local apply is synchronous; the socket send is async and retried.
- The server persists **updates**, not keystrokes: Yjs updates are already batched per transaction.
- No per-keystroke database write. Persistence is debounced and WAL-backed (see [realtime § persistence](./realtime.md#4-persistence-and-durability)).

### 4.2 Join an anonymous pad

```mermaid
sequenceDiagram
    participant V as Visitor
    participant S as SPA
    participant A as API
    participant P as Postgres
    V->>S: click "New pad"
    S->>A: POST /v1/pads {language, template}
    A->>P: insert workspace(type=pad) + file + doc
    A-->>S: {padId, fileId, shareUrl, anonymousToken}
    S->>S: store token (__Host cookie, signed)
    S->>A: GET /v1/pads/:id (role resolution)
    S->>S: route /w/:id/:file, connect gateway
```

Anonymous identity is issued on first API call and is an opaque signed token. It carries no email or name and is used only for rate limits, ownership, and abuse controls ([FR-AUTH-02](../00-product/requirements.md#2-identity-and-accounts-fr-auth)).

### 4.3 Run code

```mermaid
sequenceDiagram
    participant U as User
    participant S as SPA
    participant A as API
    participant Q as Job queue (PG)
    participant R as Runner
    participant W as Gateway
    U->>S: press Run
    alt Tier 0 (WASM)
        S->>S: execute in worker; stream output locally
    else Tier 1/2
        S->>A: POST /v1/runs {fileId, language, stdin?}
        A->>A: authorize + entitlements + quota
        A->>Q: insert run (queued)
        A-->>S: {runId, channelToken}
        S->>W: subscribe run/:runId
        R->>Q: claim job (SKIP LOCKED)
        R->>R: start gVisor container (no net, RO root, tmpfs)
        R->>W: stream stdout/stderr chunks
        W-->>S: chunks → xterm.js / output pane
        R->>Q: mark finished (exit code, duration, usage)
        A->>A: meter usage, emit webhook
    end
```

### 4.4 Snapshot and history

```mermaid
sequenceDiagram
    participant T as Timer/User
    participant A as API
    participant C as Collab
    participant P as Postgres
    T->>A: POST /v1/projects/:id/snapshots {name?}
    A->>C: quiesce doc (flush pending updates)
    C->>P: encode full Y.Doc state per file
    A->>P: insert snapshot + snapshot_files (content-addressed)
    A-->>T: {snapshotId, createdAt, files}
    Note over A,P: Restore never rewrites history — it creates a new snapshot
```

## 5. Runtime topology by stage

| Stage | Topology | Notes |
|---|---|---|
| **S0 dev** | Compose: app, Postgres, mailpit, runner (optional) | Hot reload, seeded fixtures, WASM-only execution, `relay` dev mode |
| **S1 beta** | 1 app VM (API + gateway + worker), managed PG, R2, Cloudflare | Vertical scale first; blue/green by DNS swap; customer-hosted LAN relays |
| **S2 growth** | 2 app VMs behind LB, PG read replica, optional runner VM, optional Redis | Sticky sessions by document hash; schedule worker on one VM |
| **S3 scale** | 4–12 app VMs, separate gateway deployment, PG shard by workspace, Meilisearch, queue | Promote components per [triggers](./stack.md#7-trigger-based-scale-out) |
| **S4 multi-region** | Regional app stacks, global CDN, workspace region pinning | Only on proven latency or compliance need |

LAN relays do not change this table: they add no infrastructure we operate. A multi-site workspace (L2) contributes one relay per site, each holding only its own replica.

## 6. Cross-cutting concerns

| Concern | Approach |
|---|---|
| **Authorization** | Every route resolves an `Actor` and calls `assertAccess`; no route reads tables directly. Object-level checks, never trusting IDs from the client. |
| **Idempotency** | All mutating REST routes accept `Idempotency-Key`; Yjs updates are naturally idempotent by client ID + clock. |
| **Rate limiting** | Token bucket per identity + IP hash, in Postgres/in-process; execution has a separate budget. |
| **Backpressure** | Gateway drops *awareness* first, coalesces updates, and closes sockets that exceed per-connection buffers. |
| **Failure isolation** | Execution runners are separate processes; a crash cannot take the gateway down. Every external call has a timeout and a fallback. |
| **Time** | All timestamps UTC, server-assigned; clients never authoritative for ordering. |
| **IDs** | UUIDv7 for sortable entities; short base32 for share links (128-bit). Public IDs are unguessable; sequential IDs never leak. |
| **Feature flags** | Env + `feature_flags` table, read per request with in-process cache; used to dark-launch IDE mode, video, billing. |

## 7. Explicit non-goals at launch

- No Kubernetes, no service mesh, no gRPC between modules.
- No separate realtime service, no Redis Cluster, no Kafka, no Elasticsearch, no ELK.
- No SSR framework, no per-session VM.
- No relay-to-relay mesh; no browser P2P for document content.
- No multi-region active-active.

Each has an upgrade path and a numeric trigger: [stack § 7](./stack.md#7-trigger-based-scale-out).

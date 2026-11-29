# Technology Stack: Lightweight, Feature-Complete

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Architecture
**Related:** [ADR index](../02-decisions/README.md) · [system overview](./overview.md) · [costs](../03-operations/costs.md)
**Supersedes:** the "Technology Stack Recommendation" and "Deployment & Operations" sections of [`research-report.md`](../../research-report.md)

## 0. The short answer

> **Node.js is not too heavy for this. React is not required. Next.js is required for nothing here.**
>
> The report's cost comes from its *topology* — SSR servers, Kubernetes, Kafka, Elasticsearch, ELK, Redis Cluster, Auth0, Twilio, always-on container runners. Every feature survives; those components become **replaceable stages behind numeric triggers**.

The plan: **static React SPA on a CDN**, **one Node/TypeScript API process that also terminates the realtime gateway**, **one Postgres**, **S3-compatible object storage**, and **browser-WASM execution for the free tier**. Three processes at launch (app, database, optional runner), two in development.

This is not a "lite" product. It is the same feature set on a topology that costs one to two orders of magnitude less to operate, with an explicit upgrade path for every deferred piece.

## 1. Decomposing "is Node heavy?"

"Heavy" conflates four different things. They have very different costs.

| Layer | What it costs | Reality for CodyPaste |
|---|---|---|
| **Language runtime** | Memory per process, CPU per operation | Node's baseline RSS is ≈ 40–70 MB. Irrelevant: you run 1–3 processes, not one per user. Yjs merge CPU is a few hundred microseconds per op — the workload is I/O concurrency, which is Node's strength, not its weakness. |
| **Framework** | Cold start, abstraction layers, dependency weight | NestJS adds decorators, DI, and ~100 MB of deps; Express is minimal but slow-ish and unmaintained. **Fastify** adds ~1 MB and is among the fastest Node HTTP servers. |
| **Delivery model** | Does every page need a server? | **This is where Next.js hurts.** SSR = a Node process per request, no CDN cache for the editor shell, and a hosting bill that scales with traffic. A static SPA is $0 at the CDN, regardless of traffic. |
| **Topology** | Number of stateful services, always-on workers | Kafka + Elasticsearch + ELK + Redis Cluster + K8s control plane is ~$400–600/mo idle before a single user. **This**, not Node, is the weight in the report. |

The honest comparison is not "Node vs Go". It is "one Node process that multiplexes 5k WebSockets" vs "a fleet of SSR workers, three clusters, and a control plane".

### 1.1 Runtime comparison for this workload

| Runtime | Fit for CodyPaste | Verdict |
|---|---|---|
| **Node 22 LTS + TS** | Best-in-class Yjs/CodeMirror/editor ecosystem; WebSocket concurrency is adequate when written carefully; one language across the stack | **Chosen.** The ecosystem *is* the product here: `yjs`, `y-protocols`, `y-codemirror.next`, `monaco`, `xterm`, `prettier`, `eslint-linter-browserify`, `pyodide`, `sql.js` are all JS-first. |
| **Bun** | Faster startup, Node-compatible APIs, good WS | Tempting, but a younger operational story (memory leaks, native module gaps, fewer managed hosts). Revisit after GA (ADR-0003). |
| **Deno** | Strong security defaults, TS native | Ecosystem gaps for Node-native editors/tooling; deployment story weaker. No. |
| **Go** | Excellent concurrency and memory per connection | Great for a future dedicated sync gateway, wrong for the API layer where the collaboration/tooling ecosystem is JS. Keep as the documented escape hatch if Gateway CPU becomes the bottleneck (ADR-0002). |
| **Rust** | Maximum efficiency | Same as Go, plus slower iteration. Premature. |
| **Python/Ruby** | — | No. Realtime fan-out and editor tooling are weaker. |

**Numbers to design against (to validate in Phase 1 load tests, not assumed):**

- 1 Fastify gateway replica, 2 vCPU / 4 GB: target 2,000–5,000 concurrent WS connections with 1 MB documents and 60% memory headroom.
- One edit op: ≈ 0.1–1 ms server CPU including Yjs merge and Postgres batching.
- Postgres persistence: batched every 250 ms per document (not per keystroke).

If those fail, the architecture still holds — you add gateway replicas, not a new stack.

### 1.2 What actually costs money at scale

| Cost driver | Naive (report) | Lightweight | Lever |
|---|---|---|---|
| Frontend delivery | SSR Node fleet | Static files on CDN | Cache hit ratio ≈ 99% |
| Always-on JS processes | K8s pods + control plane | 1–2 Compose VMs | Autoscale on CPU only |
| Search | Elasticsearch cluster | Postgres GIN/tsvector | Swap at 250k docs |
| Queue | Kafka cluster | Postgres `SKIP LOCKED` | Swap at 50k jobs/day |
| Auth | Auth0 per-MAU | Better Auth self-hosted | Flat cost |
| Video | Twilio per-minute | JaaS (free ≤ 25 MAU) | > 25 MAU or privacy need |
| Execution | Always-on container fleet | Browser WASM for free tier | Swap when container demand > 30% |
| Logs/metrics | ELK cluster + Datadog | Pino → Loki/Grafana Cloud free tier | Sample and retain 14 days |
| Egress | S3 + CloudFront | Cloudflare R2 (zero egress) | Blob size caps |

## 2. Frontend: React + Vite static SPA (no Next.js)

### 2.1 Why not Next.js

The report proposes Next.js for "SSR/SEO support" and an SPA editor. That conflates two audiences:

| Route | Rendering need | Next.js value |
|---|---|---|
| Marketing, docs, pricing, templates gallery | Static, SEO | **None.** Pre-rendered HTML from Astro/Vite SSG is identical to the crawler and cacheable at the edge. |
| Auth, dashboard, workspace list | Dynamic but private | **None.** Crawlers don't index private app pages; SSR adds latency and a Node process. |
| Editor | Dynamic, auth-gated, long-lived | **Negative.** SSR cannot pre-render a live CRDT document meaningfully; it adds a server hop before first paint, and the app is a client-heavy SPA regardless. |

Next.js also brings: a server runtime to operate, RSC complexity, framework-coupled routing/middleware, frequent breaking changes, and a build that assumes Node in production. With Vite you get a `dist/` of static files — deployable to Cloudflare Pages, any CDN, or even S3, with zero servers and instant rollbacks.

**Decision:** Vite + React 19 + TypeScript SPA. Marketing pages as statically generated routes in the same project (or Astro if marketing grows). No SSR framework. → [ADR-0001](../02-decisions/0001-frontend-delivery.md)

### 2.2 Why React (and when it would not be)

React is chosen for **ecosystem gravity**, not performance:

- CodeMirror 6 and Monaco both have first-class React bindings and Yjs collab bindings (`y-codemirror.next`, `y-monaco`).
- Headless UI/a11y libs, virtualization for file trees, `xterm.js` wrappers, comment thread UIs.
- Hiring and documentation.

Alternatives evaluated:

| Framework | Runtime cost | Verdict |
|---|---|---|
| **React 19 + Vite** | ~45–60 KB gzip baseline | **Chosen.** Largest collab/editor ecosystem; concurrent rendering helps long lists. |
| Svelte 5 | ~10–15 KB smaller | Excellent DX, smaller runtime, but thinner editor/collab binding ecosystem and fewer hires. Revisit for a future landing page. |
| Solid | Smallest runtime | Immature ecosystem for this UI surface. |
| Vue | Comparable | Fine, no advantage here. |
| Vanilla/Web Components | Smallest | Would cost weeks on editor integrations and a11y patterns. |

The optimisation that matters is **not** which framework — it is **what loads on the editor route**. See §2.4.

### 2.3 Frontend shape

```
apps/web (Vite SPA)
├── routes/                 file-based, lazy
│   ├── landing, pricing, templates      (static, no JS beyond shell)
│   ├── auth/*                            (small bundle)
│   ├── dashboard/*                       (lists, settings)
│   └── w/:workspaceId/:fileId?           (editor route — the heavy one)
├── features/
│   ├── editor/            CodeMirror 6 default, Monaco lazy "IDE mode"
│   ├── collab/            Yjs doc lifecycle, provider, awareness
│   ├── files/             tree, tabs, upload
│   ├── chat/              messages, presence, typing
│   ├── comments/          anchors, threads
│   ├── run/               output pane, xterm.js (lazy)
│   └── share/             permissions, invites
├── lib/                   api client, ws client, entitlements, flags
└── design-system/         tokens, primitives, a11y primitives
```

State: **Zustand** for UI/editor-adjacent state, **TanStack Query** for server cache, **Yjs** as the single source of truth for document content. No Redux. No global event bus. Server state is never duplicated into Yjs and vice versa.

### 2.4 Performance budgets (enforced in CI)

| Budget | Target | Enforcement |
|---|---|---|
| Landing route initial JS (gzip) | ≤ 100 KB | `rollup-plugin-visualizer` gate |
| Editor route initial JS (gzip, excl. lazy chunks) | ≤ 250 KB | Bundle budget in CI; fails build |
| Lazy chunks | CodeMirror language packs, Monaco, xterm, Pyodide, chart libs never in entry | Route-level `import()` assertions |
| LCP p75 on 4G (editor shell) | ≤ 2.5 s | Lighthouse CI |
| INP p75 | ≤ 200 ms | RUM + Lighthouse |
| Keystroke-to-paint | p99 ≤ 16 ms | Perf marks in dev + RUM |
| Long tasks on typing | none > 50 ms | `PerformanceObserver` CI probe |
| CSS | ≤ 40 KB gzip, no render-blocking web fonts | Build gate |

Techniques that are mandatory, not optional: route-level code splitting, `content-visibility` for offscreen panels, virtualized file tree, `React.lazy` for every panel not visible on first paint, web workers for Prettier/ESLint/Pyodide, `requestIdleCallback` for prefetching, and an explicit "reduce motion" path.

## 3. Collaboration engine: Yjs (CRDT), embedded

This is the most consequential decision. See [realtime.md](./realtime.md) for the protocol and [ADR-0002](../02-decisions/0002-collaboration-engine.md).

| Engine | Model | Strengths | Costs |
|---|---|---|---|
| **Yjs** | CRDT | No central transform logic, offline-first for free, mature editor bindings, awareness protocol, battle-tested (Liveblocks, JupyterLab, Serenity) | Per-item metadata, tombstones, no native snapshot/diff model → we add compaction |
| **ShareDB** | OT | Smaller ops, familiar Google-Docs model, built-in presence + history | Requires a stateful OT server and careful transform correctness; Node-only; older design; offline handling is manual |
| **Automerge** | CRDT | Excellent history/diff (event-sourced), JSON documents | Heavier documents (history DAG), slower for large text, Rust/WASM-in-Node complexity |
| **Loro** | CRDT | Very fast, movable tree/list, compact encoding | Younger ecosystem; editor bindings thinner |
| **Custom OT** | OT | Full control | Months of correctness work; property-based testing burden |

**Decision: Yjs.** Rationale:

1. **Editor bindings exist and are maintained** (`y-codemirror.next`, `y-monaco`, `y-prosemirror` for comments).
2. **Offline is a property, not a feature you build.** [FR-COLLAB-04](../00-product/requirements.md#4-real-time-collaboration-fr-collab) and [FR-PAD-05](../00-product/requirements.md#1-sessions-and-anonymous-pads-fr-pad) fall out of local-first state.
3. **No transform server.** The gateway is a relay + persistence layer, which is why it can live inside the API process.
4. **History is ours to define.** We deliberately do not expose raw op history; we compact into snapshots ([FR-HIST-01..06](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)). Yjs gives us the state; we own the retention policy.

**Mitigations for the known Yjs costs:**

| Yjs cost | Mitigation |
|---|---|
| Tombstones grow with edits | Background compaction: when a doc's update log exceeds a threshold or age, rebuild the doc from a full state snapshot and drop the log. Trigger: log > 4× snapshot size |
| Per-character metadata memory | Per-file documents (not one doc for a whole project); 2 MB per-file cap by default; measure with [NFR-PERF-07](../00-product/requirements.md#5-performance-nfr-perf) |
| No built-in named history | Our snapshot table + `Y.encodeStateAsUpdate` at named points; diffs computed with a text diff library |
| Provider choice churn | One narrow `SyncProvider` interface; `y-websocket`-style protocol first, Hocuspocus-compatible later if we need its extension ecosystem |

Sync topology: **client ↔ gateway ↔ Postgres**. No Redis at launch; fan-out across gateway replicas is stage 2 ([trigger table](#7-trigger-based-scale-out)). No peer-to-peer WebRTC document sync (it would bypass permissions and abuse controls).

## 4. Backend: Node 22 + TypeScript + Fastify, modular monolith

### 4.1 Framework

| Option | Verdict |
|---|---|
| **Fastify 5** | **Chosen.** ~1 MB, schema-first validation, first-class TS, fast JSON/serialization, solid plugin model, good WebSocket story (`@fastify/websocket`). |
| Express 5 | Ubiquitous but slower, middleware-style, weaker TS ergonomics, historically stale. |
| NestJS | Excellent for large teams; DI/decorators add weight, cold start, and indirection a 2–4 person team does not need. Revisit at ~15 engineers. |
| Hono | Very light and fast; fewer server-side ecosystem pieces (queues, cron, multipart) and a smaller ops footprint today. Strong second choice. |
| Go (Fiber/Chi) | Would split the stack and lose editor/tooling libraries. Documented escape hatch for the gateway only. |

### 4.2 Module boundaries (enforced)

```
apps/api/src/
├── modules/
│   ├── auth/          identities, sessions, anonymous identity, OAuth
│   ├── workspaces/    workspaces, projects, files, folders, assets
│   ├── collab/        Yjs docs, gateway, presence, persistence, compaction
│   ├── history/       snapshots, diffs, purge
│   ├── comments/      annotations, threads
│   ├── chat/          messages, typing, retention
│   ├── execution/     jobs, WASM orchestration, runner client, quotas
│   ├── git/           import/export
│   ├── search/        Postgres FTS
│   ├── notifications/ in-app, email, webhooks
│   ├── billing/       plans, entitlements, Stripe webhooks
│   ├── admin/         moderation, audit, analytics queries
│   └── platform/      config, logging, metrics, jobs, storage, email
├── contracts/         zod schemas + shared types (also consumed by web)
└── server.ts          composition root only
```

Rules (checked by lint):

- A module exposes a service interface; no other module imports its repositories or tables ([NFR-MAINT-01](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).
- Cross-module side effects go through the job queue or domain events, not direct calls where avoidable.
- `contracts/` is shared with the frontend so request/response drift is a compile error.

### 4.3 Supporting libraries (all small, replaceable)

| Concern | Choice | Note |
|---|---|---|
| Validation | **Zod** → JSON Schema | Single source of truth for REST + WS payloads |
| DB access | **Drizzle ORM** + `postgres` driver | Typed SQL, no runtime magic, easy migrations; raw SQL where needed |
| Migrations | Drizzle Kit | Reviewed SQL files, forward-only |
| Jobs | Postgres `jobs` table + `SKIP LOCKED` worker | Replaces Kafka at this scale |
| Email | Resend or Postmark (free tier) | Templates in code; no marketing blasts |
| Payments | Stripe | Hosted checkout + webhooks |
| Logging | **Pino** (JSON), redaction enforced | No file content, ever |
| Tracing/metrics | OpenTelemetry → Grafana Cloud / self-hosted | Sampling by route |
| Feature flags | Env + entitlements table | No vendor SDK |
| Errors | Sentry (free tier) with PII scrubbing | Source maps uploaded in CI |

## 5. Data: one Postgres, one object store

| Need | Lightweight choice | Why | Promotion trigger |
|---|---|---|---|
| Relational data | **PostgreSQL 16** (managed at beta) | Permissions, metadata, audit, FTS, jobs — one engine does four jobs | — |
| Document state | Yjs updates + snapshots in Postgres | Same backup/DR story as metadata; no extra service | Doc write latency p95 > 50 ms → move hot docs to Redis |
| Cache/sessions | Postgres + in-process LRU | Avoids a stateful service | [Trigger table](#7-trigger-based-scale-out) |
| Pub/sub | Postgres `LISTEN/NOTIFY` for cross-process hints; in-process bus otherwise | Adequate at 2 replicas | > 2 replicas or > 10k msg/s → Redis |
| Search | Postgres `tsvector` + GIN + `pg_trgm` | No cluster, ACL-aware SQL joins | 250k docs or p95 > 500 ms → Meilisearch |
| Queue | Postgres job table | Transactional with domain writes | 50k jobs/day → SQS/RabbitMQ |
| Blobs | **Cloudflare R2** (S3 API) | Zero egress fees; signed URLs; ~$0.015/GB-mo | — |
| Analytics events | Postgres partitioned table (90-day retention) | Self-hosted, privacy-first | Dashboard slow → ClickHouse node |

Notes:

- **Do not** use SQLite for the platform database. Concurrent writers + managed backups + Postgres FTS make SQLite a false economy at more than a single instance. It is correct only for local dev and CLI demos.
- RLS-style multi-tenancy is enforced in the service layer with a mandatory `workspace_id` filter; every query goes through repository functions that require an actor context. Cross-tenant tests are part of CI.
- Large files never enter Postgres: text ≤ 2 MB in documents (CRDT), binaries in R2.

## 6. Execution sandbox: tiered, cost-aware

Full design: [execution.md](./execution.md). Decision record: [ADR-0005](../02-decisions/0005-execution-strategy.md).

| Tier | Runs where | Languages | Cost | Security boundary | Plan |
|---|---|---|---|---|---|
| **T0** | Browser Web Worker / sandboxed iframe | JS, TS (transpiled), HTML/CSS preview, SQL (sql.js), Python (Pyodide, lazy ~10–20 MB) | **~$0** | Browser sandbox; **not** a hostile-code boundary; no credentials, CSP-limited egress | Free |
| **T1** | gVisor containers on a runner VM | Node, Python, Go, Java, C/C++, Ruby, PHP, bash | VM + seconds of CPU | Kernel-level isolation, no network namespace egress, read-only root, tmpfs, quotas | Pro |
| **T2** | Dedicated runner pool, autoscaled | Same as T1 + multi-file projects, deps install, test runners | Higher | Same as T1, with per-tenant limits | Team |

Alternatives evaluated and rejected as *defaults* (kept as documented options):

| Option | Why not default |
|---|---|
| Firecracker microVMs | Best isolation per run, but requires KVM hosts, image pipeline, and ops expertise. Use at scale (T2b) if gVisor contention appears. |
| Kata Containers | Requires nested virtualisation on most clouds; heavier ops than gVisor. |
| AWS Fargate / Lambda per run | Cold starts (1–10 s) break the "Run" experience; per-request cost dominates at free-tier volume. |
| E2B / Modal / Fly Machines | Fast to ship, excellent isolation, but per-second pricing and a vendor dependency for a core differentiator. Acceptable as a Phase 3 stopgap for T1 if runner ops delay launch. |
| WebContainers (StackBlitz) | Excellent Node-in-browser, but commercial licensing and heavy download. |
| Always-on dev containers per session | The report's implied model; idle cost is unbounded. Rejected. |

**Consequence:** most anonymous users get instant execution with zero server cost, and the expensive path is gated by plan and quota. That is the single largest cost optimisation in this design.

## 7. Trigger-based scale-out

Every component below is *deferred, not omitted*. Triggers are measured by [observability](./../03-operations/observability.md), and an alert fires at 70% of each threshold so the upgrade is planned, not reactive.

| Stage | Users | Topology | Trigger to next stage |
|---|---|---|---|
| **S0 dev** | team | Local Compose; Neon free DB optional | — |
| **S1 beta** | ≤ 1k DAU | 1 app VM (API + gateway), managed PG, R2, Cloudflare | p95 gateway CPU > 60% for 7 days |
| **S2 growth** | ≤ 10k DAU | 2 app VMs behind LB, PG with replica, optional Redis, runner VM | PG p95 > 25 ms or connection saturation > 70% |
| **S3 scale** | ≤ 100k DAU | 4–12 app VMs, dedicated gateway pods, PG sharding by workspace, Redis, Meilisearch, queue | Region latency SLO breach for > 15% traffic |
| **S4 multi-region** | > 100k DAU | Region shards + read replicas, K8s optional, dedicated search, ClickHouse analytics | — |

Concrete numeric triggers: [feature-matrix §4](../00-product/feature-matrix.md#4-deferral-triggers-cost-control-without-feature-loss). Cost per stage: [costs.md](../03-operations/costs.md#2-cost-model-by-stage).

## 8. Auth, media, and vendors

| Need | Choice | Alternative | Cost posture |
|---|---|---|---|
| Auth | **Better Auth** (self-hosted, TS, OAuth + email/password + 2FA, org plugin) | Auth.js, Keycloak (enterprise SSO) | Flat; no per-MAU |
| Session transport | HTTP-only, `SameSite=Lax`, rotating refresh tokens; CSRF double-submit for state changes | — | — |
| Anonymous identity | Server-signed opaque token in a `__Host-` cookie; no PII | — | — |
| Video | **JaaS** (Jitsi as a Service, 8x8) IFrame API; self-host an SFU later | LiveKit self-hosted, Twilio | Free ≤ 25 MAU, then per-MAU |
| GitHub | GitHub App (fine-grained scopes) | OAuth app with `repo` scope (too broad) | Free |
| Email | Resend / Postmark | SES | Free tier until volume |
| Observability | Grafana Cloud free / self-hosted Grafana + Loki | Datadog | Free → $29 |
| CDN/WAF | Cloudflare (free/pro) | CloudFront + WAF | $0–20 |
| Hosting | Region-appropriate VM: Hetzner (EU/US), DigitalOcean/Vultr (SIN/BLR) | PaaS (Fly/Render), AWS | $12–48/VM |

## 9. What we deliberately do **not** compromise

"Lightweight" applies to operations, not to product quality. These are non-negotiable and budgeted for:

| Non-negotiable | Where it shows up |
|---|---|
| Zero lost acknowledged edits | WAL + batched persistence + replay; crash tests in CI |
| p99 < 150 ms in-region propagation | Gateway design, binary protocol, per-file docs, no per-keystroke DB write |
| Real sandbox isolation for untrusted code | gVisor, no egress, read-only root, quotas; escape tests |
| Deletion actually deletes | Bounded logs, compaction, purge jobs, verified tests |
| Full RBAC enforced server-side | Authorization matrix tests, live revocation |
| Accessibility WCAG 2.2 AA | Keyboard-first core flows, automated + manual audits |
| Multi-file projects and history | First-class schema and sync, not bolted on |
| Offline editing | Yjs local persistence, resync on reconnect |
| No ads, no trackers, privacy-first analytics | Self-hosted events, no third-party pixels |
| Clear, documented limits | Entitlements visible in UI and enforced in API |

## 10. Rejected stack elements (and what replaces them)

| Report element | Status | Replacement | Revisit when |
|---|---|---|---|
| Next.js SSR | Rejected | Vite static SPA + static marketing | SEO/brand content needs dynamic SSR |
| NestJS | Not needed | Fastify + explicit modules | Team > 15 engineers |
| ShareDB/OT server | Rejected | Yjs CRDT embedded gateway | Never expected; Yjs covers offline better |
| Kafka | Deferred | Postgres job queue | > 50k jobs/day |
| RabbitMQ | Deferred | same | same |
| Redis Cluster | Deferred | Postgres + in-process | > 2 app replicas or p95 DB contention |
| Elasticsearch | Deferred | Postgres FTS | > 250k docs |
| ELK stack | Rejected | Pino → Loki/Grafana, 14-day retention | Compliance retention > 90 days |
| Auth0 | Rejected | Better Auth | Enterprise SSO demand |
| Twilio Video | Deferred | JaaS embed (free ≤ 25 MAU) | > 25 MAU or privacy need |
| Kubernetes (EKS/GKE) | Deferred | Docker Compose on VMs | 2 months at capacity ceiling or 2 deploy incidents |
| Terraform | Deferred | Compose + documented runbooks | > 10 VMs |
| Multi-region at launch | Deferred | Single region + CDN | Latency SLO breach |
| S3 + CloudFront | Replaced | Cloudflare R2 | — |
| Full Git clone per project | Deferred | GitHub API import with size caps | Large repo demand |

## 11. Verification

This stack is a **hypothesis until measured**. Exit criteria for the stack:

| Claim | Test | Phase | Pass condition |
|---|---|---|---|
| One gateway replica sustains 2,000+ connections | Load test with synthetic editors | 1 | SLO held, RSS < 3 GB |
| p99 propagation < 150 ms in-region | Synthetic probe, 2 regions of clients | 1 | Met for 24 h |
| Static SPA meets LCP budget | Lighthouse CI on 4G profile | 1 | p75 ≤ 2.5 s |
| Yjs convergence under churn | 10 clients × 10k ops fuzz | 1 | Byte-identical replicas |
| Postgres FTS is enough | 250k doc corpus | 4 (or earlier) | p95 ≤ 300 ms |
| WASM covers free-tier demand | Language mix + failure telemetry | 3 | ≥ 70% of runs succeed in T0 |
| Beta infra ≤ $90/mo | Billing review | 1 | Met for two consecutive months |
| LAN relay holds LAN latency | 50 clients, netem + real Wi-Fi | 2 | p99 ≤ 20 ms ([NFR-PERF-09](../00-product/requirements.md#5-performance-nfr-perf)) |

## 12. LAN mode: the same stack, locally

LAN mode is the clearest test of this architecture: a **new delivery profile reusing every existing component**, rather than a second stack. Detail: [lan-mode.md](./lan-mode.md) · [ADR-0007](../02-decisions/0007-lan-mode-transport.md).

| Reused | Not introduced |
|---|---|
| The same Yjs protocol and binary frames | No second collaboration engine |
| The same `collab` gateway module, packaged as a relay binary | No new merge/transform logic |
| The same web build artifact (served by the relay) | No separate frontend |
| The same lease and identity model (server-signed leases) | No new auth system |
| The same Postgres schema (relay is a replica) | No new database |

Why this is cheap:

1. **Zero infrastructure cost to us.** The relay runs on the customer's machine for the length of a session. It is the cheapest possible edge presence.
2. **Same-origin by construction.** The relay serves the app shell, which avoids Chrome's Private Network Access problems entirely.
3. **No new hot-path persistence.** The relay acks after merging into its replica; upstream sync to the cloud is batched and off the critical path.
4. **Bounded trust.** A relay is authorized by short-lived, role-scoped leases and holds no credentials beyond one scoped machine token.

What it costs us: **a second artifact to build, test, and support**, plus version/clock-skew failure modes. That is a support cost, not an infrastructure cost, and it is accepted explicitly in ADR-0007.

Deliberate exclusion: **browser P2P for document content** is not offered. It cannot enforce per-frame authorization, has no durable replica, and is unreliable under browser Private Network Access rules ([lan-mode § 11](./lan-mode.md#11-why-not-browser-p2p--webrtc-l3)).

## 13. References

- Source report: [`research-report.md`](../../research-report.md) (CodeShare pain points, OT vs CRDT, sandbox patterns, cost ranges).
- Decisions: [ADR-0001](../02-decisions/0001-frontend-delivery.md) · [ADR-0002](../02-decisions/0002-collaboration-engine.md) · [ADR-0003](../02-decisions/0003-backend-runtime.md) · [ADR-0004](../02-decisions/0004-persistence-and-infra.md) · [ADR-0005](../02-decisions/0005-execution-strategy.md) · [ADR-0006](../02-decisions/0006-deployment-topology.md) · [ADR-0007](../02-decisions/0007-lan-mode-transport.md).
- Vendor prices are **planning assumptions** and must be re-verified before spend: [costs § price verification](../03-operations/costs.md#8-price-verification).

# Feature Matrix and Prioritization

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Product
**Related:** [requirements](./requirements.md) · [roadmap](../04-delivery/roadmap.md) · [costs](../03-operations/costs.md)

The full product scope in [`research-report.md`](../../research-report.md) is preserved. Nothing is cut. What this document controls is **sequencing** and **which implementation tier** each feature ships in, driven by cost and evidence.

## 1. Full scope by priority

| # | Feature | Priority | Phase | Plan tier | Implementation note |
|---|---|---|---|---|---|
| 1 | Instant anonymous sessions | Must | 1 | Free | Signed anonymous identity; TTL |
| 2 | Real-time multi-user editing | Must | 1 | Free | Yjs gateway in the API process |
| 3 | Presence (cursor, selection, colors) | High | 1 | Free | Yjs awareness |
| 4 | Accounts / workspaces | Must | 1–2 | Free/Pro | Better Auth; claim flow |
| 5 | Multi-file projects | High | 2 | Free (limits) / Pro | PG metadata + CRDT per file |
| 6 | Chat | Medium | 2 | Free | Postgres + realtime channel |
| 7 | Comments / line annotations | Medium | 2 | Free | Anchor mapping; threads |
| 8 | Version history / snapshots / diffs | High | 2 | 7 days free / 90 days Pro | Compaction + named snapshots |
| 9 | Permissions and sharing (owner/editor/commenter/viewer) | Must | 2 | Free/Pro | RBAC; live enforcement |
| 10 | Templates and snippets | Medium | 1–2 | Free | Static bundle + personal templates |
| 11 | Code execution | Must | 3 | Free (WASM) / Pro (containers) | Tiered execution |
| 12 | Terminal / stdin over xterm.js | High | 3 | Pro | Same WS gateway |
| 13 | Formatting and linting | Medium | 3 | Free | Web workers |
| 14 | LSP / intellisense ("IDE mode") | Medium | 4 | Pro | Lazy-loaded Monaco + LSP service |
| 15 | GitHub import/export | High | 3 | Free (public) / Pro (private) | GitHub App |
| 16 | Search | Medium | 4 | Pro | Postgres FTS → engine on trigger |
| 17 | Notifications and webhooks | Medium | 4 | Free/Pro | In-app + email; signed hooks |
| 18 | Voice / video | Medium | 4 | Pro | JaaS embed → self-host SFU on trigger |
| 19 | Interview / teaching mode | Medium | 4 | Free/Pro | Layout, follow mode, replay |
| 20 | Accessibility and mobile | Must | 1–5 | All | WCAG 2.2 AA, responsive |
| 21 | Admin / moderation / audit | Lower (for launch) | 4–5 | Internal | Console + append-only audit |
| 22 | Billing and plans | Lower (for launch) | 4 | — | Stripe; entitlement service |
| 23 | Analytics dashboard | Lower | 5 | Internal | Self-hosted, privacy-first |
| 24 | Data export / deletion / compliance | High | 2 & 5 | All | Jobs + documented workflows |
| 25 | Offline editing and resync | High | 2 | Pro | Local CRDT persistence |
| 26 | **LAN mode (relay + leases)** | High | 2 | Free (self-hosted) / Pro (multi-site) | Transport profile, not a second engine |
| 27 | Multi-site LAN (one relay per site) | Medium | 3 | Team | Cloud bridges sites; no relay mesh |
| 28 | **Terminal CLI (`connect <file>`)** | High | 2 | Free | Go static binary; bind a local file to a session |
| 29 | CLI distribution (7 platforms, signed) | High | 2 | Free | GitHub Releases; no runtime, no package manager |
| 30 | CLI local `run` (streams into session) | Medium | 3 | Free | Local interpreter, not a sandbox |
| 31 | **Device pairing / `serve --lan` / offline host** | High | 2 | Free | Peer runs relay; leases online, PIN offline |
| 32 | **Premium gating (web + CLI)** | Must | 4 | — | Server-enforced entitlements, one contract |

Priority meanings: **Must** = beta blocker · **High** = GA blocker · **Medium** = full product · **Lower** = post-launch / business-driven.

## 2. MVP definition (public beta)

**In:** anonymous pads, realtime editing, presence, accounts, claim flow, single-file and small multi-file projects (≤ 20 files), templates, permissions (owner/editor/viewer + link modes), snapshots with 7-day history, basic chat, WASM execution for JS/TS (and 2 more languages), WASM-only run limits, accessibility baseline, data export (v1), abuse controls, **CLI (`connect`/`join`/`status`) for all 7 platforms**.

**Deliberately after beta:** private GitHub import, LSP/IDE mode, containers for free users, video, webhooks/public API, search, replay, billing (beta is free), Team plan, analytics dashboard, multi-site LAN (single-site relay ships in beta).

**Never cut, only sequenced:** every row in the table above.

## 3. Plan entitlements

Values are **provisional** and must pass the pricing test (A1) before billing ships.

| Entitlement | Free | Pro (≈ $8–12/mo) | Team (≈ $20–30/seat) |
|---|---|---|---|
| Anonymous sessions | Unlimited, 30-day TTL | Unlimited | Unlimited |
| Projects | 5 | Unlimited | Unlimited |
| Files per project | 20 | 200 | 500 |
| Concurrent editors / pad | 10 | 50 | 100 |
| History retention | 7 days | 90 days | 1 year / unlimited |
| Named snapshots | 5 | 100 | Unlimited |
| Execution | WASM only, 60 min/day | Containers + WASM, 300 min/mo | Containers, pooled seats × 300 min |
| Terminal / stdin | No | Yes | Yes |
| Private GitHub import | No | Yes | Yes |
| IDE mode (LSP) | No | Yes | Yes |
| Search | Current session only | All projects | All + team |
| Video | JaaS embed (25 MAU free) | Embedded, provider seat | Team room |
| Permissions | owner/editor/viewer | + commenter, password, expiry | + domain, SSO, audit export |
| LAN mode | 1 relay, 50 clients, 4 h max lease | Up to 4 relays, 8 h leases, QR + PIN | Multi-site, guest leases, site management |
| CLI | Full (`connect`, `join`, `status`, `relay`) | Same | Same |
| CLI `serve` / device pairing | 1 serve, 4 h lease, 25 peers | 4 serves, 8 h, 50 peers | 8 serves, guest leases, multi-site |
| CLI `watch` (multi-file) | No (1 file/process) | 50 files | 50 files |
| CLI `snapshot`/`diff`/`restore` | 5 snapshots, no diff/restore | Full | Full |
| CLI `export` | **Always** | **Always** | **Always** |
| Support | Community | Email | Priority + SLA |
| Ads | None | None | None |

Enforcement is server-side entitlement checks ([FR-BILL-01](./requirements.md#16-billing-and-plans-fr-bill)); UI hides nothing that the API would reject without explanation.

## 4. Deferral triggers (cost control without feature loss)

Each deferred heavy component has a **numeric trigger** that promotes it. This is the core of the lightweight strategy: buy the cheap implementation now, and only replace it when data says the cheap one is failing.

| Deferred component | Cheap implementation now | Promotion trigger | New component |
|---|---|---|---|
| Separate realtime service | Yjs gateway in API | > 60% gateway CPU at p95, or > 20k connections, or WS errors > 0.5% | Split gateway pods + Redis stream fan-out |
| Redis | Postgres `SKIP LOCKED` + in-process cache | p95 API > 300 ms due to DB contention, or queue depth > 1k | Managed Redis |
| Elasticsearch/Algolia | Postgres FTS | p95 search > 500 ms, or > 250k docs, or ranking complaints | Meilisearch → Elasticsearch |
| Kafka/queue service | Postgres job table + one worker | > 50k jobs/day or delayed jobs > 5 min | Managed queue (SQS/RabbitMQ) |
| Kubernetes | Docker Compose, 1–2 VMs | 2 consecutive months of capacity ceiling, or deploy risk incidents > 2 | Managed K8s or Nomad |
| Multi-region | Single region + CDN | p95 sync > 250 ms for > 15% of traffic, or compliance requirement | Region sharding by workspace |
| Hocuspocus/other server | Embedded Yjs sync module | Module extraction needed by team size or isolation requirement | Standalone sync service |
| Container execution | WASM in-browser for free tier | Container demand > 30% of runs, or language gap > 20% of run errors | Runner fleet (gVisor) |
| Self-hosted video | JaaS embed (free ≤ 25 MAU) | > 25 MAU or privacy requirement | SFU (Jitsi Videobridge) |
| Hosted auth | Better Auth self-hosted | SSO/enterprise demand, or auth incidents > 1/quarter | OIDC broker (Keycloak/managed) |
| Hosted LAN relays | Self-hosted relay (customer machine) | Classroom pilots > 100/mo or relay support load > 10% of tickets | Managed relay appliance (paid add-on) |
| Browser P2P document sync | LAN relay instead | Never for content; possible for presence-only | Re-evaluate only if PNA + per-frame authz become viable |
| Search for chat | None (session scroll) | Explicit demand | Extend FTS |
| Analytics SaaS | Self-hosted events table | Dashboard load > 2 s | ClickHouse (single node) |

## 5. Feature completeness guardrails

To be sure "lightweight" never becomes "less":

1. **No feature removed from [requirements](./requirements.md).** A deferral changes *when* and *how*, not *whether*.
2. **Every deferral has a trigger** in the table above and a metric in [observability](../03-operations/observability.md).
3. **Plan entitlements are product features.** Execution minutes, history windows, and editor caps are enforced and visible, not hidden.
4. **Feature parity review** at each phase exit: walk the report's feature list and mark shipped / scheduled / deferred-with-trigger. Any "missing" item blocks the exit.
5. **Upgrade path is architectural, not a rewrite.** The [overview](../01-architecture/overview.md) keeps module boundaries so deferrals are swaps.

## 6. Competitive gaps we intentionally address

| Gap in CodeShare-class tools | Our answer | Requirement |
|---|---|---|
| No code execution | Tiered sandbox + terminal | FR-RUN-01..06 |
| Hidden edit logs / recoverable deletions | Bounded, purgeable history; no raw log retention | FR-HIST-05..06 |
| No accounts/workspaces | Accounts + claim + projects | FR-PAD-04, FR-AUTH-03, FR-WS-01 |
| No multi-file | Project tree with per-file CRDT | FR-WS-01..03 |
| Weak sharing/permissions | Full role matrix + link modes | FR-PERM-01..06 |
| No collaboration extras | Chat, comments, presence, follow mode | FR-CHAT, FR-AWARE |
| Cloud-only: unusable on a flaky or blocked uplink | **LAN mode: same-protocol local relay, works through a WAN outage** | FR-LAN-01..14 |
| Browser-only collaboration | **CLI binds your local file; keep your own editor and toolchain** | FR-CLI-01..26 |
| Ad-supported instability | Paid plans, no ads, documented limits | FR-BILL, FR-PAD-03 |

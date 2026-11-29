# Glossary

**Status:** Living · `v0.1` · 2026-11-20

Shared vocabulary. If a term appears in two documents, it is defined here and linked.

## Product terms

| Term | Definition |
|---|---|
| **Pad** | An anonymous, link-shared session (workspace of kind `pad`). The fastest entry point; expires per TTL unless claimed. |
| **Workspace** | The tenancy root. Owns projects, members, roles, plan, and billing. Kinds: `personal`, `team`, `pad`. |
| **Project** | A collection of files/folders inside a workspace, with its own history and snapshots. |
| **File** | A text document (or folder) in a project's tree. Each text file has its own CRDT document. |
| **Claim** | Converting an anonymous pad into a persistent workspace under a signed-in account, preserving content and participants. |
| **Session** | A live collaborative editing period on a pad/workspace. Also used for auth sessions — always qualified ("auth session") in ambiguous contexts. |
| **Presence** | Ephemeral awareness data: cursor, selection, active file, typing indicator, color. Never persisted. |
| **Snapshot** | An immutable, full-state capture of a project's files at a point in time. Kinds: `auto`, `manual`, `pre_restore`, `import`, `export`. |
| **Restore** | Applying a snapshot's content to live state. Creates a **new** snapshot; never rewrites history. |
| **Compaction** | Rebuilding a document from its current state and discarding the raw update log, bounding storage and removing tombstones. |
| **Ghost history** | The CodeShare failure mode where deleted content remains recoverable from an edit log. Explicitly designed out. |
| **Entitlement** | A plan-granted capability or limit (e.g. 50 editors, 90-day history), resolved server-side. |
| **Tier (execution)** | `T0` browser WASM, `T1` gVisor container, `T2` dedicated runner pool. |
| **Run** | A single code execution request with its limits, output, and status. |
| **Share link** | A scoped capability URL granting a role on a workspace, optionally password-protected or expiring. |
| **Stage (S0–S4)** | Deployment topology stage: dev, beta, growth, scale, multi-region. |
| **LAN mode** | A transport profile that syncs participants on one local network through a small relay at LAN latency. Same protocol, same documents, no second engine. |
| **LAN relay** | The customer-hosted process that serves the app shell and a replica of the leased workspace. Semi-trusted, ephemeral, never the system of record. |
| **Lease** | A server-signed (Ed25519), role-scoped, expiring authorization for a LAN participant: workspace, doc list, role, optional PIN, `exp` ≤ 8 h. |
| **L0 / L1 / L2** | Loopback (multi-tab, `BroadcastChannel`), single-site relay, and multi-site relays bridged by the cloud. |
| **Sync-of-record** | The cloud copy that owns permissions, history, and compaction. A relay is a replica of it. |
| **Spill** | Optional, opt-in local persistence on a relay for WAN outages (≤ 1 GB, purged at session end, plaintext). |
| **guest lease** | A lease scoped to specific docs and a role, for people from another team; cannot enumerate the workspace. |

## CLI and pairing terms

| Term | Definition |
|---|---|
| **Binding** | Associating one local file with one collaborative document, so saves flow both ways. |
| **Echo loop** | The failure where a remote write triggers our own watcher, which uploads the change back. Prevented by three independent guards. |
| **Dirty hold** | Deliberately not writing a remote update to disk because the local file has bytes the user has not synced. |
| **Differential save** | Converting a whole-file save into insert/delete edits relative to `lastSyncedText`, so concurrent remote edits are never reverted. |
| **`serve`** | CLI command that hosts a session from this machine (LAN or offline). |
| **Device pairing** | Connecting to a teammate's machine that is running `serve`, authenticated by PIN or one-time token, with key pinning. |
| **Offline mode** | `serve --offline`: a new local session where the host machine is sole authority; publishable later. |
| **Host authority** | The state where the served machine, not the cloud, is the system of record. Always visible in the UI. |
| **Publication** | `codypaste publish`: promoting an offline session into a cloud workspace under the host's account. |
| **Entitlements** | The server-issued object describing what a plan may do; the only input clients use to gate UI, never to authorize. |
| **Fail closed** | Denying a gated action when entitlement state cannot be verified (e.g. stale cache offline). |

## Architecture terms

| Term | Definition |
|---|---|
| **CRDT** | Conflict-free Replicated Data Type. Updates merge deterministically in any order; used here via Yjs. |
| **OT** | Operational Transformation. Server-ordered intent transforms (Google Docs model). Evaluated and not chosen for v1. |
| **Y.Doc** | A Yjs document instance. One per text file on both client and server. |
| **Awareness** | Yjs protocol for ephemeral per-client state (presence). |
| **Sync gateway** | The WebSocket service that relays and persists document updates. Embedded in the API process at launch. |
| **Modular monolith** | One deployable with enforced internal module boundaries, not network-separated services. |
| **Update** | A binary Yjs changeset applied to a document. Idempotent, commutative. |
| **State vector** | A Yjs summary of what a replica has seen, used to request only missing updates. |
| **Doc epoch** | Server-side counter incremented on compaction/restore; tells clients a full resync is required. |
| **Epoch / seq** | Monotonic per-document counters for update ordering and snapshot boundaries. |
| **Job** | A unit of deferred work stored in Postgres and claimed with `SKIP LOCKED`. |
| **Trigger** | A numeric condition that promotes a deferred component (e.g. Redis, Meilisearch, K8s). |
| **Actor** | The resolved caller identity for a request: user, anonymous identity, staff, or system. |
| **assertAccess** | The single server-side authorization door; all routes use it. |
| **Object-level authorization** | Checking permission on the specific resource, not just the route or tenant. |
| **IDOR / BOLA** | Insecure Direct Object Reference / Broken Object Level Authorization; tested explicitly. |
| **gVisor (runsc)** | Userspace kernel providing strong isolation for untrusted containers on ordinary VMs. |
| **PNA** | Private Network Access; browser rules that restrict public pages from reaching private network addresses. The main reason the LAN relay serves its own app shell. |
| **mDNS** | Multicast DNS; how a relay advertises `codypaste.local` on a LAN (best-effort; browsers cannot browse it). |
| **WASM** | WebAssembly; used for in-browser execution (T0). |
| **SFU** | Selective Forwarding Unit for multi-party audio/video (Jitsi Videobridge). |
| **LSP** | Language Server Protocol; powers intellisense in IDE mode. |

## Operational terms

| Term | Definition |
|---|---|
| **SLI / SLO** | Service Level Indicator (measured) / Objective (target). See [observability](03-operations/observability.md#1-slis-and-slos). |
| **Error budget** | Allowed amount of SLO violation in a window; exhausting it pauses risky feature work on that path. |
| **RPO / RTO** | Recovery Point Objective (max tolerable data loss) / Recovery Time Objective (max tolerable downtime). |
| **PITR** | Point-in-time recovery for Postgres. |
| **Blue/green** | Two identical environments where traffic shifts between old and new; rollback is a switch. |
| **Expand/contract migration** | Add new schema alongside old, migrate readers/writers, then remove old in a later release. |
| **Kill switch** | A feature flag that disables a risky subsystem (e.g. T1+ execution) without a deploy. |
| **Degradation mode** | A documented reduced-capability state with user-visible copy. |
| **Synthetic probe** | Scripted user flow that verifies an SLO from outside. |
| **RUM** | Real User Monitoring; field performance data from browsers. |
| **DAU / MAU** | Daily / Monthly Active Users. Used in cost-per-1k-DAU targets. |
| **Unit economics** | Infra cost per active user, per session, and per run. |
| **Marginal cost** | Cost of one additional unit of usage (e.g. one WASM run). |

## Conventions

| Term | Definition |
|---|---|
| **P0/P1/P2** | Requirement priority: beta blocker / GA blocker / full product or triggered. |
| **FR-\* / NFR-\*** | Stable requirement IDs. Never renumber. |
| **ADR-nnnn** | Architecture Decision Record ID. Never renumber; supersede instead. |
| **Normative** | Content that implementations must follow exactly (schema, payloads, limits). |
| **Provisional** | Numbers or plans explicitly expected to change. |
| **Trigger-based scale-out** | Replacing a cheap implementation only when a measured condition is met. |

## Acronyms

ADR · API · ACL · BOLA · CDN · CRDT · CSRF · CSP · DAU · DSAR · E2EE · FTS · HMAC · IDOR · JWT · LAN · LSP · MAU · mDNS · NFR · OT · PITR · PNA · RBAC · RPO · RTO · RUM · SFU · SLI · SLO · SPA · SSO · TTL · WASM · WAF · WCAG · WS

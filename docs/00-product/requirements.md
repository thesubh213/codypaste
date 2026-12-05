# Requirements

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Product, Architecture
**Related:** [vision](./vision.md) · [feature matrix](./feature-matrix.md) · [architecture overview](../01-architecture/overview.md)

This document defines **what must be true** when CodyPaste is complete. Requirements use RFC 2119 language. Every requirement has a stable ID, a priority, and an acceptance criterion. Priority is:

- **P0** — required for public beta (Phase 1–2 exit)
- **P1** — required for GA (Phase 3–4)
- **P2** — required for full product (Phase 5) or triggered by a scale/business event

Phase assignments come from the [roadmap](../04-delivery/roadmap.md). The [feature matrix](./feature-matrix.md) maps requirements to plans.

---

## 1. Sessions and anonymous pads (FR-PAD)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-PAD-01 | A visitor MUST be able to create an anonymous session with no account, email, or CAPTCHA (except on abuse signals) and edit immediately. | P0 | New visitor `POST /v1/pads` → editable buffer in ≤ 5 s p95 on a 4G profile; no auth required |
| FR-PAD-02 | Every session MUST be reachable by a single unguessable share link. | P0 | Link contains a 128-bit random ID; sharing copies URL; permission `view`/`edit` selectable |
| FR-PAD-03 | A session MUST support at least one anonymous editor plus unlimited viewers under documented limits. | P0 | Anonymous edit capacity documented and enforced server-side; viewers do not consume editor seats |
| FR-PAD-04 | Anonymous sessions MUST persist for a documented TTL after last activity (default 30 days) and be claimable into an account. | P0 | TTL visible in UI; claim transfers content, owner, and history without data loss |
| FR-PAD-05 | Anonymous sessions MUST be recoverable after full page reload or reconnect without loss of acknowledged edits. | P0 | Kill network 30 s mid-edit; on reconnect buffer equals server state; zero acknowledged edits lost |
| FR-PAD-06 | Owners MUST be able to set an expiry, a password, or read-only mode on a session link. | P1 | Settings applied atomically; old links respect new policy immediately |
| FR-PAD-07 | Sessions MUST support a language and a template at creation. | P0 | `POST /v1/pads?language=ts&template=react-ts` returns initialized files |

## 2. Identity and accounts (FR-AUTH)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-AUTH-01 | Users MUST be able to register and sign in with email + password and at least one OAuth provider (GitHub and Google). | P0 | End-to-end auth flow passes; sessions are HTTP-only, SameSite cookies |
| FR-AUTH-02 | Anonymous users MUST be represented by signed, server-issued identities so that rate limits and abuse controls apply. | P0 | Identity is an opaque signed token; no PII attached; revocable |
| FR-AUTH-03 | A signed-in user MAY claim an anonymous pad they own or co-edit. | P0 | Claim requires proof of participation; content and permissions preserved |
| FR-AUTH-04 | Accounts MUST support profile settings, display name, avatar, and password reset. | P0 | Email verification and reset flows pass transactional tests |
| FR-AUTH-05 | Sessions MUST be revocable; users MUST see and be able to sign out active sessions. | P1 | Revocation invalidates refresh tokens within ≤ 5 s |
| FR-AUTH-06 | Organisations/teams MAY exist to group members and billing. | P2 | Team CRUD; membership roles; seat counting |
| FR-AUTH-07 | Enterprise SSO (SAML/OIDC) MAY be added without changing the authorization model. | P2 | Identity provider maps to a user + membership; RBAC unchanged |

## 3. Workspaces, projects, and files (FR-WS)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-WS-01 | A workspace MUST contain a project with a tree of files and folders. | P0 | Create/rename/move/delete file and folder; tree depth ≥ 8; path length ≥ 200 chars |
| FR-WS-02 | Each file MUST support a language, an encoding, and a line-ending policy. | P0 | Metadata persisted; editor honors it; CRLF/LF round-trip test |
| FR-WS-03 | Files MUST be collaboratively editable with per-file independent history. | P0 | Two clients edit different files concurrently without interference |
| FR-WS-04 | Owners MUST be able to upload binary assets with size quotas. | P1 | Upload ≤ 25 MB default; quota enforced; served via object storage signed URLs |
| FR-WS-05 | Users MUST be able to duplicate a workspace/project. | P1 | Duplicate is a new project with copied files and reset history owner |
| FR-WS-06 | The system MUST support at least 200 files per project and 2 MB of text per file by default. | P1 | Load test creates 200 files × 100 KB; sync stays within latency SLO |
| FR-WS-07 | Deleting a project MUST be recoverable for 7 days (soft delete) then permanently purged. | P1 | Trash view; restore; purge job verified by test |

## 4. Real-time collaboration (FR-COLLAB)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-COLLAB-01 | Concurrent edits from multiple clients MUST converge to identical content. | P0 | Fuzz: 10 clients × 10k random ops converge byte-identical |
| FR-COLLAB-02 | Local edits MUST apply optimistically with no perceptible input lag. | P0 | Keystroke-to-paint p99 < 16 ms locally; no blocking network call on keystroke |
| FR-COLLAB-03 | Remote edits MUST appear within the latency SLO (p99 < 150 ms in-region). | P0 | RUM + synthetic measurement; see [NFR-PERF-01](#5-performance-nfr-perf) |
| FR-COLLAB-04 | Collaboration MUST degrade gracefully: read/write during reconnection with eventual merge. | P0 | Offline edits reconcile on reconnect without duplication or loss |
| FR-COLLAB-05 | The system MUST support text, cursor position, and selection awareness per participant. | P0 | Presence ≤ 300 ms update; colored labels; disconnect removes presence ≤ 10 s |
| FR-COLLAB-06 | A session MUST tolerate 50 concurrent editors and 200 viewers on one document (plan limit: documented). | P1 | Load test at 50 editors; SLO held; hard cap enforced with clear error |
| FR-COLLAB-07 | The server MUST persist acknowledged operations durably and replay missed ops on reconnect. | P0 | Crash test: kill realtime process; zero acknowledged edits lost |
| FR-COLLAB-08 | Collaborative state MUST be scoped per file, isolating failure and memory. | P1 | One hot file does not degrade unrelated files in the same project |

## 5. Presence and awareness (FR-AWARE)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-AWARE-01 | Each participant MUST have a stable, distinct color and label for the session. | P0 | Color assigned deterministically per identity; contrast ≥ 4.5:1 |
| FR-AWARE-02 | Presence MUST include active file, cursor, and selection; typing-activity indicator SHOULD exist. | P0 | Presence payload versioned and documented in [api](../01-architecture/api.md) |
| FR-AWARE-03 | A participant list MUST show online/offline and last-seen. | P1 | Offline entries retained for session duration |
| FR-AWARE-04 | Follow mode MUST let a viewer follow a presenter's cursor/file. | P1 | Follower switches file automatically; easy exit; never traps the user |
| FR-AWARE-05 | Presence MUST be ephemeral and never used for analytics without consent. | P0 | No persistence of cursor streams; verified by schema and logs audit |

## 6. History, snapshots, and diffs (FR-HIST)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-HIST-01 | The system MUST create automatic snapshots at a documented cadence (e.g. every 60 s of activity and on session end). | P0 | Snapshot list shows timestamps and authors; restore reproduces exact content |
| FR-HIST-02 | Users MUST be able to create named snapshots manually. | P0 | Name + optional description; shown in history |
| FR-HIST-03 | Users MUST be able to view a line diff between any two snapshots and against current state. | P1 | Diff endpoint returns structured hunks; UI renders additions/deletions |
| FR-HIST-04 | Users MUST be able to restore a snapshot. | P0 | Restore creates a new snapshot (never rewrites history) and syncs live clients |
| FR-HIST-05 | History MUST be bounded by plan (e.g. free: 7 days; paid: 90 days/unlimited) and purgeable by the user. | P0 | Purge removes snapshots and CRDT state per retention policy; verified by test |
| FR-HIST-06 | Deleted text MUST NOT persist outside explicit snapshots; raw operation logs MUST be bounded and encrypted at rest. | P0 | "Delete means delete" test: content absent from DB dumps after purge window |
| FR-HIST-07 | Session replay MAY reconstruct edit order for teaching mode from snapshots + bounded ops. | P2 | Replay within bounds; disabled when history purged |

## 7. Permissions and sharing (FR-PERM)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-PERM-01 | Roles MUST be owner, editor, commenter, viewer, with least privilege enforced server-side on every route. | P0 | Authorization matrix test covers every endpoint × role |
| FR-PERM-02 | Owners MUST invite by link, by email, or by username, with an optional expiry. | P0 | Invites are single-use or link-scoped per setting; revocation immediate |
| FR-PERM-03 | Access changes MUST apply to live sessions within ≤ 2 s. | P0 | Downgraded editor loses write ability without reconnect; verified by integration test |
| FR-PERM-04 | Link sharing MUST support password protection and domain restriction (paid). | P1 | Password hashed (argon2id); domain allowlist per workspace |
| FR-PERM-05 | All privileged actions MUST be audited. | P0 | Audit record: actor, action, target, timestamp, IP hash (no raw IP retention) |
| FR-PERM-06 | Guests MUST be limited to invited resources; no directory enumeration. | P0 | Object-level authorization; IDOR test suite passes |

## 8. Chat, comments, and annotations (FR-CHAT)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-CHAT-01 | A session MUST include real-time text chat with history for the session duration. | P1 | Messages delivered ≤ 250 ms p95; reconnect replays missed messages |
| FR-CHAT-02 | Comments MUST anchor to a file and line range and survive edits via position mapping. | P1 | Anchor survives ±20 line insertion above; orphaned comments are visible and reattachable |
| FR-CHAT-03 | Comments MUST support threads, resolve/reopen, and mentions with notifications. | P1 | Resolution state persists; mention generates notification per [FR-NOTIF-01](#11-notifications-and-integrations-fr-notif) |
| FR-CHAT-04 | Chat and comments MUST be included in export and search per permissions. | P1 | Export JSON/Markdown includes threads; search respects ACL |
| FR-CHAT-05 | Moderation MUST support deleting messages and muting participants (owner/admin). | P1 | Actions audited; deleted message replaced with tombstone label |

## 9. Voice and video (FR-AV)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-AV-01 | A session MAY include an optional voice/video room embedded in the workspace. | P2 | Join/leave ≤ 2 s; no account required for anonymous sessions |
| FR-AV-02 | Media MUST be permission-gated by session role and never recorded by default. | P1 (policy) | Room token requires edit/view role; recording is explicit and consented |
| FR-AV-03 | The integration MUST be replaceable (self-hosted SFU vs. vendor) behind one interface. | P2 | Provider switch requires no product code change beyond adapter |
| FR-AV-04 | Bandwidth MUST adapt to poor networks; audio-only fallback MUST exist. | P2 | 3G profile test: audio works, video disabled automatically |

## 10. Execution and terminal (FR-RUN, FR-TERM)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-RUN-01 | Users MUST be able to run code for supported languages and see stdout/stderr. | P0 (WASM tier) / P1 (containers) | Run button produces output ≤ 3 s p95 for small programs |
| FR-RUN-02 | Execution MUST be isolated: no network egress, no host filesystem, CPU/memory/time quotas. | P0 | Escape test suite fails to break out; egress blocked; timeouts enforced |
| FR-RUN-03 | Output MUST stream incrementally and be retained per plan for replay. | P1 | Terminal streams chunks ≤ 200 ms after process write |
| FR-RUN-04 | Execution MUST be rate-limited per identity and plan, with queueing and clear errors. | P0 | Quota returns 429 with reset time; queue depth alert |
| FR-RUN-05 | Supported languages MUST be documented with versions and limits. | P0 | Matrix in [execution](../01-architecture/execution.md#2-supported-runtimes-v1); tests per language |
| FR-RUN-06 | Users MUST be able to pass stdin interactively for supported runtimes. | P2 | xterm.js stdin round-trip test |
| FR-TERM-01 | A terminal pane MUST attach to an execution session and support resize, copy, and clear. | P1 | xterm.js attach; ANSI colors; resize propagates |
| FR-TERM-02 | Terminal sessions MUST end when the run ends or after an idle timeout. | P0 | Idle kill ≤ 5 min; no orphan processes |
| FR-TERM-03 | Terminal I/O MUST be multiplexed over the same authenticated WebSocket gateway. | P0 | No unauthenticated port exposed; per-run channel authorization |

## 11. Notifications and integrations (FR-NOTIF)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-NOTIF-01 | In-app notifications MUST cover invites, mentions, comments, and share changes. | P1 | Delivered ≤ 2 s online; unread counts consistent |
| FR-NOTIF-02 | Email notifications MUST be opt-in per category, with digest and unsubscribe. | P1 | One-click unsubscribe; bounce handling; no email to anonymous users |
| FR-NOTIF-03 | A REST webhook MAY notify external systems on session/workspace events. | P2 | Signed payloads (HMAC), retries with backoff, delivery log |
| FR-NOTIF-04 | A public read/write API MAY exist for integrations with scoped tokens. | P2 | Token scopes, rotation, audit |

## 12. Git, import, and export (FR-GIT)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-GIT-01 | Users MUST be able to import a public GitHub repository (branch/tag) into a project. | P1 | Import ≤ 30 s for 500 files; size and file-count limits enforced |
| FR-GIT-02 | Users MAY connect a GitHub App for private repositories with minimal scopes. | P1 | Installation flow; token stored encrypted; revocation |
| FR-GIT-03 | Users SHOULD be able to export a project as a ZIP or commit back to a branch. | P1 | ZIP includes manifest; commit creates branch, never force-push |
| FR-GIT-04 | Import/export MUST be idempotent and resumable on failure. | P1 | Retry resumes without duplicate files; checksum manifest |
| FR-GIT-05 | Export MUST be usable without an account via a read-only link (paid/limited). | P2 | Signed URL expiry; rate limited |

## 13. Templates and snippets (FR-TPL)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-TPL-01 | The product MUST ship starter templates per language/framework. | P0 | ≥ 10 templates at beta: plain JS/TS, React (Vite), Python, Go, Java, C++, HTML/CSS, SQL, bash, pseudocode |
| FR-TPL-02 | Users MUST be able to save a project as a personal template and create from it. | P1 | Template store; create-from-template yields fresh history |
| FR-TPL-03 | A public snippet library MAY be curated with moderation. | P2 | Report/hide; nothing public without review |

## 14. Language tooling (FR-TOOL)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-TOOL-01 | The editor MUST support syntax highlighting for all supported languages. | P0 | Highlighting verified per language in smoke tests |
| FR-TOOL-02 | Users MUST be able to format a file on demand for supported languages (Prettier-based web worker). | P1 | Format ≤ 300 ms for 100 KB file; undoable |
| FR-TOOL-03 | Linting diagnostics SHOULD appear inline for JavaScript/TypeScript (web worker) and MAY for server LSP. | P1 | Diagnostics ≤ 1 s debounce; no main-thread blocking |
| FR-TOOL-04 | Full LSP/intellisense MAY be available in IDE mode via an isolated LSP service. | P2 | Language server crashes are contained; quota per user |
| FR-TOOL-05 | Formatting and linting MUST NOT transmit file content to third parties. | P0 | Runs locally or on owned infrastructure; verified by network audit |

## 15. Search (FR-SEARCH)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-SEARCH-01 | Users MUST be able to full-text search their own accessible files/projects. | P1 | Postgres FTS; p95 ≤ 300 ms for 100k documents per user |
| FR-SEARCH-02 | Search MUST enforce ACLs and never leak titles/content across tenants. | P0 | Cross-tenant search test suite |
| FR-SEARCH-03 | Searching inside a session (files + chat + comments) SHOULD be available. | P1 | Scoped to session; respects viewer role |
| FR-SEARCH-04 | A dedicated search engine MAY replace Postgres FTS when measured triggers are met. | P2 | Trigger documented in [stack](../01-architecture/stack.md#7-trigger-based-scale-out) |

## 16. Billing and plans (FR-BILL)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-BILL-01 | Free, Pro, and Team plans MUST exist with documented entitlements. | P1 | Entitlement table in [feature matrix](./feature-matrix.md#3-plan-entitlements) enforced server-side |
| FR-BILL-02 | Payments MUST be handled by a PCI-compliant provider (Stripe); no card data touches CodyPaste. | P1 | Webhook signature verification; idempotent reconciliation |
| FR-BILL-03 | Upgrades/downgrades MUST apply entitlements within ≤ 30 s and never delete data. | P1 | Downgrade keeps data read-only over limits |
| FR-BILL-04 | Invoices, receipts, and VAT/tax fields MUST be available to the payer. | P2 | Provider-hosted portal |
| FR-BILL-05 | Usage-based execution minutes MUST be metered with visible balance and hard stops. | P1 | Meter accurate within 2%; stop at 0 balance with warning |

## 17. Admin, moderation, and audit (FR-ADMIN)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-ADMIN-01 | Staff MUST have a moderation console for reported content and abusive sessions. | P1 | Quarantine/disable session; appeal note; audited |
| FR-ADMIN-02 | Abuse controls MUST include rate limits, IP/identity reputation, and optional CAPTCHA. | P0 | 429s and challenge flow tested under load |
| FR-ADMIN-03 | Immutable audit logs MUST record privileged actions and admin access. | P1 | Append-only table; retention ≥ 1 year; export |
| FR-ADMIN-04 | Tenant admins (Team plan) MUST manage members, roles, and SSO. | P2 | Role changes propagate ≤ 2 s |
| FR-ADMIN-05 | The platform MUST provide analytics dashboards (sessions, runs, retention) to staff. | P2 | Dashboards documented in [observability](../03-operations/observability.md) |

## 18. Data controls and privacy (FR-DATA)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-DATA-01 | Users MUST be able to export all their data (JSON + files). | P1 | Export job completes; includes workspaces, snapshots, comments |
| FR-DATA-02 | Users MUST be able to permanently delete their account and data. | P1 | Cascade delete; backups age out ≤ 30 days; confirmation + grace period |
| FR-DATA-03 | A retention policy MUST be documented and enforced by scheduled jobs. | P0 | Abandoned anonymous pads purged per TTL; tested |
| FR-DATA-04 | Privacy policy and terms MUST cover minors/education use and GDPR/CCPA rights. | P1 | Legal review; DSAR workflow documented |
| FR-DATA-05 | Analytics MUST be privacy-preserving (no content, no third-party pixel tracking). | P0 | Event schema reviewed; self-hosted analytics |

## 19. Accessibility and compatibility (FR-A11Y)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-A11Y-01 | Core flows MUST meet WCAG 2.2 AA. | P1 | Automated axe checks + manual audit; zero critical violations |
| FR-A11Y-02 | All core actions MUST be keyboard reachable with visible focus. | P1 | Keyboard-only test script completes create → edit → share → run |
| FR-A11Y-03 | The UI MUST respect reduced motion and high-contrast preferences. | P1 | `prefers-reduced-motion` honored; contrast tokens tested |
| FR-A11Y-04 | The product MUST work on current Chrome, Edge, Firefox, Safari (desktop) and iOS/Android browsers with documented limits. | P1 | Browser matrix in [frontend](../01-architecture/frontend.md#9-browser-support) |
| FR-A11Y-05 | Screen readers MUST announce presence, comments, and run output changes without flooding. | P2 | Live-region policy documented; manual NVDA/VoiceOver pass |

## 20. Interview and teaching mode (FR-MODE)

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-MODE-01 | A presenter MUST be able to open a problem statement and a scratch file in a focused layout. | P1 | Mode toggle; layout persists per session |
| FR-MODE-02 | Viewers MUST be able to follow the presenter's cursor and active file. | P1 | Follow toggle; 300 ms max lag |
| FR-MODE-03 | A session MAY record a replay (edits + chat + run output) for later review. | P2 | Replay generated from snapshots; consent; purgable |
| FR-MODE-04 | Private problem statements MUST be visible only to permitted roles. | P1 | Viewer cannot fetch hidden files by ID; IDOR tests |

## 21. LAN mode and local collaboration (FR-LAN)

LAN mode is a transport profile of the same sync protocol, not a separate engine ([lan-mode](../01-architecture/lan-mode.md), [ADR-0007](../02-decisions/0007-lan-mode-transport.md)). Authority is delegated by server-signed leases.

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-LAN-01 | A session owner MUST be able to start a LAN relay and invite participants on the same network with a LAN URL or QR code. | P1 | Relay starts with one command; a non-engineer joins from the printed instructions in ≤ 2 min |
| FR-LAN-02 | LAN participants MUST edit with LAN-class latency without a WAN round-trip on the hot path. | P1 | p99 ≤ 20 ms with 50 clients and 20 docs ([NFR-PERF-09](#5-performance-nfr-perf)) |
| FR-LAN-03 | A LAN session MUST keep working through a WAN outage for the lease duration. | P1 | 10-min partition: editing continues; zero acknowledged edits lost on reconnect |
| FR-LAN-04 | Joining a LAN session MUST NOT require an account. | P1 | Login page never appears; guest leases work |
| FR-LAN-05 | Every LAN participant MUST present a server-signed, role-scoped, expiring lease. | P0 | Relay rejects unsigned/expired/wrong-scope leases; role enforced per frame |
| FR-LAN-06 | LAN mode MUST NOT grant more access than the participant's cloud role. | P0 | Guest lease cannot enumerate workspace or read unlisted files; IDOR tests |
| FR-LAN-07 | The relay MUST serve the app shell so LAN traffic is same-origin. | P0 | No public→private cross-origin request path exists |
| FR-LAN-08 | The relay MUST sync with the cloud when connectivity exists, and the cloud MUST remain the system of record. | P0 | Upstream lag ≤ 2 s p95; conflicts merge via CRDT; no duplicate docs |
| FR-LAN-09 | An owner MUST be able to end a LAN session and revoke all its leases. | P1 | Online revoke ≤ 5 s; offline bounded by lease expiry |
| FR-LAN-10 | LAN mode SHOULD support multi-site (L2): one relay per site, cloud bridges. | P2 | Two-site concurrent edit converges identically |
| FR-LAN-11 | Lease expiry MUST be enforced offline by the relay. | P0 | Expired lease refused; open sessions close at `exp` |
| FR-LAN-12 | LAN sessions MUST be visibly labeled with site, role, expiry, and transport security state. | P1 | Badge + `/relay-info` panel; TLS state never implied if absent |
| FR-LAN-13 | A relay MUST refuse to run with an incompatible app/protocol version and print an actionable error. | P1 | Version-skew test yields guidance, not a blank page |
| FR-LAN-14 | LAN mode MUST work without VPN, DNS, or internet routing (L2 segment only). | P1 | Test on an isolated switch with no uplink |

## 22. CLI and local development (FR-CLI)

The CLI binds a local file to a live session so developers keep their own editor ([cli spec](../06-cli/spec.md), [ADR-0008](../02-decisions/0008-cli-runtime.md)).

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-CLI-01 | The CLI MUST bind a local file to a collaborative document, syncing saves both directions. | P1 | `connect <file>`; every editor save syncs exactly once across the editor matrix |
| FR-CLI-02 | Remote edits MUST NOT cause an echo loop back to the server. | P0 | Zero re-upload after a remote write; verified by event counting |
| FR-CLI-03 | A remote update MUST NEVER overwrite local bytes the user has not seen synced. | P0 | Dirty file + remote update ⇒ held, warned, applied after save |
| FR-CLI-04 | File writes MUST be atomic; no partially written files, ever. | P0 | SIGINT mid-write leaves the original or the new content, never a fragment |
| FR-CLI-05 | Line endings, trailing newline, and file mode MUST round-trip unchanged. | P1 | CRLF and no-final-newline fixtures byte-identical after two-way sync |
| FR-CLI-06 | The CLI MUST work without an account; `auth login` MAY upgrade the session. | P1 | `connect` succeeds anonymously; claim works |
| FR-CLI-07 | The CLI MUST support display-only mode that never writes to disk. | P1 | `join <url>` with no `--file` prints edits, writes nothing |
| FR-CLI-08 | Simultaneous CLI and browser editors MUST converge identically to browser-only. | P0 | 3 CLI + 2 browser clients byte-identical |
| FR-CLI-09 | A local save MUST be transmitted as a differential edit, not a whole-file replacement. | P0 | Concurrent remote edit is not reverted by a stale save |
| FR-CLI-10 | The CLI MUST reconnect indefinitely with backoff and merge offline edits. | P1 | 10-min offline; zero duplication, zero loss |
| FR-CLI-11 | Files larger than the limit MUST be refused with a clear error, never truncated. | P0 | 2 MB accepted; 2 MB + 1 byte exits 7 |
| FR-CLI-12 | UTF-8 and UTF-16 LE/BE text MUST sync; binary files MUST be refused with a named-format, actionable message. | P1 | UTF-16 round-trips byte-identically; a PNG exits 7 and suggests display mode |
| FR-CLI-13 | `--json` MUST emit a versioned, stable schema on stdout with logs on stderr. | P1 | Snapshot test; no ANSI, no prompts when not a TTY |
| FR-CLI-14 | Exit codes MUST be stable and documented. | P1 | Script branches on codes, not text ([spec § 9](../06-cli/spec.md#9-exit-codes)) |
| FR-CLI-15 | The CLI MUST respect `NO_COLOR`, `TERM=dumb`, and non-TTY output. | P1 | No escape sequences in piped output |
| FR-CLI-16 | Credentials MUST live in the OS keychain where available, never in the repo or shell history. | P0 | Token absent from `--json`, logs, and process args |
| FR-CLI-17 | Transport MUST be TLS; plaintext only for localhost with an explicit flag. | P0 | Certificate errors are fatal; no skip-verify flag exists |
| FR-CLI-18 | A single static binary MUST run on glibc and musl Linux without a package manager. | P0 | Runs on Alpine and Debian slim in CI; `ldd` says static |
| FR-CLI-19 | Binaries MUST be published for Linux amd64/arm64/arm, Windows amd64/arm64, macOS amd64/arm64. | P1 | All 7 artifacts built and smoke-tested per release |
| FR-CLI-20 | Every release MUST publish SHA-256 checksums and an Ed25519 signature. | P0 | Fresh container verifies using only published artifacts |
| FR-CLI-21 | Self-update MUST verify the signature and MUST fail closed. | P0 | Tampered artifact refused; original binary untouched |
| FR-CLI-22 | The CLI MUST negotiate protocol version and refuse on incompatibility. | P1 | Mismatch exits 8 with an upgrade hint |
| FR-CLI-23 | `codypaste relay` MUST run the LAN relay from the same binary. | P1 | Relay starts, prints QR, enforces leases ([FR-LAN-05](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)) |
| FR-CLI-24 | `codypaste run` MUST stream local execution output into the session. | P2 | Collaborators see output in the run panel |
| FR-CLI-25 | The CLI MUST NOT require Docker, a runtime, or admin rights to run. | P0 | Works as an unprivileged user on a bare system |
| FR-CLI-26 | Anonymous aggregate telemetry MUST be opt-out via `CODYPASTE_TELEMETRY=off`. | P1 | No network calls when disabled |

## 23. Device pairing and hosting (FR-DEV)

Device-to-device collaboration, bounded by [ADR-0009](../02-decisions/0009-device-pairing.md). "Device mode" means a peer runs the relay — never browser P2P.

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-DEV-01 | A user MUST be able to host a session for peers on the same network with one command. | P1 | `serve --lan` prints join URL + QR; peer joins in ≤ 2 min |
| FR-DEV-02 | A peer MUST be able to connect to a paired device by name. | P1 | `connect --device <name> --file <path>` syncs both ways |
| FR-DEV-03 | `serve` MUST bind to private interfaces only by default. | P0 | Public bind refused without explicit override + warning |
| FR-DEV-04 | Pairing MUST require a PIN or a one-time token. | P0 | Joining without a valid PIN/token fails; exit 10 |
| FR-DEV-05 | PIN attempts MUST be rate-limited and locked out. | P0 | 5 attempts/min then 10-min lockout |
| FR-DEV-06 | Device identity keys MUST be pinned; a change MUST force re-pairing. | P0 | Changed key triggers loud re-pair, never silent trust |
| FR-DEV-07 | Offline hosting MUST create a new local session, never expose cloud content. | P0 | `serve --offline` session has no cloud documents |
| FR-DEV-08 | Offline mode MUST be visibly labeled to every participant at all times. | P0 | `OFFLINE · host authority` in status and peer UI |
| FR-DEV-09 | An offline session MUST be publishable to the cloud as an explicit action. | P1 | `publish` produces byte-identical cloud content |
| FR-DEV-10 | Online device sessions MUST use server-signed leases, not PIN-only auth. | P0 | Lease present and verified in online mode |
| FR-DEV-11 | Peers per serve MUST be capped and enforced by the relay. | P1 | 51st peer rejected with a clear message |
| FR-DEV-12 | Host death MUST NOT silently lose data: spill recovers, or peers are told. | P0 | `kill -9` with spill recovers; without, explicit failure notice |
| FR-DEV-13 | Pairing tokens MUST be single-use and expire in ≤ 10 minutes. | P0 | Reuse and expiry both rejected |
| FR-DEV-14 | Concurrent/simultaneous modes MUST NOT mix (offline ≠ joined cloud session). | P0 | Attempt to mix exits with a clear error |

## 24. Entitlements and gating (FR-GATE)

Premium gating, specified once in [entitlements](../00-product/entitlements.md) and enforced by the server on both surfaces.

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-GATE-01 | Every paid action MUST be enforced server-side; client checks are advisory. | P0 | Forged client yields 403, no side effect |
| FR-GATE-02 | Web and CLI MUST receive the same entitlements object. | P0 | Contract test compares both surfaces |
| FR-GATE-03 | Unknown feature keys MUST deny; unknown limits MUST be most restrictive. | P0 | Adding a key never grants access |
| FR-GATE-04 | Downgrade MUST make over-limit content read-only, never delete. | P0 | Data intact; writes blocked |
| FR-GATE-05 | Data export MUST never be gated on any plan. | P0 | `export` works on free and post-downgrade |
| FR-GATE-06 | Accessibility and security behaviors MUST never be gated. | P0 | `--no-color`, keychain, TLS on free |
| FR-GATE-07 | The CLI MUST exit 9 on a paywall with an upgrade URL. | P1 | Distinguishable from generic error |
| FR-GATE-08 | Entitlement cache older than 24 h MUST fail closed offline. | P0 | Stale-cache test exits 9 |
| FR-GATE-09 | Gated flags MUST NOT be silently ignored. | P1 | Warn and stop; no partial behavior |
| FR-GATE-10 | At most one upgrade prompt per session; suppressed by `--quiet`. | P1 | No nagging |
| FR-GATE-11 | Entitlement changes MUST apply within ≤ 30 s. | P1 | Measured propagation |
| FR-GATE-12 | Marketing, web, and CLI MUST derive limits from one committed table. | P1 | CI fails on disagreement |

---

## 5. Performance (NFR-PERF)

| ID | Requirement | Target | Measurement |
|---|---|---|---|
| NFR-PERF-01 | Remote edit propagation p99, in-region | < 150 ms | Synthetic two-client probe + RUM |
| NFR-PERF-02 | p50 remote propagation | < 60 ms | Same |
| NFR-PERF-03 | Editor session join (snapshot + socket) p95 | < 1.5 s | OpenTelemetry span |
| NFR-PERF-04 | Initial JS bundle (anonymous editor), gzip | < 150 KB | CI bundle budget |
| NFR-PERF-05 | Lighthouse LCP (editor route, 4G profile) p75 | < 2.5 s | CI + weekly field data |
| NFR-PERF-06 | Keystroke-to-paint local | p99 < 16 ms | Firefox/Chrome RUM |
| NFR-PERF-07 | Memory per 1 MB document in gateway | < 12 MB | Soak test |
| NFR-PERF-08 | Snapshot creation p95 for 2 MB project | < 2 s | Service metric |
| NFR-PERF-09 | LAN edit propagation p99 (wired / Wi-Fi 5) | < 15 ms / < 25 ms | Relay RTT probe + synthetic peers |
| NFR-PERF-10 | LAN join (app shell + snapshot) p95 | < 800 ms | Relay metric |
| NFR-PERF-11 | CLI binary size, uncompressed | ≤ 16 MB | CI assertion per artifact |
| NFR-PERF-12 | CLI cold start (`version`) | ≤ 10 ms | Benchmark on CI runner |
| NFR-PERF-13 | CLI save → sync round trip p95 | ≤ 250 ms in-region | Instrumented test |
| NFR-PERF-14 | CLI idle CPU while watching | < 1% | 10-min measurement |

## 5.1 CLI and distribution (NFR-CLI)

| ID | Requirement | Target |
|---|---|---|
| NFR-CLI-01 | Binary size, uncompressed, every target | ≤ 16 MB |
| NFR-CLI-02 | Cold start (`version`) | ≤ 10 ms |
| NFR-CLI-03 | Idle CPU while watching a file | < 1% |
| NFR-CLI-04 | Distribution cost | $0 marginal |

## 6. Scale and capacity (NFR-SCALE)

| ID | Requirement | Target |
|---|---|---|
| NFR-SCALE-01 | Concurrent realtime connections supported by the v1 topology | 5,000 baseline, 20,000 with added gateway replicas |
| NFR-SCALE-02 | Active documents per process | ≤ 2,000 with 1 MB documents at 60% memory headroom |
| NFR-SCALE-03 | API throughput per replica | ≥ 800 rps for CRUD routes at p99 < 200 ms |
| NFR-SCALE-04 | Execution concurrency | 20 containers / 500 WASM sessions default; autoscaled |
| NFR-SCALE-05 | Database growth per 10k MAU | ≤ 40 GB/month at default quotas (tested by projection) |
| NFR-SCALE-06 | Horizontal scaling MUST be possible without redesign at each documented trigger | See [stack triggers](../01-architecture/stack.md#7-trigger-based-scale-out) |

## 7. Reliability and durability (NFR-REL)

| ID | Requirement | Target |
|---|---|---|
| NFR-REL-01 | Availability (editor + sync), monthly | 99.9% (SLO-02) |
| NFR-REL-02 | Acknowledged edits lost | 0 |
| NFR-REL-03 | RPO for user content | ≤ 5 min (continuous archiving) |
| NFR-REL-04 | RTO for editor service | ≤ 1 h warm standby; ≤ 4 h restore from backup |
| NFR-REL-05 | Execution jobs crash-contained | One job failure cannot affect other jobs or the gateway |
| NFR-REL-06 | Graceful degradation | Editor/sync degrade before auth/history; documented in [deployment](../03-operations/deployment.md#9-degradation-modes) |

## 8. Security (NFR-SEC)

| ID | Requirement | Target |
|---|---|---|
| NFR-SEC-01 | All traffic | TLS 1.3 preferred, 1.2 minimum; HSTS |
| NFR-SEC-02 | Secrets | Never in source; encrypted at rest; rotation runbook |
| NFR-SEC-03 | Auth tokens | HTTP-only cookies, CSRF protection, rotation, revocation ≤ 5 s |
| NFR-SEC-04 | Authorization | Server-side on every object; IDOR/BOLA test suite in CI |
| NFR-SEC-05 | Untrusted code | No network egress, no host disk, kernel isolation (gVisor/VM) for containers |
| NFR-SEC-06 | Dependencies | Automated audit; high/critical patched ≤ 7 days |
| NFR-SEC-07 | Data at rest | Encrypted volumes; object storage SSE |
| NFR-SEC-08 | Abuse | Rate limits per identity/IP; CAPTCHA escalation; WAF at edge |
| NFR-SEC-09 | Security headers | CSP (no unsafe-inline), frame-ancestors allowlist, no third-party scripts on editor |
| NFR-SEC-10 | LAN relay | Server-signed role-scoped leases only, ≤ 8 h expiry, offline signature verification, same-origin app shell, optional TLS, no credential beyond a scoped machine token |
| NFR-SEC-11 | LAN transport honesty | Plaintext LAN transport MUST be labeled in-product; TLS state MUST never be implied when absent |

## 9. Privacy and compliance (NFR-PRIV)

| ID | Requirement | Target |
|---|---|---|
| NFR-PRIV-01 | Data minimization | No content in logs; telemetry without file text by default |
| NFR-PRIV-02 | Data subject rights | Export and deletion workflows documented and tested |
| NFR-PRIV-03 | Retention | Anonymous pad TTL default 30 days; snapshot retention by plan |
| NFR-PRIV-04 | Minors | Education-safe defaults; no ad tracking; COPPA-aware consent |
| NFR-PRIV-05 | Regional | Data residency documented; single-region initially with disclosure |
| NFR-PRIV-06 | Sub-processors | Registry maintained; DPAs before GA |

## 10. Cost and operability (NFR-COST, NFR-MAINT)

| ID | Requirement | Target |
|---|---|---|
| NFR-COST-01 | Infra cost per 1k DAU (beta) | ≤ $80/mo |
| NFR-COST-02 | Infra cost per 1k DAU (growth) | ≤ $40/mo |
| NFR-COST-03 | Free-tier execution marginal cost | ≤ $0.002 per run average |
| NFR-COST-04 | Fixed monthly floor before beta | ≤ $90/mo |
| NFR-COST-05 | CLI distribution cost | $0 marginal (GitHub Releases + static CDN) |
| NFR-MAINT-01 | Module boundaries | Enforced imports; no cross-module table access |
| NFR-MAINT-02 | Deploy | One command per environment; rollback < 5 min |
| NFR-MAINT-03 | Dependency upgrades | At most one major framework upgrade per phase |
| NFR-MAINT-04 | On-call load | ≤ 2 pages/week per engineer at beta |

---

## Traceability

- Product scope and priorities: [feature matrix](./feature-matrix.md)
- Architecture decisions that satisfy these requirements: [ADR index](../02-decisions/README.md)
- Verification methods: [testing](../03-operations/testing.md)
- Operational commitments: [observability](../03-operations/observability.md#1-slis-and-slos)
- Accounts, keys, and provisioning: [build/provisioning](../05-build/provisioning.md)
- Terminal client: [cli/spec](../06-cli/spec.md) · [cli/distribution](../06-cli/distribution.md)

**Open questions**

1. Anonymous editor capacity per pad: 50 editors is generous; validate against abuse and cost. → Phase 1 load test.
2. Free-tier history window: 7 days vs 30 days. → Pricing test (A1).
3. Default anonymous pad TTL: 30 days vs 90 days. → Privacy review.
4. Team/organisation model timing: needed earlier if B2B education pilots appear.

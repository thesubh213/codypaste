# Delivery Roadmap

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Product, Engineering
**Related:** [vision](../00-product/vision.md) · [feature matrix](../00-product/feature-matrix.md) · [requirements](../00-product/requirements.md) · [risks](./risks.md)

Phase-based, not date-based. A phase ends when its **exit criteria** are demonstrated, not when a calendar says so. Durations are order-of-magnitude estimates for a 2–4 engineer team and are deliberately coarse.

## 1. Phase overview

| Phase | Theme | Scope | Rough duration | Exit signal |
|---|---|---|---|---|
| **0** | Foundation | Docs, repo, CI, design tokens, auth skeleton, Compose dev | 2–4 weeks | One-command dev + CI green |
| **1** | Core collaboration | Anonymous pads, Yjs sync, CodeMirror, presence, accounts, claim, templates (min), WASM JS run | 6–10 weeks | Public beta: two strangers edit a shared link reliably |
| **2** | Persistence & trust | Multi-file projects, snapshots, diffs, permissions, offline, export v1, history retention | 6–10 weeks | Users can safely keep and share work |
| **3** | Execution & tools | WASM expansion (Python/SQL/HTML), gVisor T1, terminal, formatting/linting, GitHub import | 8–12 weeks | "Run" is a dependable differentiator |
| **4** | Collaboration & business | Comments, chat polish, interview/teaching mode, video, notifications, Stripe, admin, search | 8–12 weeks | GA-ready product with a business model |
| **5** | Scale & polish | Load tuning, multi-region if triggered, audit, analytics, accessibility hardening | Ongoing | 99.95% and unit-cost targets met |

The report's estimate of 12–18 months to full release with 6–8 engineers is consistent with these phases done sequentially with a larger team. With 2–4 engineers, the same scope is a longer calendar — which is exactly why the architecture defers cost, not scope.

## 2. Phase 0 — Foundation

**Build**

- Docs baseline approved; ADRs 0001–0006 accepted.
- Repo layout: `apps/web`, `apps/api`, `packages/contracts`, `packages/collab-testkit`.
- Docker Compose: Postgres, Mailpit; `pnpm dev` runs web + api.
- CI: lint, typecheck, unit, integration, bundle budgets, axe smoke.
- Design tokens + 8 primitives (Button, Input, Dialog, Menu, Toast, Tabs, Tooltip, EmptyState) with a11y tests.
- Auth skeleton: Better Auth wired, session cookie, anonymous identity issuance.
- Observability skeleton: Pino, OTel, `/healthz`, `/readyz`, Sentry.

**Exit criteria**

1. A new engineer runs the product locally from the README in ≤ 30 minutes.
2. CI is green on a PR that touches web + api.
3. Anonymous identity is issued and rate-limited; no PII stored.
4. Deploy of a hello-world app to a fresh VM from the runbook in ≤ 30 minutes.

## 3. Phase 1 — Core collaboration (public beta)

**Build**

- `POST /v1/pads`, share links, pad TTL, language/template at creation ([FR-PAD-01..03, 07](../00-product/requirements.md#1-sessions-and-anonymous-pads-fr-pad)).
- Yjs gateway embedded in the API; binary protocol; ack semantics; persistence batching ([FR-COLLAB-01..04, 07](../00-product/requirements.md#4-real-time-collaboration-fr-collab)).
- CodeMirror 6 with lazy language packs for JS, TS, Python, HTML/CSS, JSON, Markdown, SQL.
- Presence: cursors, selections, colors, participant list ([FR-AWARE-01..03](../00-product/requirements.md#5-presence-and-awareness-fr-aware)).
- Accounts: email/password, GitHub + Google OAuth, claim flow ([FR-AUTH-01..04](../00-product/requirements.md#2-identity-and-accounts-fr-auth)).
- Minimal templates (10) and "new from template".
- T0 WASM execution for JS/TS with output pane ([FR-RUN-01 partially](../00-product/requirements.md#10-execution-and-terminal-fr-run-fr-term)).
- **L0 loopback** sync for multi-tab and projector scenarios (same browser, `BroadcastChannel`).
- **CLI shell**: `connect`, `create`, `join`, `status`, `auth`, `config`, `doctor`, `version`; static binaries for all 7 targets; checksums + Ed25519 signature ([FR-CLI-01..07, 13..22, 25..26](../00-product/requirements.md#22-cli-and-local-development-fr-cli)).
- Abuse controls: rate limits, anonymous reputation, WAF rules, CAPTCHA escalation ([FR-ADMIN-02](../00-product/requirements.md#17-admin-moderation-and-audit-fr-admin)).
- Accessibility baseline on the editor route; keyboard flow for create/edit/share.

**Exit criteria**

1. Two independent browsers edit one pad for 30 min with p99 propagation ≤ 150 ms and zero lost edits (soak test).
2. Anonymous → editable in ≤ 5 s p95 on a 4G profile; bundle budget met.
3. 10 concurrent editors per pad enforced with clear messaging; 50-editor load test documented as headroom.
4. Gateway restart mid-session loses zero acknowledged updates (crash test).
5. Claim preserves content and shows the workspace to the new account.
6. Beta infrastructure ≤ $90/mo for two consecutive months.
7. Accessibility: zero serious/critical axe issues on core routes; keyboard-only script passes.

**Explicitly not in Phase 1:** multi-file, history, comments, chat, containers, video, billing.

## 4. Phase 2 — Persistence and trust

**Build**

- Projects with file trees, create/rename/move/delete, per-file CRDT ([FR-WS-01..03](../00-product/requirements.md#3-workspaces-projects-and-files-fr-ws)).
- Snapshots: auto cadence, manual named, restore-as-new-snapshot ([FR-HIST-01..04](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)).
- Diffs: snapshot ↔ snapshot, snapshot ↔ current; diff viewer UI.
- Permissions: owner/editor/commenter/viewer; link sharing with role, expiry, password; live revocation ([FR-PERM-01..05](../00-product/requirements.md#7-permissions-and-sharing-fr-perm)).
- Offline editing with bounded local persistence and resync ([FR-COLLAB-04](../00-product/requirements.md#4-real-time-collaboration-fr-collab)).
- Compaction job and retention enforcement; "delete means delete" tests ([FR-HIST-05..06](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)).
- Export v1 (JSON + ZIP) and project trash/restore ([FR-WS-07, FR-DATA-01](../00-product/requirements.md#18-data-controls-and-privacy-fr-data)).
- Search v1 scoped to current project (Postgres FTS).
- **L1 LAN relay**: relay binary with the app shell, Ed25519 lease issuance and offline verification, QR join, optional PIN, end-of-session revoke, upstream sync with WAN-outage tolerance ([FR-LAN-01..09, 11..14](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)).
- **CLI file binding**: watcher, atomic writes, echo suppression, dirty-hold, differential saves, offline merge, display mode, `snapshot`/`diff`/`export` ([FR-CLI-01..12, 23, 24](../00-product/requirements.md#22-cli-and-local-development-fr-cli)).
- **Device pairing**: `serve --lan`, `device add/list/remove/pair`, PIN + token auth, key pinning, peer caps ([FR-DEV-01..06, 10..13](../00-product/requirements.md#23-device-pairing-and-hosting-fr-dev)).
- **Offline hosting**: `serve --offline`, host-authority labeling, spill, `publish` ([FR-DEV-07..09, 14](../00-product/requirements.md#23-device-pairing-and-hosting-fr-dev)).
- **Gating infrastructure**: entitlements contract, server checks, CLI exit 9, cached entitlements ([FR-GATE-01..09](../00-product/requirements.md#24-entitlements-and-gating-fr-gate)). Plan values stay "everything free" until billing ships in Phase 4.

**Exit criteria**

1. Convergence and crash suites green at 50 editors; memory budget met for 2,000 docs.
2. Restore drill: snapshot restore reproduces byte-identical files; history never rewritten.
3. Authorization matrix covers every route; IDOR suite green — **including lease-scoped access** (a guest lease cannot reach an unlisted doc).
4. Permission downgrade takes effect ≤ 2 s on open sockets; **lease revocation ≤ 5 s online**.
5. Offline 10 min → reconnect merges with zero duplication.
6. Retention jobs verified: pad and history purge demonstrably removes rows after the window.
7. Export produces a restorable archive (import is Phase 3).
8. **LAN mode: p99 propagation ≤ 20 ms with 50 clients and 20 docs; 10-min WAN partition loses zero acknowledged edits; a non-engineer joins from the printed QR instructions in ≤ 2 min.**
9. **Lease expiry is enforced offline and version/clock skew produce actionable errors, not blank pages.**
10. **CLI: zero echo loops across the editor matrix (vim, VS Code, JetBrains, nano, shell append); no remote write ever overwrites unsynced local bytes; atomic writes survive SIGINT; CRLF round-trips byte-identically; 3 CLI + 2 browser clients converge.**
11. **CLI binaries: static, ≤ 16 MB, run on Alpine and Debian slim, signature verifies in a fresh container, installation needs no package manager.**
12. **Device pairing: `serve --lan` joins in ≤ 2 min; PIN lockout after 5 attempts; key change forces re-pair; public bind refused without override; offline host survives `kill -9` with spill and `publish` is byte-identical.**
13. **Gating: forged client entitlements are denied server-side; downgrade makes data read-only but never deletes; `export` works on every plan.**

## 5. Phase 3 — Execution and developer tools

**Build**

- T0 expansion: Pyodide Python, sql.js SQL, HTML/CSS preview ([FR-RUN-01, 05](../00-product/requirements.md#10-execution-and-terminal-fr-run-fr-term)).
- T1 gVisor runner: Node, Python, Go, Java, C/C++, Ruby, PHP, bash; queue, streaming, cancel, quotas.
- Terminal pane with xterm.js and stdin ([FR-TERM-01..03](../00-product/requirements.md#10-execution-and-terminal-fr-run-fr-term)).
- Formatting (Prettier web worker) and JS/TS lint diagnostics ([FR-TOOL-02..03](../00-product/requirements.md#14-language-tooling-fr-tool)).
- GitHub import (public, size-capped) and ZIP export with manifest; commit-back in beta behind a flag ([FR-GIT-01..04](../00-product/requirements.md#12-git-import-and-export-fr-git)).
- Run history and output retention policy.
- Abuse hardening for execution: concurrency, minutes, CAPTCHA, kill switch.
- **L2 multi-site LAN**: one relay per site, cloud-bridged convergence, site list and version skew surfaced in the dashboard ([FR-LAN-10](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)).

**Exit criteria**

1. Escape corpus passes on the released runner image; egress blocked.
2. 100 simultaneous small runs with p95 completion ≤ 3 s and no cross-run interference.
3. Free-tier marginal cost per run ≤ $0.002 measured over a week.
4. ≥ 70% of free-tier runs succeed in T0 (coverage signal); unsupported languages give clear upgrade paths.
5. Terminal attach/cancel/idle-kill verified; no orphan processes after a soak.
6. Import of a 500-file public repo completes ≤ 30 s with limits enforced.

## 6. Phase 4 — Collaboration, business, and GA

**Build**

- Comments with anchors, threads, mentions, resolve ([FR-CHAT-02..05](../00-product/requirements.md#8-chat-comments-and-annotations-fr-chat)).
- Chat polish: history, typing, unread, moderation ([FR-CHAT-01](../00-product/requirements.md#8-chat-comments-and-annotations-fr-chat)).
- Interview/teaching mode: focused layout, follow mode, private problem statement ([FR-MODE-01..02, 04](../00-product/requirements.md#20-interview-and-teaching-mode-fr-mode)).
- Video: JaaS IFrame embed behind a flag, plan-gated (free ≤ 25 MAU) ([FR-AV-01..04](../00-product/requirements.md#9-voice-and-video-fr-av)).
- IDE mode: lazy Monaco + LSP service, quota-bound ([FR-TOOL-04](../00-product/requirements.md#14-language-tooling-fr-tool)).
- Notifications: in-app, email prefs, digest, webhooks ([FR-NOTIF-01..03](../00-product/requirements.md#11-notifications-and-integrations-fr-notif)).
- Billing: Free/Pro/Team, Stripe checkout + portal + webhooks, entitlement enforcement, usage meters ([FR-BILL-01..05](../00-product/requirements.md#16-billing-and-plans-fr-bill)).
- Admin/moderation console and audit export ([FR-ADMIN-01, 03](../00-product/requirements.md#17-admin-moderation-and-audit-fr-admin)).
- Search across projects, session search.
- Account deletion, DSAR workflow, privacy/terms.

**Exit criteria**

1. Upgrade/downgrade applies entitlements ≤ 30 s with no data deletion.
2. Comment anchors survive ±20-line insertion; orphan flow works.
3. Pen test complete; criticals closed; sandbox findings addressed.
4. WCAG 2.2 AA audit passed with manual SR pass.
5. Follow mode ≤ 300 ms lag; no user trapping.
6. Billing reconciliation matches Stripe for a full cycle; dunning tested.
7. Public launch checklist (legal, status page, support inbox, runbooks) complete.

## 7. Phase 5 — Scale and polish

- Load tuning to plan caps; capacity headroom ≥ 40%.
- Component promotions only at triggers ([feature matrix § 4](../00-product/feature-matrix.md#4-deferral-triggers-cost-control-without-feature-loss)).
- Multi-region only if latency SLO breached for > 15% of traffic.
- Replay/recording for teaching mode (consented).
- Analytics dashboards for staff; unit-cost optimisation.
- Accessibility hardening; mobile improvements.
- Reliability: 99.95% target; chaos drills.

## 8. Workstreams and team shape

| Workstream | Phase 1–2 | Phase 3–4 | Phase 5 |
|---|---|---|---|
| Frontend/editor | 1–2 | 1–2 | 1 |
| Backend/realtime | 1–2 | 1–2 | 1–2 |
| Platform/execution | 0.5 | 1 | 1 |
| Design | 0.5 | 0.5 | 0.25 |
| Product/QA | shared | 0.5–1 | 1 |

The report proposes ~7 engineers (1 PM, 2 FE, 2 BE, 1 DevOps, 1 QA, 1 UX). That is a reasonable *full-scope* team. With 2–4, phases 1–2 are feasible; phases 3–4 require either more people or a longer calendar. **Do not compress by skipping exit criteria** — the exit criteria are the product's reliability promise.

## 9. Sequencing rationale

1. **Collaboration before persistence.** A pad that loses edits is worse than a pad with no file tree.
2. **History before execution.** Trust (deletion, restore) is a differentiator and gates adoption by interviewers.
3. **Execution after history.** Running code is the loudest feature; shipping it on top of untrusted history would multiply privacy risk.
4. **Business last.** Billing on an unproven retention curve wastes effort and adds compliance surface.
5. **Scale never first.** Every promotion has a measured trigger.

## 10. Definition of done (per feature)

A feature is done when:

1. Requirements IDs are implemented and linked.
2. Unit + integration + (if user-visible) E2E coverage exists.
3. Authorization and error paths are tested.
4. Observability: at least one metric or log that would reveal failure.
5. Docs updated (this set), including limits and plan entitlements.
6. Accessibility checked for the new UI.
7. Rollback or kill switch identified.
8. Cost impact stated (if it runs anything).

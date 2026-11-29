# Testing Strategy

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** QA, Architecture
**Related:** [deployment § 4](./deployment.md#4-pipeline) · [realtime § 10](../01-architecture/realtime.md#10-test-obligations) · [execution § 9](../01-architecture/execution.md#9-test-obligations)
**Requirements:** all FR/NFR acceptance criteria

The test strategy answers one question: **which claims are verified, and how?** Anything in [requirements](../00-product/requirements.md) should map to a test below or be marked manual.

## 1. Pyramid and ownership

```mermaid
flowchart TB
    E2E[E2E Playwright<br/>~40 scenarios] --> INT[Integration<br/>API + DB + WS]
    INT --> FUZZ[Convergence + property fuzz]
    FUZZ --> UNIT[Unit + component<br/>the bulk]
    UNIT --> STATIC[Static: types, lint, budgets, axe]
```

| Layer | Scope | Tooling | Gate |
|---|---|---|---|
| Static | Types, lint, security rules, bundle budgets, schema drift | `tsc`, ESLint, Semgrep, custom budget scripts | Every PR |
| Unit | Pure functions, modules, repositories (with test DB), components | Vitest, Testing Library | Every PR |
| Component | Editor shell, presence rendering, comment anchors, run panel | Testing Library + CodeMirror test harness | Every PR |
| Integration | HTTP routes × roles, WS handshake, jobs, Stripe webhooks | Vitest + real Postgres (per-worker schema), `ws` client | Every PR |
| Convergence | CRDT merge correctness under adversarial delivery | Custom `collab-testkit` | Every PR (fast), nightly (heavy) |
| E2E | Real browser flows | Playwright | Every PR (smoke), every merge (full) |
| Load | Throughput, latency, soak | k6 + synthetic WS editors | Nightly + pre-release |
| Security | Authz matrix, escape corpus, dependency audit, DAST baseline | Custom suites, Trivy, Semgrep | Every PR / image change |
| Accessibility | Automated + manual | axe-core, Playwright a11y, NVDA/VoiceOver pass | Every PR / phase |
| Visual | Editor shell, presence, diff view | Playwright screenshots | Every merge |

## 2. Unit and component

- **Coverage floor:** 80% lines on changed modules; critical modules (`workspaces`, `permissions`, `collab`, `history`, `billing`) require 90% branch coverage. Coverage is a floor, not a goal.
- Repositories are tested against a real Postgres, not mocks. Mocks are reserved for network/vendor boundaries.
- Time, randomness, and IDs are injected, never patched globally.
- Component tests assert **behavior and a11y roles**, not CSS classes.
- CodeMirror integration is tested through a harness that mounts a real editor instance and simulates typing, paste, IME, undo, and multi-cursor.

## 3. Realtime and convergence testing

This is the highest-value suite: a data-loss bug here is a product-ending event.

| Test | Design | Pass condition |
|---|---|---|
| **Convergence fuzz** | N clients (2–10) apply random insert/delete/replace ops to a shared doc, delivered in random order with duplication and delay | All replicas byte-identical after quiescence |
| **Partition** | Split clients into two groups, edit, heal, sync | Identical, no lost local edits |
| **Offline duration** | Client offline 30 s–10 min while others edit; reconnect | Local edits merged, no duplication |
| **Server restart** | Kill gateway after ack; restart; clients reconnect | Zero acknowledged updates lost ([SLO-03](./observability.md#1-slis-and-slos)) |
| **Compaction during edits** | Trigger compaction while clients type | State identical before/after; log bounded |
| **Permission revocation mid-edit** | Downgrade editor while typing | Writes rejected ≤ 2 s, local buffer preserved, user informed |
| **Snapshot/restore under load** | Restore while 5 clients edit | Deterministic outcome; `force_reload` handled; new snapshot created |
| **Awareness flood** | 200 presence updates/s per client | Sync updates not starved; drops in documented order |
| **Large doc** | 2 MB doc, 5 clients, 10 min | p99 latency held; memory < budget |

The testkit also runs a **property-based** suite over operation sequences (shuffle order, idempotent re-application) and a **determinism** check for snapshot encoding.

### 3.1 LAN relay testing

| Test | Design | Pass condition |
|---|---|---|
| LAN latency under `tc netem` (0.5 ms, 0.1% loss) | 50 clients, 20 docs, 30 min | p99 ≤ 20 ms ([SLO-11](./observability.md#1-slis-and-slos)) |
| Real Wi-Fi test | 30 devices on a school-like AP | p99 ≤ 25 ms; outliers attributed |
| WAN partition | Drop relay uplink 10 min while editing | Zero lost acks; clean merge on reconnect |
| Relay `kill -9` mid-edit | Clients keep editing, retry | Reconnect ≤ 3 s; zero acked loss |
| Lease expiry offline | Advance clock past `exp` | Relay refuses new joins; open sessions close |
| Revocation online | Owner ends session | Disconnect ≤ 5 s |
| Read-only lease | Send update frames | Rejected at the relay, not just hidden in UI |
| Scope escape | Request an unlisted doc ID | Refused; no existence disclosure |
| Forged/edited lease | Tamper with `role`, `exp`, `docs` | Signature verification fails; actionable error |
| Version skew | Relay app `contractVersion` = N−1 | Refuses with upgrade instructions |
| Clock skew | `iat` 5 min in the future | Refuses and names NTP |
| Two-site (L2) | Concurrent edits in both sites | Identical convergence; no duplicate docs |
| PNA / cross-origin | Inspect network paths | App served same-origin by the relay; no public→private request |
| Classroom pilot | 30 real devices, one teacher | Join ≤ 2 min; no per-device setup |

### 3.2 CLI and device pairing

| Test | Design | Pass condition |
|---|---|---|
| Echo loop | Remote edit → write → watcher fires | Zero re-upload; event count stable |
| Editor matrix | vim, VS Code, JetBrains, nano, `echo >>` | Each save syncs exactly once |
| Atomic-save inode change | Temp+rename save | Directory watch catches it |
| Dirty hold | Unsaved edit + remote update | File untouched; applied after save |
| Differential save | Concurrent remote edit, then stale local save | Remote edit not reverted |
| Byte fidelity | CRLF and no-final-newline fixtures | Byte-identical after two-way sync |
| SIGINT mid-write | Kill during write | Original or new content, never a fragment |
| Windows `EBUSY` | Rename while editor holds the file | Retries then reports; no corruption |
| Static + portable | Run on Alpine and Debian slim | Works with no package manager |
| Size/startup | CI assertion per artifact | ≤ 16 MB; ≤ 10 ms cold start |
| Signature | Fresh container, published artifacts only | Signature and SHA-256 verify |
| Tampered update | Serve a bad artifact to `update` | Refused; original binary intact |
| Device PIN brute force | 6 attempts in a minute | Lockout; exit 10 |
| Device key change | Replace host key | Forced re-pair, no silent trust |
| Offline host death | `kill -9` with and without spill | Recover, or explicit failure notice |
| Offline → publish | Publish an offline session | Byte-identical cloud content |
| Public bind | `serve` without override on a public IP | Refused with warning |
| Forged entitlements | Patch client to claim Pro | Server denies; exit 9 path still server-verified |
| Stale entitlement cache | Offline with > 24 h cache | Gated action fails closed |

## 4. Integration and API

- Matrix test: every route × {anonymous, viewer, commenter, editor, owner, staff, no session, wrong tenant} → expected status. Missing matrix entry fails CI.
- Idempotency: replaying a mutating request with the same key returns the first response and does not duplicate side effects.
- Pagination cursors: stable under inserts, no duplicates/skips in a page walk.
- Validation: fuzz JSON bodies against Zod schemas; unknown fields handled per policy.
- Webhooks: Stripe signature verification, replay protection, out-of-order events.
- Email: rendered in Mailpit; links single-use; unsubscribe works.

## 5. Security testing

| Test | Frequency | Blocking |
|---|---|---|
| Authorization matrix | Every PR | Yes |
| IDOR/BOLA probes (enumerate IDs across tenants) | Every PR | Yes |
| Session revocation timing | Every PR | Yes |
| CSRF and cookie attributes | Every PR | Yes |
| Rate-limit behavior | Every PR | Yes (for changed routes) |
| Dependency audit + secret scan | Every PR | Yes |
| Sandbox escape corpus | Per runner image | Yes |
| Egress attempt from runner | Per runner image | Yes |
| Resource bomb containment | Per runner image | Yes |
| DAST baseline (ZAP) on staging | Weekly | No (ticket) |
| Pen test (external) | Pre-GA, annually | Findings tracked |

## 6. Performance and load

| Test | Tool | Target |
|---|---|---|
| Two-client propagation p99 | Synthetic probes + RUM | ≤ 150 ms in-region ([NFR-PERF-01](../00-product/requirements.md#5-performance-nfr-perf)) |
| 2,000 concurrent WS clients | k6 + WS script | SLO held, RSS < 3 GB per replica |
| API 800 rps CRUD | k6 | p99 < 200 ms |
| 50 editors on one doc | WS bots | SLO held; plan cap behavior verified |
| Reconnect storm | 100 clients drop/reconnect | p99 reconnect < 3 s, zero loss |
| Snapshot of 200 files / 2 MB | Direct call | p95 < 2 s |
| Search 250k docs | Seeded corpus | p95 ≤ 300 ms |
| Soak 6 h | Mixed workload | No memory growth > 5%, no fd leak |

Budgets are enforced in CI where possible; the rest run on a schedule with results in the observability dashboards.

## 7. Accessibility and compatibility

- axe-core on landing, auth, dashboard, editor shell, share dialog, run panel: **zero serious/critical**.
- Keyboard-only scripted flow: create pad → edit → share → run → snapshot → restore, all without a mouse.
- Screen reader manual pass per phase (NVDA on Windows, VoiceOver on macOS) covering presence announcements and run output.
- Zoom 200%, contrast themes, reduced motion.
- Browser matrix ([frontend § 9](../01-architecture/frontend.md#9-browser-support)) via Playwright projects where feasible + manual smoke.

## 8. E2E scenarios (Playwright)

1. Anonymous create → edit → share link → second user edits → both see each other.
2. Signup → claim a pad → project appears → history preserved.
3. Invite viewer → viewer cannot type → upgrade to editor → can type ≤ 2 s.
4. Run JS in T0 → output → run history entry.
5. Run Python in T0 → Pyodide lazy-loads → output.
6. T1 run (staging, Pro fixture) → terminal → stdin → cancel.
7. Snapshot → edit → diff → restore → new snapshot → clients reloaded.
8. Export project → ZIP contains manifest and files.
9. Delete project → trash → restore.
10. Account delete → grace period state → data purged.
11. Offline edit → reconnect → merged.
12. Billing upgrade (Stripe test clocks) → entitlements applied → limits change.
13. Permission downgrade mid-session → read-only banner.
14. Rate-limit and quota-exceeded UX.
15. Public template → create from template → fresh history.

## 9. Test data and environments

- **Fixtures** are code-first (typed builders), not SQL dumps; they include cross-tenant adversarial sets.
- **No production data in tests.** Staging snapshots are anonymized and access-controlled.
- **Test clocks** for billing and retention jobs; never `sleep` for time-dependent logic.
- **Parallelism:** per-worker Postgres schema; WS tests get isolated ports and doc IDs.
- **Flaky test policy:** a test that fails intermittently is quarantined within 24 h with an owner; quarantine count is reviewed weekly. No `retry` masks.

## 10. Release gates by phase

| Gate | Phase 1 | Phase 2 | Phase 3 | Phase 4 | Phase 5 |
|---|---|---|---|---|---|
| Convergence fuzz | ✅ | ✅ | ✅ | ✅ | ✅ |
| Authz matrix | ✅ | ✅ | ✅ | ✅ | ✅ |
| Crash durability | ✅ | ✅ | ✅ | ✅ | ✅ |
| Restore drill | — | ✅ | ✅ | ✅ | ✅ |
| Escape corpus | — | — | ✅ | ✅ | ✅ |
| Load at plan caps | ✅ (10 editors) | ✅ (50) | ✅ | ✅ | ✅ |
| LAN relay latency + partition (SLO-11) | L0 loopback only | ✅ L1 | ✅ L2 | ✅ | ✅ |
| Lease forgery / expiry / skew | — | ✅ | ✅ | ✅ | ✅ |
| CLI sync loop + editor matrix | — | ✅ CLI | ✅ | ✅ | ✅ |
| CLI static binary on musl + glibc | — | ✅ | ✅ | ✅ | ✅ |
| Device pairing + PIN lockout | — | ✅ | ✅ | ✅ | ✅ |
| Offline host → publish | — | — | ✅ | ✅ | ✅ |
| Server-side gating (forged client) | ✅ | ✅ | ✅ | ✅ | ✅ |
| Accessibility audit | baseline | ✅ | ✅ | ✅ | ✅ |
| Pen test | — | — | — | ✅ (pre-GA) | ✅ |
| DR drill | — | ✅ | ✅ | ✅ | ✅ |

## 11. Manual test charters (not automatable)

- Screen-reader experience for presence and chat.
- IME (Japanese/Chinese) input in a collaborative session.
- Mobile soft-keyboard editing and scroll behavior.
- Very large paste (1 MB) behavior and confirmation.
- Poor-network (3G) interview session end to end.
- Payment failure and dunning emails.

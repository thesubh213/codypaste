# Product Vision

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Product
**Related:** [requirements](./requirements.md) · [feature matrix](./feature-matrix.md) · [roadmap](../04-delivery/roadmap.md)

## One-liner

> CodyPaste is the fastest way to open a shared code workspace — and the first one you do not have to leave when the session gets serious.

## The problem

Live coding is split between two bad options:

1. **Ephemeral pads** (CodeShare and similar) — zero friction, but no accounts, no multi-file projects, no execution, weak history, and deleted content may live on in server logs.
2. **Full IDEs / cloud dev environments** — powerful, but heavy, account-gated, and slow to start. Nobody spins one up for a 20-minute interview or a quick pairing session.

There is a gap for a product that starts as a pad in **under five seconds** and grows into a persistent, permissioned, executable workspace without forcing a restart.

### Evidence from the source report

| Finding | Product implication |
|---|---|
| "CodeShare doesn't have the feature to run the code" | Execution is a must-have differentiator, not a nice-to-have |
| Users discovered deleted content remained recoverable from edit logs | History must be explicit and purgeable; privacy is a feature |
| No accounts or workspaces → pads are disposable | Optional persistence and project management must exist |
| No chat, comments, multi-file, or permissions | Collaboration must be first-class, not an add-on |
| Free/ad-supported infrastructure shows downtime and unknown limits | Reliability and transparent limits are part of the value proposition |

## Target users

| Persona | Primary job | Success looks like |
|---|---|---|
| **Interviewer** | Run a live coding interview with a candidate | Create a pad, share one link, see the candidate type, run tests, review a diff afterward |
| **Candidate** | Solve a problem in a shared editor | Zero setup, stable connection, clear problem statement, code runs |
| **Teacher / mentor** | Explain code to a group or 1:1 | Follow one cursor, annotate lines, replay the session, **run the whole class on the room's own network** |
| **Pair programmer** | Fix something together with a teammate | Multi-file project, chat, presence, history that survives disconnects — and LAN-class latency when in the same office |
| **Developer with a local editor** | Collaborate without leaving my editor | `codypaste connect file.ts` binds my file; my vim/VS Code/JetBrains keeps working |
| **Student / learner** | Experiment without installing a toolchain | Templates, instant run, readable errors, no account required |
| **Open-source maintainer** | Share a reproducible snippet or repo | Import from GitHub, run it, export or commit changes back |

## Jobs to be done

- "When I need to interview someone, I want a shared editor in one link, so I can spend the time on the candidate, not the setup."
- "When I pair on a bug, I want my teammate to see my cursor and edits live, so we do not talk over each other."
- "When I teach, I want to point at a line and have everyone follow, so nobody gets lost."
- "When I close the tab, I want to know whether my work was saved and who can still see it."
- "When I paste code with a secret by mistake, I want deletion to actually delete it."
- "When I run untrusted code, I want it isolated from my account and the internet."
- "When my class or my pair is in the same room, I want the editor to feel local and keep working even if the internet drops."
- "When I am working on a real project, I want to collaborate on the file I already have open, in my own editor."

## Product principles

1. **Instant first.** Anonymous editing is the default entry point. Signup is an upgrade, never a gate. Target: URL → editable in ≤ 5 seconds on a warm cache.
2. **Grow, don't restart.** An anonymous pad can be claimed into an account/workspace with its content, participants, and history intact.
3. **History is a contract.** Users can see, export, and purge their history. Deletion removes content from live state and snapshots per a documented policy. No hidden edit log.
4. **Feature-complete, not feature-heavy.** The full report scope is the product. Expensive implementation choices are deferred behind measurable triggers, never removed from scope.
5. **Safe by construction.** Untrusted code never shares a kernel with the platform, never has network egress, and never outlives its quota.
6. **One obvious action per screen.** Joining, sharing, running, and restoring should each be one click.
7. **Accessible and fast on a mid-range laptop.** WCAG 2.2 AA, keyboard-first for core flows, usable on a 4G connection.
8. **Transparent economics.** Free tier limits are visible in-product. No ad-supported surveillance model.
9. **Local when local is better.** If the participants share a network, sync should use it — without giving up permissions, history, or durability.

## Differentiation

| Capability | CodeShare-class pads | Cloud IDEs | CodyPaste |
|---|---|---|---|
| Time to first edit | Seconds | Minutes | **Seconds** |
| Account required | No | Yes | **No (optional)** |
| Multi-file workspace | No | Yes | **Yes** |
| Safe code execution | No | Yes | **Yes, tiered** |
| Presence + cursor identity | Basic | Yes | **Yes** |
| Chat / comments | No | Partial | **Yes** |
| Version history + diffs | No (hidden logs) | Yes | **Yes, user-controlled** |
| Permissions / sharing | No | Yes | **Yes** |
| **LAN mode (room-local sync, survives WAN outage)** | No | No | **Yes** |
| **CLI: bind your own file, keep your editor** | No | No | **Yes** |
| Works on a locked-down machine | Yes | Usually no | **Yes (browser only)** |

## Success metrics

**North star:** weekly collaborative sessions with ≥ 2 participants and ≥ 1 meaningful edit (or run).

| Metric | Definition | Initial target (beta) | Phase 5 target |
|---|---|---|---|
| Activation | New visitor creates or joins a session and edits | ≥ 45% | ≥ 60% |
| Time to editable | p95 from URL open to first local edit accepted | < 3 s | < 1.5 s |
| Collaboration rate | Sessions with ≥ 2 participants | ≥ 30% | ≥ 45% |
| Durable conversion | Anonymous sessions claimed or saved | ≥ 8% | ≥ 15% |
| Week-4 retention | Returning editors (accounts) | ≥ 25% | ≥ 40% |
| Run adoption | Sessions with ≥ 1 execution | ≥ 20% | ≥ 35% |
| Reliability | Successful sessions without a lost edit | ≥ 99.9% | ≥ 99.95% |
| LAN adoption | Sessions using LAN mode (classroom/office) | ≥ 8% | ≥ 20% |
| Cost efficiency | Infra cost per 1k DAU | ≤ $80 | ≤ $40 |
| Satisfaction | In-product CSAT / NPS | ≥ 40 NPS | ≥ 55 NPS |

Metrics are instrumented event-first; see [observability](../03-operations/observability.md#7-product-analytics-events).

## Scope boundaries

**In scope:** browser-based real-time editing, accounts/workspaces, permissions, multi-file projects, history/diffs, chat/comments, code execution, templates, search, Git import/export, notifications, billing, admin/moderation, accessibility, data export/deletion.

**Explicitly out of scope (for now):**

- Native desktop/mobile apps (responsive web only).
- A full debugger (breakpoints/stepping) in v1; execution + terminal only.
- Arbitrary language support; a curated set with clear SLAs.
- Self-hosted enterprise deployment (possible later; architecture should not preclude it).
- End-to-end encryption in v1 (standard TLS at rest/in transit; E2EE evaluated later).
- Ad-supported free tier.
- Cryptocurrency/Web3 features.

## Constraints

| Constraint | Implication |
|---|---|
| Small founding team (2–4 engineers) | Modular monolith, managed services, ruthless scope sequencing |
| Bootstrapped / cost-sensitive | Static frontend, one database, no K8s/Kafka/ES at launch; see [costs](../03-operations/costs.md) |
| Untrusted code execution | Dedicated isolation layer and abuse controls from Phase 3 |
| Privacy-sensitive audience (interviews, education) | Deletion semantics, retention policy, export; minors may use the product |
| Global but latency-sensitive | Single region first; multi-region only on measured latency SLO breach |

## Assumptions to validate

| # | Assumption | Validation | Deadline |
|---|---|---|---|
| A1 | Users will pay for history, private workspaces, and compute | 20 interviews + pricing smoke test (fake door) | Before Phase 4 |
| A2 | Anonymous → account conversion ≥ 8% is achievable | Instrument claim flow in Phase 1 | Phase 2 exit |
| A3 | WASM execution covers enough demand to keep free tier cheap | Measure language mix and failure rate | Phase 3 exit |
| A4 | Yjs handles real code workspaces within memory/latency budgets | Concurrency fuzz + soak tests | Phase 2 exit |
| A5 | A single-region deployment meets latency targets for the initial audience | RUM p95 by geography | Beta + 4 weeks |

See [risks](../04-delivery/risks.md) for the full register.

## Elevator pitch

> CodyPaste opens like a pastebin and works like a collaborative IDE. Share one link and code together instantly — then keep the project, run the code safely, review the history, and invite the right people, without ever migrating to a heavier tool.

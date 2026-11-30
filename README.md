# CodyPaste

**Real-time collaborative code workspaces.** Instant anonymous pads, persistent projects, multi-file editing, safe code execution, and a trustworthy history model.

> **Start here:** [GUIDE.md](./GUIDE.md) — build the CLI, run a room over your LAN,
> pair devices, enable TLS, recover after a crash, use history, and troubleshoot.

> **Status:** CLI **v1.0.1** · 2026-11-30 · source in [`cli/`](./cli/README.md), releases on
> [GitHub](https://github.com/thesubh213/codypaste/releases).
> This repository contains the documentation set, the environment template [`.env.example`](./.env.example),
> the source [`research-report.md`](./research-report.md), and the Go CLI (one static binary:
> LAN/offline sync, pairing, discovery, short join codes, history, translations, and gating).

## Install

```bash
# Linux
curl -fsSL https://codypaste.link/install.sh | sh

# Windows (PowerShell)
irm https://codypaste.link/install.ps1 | iex
```

Both installers resolve the latest GitHub release and verify its SHA-256. Direct
binaries are on the [releases page](https://github.com/thesubh213/codypaste/releases).

## Sixty-second demo (no account, no internet)

```bash
codypaste serve lesson.py --offline        # prints a 6-character code + PIN
codypaste discover                         # lists nearby rooms and their codes
codypaste join ABC-DEF --pin 4821 --file lesson.py --take-remote
```

Open the URL the host prints in a browser for a mobile-friendly join page with
the code, live peer count, a QR for phones, and copy-ready commands.

## What CodyPaste is

- **Instant sessions:** open a URL, share it, edit together. No signup, no install.
- **Real projects:** accounts, workspaces, multi-file trees, permissions, templates, search.
- **A real editor:** syntax highlighting, presence, comments, chat, formatting/linting, optional IDE mode.
- **Safe execution:** run code in an isolated sandbox with streaming output and a terminal.
- **Honest history:** snapshots and diffs the user controls — deleted code is not silently retained.
- **LAN mode:** when everyone is in the same room, the whole session syncs over the local network in single-digit milliseconds — and keeps working if the internet drops.
- **Terminal CLI:** `codypaste connect file.ts` binds your local file to the session; keep vim, VS Code, or JetBrains. One static binary, no runtime, no package manager.
- **Device pairing:** `codypaste serve --lan` hosts for the room; `connect --device` joins a teammate's machine; an offline mode works with no internet at all.
- **Short join codes:** every host prints a 6-character code (`ABC-DEF`) that is easy to read aloud, type on a phone, or write on a whiteboard. `codypaste join ABC-DEF` resolves it over the local network.
- **Discovery:** `codypaste discover` finds nearby sessions over mDNS/DNS-SD, with a local index fallback for networks that block multicast.
- **Browser join page:** the relay serves a responsive page with the code, live status, QR, translations, and a PIN-gated command builder — no app install needed to see how to join.
- **Translations:** English, Spanish, French, German, Hindi, Japanese, Portuguese, and Chinese for the terminal and the join page; `codypaste lang list`.
- **Firewall help:** the host offers the exact inbound rule for TCP (relay) and UDP 5353 (discovery), and adds it automatically when it has the privilege. Ports reserved by Hyper-V/WSL are detected and skipped automatically.

## The stack question, answered

**Node.js is not too heavy for this. React is not required. Next.js is not required.**

What makes platforms like this expensive is not the language — it is the *topology*: SSR fleets, Kubernetes, Kafka, Elasticsearch, ELK, Redis clusters, hosted auth, hosted video, and always-on execution workers. The report's original design is a scale-out enterprise architecture. This plan keeps **every feature**, but ships a **modular monolith + static frontend + one database**, and defers each expensive component until a measured trigger is hit.

| Layer | Decision | Why it is cheap |
|---|---|---|
| Frontend | React 19 + Vite **static SPA** on a CDN | No SSR servers; ~$0 hosting; instant cache hits |
| Editor | CodeMirror 6 default, Monaco lazy-loaded "IDE mode" | ~10× smaller initial bundle than Monaco-only |
| Realtime | **Yjs CRDT** sync gateway embedded in the API process | One deployable, no separate OT cluster |
| Backend | Node 22 + TypeScript + **Fastify**, modular monolith | High I/O concurrency per vCPU; no NestJS/DI overhead |
| Data | **PostgreSQL** + S3-compatible object storage (R2) | One stateful service; zero-egress blobs |
| Search / queue | **Postgres FTS** + `SKIP LOCKED` jobs | Removes Elasticsearch/Algolia/Kafka until proven necessary |
| Execution | **Tier 0 WASM in-browser** + gVisor runner for containers | Free tier execution has ~zero server cost |
| Auth | **Better Auth** (self-hosted) + signed anonymous cookies | Removes Auth0 per-MAU pricing |
| Video | Jitsi embed, self-host later if needed | Removes Twilio per-minute pricing at launch |
| Infra | Docker Compose on 1–2 VMs + Cloudflare; **no Kubernetes** | ~$40–90/mo at public beta vs ~$400 |
| LAN mode | **Customer-hosted relay**, same protocol | ~$0 infra; survives a WAN outage |

Full reasoning: [`docs/01-architecture/stack.md`](./docs/01-architecture/stack.md) · Decisions: [`docs/02-decisions/`](./docs/02-decisions/README.md) · Costs: [`docs/03-operations/costs.md`](./docs/03-operations/costs.md) · LAN mode: [`docs/01-architecture/lan-mode.md`](./docs/01-architecture/lan-mode.md).

### Cost posture (planning estimates)
| Stage | Audience | Report baseline | This plan | Primary savings |
|---|---|---|---|---|
| Development / pre-launch | team only | $300–400/mo | **$0–25/mo** | CDN frontend, free tiers |
| Public beta | ≤1k DAU | $300–400/mo | **$40–90/mo** | 1–2 VMs, no K8s |
| Growth | ~10k DAU | $3k–5k/mo | **$350–900/mo** | No Kafka/ES/ELK/Auth0/Twilio; WASM offload |
| Scale | ~100k DAU | $15k–25k/mo | **$4k–9k/mo** | Ownership routing, tiered execution, R2 egress |

These are estimates, not quotes. Assumptions and line items live in [`docs/03-operations/costs.md`](./docs/03-operations/costs.md).

## Documentation map

| Area | Document | What it covers |
|---|---|---|
| Product | [Vision](./docs/00-product/vision.md) | Problem, personas, principles, success metrics |
| Product | [Requirements](./docs/00-product/requirements.md) | Functional + non-functional requirements, acceptance criteria |
| Product | [Feature matrix](./docs/00-product/feature-matrix.md) | Scope, priority, plan entitlements, MVP cut |
| Architecture | [Stack](./docs/01-architecture/stack.md) | The full lightweight-vs-heavy analysis and chosen stack |
| Architecture | [System overview](./docs/01-architecture/overview.md) | Containers, modules, data flows, scale stages |
| Architecture | [Realtime collaboration](./docs/01-architecture/realtime.md) | Yjs model, protocol, presence, history, compaction |
| Architecture | [LAN mode](./docs/01-architecture/lan-mode.md) | Room-local relay, signed leases, WAN-outage survival, multi-site |
| Architecture | [Data model](./docs/01-architecture/data-model.md) | Schema, indexes, retention, migrations |
| Architecture | [API & protocols](./docs/01-architecture/api.md) | REST endpoints, WebSocket protocol, webhooks |
| Architecture | [Frontend](./docs/01-architecture/frontend.md) | Routes, state, editor integration, perf budgets |
| Architecture | [Execution sandbox](./docs/01-architecture/execution.md) | WASM tier, gVisor runners, quotas, abuse controls |
| Decisions | [ADR index](./docs/02-decisions/README.md) | Decision log and template |
| Operations | [Deployment](./docs/03-operations/deployment.md) | Environments, CI/CD, backups, scaling playbook |
| Operations | [Observability](./docs/03-operations/observability.md) | SLOs, metrics, alerts, incidents, runbooks |
| Operations | [Security](./docs/03-operations/security.md) | Threat model, authz, privacy, compliance |
| Operations | [Costs](./docs/03-operations/costs.md) | Cost model, unit economics, guardrails |
| Operations | [Testing](./docs/03-operations/testing.md) | Test pyramid, convergence fuzzing, load, security |
| Delivery | [Roadmap](./docs/04-delivery/roadmap.md) | Phases, exit criteria, team shape |
| Delivery | [Risks](./docs/04-delivery/risks.md) | Risk register and assumptions |
| Build | [Provisioning](./docs/05-build/provisioning.md) | Every account, key, console path, and cost guardrail |
| CLI | [CLI spec](./docs/06-cli/spec.md) | Every command and flag, sync loop, pairing, gating |
| CLI | [CLI distribution](./docs/06-cli/distribution.md) | Static binaries, signing, install, auto-update |
| Gating | [Entitlements](./docs/00-product/entitlements.md) | Plans, what is gated, what is never gated |
| Reference | [Glossary](./docs/glossary.md) | Shared vocabulary |

## Reading paths

- **New engineer:** [Overview](./docs/01-architecture/overview.md) → [Stack](./docs/01-architecture/stack.md) → [Realtime](./docs/01-architecture/realtime.md) → [LAN mode](./docs/01-architecture/lan-mode.md) → [Data model](./docs/01-architecture/data-model.md) → [Testing](./docs/03-operations/testing.md).
- **Founder / PM:** [Vision](./docs/00-product/vision.md) → [Feature matrix](./docs/00-product/feature-matrix.md) → [Roadmap](./docs/04-delivery/roadmap.md) → [Costs](./docs/03-operations/costs.md) → [Risks](./docs/04-delivery/risks.md).
- **Security reviewer:** [Security](./docs/03-operations/security.md) → [Execution sandbox](./docs/01-architecture/execution.md) → [LAN mode security](./docs/03-operations/security.md#13-lan-mode-security) → [API](./docs/01-architecture/api.md) → [Observability](./docs/03-operations/observability.md).
- **Classroom / on-site pilot:** [LAN mode](./docs/01-architecture/lan-mode.md) → [Security § 13](./docs/03-operations/security.md#13-lan-mode-security) → [Testing § 3.1](./docs/03-operations/testing.md#31-lan-relay-testing).
- **Operator:** [Deployment](./docs/03-operations/deployment.md) → [Observability](./docs/03-operations/observability.md) → [Costs](./docs/03-operations/costs.md).
- **Starting from zero:** [Provisioning](./docs/05-build/provisioning.md) → [`.env.example`](./.env.example) → [Deployment](./docs/03-operations/deployment.md).
- **Using the CLI:** [Practical guide](./GUIDE.md) → [CLI spec](./docs/06-cli/spec.md) → [Distribution](./docs/06-cli/distribution.md) → [Entitlements](./docs/00-product/entitlements.md).

## Getting started (Phase 0, no cloud account needed)

```bash
git clone https://github.com/thesubh213/codypaste && cd codypaste
cp .env.example .env          # defaults point at local Postgres; secrets blank
docker compose up -d db mailpit
pnpm install && pnpm db:migrate && pnpm dev
```

The CLI is independent of the server and runs today:

```bash
cd cli
make build && make test
./dist/codypaste serve lesson.py --offline
```

Nothing in Phase 0 costs money. When you are ready for a public URL, follow [Provisioning](./docs/05-build/provisioning.md) — it lists every key, where to get it, and what not to buy.

## Engineering principles

1. **Instant first.** The anonymous path must never require an account, a download, or a second page load.
2. **Feature-complete, not feature-heavy.** Every feature in the report stays in scope; expensive *implementations* are deferred, not features.
3. **One deployable until measurement says otherwise.** Modular monolith with enforced module boundaries; extract services on evidence.
4. **Never lose an acknowledged edit.** Durability is a product promise, not a best effort.
5. **Delete means delete.** History is explicit, bounded, and purgeable. No ghost logs.
6. **Local when local is better.** When participants share a network, sync should use it — without giving up permissions, history, or durability.
7. **Boring infrastructure.** Fewer moving parts beats theoretical elegance at this stage.
8. **Measured, not assumed.** Every scale-out trigger is a number in a doc and an alert in a dashboard.

## Next step

Review the docs baseline (see the [docs index](./docs/README.md) for the status legend and review process), then start Phase 1 in the [roadmap](./docs/04-delivery/roadmap.md). The CLI is already shipping v1.0.0.

License: [AGPL-3.0](./LICENSE).

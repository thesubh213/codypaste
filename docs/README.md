# CodyPaste Documentation

This is the source of truth for **what** CodyPaste is, **why** it is built this way, and **how** it is operated. Product behavior, architecture, and operational commitments are defined here before code is written.

> Docs baseline `v0.4` · 2026-11-20 · Status: **Draft** (pending review).

## Status legend

| Status | Meaning | Can code depend on it? |
|---|---|---|
| **Draft** | Under active writing; may change materially | No |
| **Review** | Complete enough for review; decisions frozen during review | With caution |
| **Approved** | Signed off; changes require a new ADR | Yes |
| **Superseded** | Replaced by a newer document/ADR | No (follow replacement) |
| **Provisional** | Numbers or plans explicitly expected to change | Treat as a hypothesis |

Individual documents state their status near the top. Numbered IDs (`FR-*`, `NFR-*`, `ADR-*`, `RISK-*`, `SLO-*`) are stable references — keep them stable when editing.

## Structure

```
docs/
├── README.md                     ← you are here
├── glossary.md
├── 00-product/
│   ├── vision.md                 Problem, personas, principles, metrics
│   ├── requirements.md           Functional + non-functional requirements
│   ├── feature-matrix.md         Scope, priority, plan entitlements, MVP
│   └── entitlements.md           Plans, gating rules, never-gated commitments
├── 01-architecture/
│   ├── stack.md                  Lightweight-vs-heavy analysis; chosen stack
│   ├── overview.md               Containers, modules, flows, scale stages
│   ├── realtime.md               Collaboration engine, protocol, history
│   ├── lan-mode.md               Room-local sync: relay, leases, outage survival
│   ├── data-model.md             Postgres schema, retention, migrations
│   ├── api.md                    REST + WebSocket + webhooks
│   ├── frontend.md               SPA architecture, perf budgets, a11y
│   └── execution.md              Sandbox tiers, isolation, runner design
├── 02-decisions/
│   ├── README.md                 ADR index and template
│   ├── 0001-frontend-delivery.md
│   ├── 0002-collaboration-engine.md
│   ├── 0003-backend-runtime.md
│   ├── 0004-persistence-and-infra.md
│   ├── 0005-execution-strategy.md
│   ├── 0006-deployment-topology.md
│   ├── 0007-lan-mode-transport.md
│   ├── 0008-cli-runtime.md
│   └── 0009-device-pairing.md
├── 03-operations/
│   ├── deployment.md             Environments, CI/CD, backups, scaling
│   ├── observability.md          SLOs, metrics, alerts, incidents
│   ├── security.md               Threat model, authz, privacy, compliance
│   ├── costs.md                  Cost model and guardrails
│   └── testing.md                Test strategy and CI gates
├── 04-delivery/
│   ├── roadmap.md                Phases and exit criteria
│   └── risks.md                  Risk register and assumptions
├── 05-build/
│   └── provisioning.md           Accounts, keys, console steps, cost guardrails
└── 06-cli/
    ├── spec.md                   Commands, flags, sync loop, pairing, gating
    └── distribution.md           Static binaries, signing, install, updates
```

`../.env.example` is the canonical secret inventory template, committed at the repo root.

## Reading paths

| Role | Path |
|---|---|
| New engineer | `stack` → `overview` → `realtime` → `data-model` → `api` → `testing` |
| Product / founder | `vision` → `feature-matrix` → `roadmap` → `costs` → `risks` |
| Design | `vision` → `frontend` → `feature-matrix` → `requirements` (NFR-C) |
| Security | `security` → `execution` → `lan-mode` → `api` → `observability` |
| Operator / SRE | `deployment` → `observability` → `realtime` (scale section) → `lan-mode` → `costs` |
| Classroom / on-site pilot | `vision` (personas) → `lan-mode` → `security § 13` → `testing § 3.1` |
| **Provisioning / first deploy** | `05-build/provisioning` → `costs` → `deployment` → `security § 7` |
| **CLI contributor** | `06-cli/spec` → `06-cli/distribution` → `ADR-0008` → `testing § 3.2` |
| **Pricing / gating** | `entitlements` → `feature-matrix § 3` → `CLI spec § 10` → `billing requirements` |

## Conventions

- **Normative language:** MUST / MUST NOT / SHOULD / MAY follow RFC 2119.
- **Estimates:** Any number with `≈` or a range is a planning estimate. Vendor prices MUST be re-verified before spend commitments (see [costs](./03-operations/costs.md#8-price-verification)).
- **Diagrams:** Mermaid only (fenced with `mermaid`), so they render in GitHub and most editors. Keep diagrams at C4-ish levels: context, container, component, sequence.
- **Code:** Snippets are illustrative contracts, not implemented code. Schema and payload examples are normative when marked "normative".
- **Links:** Relative links only. External sources belong in the source report or a document's References section.
- **Dates:** ISO-8601 (`YYYY-MM-DD`) in UTC.
- **IDs:** `FR-<AREA>-nn`, `NFR-<AREA>-nn`, `ADR-nnnn`, `RISK-nn`, `SLO-nn`, `EV-*` (events). Never renumber.

## Decision process

1. A decision that changes a cross-cutting property (runtime, storage, protocol, deployment, vendor) requires an ADR in [`02-decisions/`](./02-decisions/README.md).
2. ADR states are `Proposed` → `Accepted` → `Superseded` (or `Rejected`). Use the template.
3. A later ADR supersedes an earlier one; never rewrite history inside an accepted ADR except for typos. Amend with a dated note.
4. Product scope changes update `requirements.md` and `feature-matrix.md` in the same change.

## Ownership and review (provisional)

| Area | Reviewer | Cadence |
|---|---|---|
| Product docs | Product owner | Each phase boundary |
| Architecture + ADRs | Tech lead | Per ADR; monthly sweep |
| Security | Security reviewer | Before Phase 1 exit and before public launch |
| Operations + costs | Operator | Monthly during beta |

Until a team exists, the founder is the default approver and documents remain **Draft**.

## Change log

| Date | Version | Change |
|---|---|---|
| 2026-11-20 | 0.1 | Initial documentation baseline derived from `research-report.md` |
| 2026-11-20 | 0.2 | Added LAN mode: design doc, ADR-0007, requirements `FR-LAN-*`, `NFR-PERF-09..10`, `NFR-SEC-10..11`, `SLO-11..12`, security § 13, testing § 3.1, relay metrics and alerts, plan entitlements, roadmap phases, risks 19–22, assumptions A11–A12, cost analysis |
| 2026-11-20 | 0.3 | Added build/provisioning: provider signup paths, complete secret inventory, self-generated keys, `.env.example`, verification checklist, "do not buy yet" list. Corrected video from `meet.jit.si` embed (no longer supported) to JaaS 8x8 |
| 2026-11-20 | 0.4 | Added CLI: full spec (48 commands/flags incl. `serve`, `device`, `watch`), static-binary distribution, ADR-0008 (Go), ADR-0009 (device pairing + offline hosting), entitlements/gating spec, `FR-CLI-*`/`FR-DEV-*`/`FR-GATE-*`, CLI tests and release gates |

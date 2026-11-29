# ADR-0003: Node 22 + TypeScript + Fastify modular monolith

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Backend
- **Related:** [stack § 1, § 4](../01-architecture/stack.md#1-decomposing-is-node-heavy) · [overview § 3](../01-architecture/overview.md#3-modules-and-ownership) · NFR-MAINT-01, NFR-SCALE-03
- **Supersedes:** "Node.js or Go; Express or NestJS" in the source report

## Context

"Is Node too heavy for this?" is really four questions: runtime cost, framework overhead, delivery model, and topology. Only the last two are significant, and this ADR is about the first two. Evidence: Node 22 has a ≈ 40–70 MB baseline RSS and handles high-I/O concurrency well; the collaboration, editor, and execution ecosystems (`yjs`, `y-protocols`, `y-codemirror.next`, `monaco`, `xterm`, `prettier`, `pyodide`) are JavaScript-first.

The team is 2–4 engineers. The report's implied microservice split (frontend, collab, API, sandbox, media) would multiply deploys, dashboards, and failure modes before product-market fit.

## Decision

- **Runtime:** Node 22 LTS, TypeScript strict.
- **HTTP:** Fastify 5 with Zod validation.
- **Shape:** a **modular monolith** — one deployable with enforced module boundaries (`auth`, `workspaces`, `collab`, `history`, `comments`, `chat`, `execution`, `git`, `search`, `notifications`, `billing`, `admin`, `platform`).
- **Gateway:** the Yjs WebSocket sync module runs **in-process** on the same deployable.
- **Jobs:** one in-process worker with a Postgres job table.
- **Language policy:** one language across client, server, and shared contracts.

## Options considered

| Option | Pros | Cons | Verdict |
|---|---|---|---|
| **Node 22 + Fastify, modular monolith** | Ecosystem fit; one deployable; explicit modules; fast HTTP; small deps | No DI framework; discipline required to keep boundaries | **Chosen** |
| Node + NestJS | Structure, DI, conventions for large teams | Decorators/DI overhead, cold start, more indirection; unnecessary at 2–4 engineers | Revisit at ~15 engineers |
| Node + Express | Ubiquitous | Slower, weaker TS, historically stale middleware ecosystem | No |
| Bun runtime | Faster startup/commodity TS | Younger ops story, native-module gaps (some editor/execution tooling), fewer managed hosts | Revisit post-GA |
| Go API (+ TS gateway) | Excellent concurrency, low memory per connection | Splits the stack; loses JS tooling libraries; two hiring profiles | Escape hatch for the gateway only |
| Full microservices | Independent scaling | Premature; 4–6 deployables for a pre-PMF product | Rejected for v1 |
| Serverless functions | No servers | WebSocket/stateful sync and long-running jobs fit poorly; cold starts | Rejected for the gateway; possible for webhooks/cron |

## Consequences

**Positive**

- One build, one deploy, one log stream, one trace. A bug is debuggable end to end by one person.
- Shared Zod contracts eliminate client/server drift ([api § 13](../01-architecture/api.md#13-contracts-package)).
- The gateway shares connection pools, auth resolution, and metrics with the API instead of duplicating them.
- Vertical scaling is simple: bigger VM first, more replicas second.

**Negative / accepted**

- A deploy restarts the gateway as well as the API. Mitigated: drain connections, reconnect is seamless, and the client keeps a local doc (no data loss).
- Module boundaries are convention plus lint, not network boundaries. Mitigated: import rules, dependency-graph CI check, and a documented extraction path for `collab` and `execution`.
- One process handles two very different loads (HTTP and long-lived WebSockets). Mitigated: memory budget per connection, and the documented gateway split trigger ([stack § 7](../01-architecture/stack.md#7-trigger-based-scale-out)).

**Neutral**

- Node is not the cheapest per-connection runtime. It is the cheapest *total* choice given ecosystem fit and team size. A Go gateway is a drop-in at S3 if CPU becomes the bottleneck.

## Verification

- Load test: one replica sustains ≥ 2,000 concurrent WS connections with 1 MB docs at < 3 GB RSS.
- API throughput ≥ 800 rps CRUD at p99 < 200 ms ([NFR-SCALE-03](../00-product/requirements.md#6-scale-and-capacity-nfr-scale)).
- CI dependency-graph check fails on cross-module table access.

## Revisit if

- Gateway CPU > 60% at p95 for 7 days with 2 replicas → extract the gateway (Go or Node) behind a consistent-hash router.
- Team exceeds ~15 engineers and module ownership becomes contested → consider NestJS or service extraction.
- Bun's operational story matures and a measurable startup/warm-path gain appears.

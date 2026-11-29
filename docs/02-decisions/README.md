# Architecture Decision Records

**Status:** Living index · `v0.1` · 2026-11-20

An ADR records a decision that is expensive to reverse. If a change crosses a module boundary, changes a runtime, storage engine, protocol, vendor, or deployment topology, it needs an ADR. Typos may be fixed in place; substance changes go into a new ADR that supersedes the old one.

## Index

| ADR | Title | Status | Date | Reversal cost |
|---|---|---|---|---|
| [0001](./0001-frontend-delivery.md) | Static SPA with Vite; no Next.js/SSR | Accepted | 2026-11-20 | Low–Medium (frontend only) |
| [0002](./0002-collaboration-engine.md) | Yjs CRDT with an embedded sync gateway | Accepted | 2026-11-20 | High (data format, clients) |
| [0003](./0003-backend-runtime.md) | Node 22 + TypeScript + Fastify modular monolith | Accepted | 2026-11-20 | Medium (server rewrite) |
| [0004](./0004-persistence-and-infra.md) | One Postgres + S3-compatible storage; no Kafka/Redis/ES at launch | Accepted | 2026-11-20 | Medium (per component) |
| [0005](./0005-execution-strategy.md) | Browser-WASM tier plus gVisor containers | Accepted | 2026-11-20 | High (security surface) |
| [0006](./0006-deployment-topology.md) | Docker Compose on VMs; no Kubernetes at launch | Accepted | 2026-11-20 | Medium (ops) |
| [0007](./0007-lan-mode-transport.md) | LAN mode as a transport profile with server-signed leases | Accepted | 2026-11-20 | Medium (new artifact, same protocol) |
| [0008](./0008-cli-runtime.md) | Go for the CLI, distributed as a static binary | Accepted | 2026-11-20 | Low–Medium (self-contained) |
| [0009](./0009-device-pairing.md) | Device pairing and offline hosting, bounded by trusted-room semantics | Accepted | 2026-11-20 | Medium (trust model) |

## Template

```markdown
# ADR-nnnn: Title

- **Status:** Proposed | Accepted | Rejected | Superseded by ADR-nnnn
- **Date:** YYYY-MM-DD
- **Deciders:** roles/names
- **Related:** links to docs/requirements
- **Supersedes:** ADR-nnnn (if any)

## Context
What forces are at play: requirements, constraints, evidence, numbers.

## Decision
The decision, stated in one or two sentences, then specifics.

## Options considered
| Option | Pros | Cons | Cost at our scale |

## Consequences
### Positive
### Negative / accepted costs
### Neutral

## Verification
How we will know this was right, and what would trigger a revisit.
```

## Conventions

- One decision per ADR. If two decisions are entangled, split them and cross-link.
- Numbers over adjectives: "one process handles 5k connections" beats "Node is fine".
- An ADR that defers a component **must** state the numeric promotion trigger.
- Rejected options stay in the document. They are the most valuable part later.

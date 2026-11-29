# ADR-0002: Yjs CRDT with an embedded sync gateway

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Realtime
- **Related:** [realtime](../01-architecture/realtime.md) · [stack § 3](../01-architecture/stack.md#3-collaboration-engine-yjs-crdt-embedded) · FR-COLLAB-01..08, FR-PAD-05, FR-HIST-01..06, NFR-PERF-01..02
- **Supersedes:** the report's "Option A (OT): ShareDB" preference

## Context

The source report weighs OT (Google Docs model) against CRDTs and leans OT, citing smaller operations, no tombstones, and reuse of existing server infrastructure. That reasoning is sound **at Google's scale**, where a purpose-built OT service and a large team already exist.

Our context is different:

- Requirements include offline editing and reconnection without loss ([FR-COLLAB-04](../00-product/requirements.md#4-real-time-collaboration-fr-collab), [FR-PAD-05](../00-product/requirements.md#1-sessions-and-anonymous-pads-fr-pad)).
- The editor ecosystem (CodeMirror 6, Monaco, ProseMirror) has maintained Yjs bindings.
- We must operate with 2–4 engineers and cannot afford months of transform-correctness work.
- History must be **bounded and purgeable** ([FR-HIST-05..06](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)) — we do not want a raw operation log by default.

## Decision

Use **Yjs (CRDT)** for document state, with a **sync gateway embedded in the API process**. One `Y.Doc` per file. Persist Yjs binary updates to Postgres in batches, compact with snapshots, and own the history surface ourselves.

## Options considered

| Option | Pros | Cons | Fit |
|---|---|---|---|
| **Yjs** | Offline-first; maintained editor bindings; awareness protocol; no transform server; strong production track record | Per-item metadata; tombstones grow; no native snapshot/diff model → we build compaction | **Chosen** |
| ShareDB (OT) | Familiar Docs model; smaller ops; built-in presence/history | Stateful OT server and correctness burden; Node-only; offline needs custom work; older design; no maintained CRDT bindings | Rejected for v1; viable alternative |
| Automerge | Event-sourced history, excellent diffs | Heavier docs, slower large-text editing, Rust/WASM-in-Node complexity | Rejected: editing latency matters more than free diffs |
| Loro | Very fast, movable structures | Younger ecosystem, fewer editor bindings | Watch list |
| Custom OT | Full control, minimal metadata | Months of property-based correctness work; ops expertise | Rejected |

## Consequences

**Positive**

- Offline and reconnect behavior are properties of the data structure, not features to build.
- The gateway is a relay + persistence layer; it can run in-process, which removes a deployable and a network hop.
- Convergence has no server-side transform logic to get subtly wrong.
- Presence uses the standard awareness protocol; no bespoke presence server.

**Negative / accepted**

- Metadata and tombstones increase memory and storage. Mitigated: per-file docs, 2 MB default file cap, compaction when log > 4× snapshot or older than 24 h ([realtime § 5](../01-architecture/realtime.md#5-history-snapshots-compaction-diffs)).
- No built-in "named version" semantics; we implement snapshots in our own tables.
- Compaction rewrites document history; that is intentional and is the mechanism for "delete means delete".

**Neutral**

- We deliberately do not expose raw operation history. Users see snapshots and diffs, not a keystroke log.

## Verification

- Convergence fuzz: 10 clients × 10k random operations converge byte-identically, in CI.
- Crash durability: kill the gateway after ack; zero acknowledged updates lost.
- Memory soak: 2,000 docs × 1 MB under 12 MB/doc and stable over 6 h ([NFR-PERF-07](../00-product/requirements.md#5-performance-nfr-perf)).
- p99 propagation < 150 ms in-region ([NFR-PERF-01](../00-product/requirements.md#5-performance-nfr-perf)).

## Revisit if

- A scale test shows gateway CPU dominated by Yjs merges beyond what replication solves → consider a Go sync service or a CRDT with cheaper metadata (Loro).
- A hard requirement emerges for server-side OT-style intent transforms (it is unlikely), or for transactional document validation.
- Hocuspocus-style extensions (persistence hooks, auth, webhooks) become necessary → adopt its protocol rather than swapping the data structure.

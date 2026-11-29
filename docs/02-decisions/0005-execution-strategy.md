# ADR-0005: Browser-WASM tier plus gVisor containers for execution

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Security, Platform
- **Related:** [execution](../01-architecture/execution.md) · [security](../03-operations/security.md) · FR-RUN-01..06, FR-TERM-01..03, NFR-SEC-05, NFR-COST-03
- **Supersedes:** the report's "Firecracker/Kata on Kubernetes for every run" default

## Context

Code execution is the clearest differentiator over pads ([feature matrix § 6](../00-product/feature-matrix.md#6-competitive-gaps-we-intentionally-address)) and the largest cost and risk. The report proposes Firecracker/Kata microVMs on Kubernetes with strict quotas for every run. That is the right *security* answer and the wrong *default economics*: the majority of anonymous users will run JavaScript, TypeScript, HTML/CSS, SQL, or simple Python — all of which can run without any server kernel.

Requirements: no network egress, no host filesystem, CPU/memory/wall quotas, and a marginal cost that supports a free tier ([NFR-COST-03](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).

## Decision

**Tiered execution:**

1. **T0 (default, free):** run in the browser — Web Worker (JS/TS), sandboxed iframe (HTML/CSS), sql.js (SQL), Pyodide (Python). Instant, private, ~$0 server cost.
2. **T1 (Pro/Team):** **gVisor (`runsc`) containers** on a separate runner VM, no egress, read-only root, tmpfs, cgroups, unprivileged user, hard timeouts.
3. **T2 (Team/scale):** dedicated autoscaled runner pool; optional Firecracker for strongest isolation if contention or compliance demands.
4. **T3:** arbitrary user Docker images are **not offered** in v1.

## Options considered

| Option | Isolation | Latency | Marginal cost | Verdict |
|---|---|---|---|---|
| Browser WASM/worker | Browser sandbox (not hostile-code safe) | Instant | ≈ 0 | **T0** |
| **gVisor** | Strong userspace kernel | ~300–800 ms cold | Low (shared VM, CPU-seconds) | **T1 default** |
| Firecracker | Strongest, VM-level | ~100–300 ms with pools | Needs KVM hosts, image pipeline | T2b at scale |
| Kata | Strong (nested virt) | Slower boot on cloud | High ops | Rejected as default |
| Plain Docker/runc | Weak — shared kernel | Fast | Low | **Rejected: never for untrusted code** |
| Fargate/Lambda per run | Strong | 1–10 s cold | Per-request pricing dominates | Rejected as default |
| Managed (E2B/Modal) | Strong, vendor | Fast | Per-second, vendor lock | Phase 3 stopgap only |
| Always-on container per session | Varies | Fast | Unbounded idle cost | Rejected |

## Consequences

**Positive**

- The free tier's dominant cost — execution — approaches zero for the most common languages, which makes a sustainable free plan possible.
- T0 code never leaves the browser, which is a privacy and security win for interview use.
- The expensive path is plan-gated and metered, so cost scales with revenue.
- gVisor runs on ordinary VMs: no Kubernetes or bare-metal KVM requirement at launch.

**Negative / accepted**

- Two execution paths to maintain, and the language matrix differs by tier. Mitigated by one `Runtime` contract and a documented matrix surfaced via `GET /v1/runtimes`.
- T0 cannot run Go/Java/C/C++/Ruby/PHP or install dependencies. Mitigated by clear upgrading prompts, not silent failure.
- T0 is **not** a hostile-code boundary. Mitigated by honest UI copy ("runs in your browser") and by never claiming platform-grade isolation for it.
- gVisor is not a hardware boundary. Accepted at T1; Firecracker is the escalation for tenants with higher assurance needs.

**Neutral**

- Runner capacity is scheduled/alert-driven at S1–S2 and autoscaled at S3. There is a documented kill switch that disables T1+ while keeping T0 available.

## Verification

- Escape corpus (mount tricks, `/proc` abuse, symlink races, known PoCs) fails on every runner image change.
- Egress attempts blocked at T1; verified by network test in CI.
- Fork/memory/output bombs contained; platform unaffected; orphans reaped ≤ 5 s.
- Marginal cost per free run ≤ $0.002 measured monthly ([NFR-COST-03](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).
- ≥ 70% of free-tier runs succeed in T0 (language coverage signal).

## Revisit if

- Containers > 30% of total runs, or T0 failure rate > 20% due to missing runtimes → expand T1 capacity and reconsider T0 language list.
- A tenant requires hardware-virtualised isolation or compliance evidence → Firecracker pool (T2b).
- Runner operations become a bottleneck for the team → managed execution stopgap for T1.

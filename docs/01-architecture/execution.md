# Execution Sandbox

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Platform, Security
**Related:** [stack § execution](./stack.md#6-execution-sandbox-tiered-cost-aware) · [ADR-0005](../02-decisions/0005-execution-strategy.md) · [security](../03-operations/security.md)
**Requirements:** FR-RUN-01..06, FR-TERM-01..03, NFR-SEC-05, NFR-COST-03

Running untrusted code is the highest-risk and highest-cost feature. The strategy has two parts: make the common case free (browser WASM), and make the powerful case safe and metered (isolated containers).

## 1. Tiers

| Tier | Where | Isolation | Languages (v1) | Cost model | Plans |
|---|---|---|---|---|---|
| **T0** | Browser worker/iframe | Browser origin sandbox; CSP `connect-src 'none'` | JavaScript, TypeScript, HTML/CSS, SQL (sql.js/WASM), Python (Pyodide) | ~$0 server | Free |
| **T1** | gVisor container on a runner VM | Kernel-level syscall filtering, namespaces, read-only root, tmpfs, no egress | Node, Python, Go, Java, C/C++, Ruby, PHP, bash | VM + CPU-seconds | Pro, Team |
| **T2** | Dedicated runner pool (autoscaled), optional Firecracker | microVM hardware-virtualised | T1 languages + dependency install, test runners | Higher | Team |
| **T3** | Not built | — | Arbitrary Docker images | — | Not offered in v1 |

Rules:

1. **T0 is the default.** It is instant, private (code does not leave the browser), and free.
2. **T0 is not a hostile-code boundary.** It runs code the user already trusts enough to paste. We never claim otherwise in UI or docs.
3. **T1+ never shares a kernel with the platform** and never has network egress.
4. **No tier persists across requests.** Each run starts clean; a run that needs state gets a workspace-scoped volume at T2 only.

## 2. Supported runtimes (v1)

***Normative matrix** — versions pinned per release; the UI reads `GET /v1/runtimes`*

| Language | T0 | T1 | Version policy | Default limits |
|---|---|---|---|---|
| JavaScript | ✅ Web Worker | ✅ Node 22 | Major pinned, security minors | 10 s wall, 512 MB, 256 KB output |
| TypeScript | ✅ Transpiled in worker | ✅ Node 22 + tsx | Same as JS | Same |
| Python | ✅ Pyodide (lazy) | ✅ 3.12 | Same | 10 s wall, 512 MB |
| HTML/CSS | ✅ Sandboxed iframe | — | Static preview | 2 s, 64 MB |
| SQL | ✅ sql.js (in-memory) | ✅ Postgres/MySQL client | Engine versions documented | 5 s, 256 MB |
| Go | — | ✅ 1.23 | Same | 10 s, 512 MB |
| Java | — | ✅ 21 | LTS only | 15 s, 768 MB |
| C / C++ | — | ✅ gcc 13 / clang 17 | Same | 10 s, 512 MB |
| Ruby | — | ✅ 3.3 | Same | 10 s, 512 MB |
| PHP | — | ✅ 8.3 | Same | 10 s, 512 MB |
| bash | — | ✅ Restricted shell | No coreutils writes | 5 s, 256 MB |

Unsupported language or tier returns `unsupported_language` with an upgrade hint, never a silent failure ([FR-RUN-05](../00-product/requirements.md#10-execution-and-terminal-fr-run-fr-term)).

## 3. Isolation model (T1)

```mermaid
flowchart TB
    SPA[Browser] -->|POST /v1/runs| API[API]
    API -->|insert job| PG[(Postgres jobs/runs)]
    RUNNER[Runner daemon] -->|SKIP LOCKED claim| PG
    RUNNER --> GVIS[gVisor sandbox]
    subgraph GVIS
      P[process<br/>uid 65534]
      RO[(read-only rootfs)]
      TMP[(tmpfs /tmp 64MB)]
      NET[no network namespace egress]
      L[resource limits]
    end
    RUNNER -->|stream chunks| PG
    API -->|WS| SPA
```

Mandatory controls:

| Control | Setting |
|---|---|
| Runtime | `runsc` (gVisor) with a pinned, reviewed config; `--network=none` |
| Root filesystem | Read-only base image, per-language, digest-pinned |
| Writable paths | `/tmp` tmpfs only, 64 MB, `noexec` where possible |
| User | Unprivileged (`65534`), no capabilities, `no-new-privileges` |
| Process limits | PID cap, fork bomb protection, `ulimit` set by cgroup |
| CPU | `cpu.max` quota; wall-clock kill by supervisor |
| Memory | `memory.max`; OOM kills the sandbox only |
| Output | Capped 256 KB default; truncation marker; artifacts to object storage |
| Env | Whitelisted env only; no platform secrets, no DB credentials |
| Filesystem mount | Only the project's files for the run, copied read-only |
| Time | Supervisor hard kill at `wallMs`; runner reaps orphans |
| Network | No interfaces except loopback; DNS disabled; egress blocked at netfilter and namespace |
| Syscalls | gVisor platform intercepts; documented permissive set |
| Seccomp (fallback runtime) | Deny-list of dangerous syscalls when gVisor unavailable |

**Fail closed.** If the sandbox cannot be verified (gVisor missing, config drift), the runner refuses to start and reports `runner_unavailable`. It never falls back to running code on the host.

### 3.1 Why gVisor by default

| Option | Isolation strength | Ops cost | Verdict |
|---|---|---|---|
| Plain Docker/runc | Weak (shared kernel), escape-prone | Low | **Never** for untrusted code |
| Rootless Podman + seccomp | Moderate | Low | Acceptable only for trusted/internal code |
| **gVisor (runsc)** | Strong userspace kernel | Moderate | **Default T1** — mature, runnable on normal VMs |
| Kata Containers | Strong (VM) | High (nested virt) | Option at T2 if needed |
| Firecracker | Strongest, fast boot | High (KVM hosts, image pipeline) | T2b at scale |
| Managed (E2B/Modal) | Strong, vendor-operated | Low ops | Phase 3 stopgap if runner ops slip |

## 4. Job lifecycle

```mermaid
stateDiagram-v2
    [*] --> queued
    queued --> running: claimed by runner
    queued --> canceled: user cancels
    queued --> failed: quota/permission recheck fails
    running --> succeeded: exit 0
    running --> failed: nonzero exit
    running --> timeout: wall clock exceeded
    running --> canceled: user cancel
    succeeded --> [*]
    failed --> [*]
    timeout --> [*]
    canceled --> [*]
```

- **Claim:** `UPDATE … WHERE status='queued' … FOR UPDATE SKIP LOCKED RETURNING` — no coordinator needed.
- **Heartbeat:** runner updates `locked_at` every 5 s; the reaper requeues stale jobs (crash recovery) after 30 s.
- **Idempotency:** a run ID executed twice yields the same terminal status; output chunks are append-only with sequence numbers.
- **Cancellation:** sets a flag; runner kills the container and marks canceled.
- **Streaming:** chunks inserted and pushed over the WS channel; the client may also poll chunks.
- **Quota:** checked at submit and before run; metered after (`usage_meters`), with a hard stop at zero balance ([FR-BILL-05](../00-product/requirements.md#16-billing-and-plans-fr-bill)).

## 5. Abuse controls

| Vector | Control |
|---|---|
| Crypto mining / infinite loop | CPU quota + wall clock + per-identity concurrency (default 1 free, 3 pro) + daily minutes |
| Fork bombs | PID cap + cgroup pids.max |
| Memory bombs | `memory.max` with OOM kill; output cap |
| Disk bombs | tmpfs size cap, no persistent writes at T1 |
| Network scanning | No interfaces; egress denied; DNS disabled |
| Container escape attempts | gVisor + non-root + no caps + read-only root; escape test corpus per release |
| Prompt-injection style abuse via output | Output rendered as plain text in a terminal; ANSI restricted to a safe allowlist |
| Enumeration of platform internals | No `/proc` host view, no env secrets, no service sockets |
| Coordinated abuse | Anonymous identity reputation, CAPTCHA escalation, IP-hash rate limits |

Free tier hard stops are visible before they are hit: a banner at 80% of daily execution minutes, and an explicit `quota_exceeded` with reset time.

## 6. T0 (browser) design

- **JavaScript/TypeScript:** run in a dedicated Web Worker with a timeout (terminate worker on exceed) and a message-based stdio shim. TS transpiled with `esbuild-wasm` or `sucrase` in-worker.
- **HTML/CSS:** sandboxed iframe with `sandbox="allow-scripts"`, no `allow-same-origin`, CSP `connect-src 'none'`, and no access to platform cookies.
- **Python (Pyodide):** lazy-loaded only on first Python run, cached immutably; stdout/stderr piped to the run panel; memory is the browser tab's.
- **SQL:** sql.js for in-memory SQLite; hosted Postgres/MySQL only at T1 with a short-lived, least-privilege connection scoped to a sandbox database.
- **Limits:** a 10 s wall timer, output cap, and a clear "runs in your browser" label.

T0 output is **not** uploaded unless the user saves it; no code content leaves the machine ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)).

## 7. Terminal design

- `xterm.js` in the run panel, attached to a run channel over the existing authenticated WS gateway ([FR-TERM-03](../00-product/requirements.md#10-execution-and-terminal-fr-run-fr-term)).
- T1+ only; stdin frames are rate-limited and size-capped; the runner forwards to the process stdin.
- Resize events forwarded as control frames; TTY is allocated with a fixed size until resize.
- ANSI allowlist: SGR colors/styles and cursor movement; no device-control sequences that could inject clipboard or title changes.
- Session ends when the process exits or after 5 min idle; orphan reaper on the runner.
- Copy/paste works natively; "clear" resets the local buffer only.

## 8. Runner deployment

| Concern | Design |
|---|---|
| Placement | Separate VM(s), never on the API VM; private network, no inbound except from the app |
| Image supply | Digest-pinned images built in CI, scanned (Trivy), signed; runner verifies digest |
| Concurrency | `cpu_cores × 2` default; queue depth alert at 20 |
| Autoscale | Manual at S1–S2 (alerts), scheduled pool at S3 |
| Updates | Drain → replace → verify smoke run; no in-place image changes |
| Observability | Per-run duration, exit codes, timeouts, OOM rate, queue wait, escape-test suite result |
| Kill switch | A flag disables T1+ globally and returns `runner_unavailable` with a clear message; T0 stays available |

## 9. Test obligations

| Test | Gate |
|---|---|
| Escape corpus (known container escape PoCs, mount tricks, `/proc` abuse, symlink races) | Must all fail to escape; run per runner image change |
| Network egress attempt (HTTP, DNS, raw socket) | Blocked at T1; logged |
| Fork bomb, memory bomb, output flood, disk fill | Container killed, platform unaffected |
| Timeout and cancellation integrity | Orphan processes reaped ≤ 5 s |
| Output integrity under chunk reordering | Deterministic order via sequence numbers |
| Quota accounting accuracy | Meter within 2% of actual usage |
| Cross-tenant isolation | A run cannot read another workspace's files (mount test) |

See [testing](../03-operations/testing.md#5-security-testing).

## 10. Cost controls specific to execution

| Lever | Effect |
|---|---|
| T0 default for free tier | Removes the largest variable cost ([NFR-COST-03](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)) |
| Per-run wall clock | Caps worst-case CPU spend |
| Concurrency = 1 free | Prevents parallel abuse |
| Output caps | Bounds storage and bandwidth |
| Runner VM autoscale by queue depth | Pay for capacity when used |
| Spot/preemptible runner VMs | 60–70% cheaper for interruptible jobs (T2) |
| No always-on per-session containers | Removes the report's implied idle cost |

Projected marginal cost per free run is ≤ $0.002, metered and reviewed monthly in [costs](../03-operations/costs.md#3-unit-economics).

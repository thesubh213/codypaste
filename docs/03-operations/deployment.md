# Deployment and Operations

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Platform
**Related:** [ADR-0006](../02-decisions/0006-deployment-topology.md) · [observability](./observability.md) · [security](./security.md) · [costs](./costs.md)
**Requirements:** NFR-MAINT-02, NFR-REL-01..06, NFR-SEC-01..02

How CodyPaste is built, shipped, backed up, and recovered. This is an operator document: if a step here is not reproducible by someone who has never deployed it, the document is wrong.

> **Implemented website:** the marketing site at `https://codypaste.link` is deployed to
> **Oracle Cloud + Cloudflare** and maintained privately, outside this repository. The
> application topology below remains the target
> for the hosted API, database, and editor.

## 1. Environments

| Environment | Purpose | Data | URL | Deploy |
|---|---|---|---|---|
| **local** | Development | Seeded fixtures, ephemeral | `localhost:5173` / `:3000` | `docker compose up` |
| **preview** | Per-PR | Ephemeral DB or branch | `pr-<n>.preview.codypaste.link` | CI on PR |
| **staging** | Pre-production, prod-like | Anonymized snapshot of prod, refreshed weekly | `staging.codypaste.link` | CI on merge to `main` |
| **production** | Real users | Real | `codypaste.link` | Tag + manual approval |

Rules: production data never leaves production except as an anonymized, access-controlled snapshot for staging. Preview environments are destroyed on PR close.

## 2. Local development

```bash
# Prerequisites: Node 22, Docker, pnpm 9
pnpm install
cp .env.example .env             # no real secrets required
docker compose up -d db mailpit  # Postgres 16 + Mailpit
pnpm db:migrate && pnpm db:seed
pnpm dev                         # web :5173, api :3000, worker in-process
```

- **No cloud dependency is required to run the product.** WASM execution works offline; container execution is disabled by a flag.
- Seed data includes a pad, a project with 20 files, a PDF-free fixture set, and two users with roles.
- `.env.example` documents every variable and marks which are required.
- Tests run against the same Compose database, or a per-worker schema for parallel runs.

## 3. Build and artifact

| Artifact | Build | Tag | Contents |
|---|---|---|---|
| `codypaste-api:<sha>` | Multi-stage Docker | Immutable SHA; `latest` in dev only | Node 22 slim, compiled TS, migrations |
| `codypaste-web:<sha>` | `vite build` | Content-hash assets | Static `dist/` |
| `runner-<lang>:<sha>` | Per-language images | Digest-pinned | Read-only base + runtime |
| OpenAPI/JSON Schema | Generated in CI | Committed | Served at `/v1/openapi.json` |

- Images are scanned (Trivy) and signed (cosign). CI fails on high/critical.
- Source maps for the web are uploaded to Sentry with PII scrubbing.
- Reproducible builds: pinned base image digests, lockfile enforced (`--frozen-lockfile`).

## 4. Pipeline

```mermaid
flowchart LR
    PR[Pull request] --> L[Lint + typecheck]
    L --> U[Unit + component tests]
    U --> I[Integration: API + DB]
    I --> C[Convergence fuzz]
    C --> B[Build images + web]
    B --> P[Preview deploy]
    P --> E[E2E Playwright]
    E --> A[Accessibility + bundle budgets]
    A --> M[Merge to main]
    M --> S[Deploy staging + smoke]
    S --> AP{Manual approval}
    AP -->|yes| PRD[Blue/green production]
    PRD --> SM[Smoke + SLO watch 30 min]
```

Gates (non-negotiable, from [testing](./testing.md)):

1. `pnpm lint` and `tsc --noEmit` clean.
2. Unit/component coverage floor on changed modules.
3. Integration tests against a real Postgres.
4. Convergence fuzz green.
5. E2E: create → edit → share → run → snapshot → restore.
6. Bundle budgets and axe checks pass.
7. Migration dry-run on a staging snapshot.

## 5. Production deploy

**Blue/green with connection draining** ([ADR-0006](../02-decisions/0006-deployment-topology.md)):

```mermaid
sequenceDiagram
    participant CI
    participant LB
    participant B as Blue (current)
    participant G as Green (new)
    CI->>G: pull image, start, healthcheck /healthz
    CI->>G: run migrations (expand-only)
    CI->>LB: shift 5% canary
    CI->>CI: watch error rate + p95 for 10 min
    alt healthy
        CI->>LB: shift 100%
        CI->>B: drain connections (max 120 s), stop
    else degraded
        CI->>LB: shift 0% to green
        CI->>G: stop
    end
```

- **Migrations are expand-only during deploy**; contract steps ship in a later release. No migration may break a running old version.
- **WebSocket draining:** stop accepting new sockets on the old VM, send `control: {type:"force_reload"}` at 90 s, close at 120 s. Clients keep local state and reconnect to the new VM; no acknowledged edits are lost.
- **Feature flags** gate risky surfaces (IDE mode, video, billing) so a rollback can be a flag flip, not a deploy.
- **Rollback:** repoint LB to the previous blue VM (kept warm for 24 h), or `docker compose up -d app:<previous-sha>`. Target ≤ 5 min ([NFR-MAINT-02](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).

## 6. Configuration and secrets

| Class | Source | Rotation |
|---|---|---|
| Public build config (`VITE_*`) | CI env, inlined | Per release |
| Server config | Env file mounted via Docker secret | Change-controlled |
| DB credentials | Managed DB + secret | 90 days |
| OAuth client secrets | Provider console + secret | 180 days or on incident |
| Signing keys (anonymous identity, share tokens) | Secret + KMS-encrypted | 90 days, with `kid` rotation |
| Stripe keys | Stripe dashboard + secret | 180 days |
| Runner signing | CI cosign keys | 90 days |
| Session secret | Secret | 90 days, invalidates sessions (announced) |

Rules: no secret in the repo, no secret in build logs, no secret in error reports. A startup check fails fast if a required variable is missing. `kid`-based rotation means two keys are valid during rotation.

## 7. Backups and disaster recovery

| Asset | Mechanism | Frequency | RPO | RTO |
|---|---|---|---|---|
| Postgres | Managed PITR + daily snapshot, encrypted | Continuous WAL | ≤ 5 min | ≤ 4 h restore |
| Object storage (R2) | Versioning + lifecycle, cross-bucket replication (Pro) | Continuous | ≈ 0 | ≤ 1 h |
| Secrets | Encrypted offline export | On change | — | ≤ 1 h |
| Config/Compose | Git | Every change | — | Minutes |
| Analytics | Derived, 30-day retention | Continuous | 24 h acceptable | Rebuildable |

**Restore drill** quarterly: restore Postgres to a scratch instance, run migrations to head, start the app pointed at it, open a seeded pad, verify snapshot restore. Record duration and gaps in the ops log. Target RTO ≤ 1 h for a warm standby at S2.

**Total loss scenario:** provision new VM from runbook, restore DB, upload web assets from the last tagged release, rotate all secrets, announce. Documented step-by-step, no tribal knowledge.

## 8. Scaling playbook

Numbers and triggers: [stack § 7](../01-architecture/stack.md#7-trigger-based-scale-out). Operator actions per stage:

| Signal | Action |
|---|---|
| App CPU > 60% p95 for 7 days | Resize VM vertically (one step), review per-connection memory |
| WS connections > 2k per replica | Add replica behind LB with sticky routing by document hash |
| DB connection saturation > 70% | Add pgBouncer, then read replica for read paths |
| Doc write p95 > 50 ms | Increase flush interval, add batching, then Redis hot-doc layer |
| Search p95 > 500 ms | Add GIN index tuning → Meilisearch |
| Queue pickup p95 > 2 s | Add worker replica(s), then dedicated queue |
| Runner queue depth > 20 | Add runner VM; review per-run limits |
| Region latency breach | Evaluate S4 multi-region; do not premature-shard |

Every action has a rollback and a cost line in [costs](./costs.md).

## 9. Degradation modes

Ordered; earlier items degrade before later ones ([NFR-REL-06](../00-product/requirements.md#7-reliability-and-durability-nfr-rel)).

| Mode | Trigger | User-visible behavior |
|---|---|---|
| Awareness throttle | Gateway CPU > 70% | Cursors update slower; editing unaffected |
| Execution queue only | Runner unavailable | Run button shows queued state + ETA class; T0 still works |
| Read-only mode | DB primary unhealthy | Editor stays open, banner "read-only while we recover"; local edits held |
| New sessions paused | Capacity/abuse spike | Landing shows waitlist/retry-after; existing sessions continue |
| Full maintenance | Security/DB event | Status page + banner; sessions drained gracefully |
| Kill T1+ execution | Incident/policy | Pro runs disabled with clear message; T0 available |

The product **never** shows a blank editor without explanation. Every degraded state has copy, an ETA class (not a fake countdown), and a status-page link.

## 10. Incident response

1. **Detect** — SLO alert ([observability § 4](./observability.md#4-alerts)). Page only for user-facing SLO breaches.
2. **Declare** — incident channel, severity (SEV1 data loss/security; SEV2 major feature; SEV3 minor).
3. **Mitigate** — rollback, flag off, scale, or degrade. Fix-forward only after user impact is contained.
4. **Communicate** — status page update within 15 min for SEV1/2; hourly thereafter.
5. **Resolve + review** — blameless postmortem within 5 business days; action items tracked with owners.

Runbook index (each ≤ 1 page): gateway restart/drain, DB failover, restore snapshot, rotate compromised key, revoke mass sessions, disable execution, purge abusive workspace, Stripe webhook backlog, email deliverability.

## 11. Release and change management

- **Semver-ish releases:** weekly cadence at beta; hotfixes as needed. Every production deploy is a tagged commit.
- **Feature flags** for anything user-visible and risky; flag states recorded per release.
- **Database changes:** expand/contract, never destructive in the same release as code that depends on it.
- **Dependency policy:** security patches ≤ 7 days ([NFR-SEC-06](../00-product/requirements.md#8-security-nfr-sec)); framework majors at most once per phase.
- **Communication:** changelog in-app; breaking API changes announced ≥ 90 days with `Sunset` headers ([api § 1](../01-architecture/api.md#1-conventions)).

## 12. Cost operations

Monthly review with [costs](./costs.md): actual vs model, unit costs per 1k DAU, and one optimisation experiment per month. Alerts for budget variance > 20%. No new vendor without a cost line and an off-ramp.

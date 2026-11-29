# ADR-0004: One Postgres + S3-compatible storage; defer Kafka, Redis, Elasticsearch

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Backend
- **Related:** [data model](../01-architecture/data-model.md) · [stack § 5, § 7](../01-architecture/stack.md#5-data-one-postgres-one-object-store) · NFR-SCALE-05, NFR-COST-01..04
- **Supersedes:** the report's "PostgreSQL + Redis + Kafka + S3 + Elasticsearch" topology

## Context

The source report specifies Postgres, Redis, Kafka, S3, and Elasticsearch as launch components, plus ELK. At zero users that topology costs roughly $400–600/mo in idle cluster and control-plane spend, and every component adds a backup story, an upgrade cadence, a failure mode, and a dashboard.

All five serve real needs: relational data, caching/pub-sub, job queues, blobs, and search. The question is whether each need requires a *separate stateful engine on day one*.

## Decision

Launch with **PostgreSQL 16** as the only stateful service (besides object storage) and use it deliberately for five jobs:

| Need | Postgres mechanism | Documented promotion trigger |
|---|---|---|
| Relational data | Tables + transactions | — |
| Cache / ephemeral | In-process LRU + `expires_at` rows | > 2 app replicas or p95 DB contention |
| Pub/sub hints | `LISTEN/NOTIFY` + in-process event bus | > 2 replicas or > 10k msg/s |
| Job queue | `jobs` table + `FOR UPDATE SKIP LOCKED` worker | > 50k jobs/day or delay > 5 min |
| Search | `tsvector` + GIN + `pg_trgm`, ACL-joined SQL | > 250k docs or p95 > 500 ms |

Blobs go to **Cloudflare R2** (S3 API, zero egress) with signed URLs. Redis is **not installed at launch**. Kafka, RabbitMQ, Elasticsearch, and ELK are **not installed at launch**.

## Options considered

| Component | Report choice | Our choice | Why |
|---|---|---|---|
| Primary DB | Postgres | **Postgres** | Agreed — relational integrity for permissions, audit, jobs |
| Cache | Redis | **In-process + PG** | A single app process has no shared cache need; adding Redis later is a client swap |
| Queue | Kafka | **`jobs` table** | Transactional with domain writes; no broker ops; sufficient to 50k jobs/day |
| Pub/sub | Redis pub/sub | **`LISTEN/NOTIFY`** | Workable for 2 replicas; no new service |
| Blobs | S3 + CloudFront | **R2** | Zero egress fees; S3-compatible |
| Search | Elasticsearch | **Postgres FTS** | Same query can join ACLs; no cluster to run |
| Logs | ELK | **Pino → Loki/Grafana Cloud** | Managed, cheaper, 14-day retention |

## Consequences

**Positive**

- **One backup/restore/PITR story.** Disaster recovery is a database restore, not five coordinated restores.
- Idle cost drops by an order of magnitude ([costs](../03-operations/costs.md)).
- Jobs are transactional with user actions: a failed write and a queued snapshot cannot diverge.
- Search cannot leak across tenants because ACL joins are in the same SQL statement.

**Negative / accepted**

- Postgres carries more load: connections, FTS, jobs. Mitigated by statement timeouts, pgBouncer when replicas appear, and per-module query budgets.
- `SKIP LOCKED` queues are less flexible than Kafka (no replay, partitioning, or consumer groups). Acceptable: our jobs are idempotent and retryable; the trigger is documented.
- Postgres FTS ranking is weaker than Elasticsearch. Acceptable for v1: code search values literal identifier matching (`simple` config) over linguistic relevance.
- Object storage vendor lock is limited by the S3 API; migration is a copy job.

**Neutral**

- Redis may arrive at S2 for caching/sessions without changing the data model. This is an operational addition, not a redesign.

## Verification

- Beta monthly bill shows no line items for Redis, Kafka, ES, or ELK ([NFR-COST-04](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).
- Job queue: 10k jobs/hour sustained with p95 pickup < 2 s in a soak test.
- Search: 250k document corpus, p95 ≤ 300 ms ([FR-SEARCH-01](../00-product/requirements.md#15-search-fr-search)).
- Failover drill: restore Postgres from PITR into a fresh instance and serve a session.

## Revisit if

- Gateway replicas exceed 2 and cross-replica fan-out latency affects presence/sync → Redis.
- Job volume exceeds 50k/day or delayed work is user-visible → managed queue.
- Search p95 exceeds 500 ms or document count exceeds 250k → Meilisearch (simple, cheap) before Elasticsearch.
- Compliance requires log retention beyond 90 days → dedicated log storage.

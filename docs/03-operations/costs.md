# Costs and Unit Economics

**Status:** Draft `v0.1` · **all numbers provisional** · 2026-11-20
**Owners:** Founders, Platform
**Related:** [stack](../01-architecture/stack.md) · [ADR-0004](../02-decisions/0004-persistence-and-infra.md) · [ADR-0006](../02-decisions/0006-deployment-topology.md) · [observability](./observability.md)
**Requirements:** NFR-COST-01..04, NFR-SCALE-05

The report's cost model assumes an enterprise topology at every stage. This model keeps the feature set, changes the topology, and states every assumption so it can be checked.

> **Price verification.** All vendor prices below are planning estimates captured 2026-11-20. Before any spend commitment, re-verify on the vendor's pricing page and record the date in the change log. Ranges are used deliberately: a single number implies false precision.

## 1. What drove the original estimate

| Report element | Approx. idle cost | Needed at launch? |
|---|---|---|
| Kubernetes control plane + nodes | $150–400 | No — 1–2 VMs |
| Kafka cluster | $100–250 | No — Postgres queue |
| Elasticsearch cluster | $100–300 | No — Postgres FTS |
| Redis Cluster | $50–150 | No — in-process + PG |
| ELK stack | $100–250 | No — Pino + Loki free tier |
| Auth0 per-MAU | $0–500+ | No — Better Auth |
| Twilio Video per-minute | variable | No — JaaS free to 25 MAU |
| Always-on container runners | $200–800 | No — browser WASM free tier |
| SSR Node fleet | $50–200 | No — static SPA on CDN |
| S3 + CloudFront egress | $20–200 | Partly — R2 zero egress |
| **Idle baseline** | **≈ $700–2,500/mo** | **This plan: ≈ $0–25/mo** |

## 2. Cost model by stage

### S0 — Development / pre-launch (0 users)

| Item | Choice | Monthly |
|---|---|---|
| Frontend | Cloudflare Pages free / R2 + CDN | $0 |
| API | local + free preview deploys | $0 |
| Database | Neon/Supabase free tier **or** local Docker | $0 |
| Object storage | R2 free tier (10 GB) | $0 |
| Email | Resend free (3k/mo) | $0 |
| Errors | Sentry free | $0 |
| Metrics/logs | Grafana Cloud free | $0 |
| Domain | amortized | ≈ $1–2 |
| **Total** | | **$0–25** |

### S1 — Public beta (≤ 1k DAU, ≤ 200 concurrent editors)

| Item | Spec | Monthly |
|---|---|---|
| App VM | 2 vCPU / 4 GB (API + gateway + worker) | $12–24 |
| Managed Postgres | 1 vCPU / 2 GB / 50 GB, PITR | $15–25 |
| Object storage | R2 50 GB + ops | $1–2 |
| Cloudflare | Free/Pro | $0–20 |
| Runner VM (T1 only, optional at beta) | 2 vCPU / 4 GB, spot | $0–12 |
| Email, errors, metrics | free tiers | $0 |
| Backups | included in managed PG | $0 |
| **Total** | | **$40–90** |

Headroom check: 200 concurrent connections at ≈ 0.6 MB average per connection ≈ 120 MB doc memory; well inside 4 GB. Peak flush load ≈ 40 tx/s. See [capacity model](#4-capacity-model).

### S2 — Growth (≈ 10k DAU, ≈ 1k concurrent)

| Item | Spec | Monthly |
|---|---|---|
| App VMs × 2 | 4 vCPU / 8 GB each | $48–96 |
| Managed Postgres | 2 vCPU / 8 GB / 200 GB + replica | $70–150 |
| Runner VM(s) | 2 × 4 vCPU, spot | $40–80 |
| Redis (optional at trigger) | 1 GB managed | $10–20 |
| Meilisearch (only at trigger) | small VM | $0–24 |
| Object storage | 500 GB + ops | $8–15 |
| Cloudflare Pro | WAF | $20 |
| Observability | Grafana Cloud paid tier | $0–29 |
| Email | Resend paid | $20 |
| **Total** | | **≈ $220–450** |

Add 30–50% headroom for spikes, egress, and experiments → **$300–650/mo**. The report's equivalent stage is $3k–5k.

### S3 — Scale (≈ 100k DAU, ≈ 10k concurrent)

| Item | Spec | Monthly |
|---|---|---|
| App VMs × 8–12 | 4–8 vCPU | $200–500 |
| Gateway (split) × 2–4 | if triggered | $50–150 |
| Postgres primary + replica | 4–8 vCPU / 32 GB, 1 TB | $300–700 |
| Runner pool | 4–10 VMs, spot, autoscaled | $200–600 |
| Redis | 4 GB | $50–100 |
| Meilisearch | 2 nodes | $60–150 |
| Object storage | 5 TB | $60–100 |
| CDN/WAF | Pro/Business | $20–200 |
| Observability | paid | $50–150 |
| Email/other | | $50–100 |
| **Total** | | **≈ $1,000–2,650** |
| With 50% headroom | | **≈ $1.5k–4k** |

The report's equivalent is $15k–25k. The gap is topology, not features.

## 3. Unit economics

| Metric | Beta target | Growth target | How measured |
|---|---|---|---|
| Infra cost per 1k DAU | ≤ $80 | ≤ $40 | Monthly bill ÷ DAU |
| Infra cost per 1k editor-sessions | ≤ $25 | ≤ $12 | Same |
| Marginal cost per free WASM run | ≤ $0.002 | ≤ $0.002 | Metered CPU/VM share |
| Marginal cost per container run (10 s, 0.5 vCPU) | ≤ $0.004 | ≤ $0.003 | Runner spend ÷ runs |
| Storage cost per active workspace | ≤ $0.06/mo | ≤ $0.04/mo | PG+blob amortization |
| Blended cost per Pro user | ≤ 8% of ARPU | ≤ 5% | Bill ÷ paying users |
| **Marginal cost of LAN mode to us** | **$0** | **$0** | Relays are customer-hosted |
| **Marginal cost of CLI (distribution + hosting)** | **$0** | **$0** | GitHub Releases + static CDN |
| Gross margin target (Pro $10/mo) | ≥ 90% | ≥ 93% | ARPU − infra |

### 3.0 LAN mode economics

LAN mode is the least expensive feature per unit of value in the design:

| Cost | Where it lands |
|---|---|
| Relay compute | **Customer** (a laptop, a mini PC, a classroom machine) |
| Relay storage | **Customer** (memory, optional ≤ 1 GB spill, purged at session end) |
| Bandwidth | A single batched outbound WSS from the relay; **less** cloud traffic than the equivalent cloud-mode session with 30 clients |
| Our infrastructure | **Nothing.** No new VM, no new managed service, no per-seat charge |
| Our support | The real cost: image builds, version policy, "relay won't start" tickets |

Why cloud traffic *drops*: in cloud mode, 30 clients each hold a gateway connection and each update fans out from Postgres-backed state. In LAN mode, one relay connection carries the room, and presence stays hop-local. Classroom sessions are strictly cheaper for us than the same session over the cloud.

The promotion trigger for monetising or hosting relays is a support-volume number, not a cost number ([feature matrix § 4](../00-product/feature-matrix.md#4-deferral-triggers-cost-control-without-feature-loss)).

### 3.1 CLI and device mode economics

| Cost | Where it lands |
|---|---|
| Builds (7 targets) | GitHub Actions free minutes |
| Hosting binaries | GitHub Releases, free |
| Install script / latest.json | Cloudflare Pages/R2, free |
| Signing | Self-managed Ed25519, free |
| **Device-to-device sessions** | **Customer machines.** A paired relay is the customer's hardware, exactly like LAN mode |
| Our infrastructure | **Nothing** |
| Our support | Real cost: editor edge cases, install friction, unsigned-binary warnings |

Two properties worth noting:

1. **Device mode reduces our cloud load.** A room of peers behind one relay carries one upstream connection instead of N, and presence stays local. Like LAN mode, it is strictly cheaper for us than the same session over the cloud.
2. **The only cost we may choose to take on** is OS code signing (~$200–400/yr Windows, $99/yr Apple). It buys install smoothness, not capability. Deferred to Phase 5 and listed in [risks](../04-delivery/risks.md#1-top-risks).

### 3.2 Gating economics

Gating costs nothing to run and is the revenue mechanism. The risk is the opposite of cost: **over-gating suppresses the funnel**. The free tier is therefore defined by product judgment, not by cost — the free tier's actual marginal cost is already near zero ([entitlements § 6](../00-product/entitlements.md#6-what-is-never-gated)).

Execution is the only usage-based cost that can run away. Controls: T0 default, per-run wall clock, concurrency 1 on free, daily minute caps, and a hard stop with a visible balance ([FR-BILL-05](../00-product/requirements.md#16-billing-and-plans-fr-bill)).

### 3.3 Example margin at growth

Assume 10k DAU, 1.5% Pro conversion at $10/mo, $450/mo infra:

- Revenue: 150 × $10 = **$1,500/mo**
- Infra: **$450/mo** (30%)
- Gross margin: **70%** before support/payment fees; with Stripe fees (~3%) and email, ≈ 65%.

The report's topology at the same audience ($3k–5k) would consume 200–330% of revenue. That is the practical reason for this design.

## 4. Capacity model

| Variable | Assumption | Source |
|---|---|---|
| Concurrent editors per 1k DAU | ≈ 6% (60 at 1k DAU) | Industry range for collaboration tools; validate in beta |
| Active docs in memory per editor | 1–3 | Session shape |
| Average doc size | 20–50 KB; p95 200 KB; cap 2 MB | Mixture of interview snippets and small repos |
| Gateway memory per connection | ≈ 0.4–0.8 MB incl. doc | Soak test to confirm |
| Update rate per editor | ≈ 0.5–2 ops/s while typing, ≈ 0.05 idle | Realistic typing |
| Persist rate | ≤ 4 flushes/s per doc (250 ms batching) | Design |
| DB write volume | ≈ 40–400 tx/s at 1k concurrent | Derived |
| Storage per 10k MAU | ≈ 30–60 GB | [data model § 8](../01-architecture/data-model.md#8-sizing-model) |
| Container runs per DAU | ≈ 0.15 (Pro-weighted) | Instrument after launch |

These are hypotheses, not measurements. Each has a test or a dashboard; errors here are corrected in the monthly cost review rather than defended.

## 5. Cost guardrails

| Guardrail | Mechanism | Action |
|---|---|---|
| Budget alarm at 80% | Cloud billing alert → ticket | Review within 1 business day |
| Budget alarm at 130% | Alert → page | Freeze non-essential jobs, investigate |
| Execution runaway | Daily meters + hard stop | Cap per identity/plan; alert at 70% |
| Object storage runaway | Quotas + lifecycle | Evict exports > 7 days, runs > 24 h |
| Log volume | Sampling + 14-day retention | Reduce retention before buying storage |
| Idle resources | Tags + scheduled shutdown | Dev/preview destroyed nightly |
| Vendor creep | New vendor requires a cost line + off-ramp | Review quarterly |
| No committed spend before beta | Only monthly, cancellable plans | Until retention is proven |

## 6. Spend plan (provisional)

| Phase | Duration | Infra/month | One-off | Notes |
|---|---|---|---|---|
| Dev (pre-launch) | 0–3 mo | $0–25 | domain | Free tiers, local |
| Beta | 3–6 mo | $40–90 | pen test (~$3–8k, optional pre-GA) | No revenue required |
| Growth | 6–12 mo | $300–650 | SOC2 readiness (optional) | Cost tracks revenue |
| Scale | 12–18 mo | $1.5k–4k | — | Proven need only |

The report estimates **$1M–$1.5M** to full release with 8 engineers. That is a staffing estimate, not a hosting one. This document covers **infrastructure** only: an order of magnitude below the report's hosting assumptions at every stage.

## 7. What would make this model wrong

| Risk | Effect | Detection |
|---|---|---|
| Documents much larger than assumed | Memory and storage ×5–10 | Soak test in Phase 1 |
| Container demand dominates free tier | Execution cost ×10 | Language mix telemetry in Phase 3 |
| Video adopted heavily | Per-minute or SFU cost | Usage telemetry; gate by plan |
| Log/analytics volume explodes | Observability cost > app cost | Monthly review; sample harder |
| Region latency requires multi-region early | Near-doubling of fixed cost | RUM by geography |
| Managed PG pricing changes | 20–40% swing | Price verification before commit |
| **Neon Free tier cap hit** (1 GB/project or 100 CU-hours) | Project suspends → outage, not a bill | `pg_database_size` and CU-hour alerts at 70% |

## 8. Price verification

| Vendor | Price used | Verified | Re-verify by |
|---|---|---|---|
| Hetzner/DigitalOcean/Vultr VM | $12–48/VM | 2026-11-20 (estimate) | Before beta |
| Managed Postgres (Neon/RDS/Cloud SQL) | $15–700 depending on size | 2026-11-20 (estimate) | Before beta |
| Cloudflare R2 | $0.015/GB-mo, zero egress | 2026-11-20 (estimate) | Before beta |
| Cloudflare Pro | $20/mo | 2026-11-20 (estimate) | Before prod |
| Grafana Cloud | free → $29+ | 2026-11-20 (estimate) | At S2 |
| Resend/Postmark | free → $20 | 2026-11-20 (estimate) | At S2 |
| Stripe | 2.9% + $0.30 | 2026-11-20 (estimate) | Before billing |
| JaaS 8x8 (video) / self-host SFU | free ≤ 25 MAU → ~$0.35/MAU | 2026-11-20 (verified) | Before video |

## 9. Monthly cost review agenda

1. Actual vs model by line, variance > 20% explained.
2. Cost per 1k DAU and per 1k sessions.
3. Execution minutes, top spenders, abuse signals.
4. Storage growth and retention job effectiveness.
5. One optimisation experiment with an expected saving and a stop condition.
6. Update this document's change log and re-verify any price older than 90 days.

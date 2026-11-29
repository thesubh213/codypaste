# Risks and Assumptions

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Founders, Architecture
**Related:** [vision § assumptions](../00-product/vision.md#assumptions-to-validate) · [costs § what would make this model wrong](../03-operations/costs.md#7-what-would-make-this-model-wrong) · [security § threat model](../03-operations/security.md#2-threat-model-stride-scoped-to-real-risks)

Risk scoring: **Likelihood** (L/M/H) × **Impact** (L/M/H). Scores of H×H are reviewed weekly until mitigated. Every risk has an owner and a detection signal — a risk without a signal is a wish.

## 1. Top risks

| ID | Risk | L | I | Score | Mitigation | Detection | Owner |
|---|---|---|---|---|---|---|---|
| RISK-01 | **Data loss** (acknowledged edits lost) destroys trust irrecoverably | L | H | **H** | Persist-before-ack, crash tests every PR, WAL, replay | `SLO-03` alert, crash suite | Realtime |
| RISK-02 | **Sandbox escape** or abuse of execution | M | H | **H** | gVisor, no egress, read-only root, escape corpus, kill switch | Escape suite, egress tests, anomaly alerts | Platform/Security |
| RISK-03 | **Cost overrun** before revenue (execution, storage, logs) | M | H | **H** | T0 default, quotas, hard stops, budget alerts at 80/130% | Metering, monthly review | Founders |
| RISK-04 | **Scope creep** — full report scope with a 2–4 person team | H | H | **H** | Phased exit criteria, deferral triggers, feature parity review | Phase reviews, roadmap slips | Product |
| RISK-05 | **Cross-tenant leak** (IDOR/BOLA) | L | H | **H** | Object-level authz, matrix tests, ACL-joined search | Authz suite, pen test | Backend |
| RISK-06 | **Yjs memory/tombstone blowup** on large projects | M | M | **M** | Per-file docs, 2 MB cap, compaction, soak tests | `cody_doc_memory_bytes`, compaction metrics | Realtime |
| RISK-07 | **Latency SLO miss** for distant users (single region) | M | M | **M** | Region selection for initial audience, CDN, measured before multi-region | RUM by geography, synthetic probes | Platform |
| RISK-08 | **Anonymous abuse** (spam, illegal content) at open signup | H | M | **H** | Rate limits, reputation, CAPTCHA, moderation, TTL purge | Abuse reports, reputation signals | Product/Admin |
| RISK-09 | **Hosting/runner ops burden** exceeds team capacity | M | M | **M** | Managed services, single deployable, runbooks, managed-execution stopgap | Pages/week, deploy incidents | Platform |
| RISK-10 | **Competitor copies the fast path** (big IDE adds instant anonymous mode) | M | M | **M** | Differentiate on trust (history/deletion), teaching mode, price | Market watch | Founders |
| RISK-11 | **No willingness to pay** (A1 fails) | M | H | **H** | Pricing test before Phase 4, usage-based compute as value | Fake-door conversion, interviews | Founders |
| RISK-12 | **Browser/Safari WebSocket + IndexedDB quirks** break offline | M | M | **M** | Matrix tests, bounded persistence, grace fallback | Browser CI, error telemetry | Frontend |
| RISK-13 | **Accessibility regressions** accumulate with feature velocity | M | M | **M** | axe in CI, manual SR pass per phase, design-system primitives | CI gate, audit | Frontend |
| RISK-14 | **Legal/PR risk** from minors or leaked interview content | L | H | **H** | No tracking, retention, deletion, ToS, moderation, takedown process | Reports, DSARs | Founders |
| RISK-15 | **Vendor lock-in** (storage, auth, email, video) | M | L | **L** | S3 API, OIDC-shaped auth, SMTP, replaceable video adapter | Adapter coverage | Architecture |
| RISK-16 | **Dependency/supply-chain compromise** | L | H | **M** | Lockfile, SBOM, audit, pinned digests, review of new deps | Secret scan, CI audit | Platform |
| RISK-17 | **Founder/team bus factor** | M | H | **H** | Docs-first (this set), runbooks, no tribal knowledge, IaC | Onboarding drill | Founders |
| RISK-18 | **Execution language gap** drives users away (T0 too limited) | M | M | **M** | Clear matrix, upgrade prompts, T1 on Pro, telemetry | T0 failure rate, language mix | Product |
| RISK-19 | **LAN relay support load** ("won't start", clock/version skew) consumes engineering time | M | M | **M** | Single actionable errors, `relay doctor` command, version policy, runbook, non-engineer pilot | Relay ticket share, join success rate | Platform |
| RISK-20 | **Plaintext LAN transport** exposes a session on an untrusted network | M | M | **M** | Badged state, one-time warning, optional TLS + pinning, trusted-network use-case only, no credentials beyond a scoped token | Support reports; TLS adoption | Security |
| RISK-21 | **Lease sharing** lets an outside party join a LAN session | M | M | **M** | Short `exp`, optional actor binding + PIN, participant list, one-click revoke, relay cap | Join rejections, revoke events | Security |
| RISK-22 | **Relay becomes a second product** (scope creep, hosting, SLAs) | M | M | **M** | Self-hosted only at launch; ADR-0007 states it explicitly; hosted relay is a paid add-on behind a support-volume trigger | Roadmap drift, support volume | Founders |
| RISK-23 | **CLI file corruption** (bad write, partial save) destroys trust | L | H | **H** | Atomic rename + fsync, dirty-hold, never overwrite unsynced bytes, SIGINT tests | Crash suite, user reports | CLI |
| RISK-24 | **CLI echo loop** floods the gateway and burns bandwidth | M | M | **M** | Three independent suppression guards; event-count assertions in CI | Loop test, gateway rate limits | CLI |
| RISK-25 | **Offline host is a single point of failure** for an air-gapped session | M | H | **H** | Spill opt-in, explicit labeling to all peers, `publish` when online, documented limitation | `kill -9` recovery test | CLI |
| RISK-26 | **Premium gating bypassed** by patching the CLI | M | M | **M** | Server-side enforcement only; client checks are UX; forged-client test in CI | Server denial logs | Backend |
| RISK-27 | **Gating backlash** — free tier feels crippled, hurting funnel | M | H | **H** | Free tier keeps anonymous collab, 1 file, local run, export; never gate export/accessibility | Activation and free→paid funnel metrics | Product |
| RISK-28 | **Two-language maintenance** (Go CLI + TS server) slows releases | M | M | **M** | Hard boundary: no shared code, protocol-only; conformance suite; `govulncheck` in CI | Release cadence | CLI |
| RISK-29 | **Unsigned binaries scare users** (SmartScreen/Gatekeeper) | H | M | **H** | Signature verification path documented; install script verifies; certificate purchase decision in Phase 5 | Install friction, support tickets | Platform |
| RISK-30 | **Unpinned/compromised download** | L | H | **M** | Ed25519 signature over checksums, fail-closed `update`, published key | Signature verification in CI | Platform |

## 2. Assumptions to validate

| # | Assumption | If false | Validation | Deadline |
|---|---|---|---|---|
| A1 | Users pay for history, private workspaces, compute | Business model fails → reposition as OSS/self-host or education-only | 20 interviews + fake-door | Before Phase 4 |
| A2 | Anonymous → claim conversion ≥ 8% | Persistence features are underused → simplify projects | Instrument claim flow | Phase 2 exit |
| A3 | Browser WASM covers ≥ 70% of free runs | Execution cost rises; free tier needs tighter caps | Language mix telemetry | Phase 3 exit |
| A4 | Yjs holds within memory/latency budgets | Realtime architecture changes (Loro/OT consideration) | Soak + fuzz | Phase 2 exit |
| A5 | Single region meets latency for initial audience | Multi-region earlier → fixed cost roughly doubles | RUM by geography | Beta + 4 weeks |
| A6 | 2–4 engineers can deliver Phase 1–2 | Timeline extends or scope sequencing changes | Phase velocity | Phase 1 exit |
| A7 | Postgres FTS suffices until 250k docs | Search engine earlier | Corpus test | Phase 4 |
| A8 | Interviewers are the beachhead segment | Rethink ICP; maybe education first | Acquisition cohort analysis | Beta + 8 weeks |
| A9 | Users accept 30-day pad TTL | TTL or claim UX changes | Support requests, interviews | Beta + 8 weeks |
| A10 | JaaS embed is acceptable for video (free ≤ 25 MAU) | Self-host SFU earlier | Usage and feedback | Phase 4 |
| A11 | Classroom/on-site users can run a relay (one command / one container) | Onboarding cost too high → hosted appliance or installer | 5 classroom pilots; join-time metric | Phase 2 exit |
| A12 | LAN mode is adopted where it matters (classrooms, offices) rather than as a novelty | Deprioritise L2; keep L1 | LAN session share of total sessions | Beta + 8 weeks |
| A13 | Developers prefer a CLI over the browser for their own files | Reallocate CLI scope to browser IDE features | CLI `connect` share of sessions; installs | Phase 3 exit |
| A14 | Gating `watch`/`diff`/`restore` converts rather than alienates | Loosen free tier; consider 3-file `watch` | Free→paid funnel, churn interviews | Phase 4 + 4 weeks |
| A15 | Users trust a pin/code for offline pairing | Require signed offline pairing or restrict to Pro | Pilot feedback, support volume | Phase 3 |

## 3. Technical debt we are consciously taking

| Debt | Why | Repay trigger |
|---|---|---|
| Yjs gateway in the API process | One deployable, fewer moving parts | Gateway CPU > 60% p95, or WS errors > 0.5% |
| Postgres job queue | Transactional with domain writes | > 50k jobs/day or pickup p95 > 5 min |
| Postgres FTS | ACL joins in one query, no cluster | > 250k docs or p95 > 500 ms |
| Single region | Cost until proven need | Latency SLO breach for > 15% traffic |
| Compose deploys | Simplicity for 1–2 VMs | Capacity ceiling 2 months, or 2 deploy incidents |
| Anonymous reputation heuristics | No ML/fraud team yet | Abuse rate > 2% of sessions |
| Diff computed on demand | No dedicated diff service | p95 diff > 1 s on 2 MB inputs |
| No E2EE | Breaks search/compaction; evaluate later | Enterprise/education demand (A1) |
| Managed execution stopgap possible | Runner ops may delay launch | Only if Phase 3 slips; must be reversible |
| LAN relay as a separate artifact | Same protocol; unlocks classrooms and on-site interviews | If its own image/version policy becomes a release bottleneck, ship the relay as a mode of the app image |
| Optional TLS only on LAN | Installing a CA on 30 devices is unrealistic | School/enterprise demand, then ship a managed CA flow |
| No relay-to-relay mesh | Avoids split-brain decisions | Multi-site demand proves cloud bridge too slow |

## 4. Watch list (not yet risks)

- Loro maturity as a faster CRDT; might reduce memory cost.
- WebContainers licensing for Node-in-browser.
- Browser support for `SharedArrayBuffer`/workers affecting T0 Python performance.
- Serverless WebSocket platforms (Cloudflare Durable Objects) as a gateway replacement at S3.
- Regulatory changes for education data handling.
- Major cloud price changes affecting the cost model.

## 5. Review cadence

- **Weekly:** RISK-01, 03, 04, 08 (the H×H or velocity-critical ones).
- **Per phase exit:** full register, assumptions, debt triggers.
- **Monthly:** cost-related risks with the cost review.
- **Post-incident:** add or update a risk with the detection signal that failed.

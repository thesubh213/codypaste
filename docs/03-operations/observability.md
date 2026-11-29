# Observability, SLOs, and Analytics

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Platform
**Related:** [deployment](./deployment.md) · [costs](./costs.md) · [requirements NFR-PERF/REL](../00-product/requirements.md#5-performance-nfr-perf)
**Requirements:** NFR-PERF-01..08, NFR-REL-01, NFR-COST-*, NFR-PRIV-01

Observability is scoped to what we promise: latency, reliability, execution health, and unit cost. Everything here maps to a requirement or an SLO. We do not instrument what we do not act on.

## 1. SLIs and SLOs

| ID | SLI | SLO | Window | Alert |
|---|---|---|---|---|
| **SLO-01** | Keystroke → remote visible, p99 in-region | ≤ 150 ms | 28 days rolling | Warning at 1.2×, page at 2× for 15 min |
| **SLO-02** | Session availability (editor + sync) | 99.9% | 28 days | Page at < 99.9% projected |
| **SLO-03** | Acknowledged edits lost | 0 | Continuous | **Page immediately** (SEV1) |
| **SLO-04** | Run success (completed within limits) | ≥ 99% T1, ≥ 97% T0 | 7 days | Warn at < 99.3% |
| **SLO-05** | Run queue wait p95 | ≤ 3 s | 7 days | Warn at 5 s |
| **SLO-06** | Join to editable, p95 | ≤ 1.5 s | 28 days | Warn at 2 s |
| **SLO-07** | Error rate (5xx) on API | ≤ 0.1% | 7 days | Page at 1% for 5 min |
| **SLO-08** | Reconnect success within 3 s | ≥ 99% | 7 days | Warn |
| **SLO-09** | Snapshot creation p95 | ≤ 2 s | 7 days | Warn |
| **SLO-10** | Infra cost per 1k DAU | ≤ $80 beta / $40 growth | Monthly | Budget variance 20% |
| **SLO-11** | LAN edit propagation p99 (same L2 segment) | ≤ 25 ms Wi-Fi 5 / ≤ 15 ms wired | 28 days | Warn at 1.5× |
| **SLO-12** | LAN join p95 (shell + snapshot) | ≤ 800 ms | 7 days | Warn at 1.2 s |

Error budget policy: when a budget is exhausted, feature work that touches that path pauses until the budget recovers or the SLO is renegotiated with an ADR note. No silent SLO edits.

## 2. Metrics (names are stable contract)

### Gateway / realtime

| Metric | Type | Labels |
|---|---|---|
| `cody_ws_connections_active` | gauge | `region`, `replica` |
| `cody_ws_connections_total` | counter | `outcome` (`accepted`,`rejected`,`auth_failed`) |
| `cody_doc_updates_in` / `_out` | counter | `doc_size_bucket` |
| `cody_doc_update_latency_ms` | histogram | `direction` |
| `cody_sync_persist_latency_ms` | histogram | — |
| `cody_sync_flush_backlog_bytes` | gauge | — |
| `cody_awareness_dropped_total` | counter | `reason` |
| `cody_doc_memory_bytes` | gauge | sampled |
| `cody_compaction_runs_total` | counter | `outcome` |

### API

| Metric | Type | Labels |
|---|---|---|
| `cody_http_requests_total` | counter | `route`, `status_class` |
| `cody_http_request_duration_ms` | histogram | `route`, `method` |
| `cody_authz_denied_total` | counter | `route`, `role` |
| `cody_job_queue_depth` | gauge | `kind` |
| `cody_job_pickup_delay_ms` | histogram | `kind` |
| `cody_job_outcome_total` | counter | `kind`, `outcome` |
| `cody_db_pool_in_use` / `_wait_ms` | gauge/histogram | — |
| `cody_search_duration_ms` | histogram | `kind` |
| `cody_snapshot_bytes` | histogram | `kind` |

### Execution

| Metric | Type | Labels |
|---|---|---|
| `cody_run_total` | counter | `tier`, `language`, `outcome` |
| `cody_run_duration_ms` | histogram | `tier`, `language` |
| `cody_run_queue_depth` | gauge | `tier` |
| `cody_run_timeout_total` | counter | `tier`, `language` |
| `cody_run_oom_total` | counter | `tier`, `language` |
| `cody_run_output_bytes` | histogram | `tier` |
| `cody_run_escape_test_result` | gauge | `image_digest` |

### LAN relay

| Metric | Type | Labels | Notes |
|---|---|---|---|
| `cody_lan_relay_sessions_total` | counter | `outcome` | Start/stop success |
| `cody_lan_clients_active` | gauge | `relay_site` | Never content |
| `cody_lan_rtt_ms` | histogram | `transport` (`wired`,`wifi`,`unknown`) | From `relay-rtt` frames |
| `cody_lan_propagation_ms` | histogram | — | SLO-11 measurement |
| `cody_lan_upstream_lag_ms` | histogram | `state` (`online`,`partitioned`) | Relay ↔ cloud |
| `cody_lan_lease_rejected_total` | counter | `reason` | Invalid/expired/mismatch |
| `cody_lan_revocation_latency_ms` | histogram | — | SLO for revoke ≤ 5 s |
| `cody_lan_version_skew` | gauge | `relay_version` | Surfaces stale relays |
| `cody_lan_spill_bytes` | gauge | — | Opt-in spill usage |

Relay metrics are **self-reported and aggregated**: the relay sends counters upstream in batches when online, tagged by a rotating site ID. No file content, no user text, no raw IPs. Offline sessions are reported on reconnect with a bounded backlog.

### Product

| Metric | Type | Notes |
|---|---|---|
| `cody_session_started` / `_ended` | counter | anonymous vs signed-in |
| `cody_session_participants` | histogram | at end |
| `cody_first_edit_latency_ms` | histogram | activation |
| `cody_pad_claimed_total` | counter | conversion |
| `cody_snapshot_created_total` | counter | `kind` |
| `cody_run_clicked_total` | counter | `tier` |
| `cody_project_created_total` | counter | plan |

Rules: **no metric labels may contain file content, user text, email, or raw IP** ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)). High-cardinality IDs are never labels.

## 3. Traces

OpenTelemetry, sampled:

| Span | Attributes | Sampling |
|---|---|---|
| `http.request` | route, status, actor kind, workspace id hash | Head-based 10%, errors 100% |
| `sync.session` | doc size bucket, replica | Head-based 5% |
| `sync.flush` | batch size, latency | 10% |
| `run.execute` | tier, language, duration, outcome | 100% for errors, 10% success |
| `snapshot.create` | files, bytes | 10% |
| `db.query` | statement fingerprint, duration | 5%, slow queries 100% |

Trace propagation: browser RUM → `traceparent` → API → job → runner where applicable. A single pad session's request path is reconstructable from logs and traces without any content ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)).

## 4. Alerts

| Alert | Condition | Route |
|---|---|---|
| Lost-edit suspected | Any ack/durability mismatch or `cody_edit_loss_detected > 0` | Page (SEV1) |
| Sync p99 breach | SLO-01 at 2× for 15 min | Page |
| API 5xx spike | > 1% for 5 min | Page |
| DB unavailable / failover | Health probe failing 2 min | Page |
| Runner unavailable | T1+ runs failing > 10% or runner down | Ticket; page if Pro > 30 min |
| Queue backlog | Pickup p95 > 30 s for 10 min | Ticket |
| Disk/DB growth | > 80% of provisioned | Ticket |
| **DB tier cap** | `pg_database_size` > 70% of the plan cap (1 GB on Neon Free) | Ticket — history purge review before upgrade |
| **DB compute allowance** | CU-hour consumption > 70 of 100/month on Free | Ticket |
| Cost anomaly | Daily spend > 130% of model | Ticket |
| LAN propagation breach | SLO-11 at 1.5× for 24 h | Ticket |
| LAN upstream lag | Relay upstream p95 > 30 s for 15 min | Ticket (site id only) |
| LAN lease rejections spike | > 10% of joins rejected for 10 min | Ticket; possible clock/version skew |
| Security signal | Mass authz denials, escape-test failure, secret scan hit | Page (SEV1) |
| Certificate/domain expiry | < 14 days | Ticket |

Every alert links a runbook and states the user impact and the first action. Alerts without a runbook are not allowed.

## 5. Logging

- **Pino** JSON to stdout; collected by Loki (Grafana Cloud free tier / self-hosted), 14-day retention at beta, 30 days at S3.
- Required fields: `ts`, `level`, `requestId`, `traceId`, `route`, `status`, `durationMs`, `actorKind`, `workspaceIdHash`.
- **Never logged:** file content, chat text, comment text, passwords, tokens, raw IPs, email bodies. Redaction is a library-level allowlist, not regex over free text.
- Sync logs are sampled; a per-document log line is rate-limited to 1/s.
- Audit logs are **not** application logs: they are the append-only table ([data model § 3.7](../01-architecture/data-model.md#37-billing-notifications-audit)).

```json
{"ts":"2026-11-20T09:14:00.123Z","level":"info","requestId":"01J9…","traceId":"4bf9…",
 "route":"PATCH /v1/files/:id","status":200,"durationMs":18,"actorKind":"user",
 "workspaceIdHash":"h_8f2a…","msg":"request.completed"}
```

## 6. Dashboards

| Dashboard | Contents | Audience |
|---|---|---|
| **Editor health** | Connections, p99 propagation, persist latency, backlog, compaction | On-call |
| **Availability** | 5xx, join success, reconnect rate, SLO burn-down | On-call |
| **Execution** | Runs by tier/language, duration, timeouts, OOM, queue depth, escape-test | Platform |
| **Business** | Sessions, participants, claims, retention, run adoption | Founders |
| **Cost** | Spend by component, cost per 1k DAU, execution minutes, storage | Founders/ops |
| **Data** | DB size, table growth, slow queries, index health | Backend |

Dashboards-as-code (JSON in the repo) so they are reviewable and reproducible.

## 7. Product analytics events

Self-hosted, first-party, no third-party pixels. Events are typed in `packages/analytics-contract` and validated at ingest.

| Event | Key properties |
|---|---|
| `session_started` | source (`new`,`link`,`template`), anon/user, language |
| `first_edit` | ms since navigation |
| `session_joined` | role, participant count bucket |
| `pad_claimed` | files, age of pad |
| `run_clicked` | tier, language, outcome |
| `snapshot_created` | kind (`auto`,`manual`) |
| `share_created` | role, password (bool) |
| `signup_completed` | method |
| `plan_viewed` / `checkout_started` | plan |

Consent: no analytics cookies; events are keyed to a rotating anonymous ID with no cross-site identifiers. IPs are truncated before storage and never joined to content. Export/delete covers analytics rows ([FR-DATA-01..02](../00-product/requirements.md#18-data-controls-and-privacy-fr-data)).

## 8. Synthetic monitoring

| Probe | Interval | From |
|---|---|---|
| Anonymous pad create → edit → snapshot | 5 min | 2 regions |
| Two-client propagation (synthetic) | 5 min | 2 regions |
| WASM run smoke (JS/Py) | 15 min | 2 regions |
| T1 container smoke | 15 min | runner region |
| Signup/login/claim flow | 15 min | 1 region |
| Marketing page LCP | Hourly | Lighthouse CI + RUM |

Synthetic failures open an incident automatically only for SLO-02/SLO-07 paths; otherwise they ticket.

## 9. Review cadence

- **Weekly:** SLO burn, top errors, cost per 1k DAU, execution failure reasons.
- **Monthly:** capacity projection, retention/purge job verification, alert noise review (target < 2 pages/week per engineer, [NFR-MAINT-04](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)).
- **Quarterly:** restore drill, escape-test review, dependency and secret audit, SLO renegotiation.

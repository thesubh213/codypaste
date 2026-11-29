# Entitlements and Premium Gating

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Product, Backend
**Related:** [feature matrix](./feature-matrix.md#3-plan-entitlements) · [CLI § 10](../06-cli/spec.md#10-premium-gating) · [API § 11](../01-architecture/api.md#11-billing-notifications-admin) · [billing requirements](./requirements.md#16-billing-and-plans-fr-bill)
**Requirements:** FR-BILL-01..05, FR-GATE-01..12

One document defines what each plan can do. The web app, the CLI, and the API all read the same contract, so gating cannot drift between surfaces. Values are **provisional** until the pricing test (A1) validates them.

---

## 1. Why this is a separate document

Gating gets specified three times in practice — once in marketing, once in the web UI, once in the CLI — and then the three disagree. This document exists to prevent that.

**Single source of truth:** the server returns an `entitlements` object for every authenticated or anonymous actor. Clients render and fail early from that object; they never hardcode plan rules.

```json
{
  "plan": "pro",
  "source": "server",
  "fetchedAt": "2026-11-20T14:30:00Z",
  "expiresAt": "2026-11-20T14:35:00Z",
  "limits": {
    "projects": null, "files_per_project": 200, "bind_files": 50,
    "concurrent_editors": 50, "history_days": 90, "snapshots": 100,
    "concurrent_serves": 4, "lease_hours": 8, "peers_per_serve": 50,
    "execution": { "tier": "container", "minutes_per_period": 300 },
    "search": "all_projects", "video": "embedded"
  },
  "features": {
    "watch": true, "diff": true, "restore": true, "import": true,
    "sandbox": true, "guest_leases": false, "multi_site": false,
    "sso": false, "audit_export": false
  }
}
```

`null` means unlimited. `source` is `server` | `cache`; a `cache` source older than 24 h must be treated as expired.

---

## 2. Enforcement model

```mermaid
flowchart LR
    U[User action] --> C[Client check<br/>fast fail, good message]
    C -->|allowed locally| R[Server request]
    R --> S{Server re-checks<br/>entitlement}
    S -->|allowed| X[Execute]
    S -->|denied| D[403 quota_exceeded<br/>+ upgrade URL]
    C -->|denied locally| D2[exit 9 / UI prompt]
```

| Principle | Consequence |
|---|---|
| **Server is the only authority** | A patched CLI or a modified browser gains nothing ([FR-GATE-01](#5-requirements)) |
| **Clients fail early for UX, not security** | The CLI reads entitlements to print a good message, then the server decides |
| **Deny by default** | An unknown feature key is `false`; an unknown limit is the most restrictive value |
| **Downgrade degrades, never deletes** | Over-limit data becomes read-only ([FR-BILL-03](./requirements.md#16-billing-and-plans-fr-bill)) |
| **Gating is visible** | `status`/`/v1/me` always exposes the plan and the limits that apply |

---

## 3. Plan matrix (provisional)

### 3.1 Collaboration

| Capability | Free | Pro | Team |
|---|---|---|---|
| Anonymous pads | Unlimited (30-day TTL) | Unlimited | Unlimited |
| Concurrent editors / pad | 10 | 50 | 100 |
| Projects | 5 | Unlimited | Unlimited |
| Files per project | 20 | 200 | 500 |
| **CLI bound files / process** | **1** | **50 (`watch`)** | **50** |
| Concurrent `serve` | 1 | 4 | 8 |
| Peers per `serve` | 25 | 50 | 50 |
| LAN lease TTL | 4 h | 8 h | 8 h |
| Guest leases (cross-team) | No | No | Yes |
| Multi-site relays | No | No | Yes (4) |

### 3.2 History and data

| Capability | Free | Pro | Team |
|---|---|---|---|
| History retention | 7 days | 90 days | 1 year / unlimited |
| Named snapshots | 5 | 100 | Unlimited |
| `snapshot` (create) | ≤ 5 | Yes | Yes |
| `diff` | No | Yes | Yes |
| `restore` | No | Yes | Yes |
| `history` (read) | Within 7 days | Within 90 days | Unlimited |
| **`export`** | **Always** | **Always** | **Always** |
| Import / `import` | No | Yes | Yes |

### 3.3 Execution

| Capability | Free | Pro | Team |
|---|---|---|---|
| WASM tier (browser/CLI local) | Unlimited | Unlimited | Unlimited |
| `run` local (your interpreter) | Unlimited | Unlimited | Unlimited |
| `--sandbox` containers | No | Yes | Yes |
| Execution minutes | — | 300 / mo | 300 / seat / mo |
| Terminal / stdin | No | Yes | Yes |

### 3.4 Team, security, support

| Capability | Free | Pro | Team |
|---|---|---|---|
| Roles beyond owner/editor/viewer | No | + commenter | + commenter |
| Password links | No | Yes | Yes |
| Domain restriction | No | No | Yes |
| SSO | No | No | Yes |
| Audit export | No | No | Yes |
| Video | No | Embedded | Team room |
| Search scope | Current session | All projects | All + team |
| Support | Community | Email | Priority + SLA |
| Ads | None | None | None |

---

## 4. CLI mapping

Every gated CLI command and its exact failure mode ([CLI § 10](../06-cli/spec.md#10-premium-gating)):

| Command / flag | Free behavior | Exit |
|---|---|---|
| `connect`, `join`, `create`, `status` | Full | 0 |
| `run` (local) | Full | 0 |
| `run --sandbox` | Blocked on free | 9 |
| `watch` | Blocked; suggests one file per process | 9 |
| `snapshot` (6th on free) | Blocked with count shown | 9 |
| `diff`, `restore` | Blocked | 9 |
| `import` | Blocked | 9 |
| `serve` (2nd concurrent) | Blocked | 9 |
| `serve --ttl > 4h` | Clamped to 4 h with a notice | 0 (clamped) |
| `device` pairing | Full | 0 |
| `export` | **Never blocked** | 0 |
| `relay` | Full | 0 |

Rules:

1. **Blocked means blocked before any side effect.** A refused `snapshot` must not create a partial snapshot.
2. **Clamping is announced**, never silent (`lease clamped to 4h on free`).
3. **Exit 9 carries the upgrade URL** in the message and in `--json`.
4. **`--quiet` still prints the exit code**, so scripts see the paywall.

---

## 5. Requirements

| ID | Requirement | Priority | Acceptance criterion |
|---|---|---|---|
| FR-GATE-01 | Every paid action MUST be enforced server-side; client checks are advisory only. | P0 | Forged client entitlements yield 403 on the server, no side effect |
| FR-GATE-02 | `GET /v1/me` and CLI `status` MUST return the same entitlements object. | P0 | Contract test compares both surfaces |
| FR-GATE-03 | Unknown feature keys MUST default to denied; unknown limits to most restrictive. | P0 | Adding an unknown key never grants access |
| FR-GATE-04 | Downgrade MUST make over-limit content read-only, never delete it. | P0 | Downgrade test: data intact, writes blocked |
| FR-GATE-05 | Data export MUST never be gated on any plan. | P0 | `export` succeeds on free and after downgrade |
| FR-GATE-06 | Accessibility and security behaviors MUST never be gated. | P0 | `--no-color`, keychain, TLS available on free |
| FR-GATE-07 | The CLI MUST exit 9 (not 1) on a paywall, with an upgrade URL. | P1 | Script distinguishes paywall from error |
| FR-GATE-08 | Cached entitlements older than 24 h MUST be treated as expired and gated actions fail closed. | P0 | Stale-cache offline test yields exit 9 |
| FR-GATE-09 | Gated CLI flags MUST NOT be silently ignored; they warn and stop. | P1 | No silent partial behavior |
| FR-GATE-10 | At most one upgrade prompt per session; suppressed by `--quiet`. | P1 | No nagging across a long session |
| FR-GATE-11 | Entitlement changes MUST take effect within ≤ 30 s for new requests. | P1 | Upgrade test measures propagation |
| FR-GATE-12 | Marketing, web UI, and CLI MUST derive limits from one committed table. | P1 | CI fails if the three disagree |

---

## 6. What is never gated

A commitment with teeth, not a slogan:

| Never gated | Why |
|---|---|
| **Your data export** | Locking data behind a paywall is extortionate and, in several jurisdictions, unlawful |
| **Anonymous collaboration** | It is the product's reason to exist and the top of the funnel |
| **Local `run`** | It costs us nothing and gating it would be pure spite |
| **Accessibility** | Plain output, no-color, stable exit codes, keyboard access |
| **Security** | TLS, verification, keychain, `doctor` |
| **Your own history within retention** | Read access to what you already made |
| **Account deletion and privacy controls** | Legally required ([FR-DATA-02](./requirements.md#18-data-controls-and-privacy-fr-data)) |
| **Core editor features** | Editing, presence, chat within limits |

Any change to this table requires an ADR.

---

## 7. Open questions

1. **Price points.** Pro ≈ $8–12, Team ≈ $20–30/seat are placeholders pending A1.
2. **`watch` on free?** Currently gated. A generous alternative is 3 files — enough for a tutorial, not for a full project. Test with real users.
3. **Free snapshot count** (5) vs history window (7 days) — one may make the other redundant; validate which users actually hit.
4. **Offline grace.** Currently fails closed after 24 h. A 72 h grace would be friendlier to travellers but more abusable.
5. **Team seat pooling** for execution minutes — pooled vs per-seat changes the abuse profile.
6. **Education pricing.** Free Team for verified classrooms is likely worth more in adoption than the revenue it forgoes; decide before Phase 4.

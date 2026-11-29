# Security and Privacy

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Security, Architecture
**Related:** [execution](../01-architecture/execution.md) · [data model](../01-architecture/data-model.md) · [API](../01-architecture/api.md) · [deployment](./deployment.md)
**Requirements:** NFR-SEC-01..09, NFR-PRIV-01..06, FR-PERM-01..06, FR-DATA-01..05

CodyPaste runs untrusted code and stores private interview and classroom material. Both facts drive the threat model. This document states the assets, the threats, the controls, and the privacy commitments — in that order.

## 1. Assets and trust boundaries

| Asset | Why it matters | Where it lives |
|---|---|---|
| Session content (code, problems) | Confidential; often interview or company material | `doc_updates`, snapshots, browser |
| Identity and sessions | Account takeover → data access | `users`, `sessions`, cookies |
| Share links and share tokens | Anyone with a link gets a role; the link is the secret | `workspaces.settings`, hashed |
| Execution output and stdin | May contain secrets users typed | `run_chunks`, runner, browser |
| Audit log | Non-repudiation for moderation and enterprise | `audit_log` |
| Billing data | Compliance and revenue | Stripe only (no card data) |
| Secrets and signing keys | Total compromise if leaked | Secrets manager / env, KMS |

```mermaid
flowchart LR
    subgraph Untrusted
      B[Browser user]
      C[Pasted / runnable code]
    end
    subgraph Semi-trusted
      RUN[Sandbox runner]
    end
    subgraph Trusted
      API[API + gateway]
      DB[(Postgres)]
      OBJ[(Object storage)]
    end
    B -->|TLS, cookie| API
    C -->|T0: browser only| B
    C -->|T1: gVisor, no egress| RUN
    RUN -->|stdout only, no DB creds| API
    API --> DB
    API --> OBJ
```

Boundaries: browser is untrusted; runner is semi-trusted (code executes there, but the host is not); API and data stores are trusted. No trust flows from client-supplied IDs.

## 2. Threat model (STRIDE, scoped to real risks)

| # | Threat | Vector | Control | Residual risk |
|---|---|---|---|---|
| T1 | **Cross-tenant data access (IDOR/BOLA)** | Guessed IDs, missing ACL | `assertAccess` on every route; object-level authz; IDOR test suite in CI | Low |
| T2 | **Share-link leakage** | Link in referrer, chat, screenshots | Referrer-Policy `no-referrer`; links are revocable; optional password/expiry; no content in link | Medium (by design) |
| T3 | **Sandbox escape** | Malicious code | gVisor, non-root, read-only root, no egress, caps dropped, escape corpus per release | Low–Medium |
| T4 | **Resource exhaustion / DoS** | Loops, forks, floods, connection spam | Quotas, cgroups, PIDs, output caps, WS buffer caps, rate limits, WAF | Medium |
| T5 | **Anonymous abuse** | Spam pads, illegal content | Identity reputation, rate limits, CAPTCHA escalation, moderation, retention purge | Medium |
| T6 | **Session hijacking** | XSS, token theft | CSP, HTTP-only cookies, rotation, device list, revocation ≤ 5 s, no token in URL | Low |
| T7 | **CSRF** | Cross-site form posts | SameSite cookies + double-submit token + Origin checks | Low |
| T8 | **Supply-chain compromise** | Malicious dependency | Lockfile, audit, SBOM, pinned image digests, sigstore, no postinstall scripts | Medium |
| T9 | **Secret leakage** | Logs, errors, repo | Redaction allowlist, secret scanning, no content in logs, KMS | Low |
| T10 | **Insider/staff abuse** | Support access to content | Staff have no content read by default; break-glass is audited and time-boxed | Low |
| T11 | **Deleted data retained** | Ghost history (the report's finding) | Bounded logs, compaction, purge jobs, tests asserting deletion | Low |
| T12 | **Prompt/terminal injection** | ANSI or control sequences in output | ANSI allowlist; output rendered as data, never HTML | Low |
| T13 | **Dependency confusion / typosquat** | npm supply chain | Scoped registry config, allowlist for new deps, review | Medium |
| T14 | **Account enumeration** | Auth endpoints | Uniform responses, rate limits, no email existence signals | Low |
| T15 | **Race in permissions** | Downgrade during edit | Server re-check per message; revocation ≤ 2 s; socket downgraded | Low |

Explicitly **not** claimed: protection against a malicious browser extension, a compromised user device, or a user pasting their own secrets and sharing the link.

## 3. Authentication

| Concern | Implementation |
|---|---|
| Passwords | Argon2id (memory 64 MB, iterations tuned), breached-password check, min length 10, no composition rules |
| Sessions | HTTP-only `__Host-` cookie, `Secure`, `SameSite=Lax`, rotating refresh, absolute + idle expiry, device list, revocation within 5 s |
| OAuth | GitHub and Google, PKCE, `state` validation, minimal scopes (`read:user`, `user:email`), no `repo` scope at login |
| Anonymous identity | Server-signed opaque token, no PII, revocable, reputation only for abuse signals; not usable across workspaces without membership |
| 2FA | TOTP + recovery codes (Phase 2) |
| Session storage | Hash of token only; IP stored as HMAC hash; UA hashed |
| Session fixation | New session ID on login; invalidate on password change |
| API tokens (Phase 4) | Scoped, hashed, rotatable, audited; never in browser storage |

Anonymous is not "unauthenticated": every request resolves to an `Actor` (user or anonymous identity) before authorization. Rate limits and audit attach to it ([FR-AUTH-02](../00-product/requirements.md#2-identity-and-accounts-fr-auth)).

## 4. Authorization

Single door: `assertAccess(actor, resource, action)` ([data model § 4](../01-architecture/data-model.md#4-access-control-model)).

Rules:

1. **Deny by default.** New routes must declare their authorization; a route without it fails startup checks in non-dev.
2. **Object-level checks.** Every read/write resolves the object and verifies membership or a scoped share capability.
3. **No client-trusted scope.** `workspaceId` query params cannot expand scope; ACL sets are computed server-side.
4. **Live revocation.** Permission changes propagate to open sockets in ≤ 2 s ([FR-PERM-03](../00-product/requirements.md#7-permissions-and-sharing-fr-perm)).
5. **Tests are the specification.** An authorization matrix test enumerates every route × role × object ownership. A new route without a matrix entry fails CI.
6. **Staff are not superusers for content.** Moderation can quarantine/disable, not read private text, unless break-glass is invoked with audit.

## 5. Transport and application security

| Control | Setting |
|---|---|
| TLS | 1.3 preferred, 1.2 minimum; HSTS with preload; no mixed content |
| CSP | `default-src 'self'`; no `unsafe-inline` for scripts; `connect-src` limited to API/WS; `frame-ancestors` allowlist; `object-src 'none'`; nonce-based styles |
| Headers | `X-Content-Type-Options`, `Referrer-Policy: no-referrer`, `Permissions-Policy` minimal, `Cross-Origin-Opener-Policy: same-origin` |
| Cookies | `__Host-` prefix, HTTP-only, Secure, SameSite=Lax; share-password attempts rate-limited |
| CSRF | Double-submit token + same-origin checks for mutating requests |
| XSS | React escaping by default; raw HTML only for Markdown via a sanitizer allowlist; no `dangerouslySetInnerHTML` without review |
| SQL injection | Parameterized queries via Drizzle; no string-built SQL; FTS query uses `websearch_to_tsquery` with bound params |
| SSRF | Outbound fetches (GitHub, webhooks) via an allowlist proxy; no arbitrary URL fetch from user input |
| File upload | Type sniffing, size caps, stored outside the app origin, served with `Content-Disposition: attachment` for unknown types, `X-Content-Type-Options: nosniff` |
| WebSocket | Origin + cookie auth; per-frame size/rate limits; no token in query string |
| Rate limiting | Per identity and IP hash; separate budgets for auth, runs, invites, search |
| WAF | Cloudflare managed rules + rate rules; blocked patterns reported to observability |
| Error handling | Generic client messages; details in logs with `requestId`; no stack traces or SQL in responses |

## 6. Untrusted code execution

Summary of [execution](../01-architecture/execution.md); the security contract:

- **No egress. No host filesystem. No platform credentials.** Enforced by namespaces, read-only root, and an env allowlist.
- **Kernel-level isolation** for T1 (gVisor); T0 is explicitly a browser sandbox and is labeled as such.
- **Fail closed.** Missing isolation config ⇒ runner refuses to start.
- **Escape corpus** runs on every runner image change; a failure blocks release.
- **Resource limits** are enforced by cgroup, not by trust in user code.
- **Kill switches** per tier and globally; Pro users are notified, T0 continues.

## 7. Data protection

| Data | At rest | In transit | Access |
|---|---|---|---|
| Session content | Encrypted volume (managed PG) | TLS + WSS | Members with role; staff no-read |
| Snapshots | Same; content-addressed copies | TLS | Same |
| Blobs | R2 SSE | TLS, signed URLs ≤ 10 min | Signed, expiring |
| Run output | PG 24 h, then optional archive | TLS/WSS | Run owner + workspace |
| Audit log | Encrypted; append-only grant | TLS | Staff + workspace owner export |
| Backups | Encrypted, 30-day PITR | TLS | Break-glass only |

Key management: KMS-managed data keys for application-level encryption of share tokens and signing material; rotation with `kid`. No homegrown crypto; no E2EE claim in v1 (stated plainly in [vision](../00-product/vision.md#scope-boundaries)).

## 8. Privacy commitments

| Commitment | Implementation |
|---|---|
| Deletion means deletion | Bounded update logs, compaction, purge jobs; tests assert absence after purge window ([FR-HIST-05..06](../00-product/requirements.md#6-history-snapshots-and-diffs-fr-hist)) |
| No ad tracking, no third-party pixels | Self-hosted analytics; CSP blocks third-party scripts on editor routes ([FR-DATA-05](../00-product/requirements.md#18-data-controls-and-privacy-fr-data)) |
| No content in telemetry | Metric/log allowlists; IDs hashed; redaction library ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)) |
| Data export | JSON + files; includes workspaces, snapshots, comments; documented schema ([FR-DATA-01](../00-product/requirements.md#18-data-controls-and-privacy-fr-data)) |
| Account deletion | 7-day grace, then cascade; backups age out ≤ 30 days; disclosed |
| Retention | Anonymous pads 30 days after activity; history by plan; documented and enforced |
| Minors / education | No behavioral ads; minimal data; guardian/teacher guidance; COPPA-aware consent for under-13 in applicable regions |
| Regional residency | Single region at launch, disclosed; multi-region only on requirement |
| Sub-processors | Registry with purpose, data class, DPA status; reviewed before GA |

Data subject request workflow: verify identity → export/delete via self-serve when possible → staff-assisted within 30 days → record in the DSAR log without storing the request content.

## 9. Compliance posture

| Framework | Status | Notes |
|---|---|---|
| GDPR/UK GDPR | Design-aligned | DPA registry, DSAR workflow, retention, lawful basis documented before GA |
| CCPA/CPRA | Design-aligned | Do-not-sell is trivially satisfied (no sale) |
| SOC 2 | Not claimed | Would require audit; architecture supports evidence collection |
| PCI DSS | N/A | Card data never touches CodyPaste (Stripe-hosted) |
| COPPA | Education-aware | No tracking, easy deletion, age gate in applicable regions |
| WCAG 2.2 AA | Committed | Product requirement, not a legal claim ([FR-A11Y-01](../00-product/requirements.md#19-accessibility-and-compatibility-fr-a11y)) |

Security review gates: before Phase 1 exit (auth + authz), before public beta (full model), before GA (pen test on sandbox and API).

## 10. Secure development

| Practice | Enforcement |
|---|---|
| Dependency audit | CI `pnpm audit`; high/critical patched ≤ 7 days ([NFR-SEC-06](../00-product/requirements.md#8-security-nfr-sec)) |
| SBOM | Generated and attached to releases |
| Secret scanning | Pre-commit + CI; no secret ever in history |
| Code review | All changes; security-sensitive paths require a second reviewer |
| Static analysis | TypeScript strict, ESLint security rules, Semgrep baseline |
| Authz tests | Matrix test must cover every route |
| Sandbox tests | Escape corpus per runner image |
| Pen test | Before GA, then annually; findings tracked |
| Threat model review | Each phase boundary; update this document |

## 11. Incident classification

| Severity | Examples | Response |
|---|---|---|
| **SEV1 Security** | Cross-tenant access, sandbox escape, secret compromise, data loss | Page immediately; contain; notify affected users within 72 h where required; postmortem |
| **SEV2** | Auth outage, permission bypass in a narrow path | Page; rollback/flag off; postmortem |
| **SEV3** | Suspicious activity, failed control, no confirmed impact | Ticket; investigate within 1 business day |

Breach notification: follow applicable law (GDPR 72 h), prepare a factual statement, avoid speculation, and keep a timeline. The runbook names who decides.

## 12. Open security questions

1. E2EE for private workspaces — product value vs. loss of server-side search/compaction. Evaluate after GA.
2. Session content retention for education tenants (school policies may require shorter windows).
3. Whether T1 gVisor is sufficient evidence for enterprise pilots, or Firecracker is required earlier.
4. Password-protected links vs. mandatory accounts for sensitive use cases.

## 13. LAN mode security

LAN mode delegates authority to a machine the user controls. It is designed so a compromised relay is a **bounded** incident, not an account takeover. Design: [lan-mode](../01-architecture/lan-mode.md) · [ADR-0007](../02-decisions/0007-lan-mode-transport.md).

### 13.1 Trust boundary

The relay is **semi-trusted** — the same class as an execution runner: it handles user data, but it is not the system of record and holds no tenant-wide credentials.

| Control | Detail |
|---|---|
| Authorization | Ed25519 **leases** signed by the cloud: workspace + doc list, role, optional actor binding, optional PIN hash, `exp` ≤ 8 h. The relay verifies offline before serving a byte |
| Scope | A relay serves only docs named in active leases. Unknown document IDs are refused, so it cannot be used to probe the workspace |
| Role enforcement | Per frame at the relay, not in the UI. A `viewer` lease rejects update frames server-side |
| Credentials | One scoped machine token for `/relay-sync`, limited to the leased workspace and TTL, revocable centrally. **No** session cookies for other users, no DB credentials, no signing keys |
| Revocation | Online ≤ 5 s (push to relay). Offline bounded by lease `exp` — stated explicitly, not hidden |
| Same-origin | The relay serves the app shell, so there is no public→private cross-origin path and no CORS/PNA surface |
| Lease transport | Lease travels in the URL **fragment**, so it is not sent in request lines, logs, or referrers. Referrer-Policy `no-referrer` still applies |
| Clock skew | Leases with `iat` more than 2 min in the future are refused; operator is told to sync NTP |
| Version skew | `contractVersion` mismatch ⇒ refuse to serve, actionable message. A stale app cannot silently run with wrong semantics |

### 13.2 Transport honesty

Plain `ws://` on a trusted L2 segment is the default because installing a CA on 30 classroom devices is not realistic. We do not pretend otherwise:

- The session badge shows `LAN (plaintext)` or `LAN (TLS, fingerprint …)`. The state is never implied when absent ([NFR-SEC-11](../00-product/requirements.md#8-security-nfr-sec)).
- Schools and enterprises can run `--tls` with a generated CA; the lease pins the certificate fingerprint, so participants verify what the owner started.
- Joining a plaintext LAN session is an explicit action with a one-time note ("anyone on this network could observe traffic"). Document content is the user's own; we do not repeat the warning on every keystroke.
- Public/untrusted networks (cafés, conferences) are a stated non-use-case; the UI does not recommend LAN mode there.

### 13.3 Threats added by LAN mode

| # | Threat | Control | Residual |
|---|---|---|---|
| T16 | **Lease sharing** — a participant forwards their LAN URL to an outsider | Optional `actorBinding`, short `exp`, owner-visible participant list, one-click revoke, per-workspace relay cap | Medium (inherent to link sharing, same as cloud) |
| T17 | **Malicious relay operator** — the host snoops or tampers | Relay is semi-trusted by definition; the owner is the host. Guest leases can be read-only; cloud remains authoritative; host actions are attributable in audit | Medium (inherent; disclosed) |
| T18 | **Relay serving stale/tampered app shell** | The relay runs a **signed image** with a published digest; the lease carries `contractVersion`; the app displays relay version and fingerprint in `/relay-info`; participants can compare with a published digest | Low |
| T19 | **On-path attacker on plaintext LAN** | Optional TLS + pinning; warning note; trusted-network assumption stated; no credentials beyond a scoped token are exposed | Medium (accepted, disclosed) |
| T20 | **Relay as anonymization bypass** — abuse from a relay IP | Leases tie actions to cloud identities; abuse signals propagate upstream with the relay site ID; rate limits apply at both tiers | Low |
| T21 | **Spill-file data at rest on a laptop** | Opt-in only, capped 1 GB, purged at session end, path shown in the UI, documented as plaintext on disk | Medium (opt-in, disclosed) |
| T22 | **Forged lease** | Ed25519 signature over canonical claims; pinned public keys in the image; `kid` rotation; replay prevented by `jti` + `exp` | Low |

### 13.4 What LAN mode must never do

- Accept a lease that grants a role higher than the participant's cloud role.
- Serve documents outside the lease's doc list.
- Persist history, create snapshots, or delete data.
- Hold credentials for any workspace other than the leased one.
- Connect a public origin to a private address (it does not need to; the app is same-origin).
- Claim encryption it does not have.

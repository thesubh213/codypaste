# Security policy

## Reporting a vulnerability

Report privately through GitHub's [private vulnerability reporting](https://github.com/thesubh213/codypaste/security/advisories/new)
or email **security@codypaste.link**. Do not open a public issue for a
vulnerability.

Please include the affected command or endpoint, the version from
`codypaste version`, and the smallest reproduction you can manage. A proof of
concept is welcome but not required.

You can expect an acknowledgement within 72 hours. If a fix is warranted, it
ships in a patch release and the advisory credits you unless you ask otherwise.
Please give us 90 days before publishing details.

## Supported versions

Security fixes land on the latest release line. Older minor versions are not
patched separately.

| Version | Supported |
|---|---|
| 1.0.x | Yes |
| < 1.0 | No |

## Threat model and boundaries

Two properties remain load-bearing for the CLI. A report that breaks either is a
vulnerability, not a configuration choice:

- **LAN relays bind private interfaces by default.** `0.0.0.0`, a public IP, or
  `--listen public` requires the explicit `--i-know-this-is-public` flag and
  prints a warning. No silent public binds.
- **Joining a room never executes the host's code.** Pairing or joining grants
  file sync and room chat only. `codypaste run` executes a file on the machine
  that invokes it; a host cannot make a peer run anything.

### Transport and channel security

- **TLS defaults to on (`serve.tls = true`).** Self-signed relay certificates
  embed the relay's Ed25519 identity key (`ed25519:<sha256>` fingerprint). Clients
  verify that Ed25519 fingerprint in TLS (`VerifyPeerCertificate`); there is
  deliberately no `--insecure` skip-verify switch for relays. When
  `--tls=false` is explicitly requested, clients require explicit opt-in rather than
  silently downgrading. `CODYPASTE_RELAY_CA` remains supported on non-pinned
  WebSocket HTTP client paths, while pinned relay clients enforce the host key
  fingerprint directly (Go ignores `RootCAs` when custom `VerifyPeerCertificate`
  runs).
- **App-layer sealed `/sync` frames.** By default (`cli/internal/seal`), host
  and peer run an ephemeral X25519 key agreement signed with their Ed25519
  device identities during `/sync` setup, deriving **separate directional**
  client-to-host (`c2h`) and host-to-client (`h2c`) AES-256-GCM keys and nonces
  via HKDF-SHA256 (`codypaste-seal2`). Sequence numbers are bound as AAD,
  strictly monotonic sequence verification refuses replays or gaps, and connections
  refuse beyond `2^32 - 1` frames. Ephemeral keys provide forward secrecy per
  connection. `--allow-plaintext` is a serve-only debug flag and still keeps
  TLS and auth enabled.
- **HTTP data-route boundary.** `/download`, `/preview`, `/members`, `/chat` POST,
  and `/chat/messages` require authorization (`Authorization: Bearer`,
  `X-Codypaste-Pin`, or the PIN-bound `HttpOnly; SameSite=Strict` `codypaste_room`
  cookie) and rely on pinned TLS for confidentiality/integrity rather than
  app-layer AEAD. `/chat` GET stays a public, rate-limited probe exposing only
  `enabled` and `pinRequired`. Unauthorized and rate-limited relay responses use
  `application/problem+json` (RFC 9457).

### Relay authorization, pairing, and revocation

- Pairing tokens are single-use and expire in 10 minutes.
- In offline sessions without a configured PIN, both `/join` and `/sync` fail
  closed unless session startup generated an offline PIN.
- PIN verification on `/join`, `/relay-info`, and request headers enforces a
  per-IP rate limit (5 failures/min, 10-minute lockout). Read routes share a
  rate limiter and a global relay cap.
- Sync traffic is rate-limited per peer (burst 300 frames, then 150/second).
  A peer that exceeds the limit receives a control error and is disconnected,
  which bounds the state-vector and update-application CPU one client can
  force. Chat relays stamp the verified sender name and `chat` kind server-side,
  so peers cannot forge host or system messages. Cumulative traffic counters
  (`stats` on `/relay-info`) are shown only to authorized callers. With spill
  durability enabled, the bounded chat history persists in plaintext beside the
  spill logs and reloads on restart.
- Discovery only probes private, loopback, or `.local` hosts and rejects cloud
  metadata addresses. The browser join page ships a strict CSP with no external
  assets, keeps any entered PIN in JS memory / `X-Codypaste-Pin` or a POSTed
  `HttpOnly` cookie, and never puts the PIN in HTML or query URLs.
- `codypaste host devices` and `codypaste host revoke <name>` inspect paired
  devices (retaining revoked state until token expiry) and immediately terminate
  live WebSocket sessions for revoked device tokens. Revocation state lives in
  the host process memory and clears on restart; ad-hoc PIN/lease peers without
  a paired device token cannot be revoked by device name (use `kick`).

### Secrets at rest

Secrets (account Bearer tokens and paired device credentials) use a 3-tier
storage backend (`cli/internal/securestore`):

1. **OS keychain** (macOS Keychain / Linux Secret Service).
2. **Windows DPAPI** encrypted blob on Windows.
3. **Plaintext base64 fallback file (`secrets-fallback.json`, mode `0600`)** on
   systems without keychain/DPAPI or when `CODYPASTE_NO_KEYCHAIN=1` is set.

The file fallback is **plaintext at rest** (guarded only by OS file
permissions). Login output and `codypaste status` (`storageProtected: bool`)
surface honestly whether secrets are OS-protected or stored in the fallback file.
Signed plan leases (`plan.lease`, `0600`) contain public signed claims rather
than secret material and are verified before use.

### Entitlements and signed plan leases

- Offline Pro gating checks Ed25519-signed leases bound to a hashed machine
  fingerprint (`fp1:`), contract version, `kid`, expiry (<= 8h on Pro / 4h on Free
  plus clock skew tolerance), check-in watermark + 7-day offline grace, and a
  monotonic clock-rollback guard (`ClockGuard`, refusing > 24h rollback).
- Releases embed the publisher verification key at build time (and operators may
  add/override keys via `CODYPASTE_PLAN_VERIFY_KEYS`). `/v1/keys` (JWKS) is
  announcement-only for key rotation discovery; the CLI never auto-trusts keys
  downloaded from an API response.

### Hosted API guarantees (`api/`)

The in-repo Go API server (`api/`) enforces:

- Single-use CLI auth state + short-lived single-use exchange code
  (`POST /v1/auth/cli` -> `POST /v1/auth/exchange`), explicit session revocation
  (`POST /v1/auth/logout`), SHA-256 hashed Bearer tokens, session TTL enforcement,
  and optional Cloudflare Turnstile verification (`TURNSTILE_SECRET_KEY`).
- Persistent Ed25519 signing keys (`LEASE_SIGNING_KEY` / staged
  `LEASE_SIGNING_NEXT_KEY`), Postgres persistence with embedded migrations, and
  persisted `audit_log` events.
- Stripe webhook HMAC-SHA256 signature verification rejecting both stale and
  future timestamps (`|delta| > 5m`), Postgres-persisted idempotency (`stripe_events`
  claim/complete/release so failed applies can retry), configured price ID
  mapping, and `invoice.payment_failed` past-due grace tracking.
- IP and post-auth per-account rate limiters returning `Retry-After` on HTTP 429,
  honoring `X-Forwarded-For` / `X-Real-IP` only when `TRUST_PROXY=true`.
- Expired login states, authorization codes, and sessions are deleted at
  startup and hourly thereafter (`CleanupExpired`, backed by expiry indexes).
  Cleanup never removes live rows. A consumed login state can never be
  re-registered or rebound to a different redirect, and device fingerprints
  must be well-formed `fp1:` SHA-256 hex digests before a lease is issued.

## Residual risks

- **AGPL-3.0 open source:** Because the CLI source is public, a user can compile a
  modified binary to bypass **local** plan gates. Server authority (signed lease
  issuance, Stripe billing, `/v1/me`, and future cloud routes) is the durable
  enforcement boundary.
- **Offline grace window:** Revoked or downgraded accounts remain valid offline
  until their current lease + check-in grace expires (up to 7 days after last
  online check-in, constrained by lease expiry and `ClockGuard`).
- **Plaintext host artifacts:** `--spill` logs store file content and CRDT
  updates unencrypted on the host disk, and Linux hosts without Secret Service
  use mode-0600 `secrets-fallback.json` (`storageProtected: false`).

The LAN trust model and security design are in
[docs/01-architecture/lan-mode.md](./docs/01-architecture/lan-mode.md). The
CLI's transport, pairing, and file-handling guarantees are in
[cli/README.md](./cli/README.md).

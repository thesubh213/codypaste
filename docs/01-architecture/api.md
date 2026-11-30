# API and Protocols

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Backend
**Related:** [overview](./overview.md) · [realtime](./realtime.md) · [data model](./data-model.md) · [security](../03-operations/security.md)
**Requirements:** FR-PAD-*, FR-WS-*, FR-PERM-*, FR-HIST-*, FR-CHAT-*, FR-RUN-*, FR-NOTIF-03..04

The public contract between the SPA and the backend. REST for state, WebSocket for live data. All payloads are versioned and schema-validated with Zod ([`contracts/`](./stack.md#42-module-boundaries-enforced)). Generated JSON Schema is committed so clients and webhooks share one truth.

## 1. Conventions

| Concern | Rule |
|---|---|
| Base URL | `https://codypaste.link` (same origin as the app); no separate API hostname at launch |
| Versioning | `/v1/…` path prefix. Breaking changes require `/v2` or a documented additive migration |
| Auth | Cookie `__Host-codypaste-session` (HTTP-only, Secure, SameSite=Lax). Anonymous identities use the same cookie shape. No `Authorization: Bearer` from the browser |
| CSRF | Double-submit token for state-changing requests; `Origin` validated |
| Content type | `application/json; charset=utf-8`, except uploads (`multipart/form-data`) and WS binary frames |
| IDs | UUIDv7 strings. Public share IDs are separate 128-bit base32 tokens |
| Time | ISO-8601 with `Z`; all server-assigned |
| Pagination | Cursor-based: `?limit=&cursor=`. Responses `{ data, nextCursor }` |
| Errors | RFC 9457 problem details: `{ type, title, status, detail, code, requestId }` |
| Idempotency | `Idempotency-Key` header on all `POST`/`PATCH`; replay returns the first result for 24 h |
| Rate limits | `429` with `Retry-After`, `code`, and `resetAt`. Headers: `RateLimit-Limit`, `RateLimit-Remaining` |
| Deprecation | `Sunset` + `Deprecation` headers; ≥ 90 days notice |
| Tracing | `requestId` returned in every response and error; `traceparent` honored |

***Normative error codes***

```
unauthenticated | forbidden | not_found | validation_failed | conflict
rate_limited | quota_exceeded | payload_too_large | unsupported_language
runner_unavailable | internal
```

## 2. Resource map

```mermaid
flowchart LR
    AUTH[/v1/auth/*] --> SESS
    PADS[/v1/pads] --> WS[/v1/workspaces/:id]
    WS --> PRJ[/v1/projects]
    PRJ --> FILES[/v1/files]
    PRJ --> SNAP[/v1/projects/:id/snapshots]
    WS --> RUNS[/v1/runs]
    WS --> CHAT[/v1/workspaces/:id/chat]
    PRJ --> COMMENTS[/v1/projects/:id/threads]
    USER[/v1/me] --> BILL[/v1/billing/*]
    WS --> MEMBERS[/v1/workspaces/:id/members]
    WS --> HOOKS[/v1/workspaces/:id/webhooks]
```

## 3. Auth

| Method | Path | Body / Query | Response | Notes |
|---|---|---|---|---|
| `POST` | `/v1/auth/register` | `{email, password, name?}` | `201 {userId}` | Argon2id; verification email |
| `POST` | `/v1/auth/login` | `{email, password, totp?}` | `200 {user}` + cookie | Rate limited per IP + email |
| `POST` | `/v1/auth/logout` | — | `204` | Revokes current session |
| `POST` | `/v1/auth/refresh` | — | `200 {expiresAt}` + rotated cookie | Rotation on each refresh |
| `POST` | `/v1/auth/forgot` | `{email}` | `202` | Always 202; no account enumeration |
| `POST` | `/v1/auth/reset` | `{token, password}` | `204` | One-time token, 30 min |
| `GET` | `/v1/auth/oauth/:provider/start` | `?redirect=` | `302` | GitHub, Google |
| `GET` | `/v1/auth/oauth/:provider/callback` | provider code | `302` | PKCE; state validation |
| `GET` | `/v1/me` | — | `200 Actor` | Includes entitlements + anon flag |
| `PATCH` | `/v1/me` | `{name?, avatarAssetId?, locale?}` | `200 Actor` | |
| `GET` | `/v1/me/sessions` | — | `200 Session[]` | UA hash, IP hash prefix, created, last seen |
| `DELETE` | `/v1/me/sessions/:id` | — | `204` | Revocation ≤ 5 s |

Anonymous identity is created implicitly by `POST /v1/pads` and returned as a cookie; there is no "sign up to try".

## 4. Pads and workspaces

| Method | Path | Body / Query | Response |
|---|---|---|---|
| `POST` | `/v1/pads` | `{language?, templateId?, ttlDays?}` | `201 {padId, fileId, shareUrl, tokenExpiresAt}` |
| `GET` | `/v1/pads/:padId` | — | `200 Pad` (role resolved from cookie or share token) |
| `POST` | `/v1/pads/:padId/claim` | `{workspaceName?}` | `201 {workspaceId}` (requires signed-in user + proof of participation) |
| `PATCH` | `/v1/pads/:padId` | `{expiresAt?, readOnly?, password?}` | `200 Pad` (owner only) |
| `GET` | `/v1/workspaces` | `?cursor=` | `200 Workspace[]` (memberships only) |
| `POST` | `/v1/workspaces` | `{name, kind}` | `201 Workspace` |
| `GET` | `/v1/workspaces/:id` | — | `200 Workspace` |
| `PATCH` | `/v1/workspaces/:id` | `{name?, settings?}` | `200 Workspace` (owner) |
| `DELETE` | `/v1/workspaces/:id` | `{confirmName}` | `204` (owner; typed confirmation) |
| `GET` | `/v1/workspaces/:id/members` | — | `200 Member[]` |
| `POST` | `/v1/workspaces/:id/invites` | `{email?\|role?\|expiresIn?}` | `201 {inviteUrl?, inviteId}` |
| `POST` | `/v1/invites/:token/accept` | — | `200 {workspaceId, role}` |
| `DELETE` | `/v1/workspaces/:id/invites/:inviteId` | — | `204` |
| `PATCH` | `/v1/workspaces/:id/members/:memberId` | `{role}` | `200 Member` (owner) |
| `DELETE` | `/v1/workspaces/:id/members/:memberId` | — | `204` (owner) |
| `POST` | `/v1/workspaces/:id/share` | `{role, password?, domain?}` | `201 {shareUrl, role}` |
| `POST` | `/v1/workspaces/:id/transfer` | `{toUserId}` | `202 {jobId}` — ownership transfer, requires acceptance |

***Normative pad payload***

```json
{
  "padId": "01J9Z6V7DQ3FK9S0B2M4R8TXKA",
  "fileId": "01J9Z6V7DQ3FK9S0B2M4R8TXKB",
  "shareUrl": "https://codypaste.link/p/7FQ2K9XW3MBT",
  "role": "editor",
  "language": "typescript",
  "expiresAt": "2026-12-20T09:14:00Z",
  "limits": { "editors": 10, "files": 20, "executionMinutesPerDay": 60 }
}
```

## 5. Projects and files

| Method | Path | Body / Query | Response |
|---|---|---|---|
| `GET` | `/v1/workspaces/:id/projects` | `?cursor=&trashed=` | `200 Project[]` |
| `POST` | `/v1/workspaces/:id/projects` | `{name, templateId?, fromProjectId?}` | `201 Project` |
| `GET` | `/v1/projects/:id` | — | `200 Project` |
| `PATCH` | `/v1/projects/:id` | `{name?, description?}` | `200 Project` |
| `DELETE` | `/v1/projects/:id` | — | `204` (soft delete → trash) |
| `POST` | `/v1/projects/:id/restore` | — | `200 Project` |
| `GET` | `/v1/projects/:id/tree` | — | `200 TreeNode` (folders + files, no content) |
| `POST` | `/v1/projects/:id/files` | `{path, kind, language?, content?}` | `201 File` |
| `GET` | `/v1/files/:id` | `?include=content` | `200 File` + optional text |
| `PATCH` | `/v1/files/:id` | `{name?, path?, language?, lineEndings?}` | `200 File` (move/rename) |
| `DELETE` | `/v1/files/:id` | — | `204` (hard delete; snapshots keep their own copy) |
| `POST` | `/v1/projects/:id/assets` | multipart `file` | `201 Asset` (≤ 25 MB default) |
| `GET` | `/v1/assets/:id/url` | `?variant=raw\|thumb` | `200 {url, expiresAt}` (signed, ≤ 10 min) |
| `POST` | `/v1/projects/:id/duplicate` | `{name?}` | `202 {jobId}` |
| `GET` | `/v1/projects/:id/export` | `?format=zip\|json` | `202 {jobId, downloadUrl?}` |

File content rule: `GET /v1/files/:id?include=content` returns text for small files (< 256 KB) as a convenience; the editor always uses the WebSocket sync channel for content, never REST, to avoid stale reads.

## 6. Realtime channel

`WSS /sync?doc=<docId>`

- Auth: cookie + origin check. `docId` is a file ID; role resolved server-side.
- Subprotocol: `codypaste.sync.v1`. Binary frames per [realtime § 3](./realtime.md#3-wire-protocol).
- Server sends `control` frames for permission changes, compaction, rate limits, forced reload.
- Chat and run output may multiplex on the same socket when a doc is open; otherwise they use `/sync?workspace=<id>` and `/sync?run=<id>` channels with the same auth.
- Reconnect: client resumes with its state vector; no replay tokens are needed.

***Normative control frames***

```json
{ "type": "permission_changed", "role": "viewer", "reason": "revoked" }
{ "type": "doc_compacted", "epoch": 4, "resyncRequired": true }
{ "type": "rate_limited", "retryAfterMs": 4000, "scope": "updates" }
{ "type": "force_reload", "reason": "snapshot_restored" }
```

## 7. History

| Method | Path | Body / Query | Response |
|---|---|---|---|
| `GET` | `/v1/projects/:id/snapshots` | `?cursor=&kind=` | `200 Snapshot[]` |
| `POST` | `/v1/projects/:id/snapshots` | `{name?, description?}` | `201 Snapshot` |
| `GET` | `/v1/snapshots/:id` | — | `200 Snapshot` (+ file manifest, no content) |
| `GET` | `/v1/snapshots/:id/files/:fileId` | — | `200 {content, encoding}` |
| `GET` | `/v1/projects/:id/diff` | `?left=snapshotId\|current&right=snapshotId\|current&fileId=` | `200 DiffHunk[]` |
| `POST` | `/v1/projects/:id/restore` | `{snapshotId, createSafetySnapshot=true}` | `201 {newSnapshotId}` + WS `force_reload` |
| `PATCH` | `/v1/snapshots/:id` | `{name?, description?}` | `200 Snapshot` (manual only) |
| `DELETE` | `/v1/snapshots/:id` | — | `204` (manual only; auto purge is by policy) |
| `POST` | `/v1/workspaces/:id/history/purge` | `{before, confirm: true}` | `202 {jobId}` |

***Normative diff payload***

```json
{
  "left": { "kind": "snapshot", "id": "01J9…" },
  "right": { "kind": "current" },
  "files": [
    {
      "fileId": "01J9…",
      "path": "src/index.ts",
      "status": "modified",
      "hunks": [
        { "type": "context", "oldStart": 10, "newStart": 10, "lines": ["const x = 1;"] },
        { "type": "delete", "oldStart": 11, "newStart": 12, "lines": ["// removed"] },
        { "type": "insert", "oldStart": 12, "newStart": 12, "lines": ["// added"] }
      ]
    }
  ],
  "truncated": false
}
```

## 8. Chat and comments

| Method | Path | Body / Query | Response |
|---|---|---|---|
| `GET` | `/v1/workspaces/:id/chat` | `?before=&limit=50` | `200 ChatMessage[]` |
| `POST` | `/v1/workspaces/:id/chat` | `{body}` | `201 ChatMessage` (also broadcast over WS) |
| `DELETE` | `/v1/chat/:messageId` | — | `204` (author or owner) |
| `GET` | `/v1/projects/:id/threads` | `?fileId=&status=` | `200 Thread[]` |
| `POST` | `/v1/projects/:id/threads` | `{fileId, anchorStart, anchorEnd, body}` | `201 Thread` |
| `POST` | `/v1/threads/:id/comments` | `{body}` | `201 Comment` |
| `PATCH` | `/v1/threads/:id` | `{resolved: boolean}` | `200 Thread` |
| `DELETE` | `/v1/comments/:id` | — | `204` (author or owner) |

Anchor mapping: comments store `anchor_start`/`anchor_end` as Yjs relative positions encoded server-side plus an excerpt for re-anchoring after bulk changes ([FR-CHAT-02](../00-product/requirements.md#8-chat-comments-and-annotations-fr-chat)). Orphaned anchors are returned with `orphaned: true` and can be re-attached.

## 9. Execution

| Method | Path | Body / Query | Response |
|---|---|---|---|
| `GET` | `/v1/runtimes` | — | `200 Runtime[]` (languages, versions, tiers, limits) |
| `POST` | `/v1/runs` | `{fileId, language, tier?, stdin?}` | `201 {runId, channel, limits}` |
| `GET` | `/v1/runs/:id` | `?include=chunks` | `200 Run` |
| `GET` | `/v1/runs/:id/chunks` | `?after=` | `200 RunChunk[]` |
| `POST` | `/v1/runs/:id/stdin` | `{data}` | `202` (T1+ only) |
| `POST` | `/v1/runs/:id/cancel` | — | `202` |
| `GET` | `/v1/usage` | — | `200 Usage[]` (plan meters, reset dates) |

***Normative run payload***

```json
{
  "runId": "01J9Z6V7DQ3FK9S0B2M4R8TXKC",
  "tier": "container",
  "language": "python",
  "status": "running",
  "limits": { "wallMs": 10000, "cpuMs": 5000, "memMb": 256, "outputKb": 256 },
  "channel": { "kind": "run", "id": "01J9Z6V7DQ3FK9S0B2M4R8TXKC" },
  "queuedAt": "2026-11-20T09:14:00Z"
}
```

## 10. Search

| Method | Path | Query | Response |
|---|---|---|---|
| `GET` | `/v1/search` | `?q=&workspaceId=&kind=all\|file\|chat\|comment&limit=50` | `200 SearchHit[]` |
| `GET` | `/v1/search/suggest` | `?q=` | `200 string[]` (files recently opened + filenames) |

ACLs are applied inside the query ([data model § 6](./data-model.md#6-search)); a client-supplied workspace ID is never trusted for scope expansion.

## 11. Billing, notifications, admin

| Method | Path | Body | Response |
|---|---|---|---|
| `GET` | `/v1/billing/plans` | — | `200 Plan[]` (public, cacheable) |
| `GET` | `/v1/billing/subscription` | — | `200 Subscription \| null` |
| `POST` | `/v1/billing/checkout` | `{planId, interval}` | `200 {checkoutUrl}` |
| `POST` | `/v1/billing/portal` | — | `200 {portalUrl}` |
| `POST` | `/v1/billing/webhook` | Stripe event | `200` (signature-verified, idempotent) |
| `GET` | `/v1/notifications` | `?cursor=&unread=true` | `200 Notification[]` |
| `POST` | `/v1/notifications/read` | `{ids?}` | `204` |
| `GET` | `/v1/notifications/prefs` | — | `200 Prefs` |
| `PATCH` | `/v1/notifications/prefs` | `{kind, email, inApp}` | `200 Prefs` |
| `POST` | `/v1/workspaces/:id/webhooks` | `{url, events, secret}` | `201 Webhook` |
| `DELETE` | `/v1/workspaces/:id/webhooks/:id` | — | `204` |
| `POST` | `/v1/reports` | `{targetKind, targetId, reason}` | `201 {reportId}` |
| `GET` | `/v1/admin/reports` | staff only | `200 Report[]` |
| `POST` | `/v1/admin/workspaces/:id/quarantine` | `{reason}` | `204` (audited) |
| `GET` | `/v1/admin/audit` | `?workspaceId=&before=` | `200 AuditEntry[]` |
| `GET` | `/v1/me/export` | — | `202 {jobId}` |
| `DELETE` | `/v1/me` | `{confirmEmail}` | `202 {deleteAt}` (7-day grace) |

## 12. Webhooks (outbound)

- Signed with `X-CodyPaste-Signature: t=<unix>,v1=<HMAC-SHA256(t.body)>`.
- Retries: 5 attempts, exponential backoff with jitter, 24 h window; delivery log visible to owners.
- Events: `session.created`, `session.ended`, `snapshot.created`, `member.added`, `member.removed`, `run.finished`, `project.deleted`, `comment.mentioned`.
- Payloads contain IDs and minimal metadata — never file content ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)).

***Normative webhook envelope***

```json
{
  "id": "evt_01J9…",
  "type": "run.finished",
  "createdAt": "2026-11-20T09:14:00Z",
  "workspaceId": "01J9…",
  "data": { "runId": "01J9…", "status": "succeeded", "exitCode": 0, "durationMs": 842 }
}
```

## 13. Contracts package

- Zod schemas in `packages/contracts`, exported as types and JSON Schema.
- The SPA imports types directly; webhook and public API docs are generated from the same schemas.
- CI fails if the OpenAPI output differs from the committed spec.
- Every breaking change requires an ADR or an additive migration note in this document.

## 14. Compatibility and limits

| Limit | Default | Plan |
|---|---|---|
| Request body | 1 MB JSON; 25 MB multipart | Global / Pro |
| WS frame | 512 KB | Global |
| File text | 2 MB | Global (5 MB Pro/Team) |
| Files per project | 20 / 200 / 500 | Free / Pro / Team |
| API rate | 120 rpm per identity burst 20/s | Global; higher for Team |
| Run rate | 10 concurrent, 60 min/day free | Per plan |
| Diff request | 2 MB per input | Global |

Machine-readable OpenAPI is committed at `apps/api/openapi.json` and served at `/v1/openapi.json` (public, cacheable).

# Data Model

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Backend
**Related:** [overview](./overview.md) · [realtime](./realtime.md) · [API](./api.md) · [security](../03-operations/security.md)
**Requirements:** FR-WS-*, FR-HIST-*, FR-PERM-*, NFR-PRIV-*, NFR-SCALE-05

One PostgreSQL database holds everything relational *and* the collaborative document state. This is deliberate: fewer stateful services, one backup/restore story, and SQL joins for ACLs.

## 1. Principles

1. **Workspace is the tenancy root.** Every project, file, comment, run, and snapshot is reachable from a `workspace_id`. Every query filters by it.
2. **No raw content in logs.** Content lives only in `doc_updates`, `snapshots`, and `assets`; `audit_log` and metrics carry IDs, never text.
3. **Deletion is real.** `ON DELETE CASCADE` for content, soft delete only where recovery is a product feature (projects: 7 days).
4. **Immutable history.** Snapshots are immutable once written; restores create new snapshots.
5. **UUIDv7** for entity PKs (time-sortable); 128-bit random base32 for public share IDs, never the PK.
6. **Timestamps** `timestamptz`, UTC, server-assigned.
7. **Money** in integer minor units + currency code; never floats.

## 2. Entity map

```mermaid
erDiagram
    users ||--o{ memberships : has
    workspaces ||--o{ memberships : has
    workspaces ||--o{ projects : contains
    workspaces ||--o{ invites : issues
    projects ||--o{ files : contains
    projects ||--o{ snapshots : has
    files ||--o{ threads : anchors
    files ||--o{ doc_updates : logs
    projects ||--o{ runs : executes
    workspaces ||--o{ audit_log : records
    users ||--o{ sessions : owns
    users ||--o{ oauth_accounts : links
    workspaces ||--o{ git_links : imports
    plans ||--o{ subscriptions : prices
    workspaces ||--o{ subscriptions : pays
```

## 3. Core schema (normative)

> SQL is the contract. Drizzle schema mirrors this file; migrations are forward-only and reviewed.

### 3.1 Identity

```sql
CREATE TABLE users (
  id              uuid PRIMARY KEY,                  -- UUIDv7
  email           citext UNIQUE,
  email_verified  boolean NOT NULL DEFAULT false,
  name            text,
  avatar_url      text,
  password_hash   text,                              -- null for OAuth-only
  locale          text NOT NULL DEFAULT 'en',
  is_staff        boolean NOT NULL DEFAULT false,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  deleted_at      timestamptz                        -- soft delete, purge job
);

CREATE TABLE oauth_accounts (
  id            uuid PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider      text NOT NULL,                        -- 'github' | 'google'
  provider_uid  text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (provider, provider_uid)
);

CREATE TABLE anonymous_identities (
  id            uuid PRIMARY KEY,
  token_hash    text NOT NULL UNIQUE,
  created_at    timestamptz NOT NULL DEFAULT now(),
  last_seen_at  timestamptz NOT NULL DEFAULT now(),
  reputation    smallint NOT NULL DEFAULT 0          -- abuse signals only
);

CREATE TABLE sessions (
  id                 uuid PRIMARY KEY,
  user_id            uuid REFERENCES users(id) ON DELETE CASCADE,
  anonymous_id       uuid REFERENCES anonymous_identities(id) ON DELETE CASCADE,
  token_hash         text NOT NULL,                   -- never the raw token
  user_agent_hash    text,
  ip_hash            bytea,                           -- HMAC(ip, salt); no raw IP
  created_at         timestamptz NOT NULL DEFAULT now(),
  last_seen_at       timestamptz NOT NULL DEFAULT now(),
  expires_at         timestamptz NOT NULL,
  revoked_at         timestamptz,
  CHECK (user_id IS NOT NULL OR anonymous_id IS NOT NULL)
);

CREATE TABLE api_tokens (                              -- Phase 4 public API
  id           uuid PRIMARY KEY,
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name         text NOT NULL,
  scopes       text[] NOT NULL DEFAULT '{}',
  token_hash   text NOT NULL UNIQUE,
  last_used_at timestamptz,
  expires_at   timestamptz,
  created_at   timestamptz NOT NULL DEFAULT now()
);
```

### 3.2 Workspaces, projects, files

```sql
CREATE TABLE workspaces (
  id          uuid PRIMARY KEY,
  kind        text NOT NULL CHECK (kind IN ('personal','team','pad')),
  name        text NOT NULL,
  owner_id    uuid REFERENCES users(id) ON DELETE SET NULL,
  anonymous_owner_id uuid REFERENCES anonymous_identities(id) ON DELETE SET NULL,
  slug        text UNIQUE,                            -- human link alias, optional
  plan_id     text NOT NULL DEFAULT 'free',
  settings    jsonb NOT NULL DEFAULT '{}',            -- password hash, flags, defaults
  expires_at  timestamptz,                            -- pads; null for accounts
  tombstoned_at timestamptz,                          -- abuse quarantine
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX workspaces_owner ON workspaces(owner_id) WHERE owner_id IS NOT NULL;
CREATE INDEX workspaces_expiry ON workspaces(expires_at) WHERE expires_at IS NOT NULL;

CREATE TABLE memberships (
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  user_id      uuid REFERENCES users(id) ON DELETE CASCADE,
  anonymous_id uuid REFERENCES anonymous_identities(id) ON DELETE CASCADE,
  role         text NOT NULL CHECK (role IN ('owner','editor','commenter','viewer')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (workspace_id, user_id)
);
-- anonymous memberships are pad participants, keyed separately
CREATE TABLE anonymous_memberships (
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  anonymous_id uuid NOT NULL REFERENCES anonymous_identities(id) ON DELETE CASCADE,
  role         text NOT NULL CHECK (role IN ('editor','viewer')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (workspace_id, anonymous_id)
);

CREATE TABLE invites (
  id            uuid PRIMARY KEY,
  workspace_id  uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  email         citext,
  role          text NOT NULL CHECK (role IN ('editor','commenter','viewer')),
  token_hash    text NOT NULL UNIQUE,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  expires_at    timestamptz NOT NULL,
  accepted_at   timestamptz,
  revoked_at    timestamptz
);

CREATE TABLE projects (
  id           uuid PRIMARY KEY,
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  name         text NOT NULL,
  description  text,
  template_id  text,
  deleted_at   timestamptz,                           -- soft delete: 7-day trash
  created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX projects_ws ON projects(workspace_id) WHERE deleted_at IS NULL;

CREATE TABLE files (
  id            uuid PRIMARY KEY,
  project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  parent_id     uuid REFERENCES files(id) ON DELETE CASCADE,   -- folders are files with kind
  kind          text NOT NULL CHECK (kind IN ('file','folder')),
  name          text NOT NULL,
  path          text NOT NULL,                                 -- normalized "src/app.ts"
  language      text,
  encoding      text NOT NULL DEFAULT 'utf8',
  line_endings  text NOT NULL DEFAULT 'lf' CHECK (line_endings IN ('lf','crlf')),
  size_bytes    int NOT NULL DEFAULT 0,
  content_hash  text,                                  -- sha256 of last snapshot content
  is_public     boolean NOT NULL DEFAULT false,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, path)
);
CREATE INDEX files_project ON files(project_id);

CREATE TABLE assets (                                  -- binary uploads
  id           uuid PRIMARY KEY,
  project_id   uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  storage_key  text NOT NULL,
  name         text NOT NULL,
  mime         text NOT NULL,
  size_bytes   bigint NOT NULL,
  sha256       text NOT NULL,
  created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);
```

### 3.3 Collaborative documents

```sql
CREATE TABLE docs (
  id             uuid PRIMARY KEY,
  file_id        uuid NOT NULL UNIQUE REFERENCES files(id) ON DELETE CASCADE,
  snapshot_seq   bigint NOT NULL DEFAULT 0,           -- sequence of last snapshot
  compacted_seq  bigint NOT NULL DEFAULT 0,
  last_update_at timestamptz NOT NULL DEFAULT now(),
  bytes_pending  int NOT NULL DEFAULT 0,
  server_epoch   int NOT NULL DEFAULT 0               -- increments on compaction/restore
);

CREATE TABLE doc_updates (
  doc_id      uuid NOT NULL REFERENCES docs(id) ON DELETE CASCADE,
  seq         bigint NOT NULL,                        -- monotonic per doc
  update      bytea NOT NULL,                         -- Yjs binary update
  actor_id    uuid,                                   -- user or anonymous id
  created_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (doc_id, seq)
);
CREATE INDEX doc_updates_recent ON doc_updates(doc_id, seq DESC);

CREATE TABLE doc_snapshots (                          -- inline small snapshots
  id         uuid PRIMARY KEY,
  doc_id     uuid NOT NULL REFERENCES docs(id) ON DELETE CASCADE,
  seq        bigint NOT NULL,
  state      bytea NOT NULL,                          -- Y.encodeStateAsUpdate
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (doc_id, seq)
);
```

> **Sizing:** Inline `bytea` up to 2 MB is fine in Postgres for document state. Larger blobs (assets, exports, run logs) go to object storage; `doc_updates` is compacted long before it approaches a problematic size.

### 3.4 History

```sql
CREATE TABLE snapshots (
  id            uuid PRIMARY KEY,
  project_id    uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  workspace_id  uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  name          text,
  description   text,
  kind          text NOT NULL CHECK (kind IN ('auto','manual','pre_restore','import','export')),
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  total_bytes   bigint NOT NULL,
  file_count    int NOT NULL
);
CREATE INDEX snapshots_project_time ON snapshots(project_id, created_at DESC);

CREATE TABLE snapshot_files (
  snapshot_id  uuid NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
  file_id      uuid NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  path         text NOT NULL,
  language     text,
  content      bytea NOT NULL,                        -- Yjs state or plain text
  content_hash text NOT NULL,
  PRIMARY KEY (snapshot_id, file_id)
);

CREATE TABLE diff_cache (
  id            uuid PRIMARY KEY,
  left_hash     text NOT NULL,
  right_hash    text NOT NULL,
  hunks         jsonb NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (left_hash, right_hash)
);
```

### 3.5 Collaboration extras

```sql
CREATE TABLE threads (
  id           uuid PRIMARY KEY,
  project_id   uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  file_id      uuid REFERENCES files(id) ON DELETE SET NULL,
  anchor_start int,
  anchor_end   int,
  anchor_context text,                                -- short excerpt to re-anchor
  resolved_at  timestamptz,
  created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE comments (
  id         uuid PRIMARY KEY,
  thread_id  uuid NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
  author_id  uuid REFERENCES users(id) ON DELETE SET NULL,
  author_anon uuid REFERENCES anonymous_identities(id) ON DELETE SET NULL,
  body       text NOT NULL,                           -- max 8 KB, sanitized for display
  created_at timestamptz NOT NULL DEFAULT now(),
  edited_at  timestamptz,
  deleted_at timestamptz,
  CHECK (author_id IS NOT NULL OR author_anon IS NOT NULL)
);

CREATE TABLE chat_messages (
  id           uuid PRIMARY KEY,
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  project_id   uuid REFERENCES projects(id) ON DELETE SET NULL,
  author_id    uuid REFERENCES users(id) ON DELETE SET NULL,
  author_anon  uuid REFERENCES anonymous_identities(id) ON DELETE SET NULL,
  body         text NOT NULL,                         -- max 4 KB
  created_at   timestamptz NOT NULL DEFAULT now(),
  deleted_at   timestamptz
);
CREATE INDEX chat_ws_time ON chat_messages(workspace_id, created_at DESC);
```

### 3.6 Execution

```sql
CREATE TABLE runs (
  id            uuid PRIMARY KEY,
  workspace_id  uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  project_id    uuid REFERENCES projects(id) ON DELETE SET NULL,
  file_id       uuid REFERENCES files(id) ON DELETE SET NULL,
  actor_id      uuid,
  tier          text NOT NULL CHECK (tier IN ('wasm','container')),
  language      text NOT NULL,
  status        text NOT NULL CHECK (status IN ('queued','running','succeeded','failed','timeout','canceled')),
  exit_code     int,
  limits        jsonb NOT NULL,                       -- cpu_ms, mem_mb, wall_ms
  queued_at     timestamptz NOT NULL DEFAULT now(),
  started_at    timestamptz,
  finished_at   timestamptz,
  duration_ms   int,
  output_bytes  int NOT NULL DEFAULT 0,
  output_key    text                                  -- object storage if truncated
);
CREATE INDEX runs_queue ON runs(queued_at) WHERE status = 'queued';
CREATE INDEX runs_ws_time ON runs(workspace_id, queued_at DESC);

CREATE TABLE run_chunks (                             -- short-lived streaming log
  run_id     uuid NOT NULL REFERENCES runs(id) ON DELETE CASCADE,
  seq        int NOT NULL,
  stream     text NOT NULL CHECK (stream IN ('stdout','stderr','stdin')),
  data       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (run_id, seq)
);

CREATE TABLE usage_meters (
  id           uuid PRIMARY KEY,
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  meter        text NOT NULL,                         -- 'exec_ms','storage_bytes','ai_tokens'
  period_start timestamptz NOT NULL,
  amount       bigint NOT NULL DEFAULT 0,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (workspace_id, meter, period_start)
);
```

### 3.7 Billing, notifications, audit

```sql
CREATE TABLE plans (
  id            text PRIMARY KEY,                     -- 'free','pro','team'
  name          text NOT NULL,
  price_cents   int NOT NULL,
  currency      text NOT NULL DEFAULT 'usd',
  interval      text NOT NULL DEFAULT 'month',
  entitlements  jsonb NOT NULL
);

CREATE TABLE subscriptions (
  id                 uuid PRIMARY KEY,
  workspace_id       uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  plan_id            text NOT NULL REFERENCES plans(id),
  provider           text NOT NULL DEFAULT 'stripe',
  provider_customer  text,
  provider_sub       text,
  status             text NOT NULL,                   -- active,past_due,canceled
  current_period_end timestamptz,
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE notifications (
  id          uuid PRIMARY KEY,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind        text NOT NULL,
  payload     jsonb NOT NULL,                         -- IDs only, no content
  created_at  timestamptz NOT NULL DEFAULT now(),
  read_at     timestamptz
);
CREATE INDEX notifications_unread ON notifications(user_id, created_at DESC) WHERE read_at IS NULL;

CREATE TABLE webhooks (
  id           uuid PRIMARY KEY,
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  url          text NOT NULL,
  secret_hash  text NOT NULL,
  events       text[] NOT NULL,
  enabled      boolean NOT NULL DEFAULT true,
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (                              -- append-only
  id           uuid PRIMARY KEY,
  workspace_id uuid REFERENCES workspaces(id) ON DELETE SET NULL,
  actor_id     uuid,
  actor_kind   text NOT NULL,                         -- user|anon|staff|system
  action       text NOT NULL,                         -- 'file.delete','role.change',...
  target_kind  text,
  target_id    uuid,
  metadata     jsonb NOT NULL DEFAULT '{}',           -- IDs and counts only
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_ws_time ON audit_log(workspace_id, created_at DESC);
```

`audit_log` is append-only by convention and by grant: the application role has no `UPDATE`/`DELETE` on it. Retention is 1 year, exportable ([FR-ADMIN-03](../00-product/requirements.md#17-admin-moderation-and-audit-fr-admin)).

### 3.8 Platform: jobs, search, flags

```sql
CREATE TABLE jobs (
  id           uuid PRIMARY KEY,
  kind         text NOT NULL,                         -- 'snapshot','purge','export','git_import',...
  payload      jsonb NOT NULL,
  status       text NOT NULL DEFAULT 'queued',        -- queued|running|done|failed|canceled
  run_after    timestamptz NOT NULL DEFAULT now(),
  attempts     int NOT NULL DEFAULT 0,
  max_attempts int NOT NULL DEFAULT 5,
  locked_by    text,
  locked_at    timestamptz,
  last_error   text,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX jobs_ready ON jobs(run_after) WHERE status = 'queued';

CREATE TABLE search_documents (                       -- FTS index, ACL-joined
  file_id      uuid PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  project_id   uuid NOT NULL REFERENCES projects(id) ON DELETE CASCADE,
  workspace_id uuid NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  title        text NOT NULL,
  body         text NOT NULL,                         -- text extraction, capped
  language     text,
  updated_at   timestamptz NOT NULL DEFAULT now(),
  tsv          tsvector
);
CREATE INDEX search_docs_tsv ON search_documents USING gin(tsv);
CREATE INDEX search_docs_ws ON search_documents(workspace_id);
-- tsv maintained by trigger on update; body capped at 256 KB for indexing

CREATE TABLE feature_flags (
  key        text PRIMARY KEY,
  enabled    boolean NOT NULL DEFAULT false,
  payload    jsonb NOT NULL DEFAULT '{}',
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE rate_limits (
  bucket     text NOT NULL,                           -- 'ip:<hash>','id:<id>'
  window_start timestamptz NOT NULL,
  count      int NOT NULL DEFAULT 0,
  PRIMARY KEY (bucket, window_start)
);
```

## 4. Access control model

| Role | Read files | Write files | Comment | Run code | Manage members | Delete project |
|---|---|---|---|---|---|---|
| `owner` | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| `editor` | ✅ | ✅ | ✅ | ✅ (quota) | ❌ | ❌ |
| `commenter` | ✅ | ❌ | ✅ | ❌ | ❌ | ❌ |
| `viewer` | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Anonymous editor | ✅ | ✅ | ❌ (Phase 2) | ✅ WASM only | ❌ | ❌ |
| Anonymous viewer | ✅ | ❌ | ❌ | ❌ | ❌ | ❌ |
| Staff (moderation) | ✅ read | ❌ | ❌ | ❌ | ❌ | quarantine only |

Rules:

- **Server-side only.** The UI hides actions; the API enforces them.
- `assertAccess(actor, {kind: 'file'|'project'|'workspace'|'run'}, action)` is the only door. Routes never build SQL directly.
- Link-sharing creates a scoped capability (`settings.share_token_hash`, `share_role`), which resolves to an anonymous membership. Password-protected links hash with argon2id and rate-limit attempts.
- Guest access never enumerates: all list queries require membership, and object reads require either membership or a valid scoped token.

## 5. Retention and deletion

| Data | Retention | Mechanism |
|---|---|---|
| Anonymous pads | 30 days after last activity | `workspaces_expiry` index → purge job |
| Abandoned anonymous identities | 90 days after last activity | Purge job |
| `doc_updates` | Until compaction (≤ 24 h normally) | Compaction job |
| Auto snapshots | Plan window (7d free, 90d pro, 1y team) | Rolling purge |
| Manual snapshots | Same plan window, user purgeable | Explicit purge |
| Deleted projects | 7 days in trash | Soft delete → hard delete |
| `chat_messages` | Session/workspace lifetime | Cascade with workspace |
| `run_chunks` | 24 h, then optional S3 archive per plan | Purge job |
| `audit_log` | 1 year | Append-only; export before purge |
| Backups | 30-day PITR | Managed PG policy |
| Analytics events | 90 days, aggregated after | Partition drop |

Account deletion ([FR-DATA-02](../00-product/requirements.md#18-data-controls-and-privacy-fr-data)): immediate soft delete, 7-day grace (cancel), then cascade. Backups age out within 30 days; this is disclosed in the privacy policy.

## 6. Search

Postgres full-text search, ACL-joined in the same query:

```sql
SELECT d.file_id, d.title, p.name AS project,
       ts_rank(d.tsv, websearch_to_tsquery('simple', $2)) AS rank,
       ts_headline('simple', d.body, websearch_to_tsquery('simple', $2)) AS snippet
FROM search_documents d
JOIN projects p ON p.id = d.project_id
WHERE d.workspace_id = ANY($1)          -- caller's accessible workspace IDs only
  AND p.deleted_at IS NULL
  AND d.tsv @@ websearch_to_tsquery('simple', $2)
ORDER BY rank DESC, d.updated_at DESC
LIMIT 50;
```

- `$1` is computed by the ACL service, never accepted from the client.
- `body` capped at 256 KB for indexing; larger files index a summary plus head/tail.
- Trigger-maintained `tsv`; reindex job on language changes.
- No stemming for `simple` config (code identifiers match literally); `pg_trgm` for fuzzy fallback.

## 7. Migrations

- Forward-only, reviewed SQL files under `apps/api/drizzle/`.
- Expand/contract pattern for column changes; no breaking migration while old code is live.
- Each migration is safe to run on a read replica first; CI runs migrations against a snapshot of staging.
- `doc_updates` and `snapshots` are content: schema changes must not require re-encoding Yjs state.

## 8. Sizing model

| Entity | Per-unit size | Example at 10k MAU |
|---|---|---|
| `doc_updates` | ~200 B–2 KB per update, compacted | ≈ 15–30 GB before compaction, ≈ 5 GB steady |
| `snapshots` | content, deduplicated by hash | 5–20 GB |
| `search_documents` | ~1–3× source text, capped | 5–10 GB |
| `runs` + `run_chunks` | ~1–20 KB metadata, 24 h chunks | < 5 GB |
| metadata tables | negligible | < 2 GB |
| **Total** | | **≈ 30–60 GB** — one managed instance at S2+ |

### 8.1 Database size against provider tiers

The projection above is a **growth-stage** figure, not a beta one. Plan tiers constrain this directly:

| Stage | Realistic DB size | Fits |
|---|---|---|
| Phase 1 beta (≤ 20 files/project, 7-day history, WASM only) | **≈ 200–800 MB** | Neon Free (1 GB/project), any small managed PG |
| Phase 2 (+ multi-file, snapshots, 90-day history on Pro) | **≈ 1–3 GB** | Neon Launch or equivalent; **exceeds Neon Free** |
| Growth (10k MAU) | **≈ 30–60 GB** | Managed PG with 200 GB+ provisioned, or self-hosted |

Two consequences that are easy to miss:

1. **Neon Free suspends the project when CU-hours or storage limits are hit** — it does not bill overage ([provisioning § 5.2](../05-build/provisioning.md#52-postgresql-choose-one)). A suspended database is an outage, not a bill. Track `pg_database_size` and alert at **70% of the tier cap**, not at a dollar figure.
2. **History is the growth driver, not documents.** `snapshots` dominates. The plan windows in [feature-matrix § 3](../00-product/feature-matrix.md#3-plan-entitlements) (7d free / 90d Pro) are therefore also a *storage* control. Compaction and snapshot purging are the levers before any DB upgrade.

Choose the competing trade-off deliberately at Phase 2:

| Option at Phase 2 | Cost | Trade-off |
|---|---|---|
| Stay on Neon Free | $0 | Must hold total under 1 GB/project → short history, aggressive purge, fewer snapshots. Real constraint on the product. |
| Neon Launch | ≈ $19/mo (usage-based, no minimum) | Removes the 1 GB cap and scale-to-zero; 7-day restore history. Sensible at the point history retention is a selling point. |
| Self-hosted Postgres on the app VM | $0 marginal | No cap, but you own backups and restore drills ([deployment § 7](../03-operations/deployment.md#7-backups-and-disaster-recovery)). |

Do not discover this at 100% storage. The alert exists for a reason.

Projection assumptions and review cadence: [costs](../03-operations/costs.md#2-cost-model-by-stage).

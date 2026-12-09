-- CodyPaste hosted API: initial schema (Postgres). Sessions are stored hashed
-- so a database dump never yields a usable credential; webhooks are deduped by
-- event id; every security-relevant decision lands in audit_log.

CREATE TABLE users (
    id             TEXT PRIMARY KEY,
    email          TEXT NOT NULL UNIQUE,
    name           TEXT NOT NULL DEFAULT '',
    plan           TEXT NOT NULL DEFAULT 'free',
    subscription   TEXT NOT NULL DEFAULT '',
    plan_expires_at TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE sessions (
    token_hash  TEXT PRIMARY KEY,           -- sha256(token); never the token
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked     BOOLEAN NOT NULL DEFAULT false
);
CREATE INDEX idx_sessions_user ON sessions(user_id);

CREATE TABLE stripe_events (
    event_id    TEXT PRIMARY KEY,           -- idempotency for webhooks
    type        TEXT NOT NULL,
    applied_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE audit_log (
    id          BIGSERIAL PRIMARY KEY,
    at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    event       TEXT NOT NULL,
    detail      TEXT NOT NULL DEFAULT '',
    request_id  TEXT NOT NULL DEFAULT '',
    remote      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX idx_audit_at ON audit_log(at DESC);

-- Pads/projects live here in the next phase (BOLA-checked ownership columns).
CREATE TABLE projects (
    id          TEXT PRIMARY KEY,
    owner_id    TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name        TEXT NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX idx_projects_owner ON projects(owner_id);

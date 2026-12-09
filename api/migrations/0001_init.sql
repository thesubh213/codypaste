-- CodyPaste hosted API schema (Postgres). Sessions and auth codes are stored
-- hashed so a database dump never yields a usable credential; webhooks are
-- claimed and marked done in stripe_events; security decisions land in audit_log.

CREATE TABLE IF NOT EXISTS users (
    id                  TEXT PRIMARY KEY,
    email               TEXT NOT NULL UNIQUE,
    name                TEXT NOT NULL DEFAULT '',
    plan                TEXT NOT NULL DEFAULT 'free',
    stripe_customer_id  TEXT NOT NULL DEFAULT '',
    subscription        TEXT NOT NULL DEFAULT '',
    subscription_status TEXT NOT NULL DEFAULT '',
    plan_expires_at     TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    grace_until         TIMESTAMPTZ NOT NULL DEFAULT 'epoch',
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_users_subscription ON users(subscription) WHERE subscription <> '';
CREATE INDEX IF NOT EXISTS idx_users_customer ON users(stripe_customer_id) WHERE stripe_customer_id <> '';

CREATE TABLE IF NOT EXISTS sessions (
    token_hash  TEXT PRIMARY KEY,           -- sha256(token); never the token
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked     BOOLEAN NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS idx_sessions_user ON sessions(user_id);

CREATE TABLE IF NOT EXISTS auth_states (
    state       TEXT PRIMARY KEY,
    redirect    TEXT NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed    BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS auth_codes (
    code_hash   TEXT PRIMARY KEY,           -- sha256(code); single-use
    state       TEXT NOT NULL,
    user_id     TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    redirect    TEXT NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    consumed    BOOLEAN NOT NULL DEFAULT false
);

CREATE TABLE IF NOT EXISTS stripe_events (
    event_id    TEXT PRIMARY KEY,           -- idempotency for webhooks
    type        TEXT NOT NULL,
    status      TEXT NOT NULL DEFAULT 'processing',
    claimed_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    applied_at  TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS audit_log (
    id          BIGSERIAL PRIMARY KEY,
    at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    event       TEXT NOT NULL,
    detail      TEXT NOT NULL DEFAULT '',
    request_id  TEXT NOT NULL DEFAULT '',
    remote      TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_audit_at ON audit_log(at DESC);

-- Indexes backing the hourly expired-row cleanup (and the opportunistic
-- sweeps on login-state registration): auth_states, auth_codes, and sessions
-- are pruned by expires_at, which was previously unindexed.
CREATE INDEX IF NOT EXISTS idx_auth_states_expires ON auth_states(expires_at);
CREATE INDEX IF NOT EXISTS idx_auth_codes_expires ON auth_codes(expires_at);
CREATE INDEX IF NOT EXISTS idx_sessions_expires ON sessions(expires_at);

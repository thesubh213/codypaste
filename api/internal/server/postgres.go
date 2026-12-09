package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/thesubh213/codypaste/api/migrations"
)

// PostgresStore backs the hosted API with PostgreSQL using pgxpool and runs
// embedded SQL migrations at startup.
type PostgresStore struct {
	pool *pgxpool.Pool
	mu   sync.Mutex
	// Keep a bounded recent mirror for in-process operator/test inspection.
	recentAudit []AuditEntry
}

// NewPostgresStore connects to Postgres, verifies connectivity, and applies any
// unapplied embedded migrations in lexical order.
func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	if strings.TrimSpace(dsn) == "" {
		return nil, errors.New("DATABASE_URL is empty")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("pgxpool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("postgres ping: %w", err)
	}
	ps := &PostgresStore{pool: pool}
	if err := ps.applyMigrations(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrations: %w", err)
	}
	return ps, nil
}

// Close releases all pooled database connections.
func (s *PostgresStore) Close() {
	if s.pool != nil {
		s.pool.Close()
	}
}

func (s *PostgresStore) applyMigrations(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`); err != nil {
		return err
	}
	entries, err := fs.ReadDir(migrations.Files, ".")
	if err != nil {
		return err
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for _, name := range files {
		var already bool
		err := s.pool.QueryRow(ctx, `SELECT true FROM schema_migrations WHERE version = $1`, name).Scan(&already)
		if err == nil && already {
			continue
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sqlBytes, rerr := fs.ReadFile(migrations.Files, name)
		if rerr != nil {
			return rerr
		}
		tx, terr := s.pool.Begin(ctx)
		if terr != nil {
			return terr
		}
		if _, err := tx.Exec(ctx, string(sqlBytes)); err != nil {
			_ = tx.Rollback(ctx)
			return fmt.Errorf("%s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO schema_migrations (version) VALUES ($1)`, name); err != nil {
			_ = tx.Rollback(ctx)
			return err
		}
		if err := tx.Commit(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (s *PostgresStore) queryUser(ctx context.Context, where string, arg any) (*User, bool) {
	var u User
	row := s.pool.QueryRow(ctx, `
		SELECT id, email, name, plan, stripe_customer_id, subscription, subscription_status,
		       plan_expires_at, grace_until, created_at
		FROM users WHERE `+where, arg)
	if err := row.Scan(
		&u.ID, &u.Email, &u.Name, &u.Plan, &u.StripeCustomerID,
		&u.Subscription, &u.SubscriptionStatus, &u.PlanExpiresAt, &u.GraceUntil, &u.CreatedAt,
	); err != nil {
		return nil, false
	}
	if u.PlanExpiresAt.Unix() == 0 {
		u.PlanExpiresAt = time.Time{}
	}
	if u.GraceUntil.Unix() == 0 {
		u.GraceUntil = time.Time{}
	}
	return &u, true
}

func (s *PostgresStore) UserByTokenHash(hash string, now time.Time) (*User, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var u User
	row := s.pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.name, u.plan, u.stripe_customer_id, u.subscription,
		       u.subscription_status, u.plan_expires_at, u.grace_until, u.created_at
		FROM sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND NOT s.revoked AND s.expires_at > $2`, hash, now.UTC())
	if err := row.Scan(
		&u.ID, &u.Email, &u.Name, &u.Plan, &u.StripeCustomerID,
		&u.Subscription, &u.SubscriptionStatus, &u.PlanExpiresAt, &u.GraceUntil, &u.CreatedAt,
	); err != nil {
		return nil, false
	}
	if u.PlanExpiresAt.Unix() == 0 {
		u.PlanExpiresAt = time.Time{}
	}
	if u.GraceUntil.Unix() == 0 {
		u.GraceUntil = time.Time{}
	}
	return &u, true
}

func (s *PostgresStore) UserByEmail(email string) (*User, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.queryUser(ctx, "email = $1", normalizeEmail(email))
}

func (s *PostgresStore) UserByID(id string) (*User, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return s.queryUser(ctx, "id = $1", id)
}

func (s *PostgresStore) EnsureUser(email, name, plan string) (*User, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	email = normalizeEmail(email)
	if u, ok := s.queryUser(ctx, "email = $1", email); ok {
		return u, nil
	}
	id := "u_" + randomJTI()
	var u User
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (id, email, name, plan)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (email) DO UPDATE SET email = EXCLUDED.email
		RETURNING id, email, name, plan, stripe_customer_id, subscription,
		          subscription_status, plan_expires_at, grace_until, created_at`,
		id, email, name, plan,
	).Scan(
		&u.ID, &u.Email, &u.Name, &u.Plan, &u.StripeCustomerID,
		&u.Subscription, &u.SubscriptionStatus, &u.PlanExpiresAt, &u.GraceUntil, &u.CreatedAt,
	)
	if err != nil {
		return nil, err
	}
	if u.PlanExpiresAt.Unix() == 0 {
		u.PlanExpiresAt = time.Time{}
	}
	if u.GraceUntil.Unix() == 0 {
		u.GraceUntil = time.Time{}
	}
	return &u, nil
}

func (s *PostgresStore) CreateSession(userID, tokenHash string, expiresAt time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
		tokenHash, userID, expiresAt.UTC())
	return err
}

func (s *PostgresStore) RevokeSession(tokenHash string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `UPDATE sessions SET revoked = true WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *PostgresStore) SetPlan(userID, plan, customerID, subscription, status string, expires, graceUntil time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exp := time.Unix(0, 0).UTC()
	if !expires.IsZero() {
		exp = expires.UTC()
	}
	grace := time.Unix(0, 0).UTC()
	if !graceUntil.IsZero() {
		grace = graceUntil.UTC()
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE users
		SET plan = $2,
		    stripe_customer_id = CASE WHEN $3 <> '' THEN $3 ELSE stripe_customer_id END,
		    subscription = $4,
		    subscription_status = $5,
		    plan_expires_at = $6,
		    grace_until = $7
		WHERE id = $1`,
		userID, plan, customerID, subscription, status, exp, grace)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("unknown user %q", userID)
	}
	return nil
}

func (s *PostgresStore) UserBySubscription(subscription string) string {
	if subscription == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var id string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM users WHERE subscription = $1`, subscription).Scan(&id); err != nil {
		return ""
	}
	return id
}

func (s *PostgresStore) UserByStripeCustomer(customerID string) string {
	if customerID == "" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var id string
	if err := s.pool.QueryRow(ctx, `SELECT id FROM users WHERE stripe_customer_id = $1`, customerID).Scan(&id); err != nil {
		return ""
	}
	return id
}

func (s *PostgresStore) SaveAuthState(state, redirect string, expiresAt time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	// Opportunistic sweep: registration is unauthenticated, so expired rows
	// must not accumulate without bound. The cutoff derives from the caller's
	// expiry (registration instant = expiry minus the 10-minute state TTL).
	cutoff := expiresAt.Add(-10 * time.Minute).UTC()
	_, _ = s.pool.Exec(ctx, `DELETE FROM auth_states WHERE expires_at <= $1`, cutoff)
	_, _ = s.pool.Exec(ctx, `DELETE FROM auth_codes WHERE expires_at <= $1`, expiresAt.Add(-2*time.Minute).UTC())
	// Insert-only: a consumed state can never be resurrected and a live state
	// cannot be rebound to a different redirect by an unauthenticated GET.
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO auth_states (state, redirect, expires_at, consumed)
		VALUES ($1, $2, $3, false)
		ON CONFLICT (state) DO NOTHING`,
		state, redirect, expiresAt.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 1 {
		return nil
	}
	var existingRedirect string
	var consumed bool
	var existingExpiry time.Time
	if err := s.pool.QueryRow(ctx, `SELECT redirect, consumed, expires_at FROM auth_states WHERE state = $1`, state).Scan(&existingRedirect, &consumed, &existingExpiry); err != nil {
		return err
	}
	if consumed || existingRedirect != redirect || !existingExpiry.After(cutoff) {
		return ErrAuthFlowInvalid
	}
	return nil // idempotent re-registration of the same live flow
}

func (s *PostgresStore) ConsumeAuthState(state, redirect string, now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tag, err := s.pool.Exec(ctx, `
		UPDATE auth_states
		SET consumed = true
		WHERE state = $1 AND redirect = $2 AND NOT consumed AND expires_at > $3`,
		state, redirect, now.UTC())
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrAuthFlowInvalid
	}
	return nil
}

func (s *PostgresStore) SaveAuthCode(codeHash, state, userID, redirect string, expiresAt time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
		INSERT INTO auth_codes (code_hash, state, user_id, redirect, expires_at, consumed)
		VALUES ($1, $2, $3, $4, $5, false)`,
		codeHash, state, userID, redirect, expiresAt.UTC())
	return err
}

func (s *PostgresStore) ConsumeAuthCode(codeHash, state string, now time.Time) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var userID string
	err := s.pool.QueryRow(ctx, `
		UPDATE auth_codes
		SET consumed = true
		WHERE code_hash = $1 AND state = $2 AND NOT consumed AND expires_at > $3
		RETURNING user_id`,
		codeHash, state, now.UTC()).Scan(&userID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrAuthFlowInvalid
		}
		return "", err
	}
	return userID, nil
}

func (s *PostgresStore) ClaimStripeEvent(eventID, evType string, now time.Time) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		INSERT INTO stripe_events (event_id, type, status, claimed_at)
		VALUES ($1, $2, 'processing', $3)
		ON CONFLICT (event_id) DO NOTHING`,
		eventID, evType, now.UTC())
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() == 1 {
		return false, tx.Commit(ctx)
	}
	// Already exists: check if done or stale processing claim.
	var status string
	var claimedAt time.Time
	if err := tx.QueryRow(ctx, `SELECT status, claimed_at FROM stripe_events WHERE event_id = $1 FOR UPDATE`, eventID).Scan(&status, &claimedAt); err != nil {
		return false, err
	}
	if status == "done" || (status == "processing" && now.Sub(claimedAt) < 5*time.Minute) {
		return true, tx.Commit(ctx)
	}
	if _, err := tx.Exec(ctx, `UPDATE stripe_events SET status = 'processing', claimed_at = $2 WHERE event_id = $1`, eventID, now.UTC()); err != nil {
		return false, err
	}
	return false, tx.Commit(ctx)
}

func (s *PostgresStore) CompleteStripeEvent(eventID string, now time.Time) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `
		UPDATE stripe_events SET status = 'done', applied_at = $2 WHERE event_id = $1`,
		eventID, now.UTC())
	return err
}

func (s *PostgresStore) ReleaseStripeEvent(eventID string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err := s.pool.Exec(ctx, `DELETE FROM stripe_events WHERE event_id = $1 AND status <> 'done'`, eventID)
	return err
}

func (s *PostgresStore) AppendAudit(entry AuditEntry) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	at := time.Now().UTC()
	if t, err := time.Parse(time.RFC3339, entry.At); err == nil {
		at = t.UTC()
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO audit_log (at, event, detail, request_id, remote)
		VALUES ($1, $2, $3, $4, $5)`,
		at, entry.Event, entry.Detail, entry.RequestID, entry.Remote); err != nil {
		return err
	}
	s.mu.Lock()
	s.recentAudit = append(s.recentAudit, entry)
	if len(s.recentAudit) > 1000 {
		s.recentAudit = s.recentAudit[len(s.recentAudit)-1000:]
	}
	s.mu.Unlock()
	return nil
}

// CleanupExpired deletes expired login states, authorization codes, and
// sessions in one pass per table.
func (s *PostgresStore) CleanupExpired(now time.Time) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	total := 0
	for _, table := range []string{"auth_states", "auth_codes", "sessions"} {
		tag, err := s.pool.Exec(ctx, `DELETE FROM `+table+` WHERE expires_at <= $1`, now.UTC())
		if err != nil {
			return total, fmt.Errorf("%s: %w", table, err)
		}
		total += int(tag.RowsAffected())
	}
	return total, nil
}

func (s *PostgresStore) AuditSnapshot() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEntry, len(s.recentAudit))
	copy(out, s.recentAudit)
	return out
}

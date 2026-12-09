package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// User is an account. Session tokens are stored hashed in sessions: a database
// dump never yields a usable credential.
type User struct {
	ID                 string
	Email              string
	Name               string
	Plan               string
	StripeCustomerID   string
	Subscription       string // Stripe subscription id, empty on free
	SubscriptionStatus string // active, past_due, canceled, ""
	PlanExpiresAt      time.Time
	GraceUntil         time.Time
	CreatedAt          time.Time
}

// ErrAuthFlowInvalid indicates a missing, expired, mismatched, or already-used
// login state or authorization code.
var ErrAuthFlowInvalid = errors.New("auth flow token invalid, expired, or already used")

// Store is the persistence boundary implemented by MemoryStore (dev/tests) and
// PostgresStore (production).
type Store interface {
	UserByTokenHash(hash string, now time.Time) (*User, bool)
	UserByEmail(email string) (*User, bool)
	UserByID(id string) (*User, bool)
	EnsureUser(email, name, plan string) (*User, error)
	CreateSession(userID, tokenHash string, expiresAt time.Time) error
	RevokeSession(tokenHash string) error
	SetPlan(userID, plan, customerID, subscription, status string, expires, graceUntil time.Time) error
	UserBySubscription(subscription string) string
	UserByStripeCustomer(customerID string) string

	SaveAuthState(state, redirect string, expiresAt time.Time) error
	ConsumeAuthState(state, redirect string, now time.Time) error
	SaveAuthCode(codeHash, state, userID, redirect string, expiresAt time.Time) error
	ConsumeAuthCode(codeHash, state string, now time.Time) (string, error)

	ClaimStripeEvent(eventID, evType string, now time.Time) (alreadyProcessed bool, err error)
	CompleteStripeEvent(eventID string, now time.Time) error
	ReleaseStripeEvent(eventID string) error

	AppendAudit(entry AuditEntry) error
	AuditSnapshot() []AuditEntry

	// CleanupExpired deletes login states, authorization codes, and sessions
	// that expired before now. It reports how many rows were removed.
	CleanupExpired(now time.Time) (int, error)
}

// MemoryStore is a mutex-guarded in-process store for dev and unit tests.
type MemoryStore struct {
	mu           sync.Mutex
	users        map[string]*User // by id
	byMail       map[string]string
	sessions     map[string]*memSession
	authStates   map[string]*memAuthState
	authCodes    map[string]*memAuthCode
	stripeEvents map[string]*memStripeEvent
	audit        []AuditEntry
	seq          int
}

type memSession struct {
	userID    string
	expiresAt time.Time
	revoked   bool
}

type memAuthState struct {
	redirect  string
	expiresAt time.Time
	consumed  bool
}

type memAuthCode struct {
	state     string
	userID    string
	redirect  string
	expiresAt time.Time
	consumed  bool
}

type memStripeEvent struct {
	evType    string
	status    string
	claimedAt time.Time
	appliedAt time.Time
}

// NewMemoryStore builds an empty in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		users:        map[string]*User{},
		byMail:       map[string]string{},
		sessions:     map[string]*memSession{},
		authStates:   map[string]*memAuthState{},
		authCodes:    map[string]*memAuthCode{},
		stripeEvents: map[string]*memStripeEvent{},
	}
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HashToken exposes the token hashing for tests and token issuance.
func HashToken(token string) string { return tokenHash(token) }

// NewToken returns a fresh 256-bit opaque session token or auth code.
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto/rand: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// UserByTokenHash looks up a non-revoked, unexpired session by token hash.
func (s *MemoryStore) UserByTokenHash(hash string, now time.Time) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[hash]
	if !ok || sess.revoked || !sess.expiresAt.After(now) {
		return nil, false
	}
	u, ok := s.users[sess.userID]
	if !ok {
		return nil, false
	}
	return cloneUser(u), true
}

// UserByEmail finds an account by email.
func (s *MemoryStore) UserByEmail(email string) (*User, bool) {
	email = normalizeEmail(email)
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byMail[email]
	if !ok {
		return nil, false
	}
	return cloneUser(s.users[id]), true
}

// UserByID finds an account by ID.
func (s *MemoryStore) UserByID(id string) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[id]
	if !ok {
		return nil, false
	}
	return cloneUser(u), true
}

// normalizeEmail canonicalizes an account email so case or whitespace
// variants can never mint duplicate accounts.
func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// EnsureUser returns the existing account for email or creates a new one.
func (s *MemoryStore) EnsureUser(email, name, plan string) (*User, error) {
	email = normalizeEmail(email)
	s.mu.Lock()
	defer s.mu.Unlock()
	if id, ok := s.byMail[email]; ok {
		return cloneUser(s.users[id]), nil
	}
	s.seq++
	u := &User{
		ID: fmt.Sprintf("u%d", s.seq), Email: email, Name: name,
		Plan: plan, CreatedAt: time.Now().UTC(),
	}
	s.users[u.ID] = u
	s.byMail[email] = u.ID
	return cloneUser(u), nil
}

// CreateSession stores a hashed session token with an explicit expiry.
func (s *MemoryStore) CreateSession(userID, hash string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.users[userID]; !ok {
		return fmt.Errorf("unknown user %q", userID)
	}
	s.sessions[hash] = &memSession{userID: userID, expiresAt: expiresAt}
	return nil
}

// RevokeSession marks a session revoked so further requests fail with 401.
func (s *MemoryStore) RevokeSession(hash string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if sess, ok := s.sessions[hash]; ok {
		sess.revoked = true
	}
	return nil
}

// SetPlan updates the plan, Stripe customer, subscription, status, and expiry/grace.
func (s *MemoryStore) SetPlan(userID, plan, customerID, subscription, status string, expires, graceUntil time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("unknown user %q", userID)
	}
	u.Plan = plan
	if customerID != "" {
		u.StripeCustomerID = customerID
	}
	u.Subscription = subscription
	u.SubscriptionStatus = status
	u.PlanExpiresAt = expires
	u.GraceUntil = graceUntil
	return nil
}

// UserBySubscription finds the account bound to a Stripe subscription id.
func (s *MemoryStore) UserBySubscription(subscription string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if subscription == "" {
		return ""
	}
	for _, u := range s.users {
		if u.Subscription == subscription {
			return u.ID
		}
	}
	return ""
}

// UserByStripeCustomer finds the account bound to a Stripe customer id.
func (s *MemoryStore) UserByStripeCustomer(customerID string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if customerID == "" {
		return ""
	}
	for _, u := range s.users {
		if u.StripeCustomerID == customerID {
			return u.ID
		}
	}
	return ""
}

// SaveAuthState registers a pending CLI login state with its loopback redirect and expiry.
// A consumed state can never be resurrected by re-registering it, and a live
// state cannot be rebound to a different redirect: the GET that registers a
// state is unauthenticated, so it must not mutate a flow already in progress.
func (s *MemoryStore) SaveAuthState(state, redirect string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Sweep with the caller's clock (expiry minus the 10-minute state TTL is
	// the registration instant), so injected test clocks stay consistent.
	s.sweepExpiredLocked(expiresAt.Add(-10 * time.Minute))
	if cur, ok := s.authStates[state]; ok {
		if cur.consumed || cur.expiresAt.After(expiresAt.Add(-10*time.Minute)) {
			if cur.redirect != redirect {
				return ErrAuthFlowInvalid
			}
			if cur.consumed {
				return ErrAuthFlowInvalid
			}
			return nil // idempotent re-registration of the same live flow
		}
	}
	s.authStates[state] = &memAuthState{redirect: redirect, expiresAt: expiresAt}
	return nil
}

// CleanupExpired removes every expired login state, code, and session.
func (s *MemoryStore) CleanupExpired(now time.Time) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	removed := 0
	for k, v := range s.authStates {
		if !v.expiresAt.After(now) {
			delete(s.authStates, k)
			removed++
		}
	}
	for k, v := range s.authCodes {
		if !v.expiresAt.After(now) {
			delete(s.authCodes, k)
			removed++
		}
	}
	for k, v := range s.sessions {
		if !v.expiresAt.After(now) {
			delete(s.sessions, k)
			removed++
		}
	}
	return removed, nil
}

// sweepExpiredLocked prunes expired login states and authorization codes so
// the unauthenticated registration endpoint cannot grow the maps without
// bound. Caller holds mu.
func (s *MemoryStore) sweepExpiredLocked(now time.Time) {
	for k, v := range s.authStates {
		if !v.expiresAt.After(now) {
			delete(s.authStates, k)
		}
	}
	for k, v := range s.authCodes {
		if !v.expiresAt.After(now) {
			delete(s.authCodes, k)
		}
	}
}

// ConsumeAuthState atomically validates and marks a pending login state consumed.
func (s *MemoryStore) ConsumeAuthState(state, redirect string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, ok := s.authStates[state]
	if !ok || st.consumed || !st.expiresAt.After(now) || st.redirect != redirect {
		return ErrAuthFlowInvalid
	}
	st.consumed = true
	return nil
}

// SaveAuthCode stores a single-use hashed authorization code bound to state and userID.
func (s *MemoryStore) SaveAuthCode(codeHash, state, userID, redirect string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepExpiredLocked(expiresAt.Add(-2 * time.Minute))
	s.authCodes[codeHash] = &memAuthCode{
		state: state, userID: userID, redirect: redirect, expiresAt: expiresAt,
	}
	return nil
}

// ConsumeAuthCode atomically validates and consumes a single-use authorization code.
func (s *MemoryStore) ConsumeAuthCode(codeHash, state string, now time.Time) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.authCodes[codeHash]
	if !ok || c.consumed || !c.expiresAt.After(now) || c.state != state {
		return "", ErrAuthFlowInvalid
	}
	c.consumed = true
	return c.userID, nil
}

// ClaimStripeEvent claims a webhook event for processing. Returns true if already done/in-flight.
func (s *MemoryStore) ClaimStripeEvent(eventID, evType string, now time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev, ok := s.stripeEvents[eventID]; ok {
		if ev.status == "done" {
			return true, nil
		}
		if ev.status == "processing" && now.Sub(ev.claimedAt) < 5*time.Minute {
			return true, nil
		}
	}
	s.stripeEvents[eventID] = &memStripeEvent{evType: evType, status: "processing", claimedAt: now}
	return false, nil
}

// CompleteStripeEvent marks a claimed webhook event as applied.
func (s *MemoryStore) CompleteStripeEvent(eventID string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ev, ok := s.stripeEvents[eventID]; ok {
		ev.status = "done"
		ev.appliedAt = now
	}
	return nil
}

// ReleaseStripeEvent releases a failed claim so a retry can reprocess the webhook.
func (s *MemoryStore) ReleaseStripeEvent(eventID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.stripeEvents, eventID)
	return nil
}

// AppendAudit records an audit entry.
func (s *MemoryStore) AppendAudit(entry AuditEntry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.audit = append(s.audit, entry)
	if len(s.audit) > 10000 {
		s.audit = s.audit[len(s.audit)-10000:]
	}
	return nil
}

// AuditSnapshot returns a copy of the stored audit entries.
func (s *MemoryStore) AuditSnapshot() []AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}

func cloneUser(u *User) *User {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

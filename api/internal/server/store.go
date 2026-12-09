package server

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// User is an account. Tokens are stored hashed: a database dump never yields
// a usable session.
type User struct {
	ID            string
	Email         string
	Name          string
	Plan          string
	TokenHash     string // sha256 of the session token
	Subscription  string // stripe subscription id, empty on free
	PlanExpiresAt time.Time
	CreatedAt     time.Time
}

// Store is the persistence boundary. The in-memory implementation is wired
// by default and used by the tests; a Postgres implementation (migrations
// in ../../migrations) plugs into the same interface.
type Store interface {
	UserByTokenHash(hash string) (*User, bool)
	UserByEmail(email string) (*User, bool)
	CreateUser(email, name, plan, tokenHash string) (*User, error)
	CreateUserSession(email, tokenHash string) (*User, error)
	SetPlan(userID, plan, subscription string, expires time.Time) error
	UserBySubscription(subscription string) string
}

// MemoryStore is a mutex-guarded in-process store.
type MemoryStore struct {
	mu     sync.Mutex
	users  map[string]*User // by id
	byHash map[string]string
	byMail map[string]string
	seq    int
}

// NewMemoryStore builds an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{users: map[string]*User{}, byHash: map[string]string{}, byMail: map[string]string{}}
}

func tokenHash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// HashToken exposes the token hashing for tests and token issuance.
func HashToken(token string) string { return tokenHash(token) }

// NewToken returns a fresh 256-bit opaque session token.
func NewToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("crypto/rand: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// UserByTokenHash looks a session up by token hash.
func (s *MemoryStore) UserByTokenHash(hash string) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byHash[hash]
	if !ok {
		return nil, false
	}
	u := s.users[id]
	return cloneUser(u), true
}

// UserByEmail finds an account by email.
func (s *MemoryStore) UserByEmail(email string) (*User, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byMail[email]
	if !ok {
		return nil, false
	}
	return cloneUser(s.users[id]), true
}

// CreateUser stores a new account with a hashed token.
func (s *MemoryStore) CreateUser(email, name, plan, hash string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.byMail[email]; exists {
		return nil, fmt.Errorf("account already exists")
	}
	s.seq++
	u := &User{
		ID: fmt.Sprintf("u%d", s.seq), Email: email, Name: name,
		Plan: plan, TokenHash: hash, CreatedAt: time.Now().UTC(),
	}
	s.users[u.ID] = u
	s.byMail[email] = u.ID
	s.byHash[hash] = u.ID
	return cloneUser(u), nil
}

// SetPlan updates the plan and subscription binding.
func (s *MemoryStore) SetPlan(userID, plan, subscription string, expires time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return fmt.Errorf("unknown user %q", userID)
	}
	u.Plan = plan
	u.Subscription = subscription
	u.PlanExpiresAt = expires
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

// CreateUserSession mints a session for an existing account: the old token
// stays valid until its own lifecycle ends; sessions are per-device tokens.
func (s *MemoryStore) CreateUserSession(email, tokenHash string) (*User, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	id, ok := s.byMail[email]
	if !ok {
		return nil, fmt.Errorf("unknown account")
	}
	u := s.users[id]
	s.byHash[tokenHash] = u.ID
	return cloneUser(u), nil
}

func cloneUser(u *User) *User {
	if u == nil {
		return nil
	}
	c := *u
	return &c
}

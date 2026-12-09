package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
	"time"
)

// Server is the hosted API: the authority for identity, plans, and lease
// signing. It exposes the exact surface the CLI's api client already speaks.
type Server struct {
	store         Store
	billing       *StripeBilling
	signer        *LeaseSigner
	limiter       *rateLimiter
	audit         *auditLog
	leaseTTL      time.Duration
	now           func() time.Time
	webhookSecret string

	seenMu     sync.Mutex
	seenEvents map[string]bool
}

// Config assembles a server.
type Config struct {
	Store         Store
	Billing       *StripeBilling
	LeaseTTL      time.Duration
	Now           func() time.Time
	WebhookSecret string
}

// New validates config and prepares routes. The lease signer is created here;
// production passes a key loaded from the secret store via LoadSigningKey.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errInvalidConfig("a store is required")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	signer, err := NewLeaseSigner(now())
	if err != nil {
		return nil, err
	}
	leaseTTL := cfg.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = 8 * time.Hour
	}
	return &Server{
		store:         cfg.Store,
		billing:       cfg.Billing,
		signer:        signer,
		limiter:       newRateLimiter(120, 60),
		audit:         &auditLog{},
		leaseTTL:      leaseTTL,
		now:           now,
		webhookSecret: cfg.WebhookSecret,
		seenEvents:    map[string]bool{},
	}, nil
}

type errInvalidConfig string

func (e errInvalidConfig) Error() string { return string(e) }

// Handler builds the HTTP surface with the middleware chain.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.Handle("/v1/auth/cli", s.ipLimited(http.HandlerFunc(s.handleAuthCLI)))
	mux.Handle("/v1/me", s.authed(http.HandlerFunc(s.handleMe)))
	mux.Handle("/v1/leases", s.authed(s.ipLimited(http.HandlerFunc(s.handleLeases))))
	mux.Handle("/v1/keys", http.HandlerFunc(s.handleKeys))
	mux.Handle("/v1/billing/plans", http.HandlerFunc(s.handleBillingPlans))
	mux.Handle("/v1/billing/checkout", s.authed(s.ipLimited(http.HandlerFunc(s.handleBillingCheckout))))
	mux.Handle("/v1/billing/portal", s.authed(s.ipLimited(http.HandlerFunc(s.handleBillingPortal))))
	mux.Handle("/v1/billing/webhook", http.HandlerFunc(s.handleBillingWebhook))
	return withRequestID(mux)
}

// handleKeys serves the lease-signing JWKS (RFC 7517): the current signing
// key first, then the staged next key so clients trust it before rotation.
func (s *Server) handleKeys(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodGet {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "GET required")
		return
	}
	writeJSON(w, rid, http.StatusOK, s.signer.Public())
}

func (s *Server) ipLimited(next http.Handler) http.Handler {
	return s.rateLimitMiddleware(remoteIP)(next)
}

// authed resolves the session and enforces object-level authorization on
// every account-scoped route. 401 problem+json on failure; the user lands in
// the request context.
func (s *Server) authed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r)
		token := bearerToken(r)
		if token == "" {
			writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first: codypaste auth login")
			return
		}
		u, ok := s.store.UserByTokenHash(HashToken(token))
		if !ok {
			s.audit.add("auth_failed", "unknown or expired session", rid, remoteIP(r))
			writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "the session is not valid; run `codypaste auth login`")
			return
		}
		if u.PlanExpiresAt != (time.Time{}) && u.PlanExpiresAt.Before(s.now()) && u.Plan != "free" {
			// Fail closed: a lapsed subscription drops to free immediately.
			_ = s.store.SetPlan(u.ID, "free", u.Subscription, time.Time{})
			u.Plan = "free"
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey, u)))
	})
}

type ctxKey string

const userKey ctxKey = "user"

func user(r *http.Request) *User {
	u, _ := r.Context().Value(userKey).(*User)
	return u
}

// bodyJSON decodes a JSON body with a strict size limit.
func bodyJSON(w http.ResponseWriter, r *http.Request, v any, max int64) bool {
	raw, err := io.ReadAll(io.LimitReader(r.Body, max+1))
	if err != nil {
		writeProblem(w, requestID(r), http.StatusBadRequest, codeValidation, "cannot read the request body")
		return false
	}
	if int64(len(raw)) > max {
		writeProblem(w, requestID(r), http.StatusRequestEntityTooLarge, codeValidation, "the request body is too large")
		return false
	}
	if err := json.Unmarshal(raw, v); err != nil {
		writeProblem(w, requestID(r), http.StatusBadRequest, codeValidation, "the request body is not valid JSON")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, rid string, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Request-Id", rid)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"time"
)

const (
	defaultSessionTTL   = 30 * 24 * time.Hour
	defaultPastDueGrace = 7 * 24 * time.Hour
)

// Server is the hosted API: the authority for identity, plans, and lease
// signing. It exposes the exact surface the CLI's api client already speaks.
type Server struct {
	store              Store
	billing            *StripeBilling
	signer             *LeaseSigner
	limiter            *rateLimiter
	accountLimiter     *rateLimiter
	webhookLimiter     *rateLimiter
	leaseTTL           time.Duration
	sessionTTL         time.Duration
	pastDueGrace       time.Duration
	now                func() time.Time
	webhookSecret      string
	trustProxy         bool
	turnstileSiteKey   string
	turnstileSecretKey string
	turnstileVerifyURL string
	turnstileHTTP      *http.Client
}

// Config assembles a server.
type Config struct {
	Store              Store
	Billing            *StripeBilling
	Signer             *LeaseSigner
	LeaseTTL           time.Duration
	SessionTTL         time.Duration
	PastDueGrace       time.Duration
	Now                func() time.Time
	WebhookSecret      string
	TrustProxy         bool
	TurnstileSiteKey   string
	TurnstileSecretKey string
	TurnstileVerifyURL string
	TurnstileHTTP      *http.Client
}

// New validates config and prepares routes. Production passes a persistent
// Signer loaded via LoadSigningKeys; nil generates an ephemeral dev signer.
func New(cfg Config) (*Server, error) {
	if cfg.Store == nil {
		return nil, errInvalidConfig("a store is required")
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	signer := cfg.Signer
	if signer == nil {
		var err error
		signer, err = NewLeaseSigner(now())
		if err != nil {
			return nil, err
		}
	}
	leaseTTL := cfg.LeaseTTL
	if leaseTTL <= 0 {
		leaseTTL = 8 * time.Hour
	}
	sessionTTL := cfg.SessionTTL
	if sessionTTL <= 0 {
		sessionTTL = defaultSessionTTL
	}
	pastDueGrace := cfg.PastDueGrace
	if pastDueGrace <= 0 {
		pastDueGrace = defaultPastDueGrace
	}
	turnstileURL := cfg.TurnstileVerifyURL
	if turnstileURL == "" {
		turnstileURL = defaultTurnstileVerifyURL
	}
	return &Server{
		store:              cfg.Store,
		billing:            cfg.Billing,
		signer:             signer,
		limiter:            newRateLimiter(120, 60),
		accountLimiter:     newRateLimiter(60, 30),
		webhookLimiter:     newRateLimiter(600, 120),
		leaseTTL:           leaseTTL,
		sessionTTL:         sessionTTL,
		pastDueGrace:       pastDueGrace,
		now:                now,
		webhookSecret:      cfg.WebhookSecret,
		trustProxy:         cfg.TrustProxy,
		turnstileSiteKey:   cfg.TurnstileSiteKey,
		turnstileSecretKey: cfg.TurnstileSecretKey,
		turnstileVerifyURL: turnstileURL,
		turnstileHTTP:      cfg.TurnstileHTTP,
	}, nil
}

type errInvalidConfig string

func (e errInvalidConfig) Error() string { return string(e) }

// Handler builds the HTTP surface with the middleware chain.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.Handle("/v1/auth/cli", s.ipLimited(http.HandlerFunc(s.handleAuthCLI)))
	mux.Handle("/v1/auth/exchange", s.ipLimited(http.HandlerFunc(s.handleAuthExchange)))
	mux.Handle("/v1/auth/logout", s.authed(s.ipLimited(http.HandlerFunc(s.handleAuthLogout))))
	mux.Handle("/v1/me", s.authed(s.ipLimited(http.HandlerFunc(s.handleMe))))
	mux.Handle("/v1/leases", s.authed(s.ipLimited(s.accountLimited(http.HandlerFunc(s.handleLeases)))))
	mux.Handle("/v1/keys", http.HandlerFunc(s.handleKeys))
	mux.Handle("/v1/billing/plans", http.HandlerFunc(s.handleBillingPlans))
	mux.Handle("/v1/billing/subscription", s.authed(s.ipLimited(http.HandlerFunc(s.handleBillingSubscription))))
	mux.Handle("/v1/billing/checkout", s.authed(s.ipLimited(s.accountLimited(http.HandlerFunc(s.handleBillingCheckout)))))
	mux.Handle("/v1/billing/portal", s.authed(s.ipLimited(s.accountLimited(http.HandlerFunc(s.handleBillingPortal)))))
	mux.Handle("/v1/billing/webhook", s.webhookLimited(http.HandlerFunc(s.handleBillingWebhook)))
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
	return s.rateLimitWith(s.limiter, s.clientIP)(next)
}

func (s *Server) accountLimited(next http.Handler) http.Handler {
	return s.rateLimitWith(s.accountLimiter, func(r *http.Request) string {
		if u := user(r); u != nil {
			return "acct:" + u.ID
		}
		return s.clientIP(r)
	})(next)
}

func (s *Server) webhookLimited(next http.Handler) http.Handler {
	return s.rateLimitWith(s.webhookLimiter, s.clientIP)(next)
}

// authed resolves the session, enforces expiry/revocation, and checks plan
// expiration (including past-due grace). 401 problem+json on failure.
func (s *Server) authed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := requestID(r)
		token := bearerToken(r)
		if token == "" {
			writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first: codypaste auth login")
			return
		}
		now := s.now()
		hash := HashToken(token)
		u, ok := s.store.UserByTokenHash(hash, now)
		if !ok {
			s.recordAudit("auth_failed", "unknown or expired session", rid, r)
			writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "the session is not valid; run `codypaste auth login`")
			return
		}
		if u.Plan != "free" {
			effectiveEnd := u.PlanExpiresAt
			if u.GraceUntil.After(effectiveEnd) {
				effectiveEnd = u.GraceUntil
			}
			if !effectiveEnd.IsZero() && effectiveEnd.Before(now) {
				// Fail closed: a lapsed subscription (past period end + grace) drops to free and is audited.
				_ = s.store.SetPlan(u.ID, "free", u.StripeCustomerID, "", "expired", time.Time{}, time.Time{})
				s.recordAudit("plan_expired", "user "+u.ID+" downgraded from "+u.Plan+" to free", rid, r)
				u.Plan = "free"
				u.Subscription = ""
				u.SubscriptionStatus = "expired"
				u.PlanExpiresAt = time.Time{}
				u.GraceUntil = time.Time{}
			}
		}
		ctx := context.WithValue(r.Context(), userKey, u)
		ctx = context.WithValue(ctx, tokenHashKey, hash)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

type ctxKey string

const (
	userKey      ctxKey = "user"
	tokenHashKey ctxKey = "tokenHash"
)

func user(r *http.Request) *User {
	u, _ := r.Context().Value(userKey).(*User)
	return u
}

func sessionTokenHash(r *http.Request) string {
	h, _ := r.Context().Value(tokenHashKey).(string)
	return h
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

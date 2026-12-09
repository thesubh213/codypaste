package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Problem is the RFC 9457 problem-details body every error response uses.
type Problem struct {
	Type      string `json:"type"`
	Title     string `json:"title"`
	Status    int    `json:"status"`
	Detail    string `json:"detail"`
	Code      string `json:"code"`
	RequestID string `json:"requestId,omitempty"`
}

// problem codes used across the surface.
const (
	codeUnauthorized  = "unauthorized"
	codePaywall       = "paywall"
	codeQuota         = "quota_exceeded"
	codeRateLimited   = "rate_limited"
	codeNotFound      = "not_found"
	codeValidation    = "invalid_request"
	codeWebhookBadSig = "webhook_signature"
	codeInternal      = "internal"
)

// writeProblem emits an RFC 9457 problem+json response.
func writeProblem(w http.ResponseWriter, rid string, status int, code, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("X-Request-Id", rid)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(Problem{
		Type:      "https://codypaste.link/problems/" + code,
		Title:     http.StatusText(status),
		Status:    status,
		Detail:    detail,
		Code:      code,
		RequestID: rid,
	})
}

// requestIDKey is the context key for the per-request id.
type ridKey string

const requestIDKey ridKey = "rid"

// withRequestID tags every request with an id and echoes it back.
func withRequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rid := r.Header.Get("X-Request-Id")
		if rid == "" || len(rid) > 64 {
			rid = randomHexID()
		}
		w.Header().Set("X-Request-Id", rid)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey, rid)))
	})
}

// rateLimiter is the per-key token bucket used for per-IP and per-account
// limits on sensitive endpoints.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*bucket
	rate    float64
	burst   float64
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newRateLimiter(perMinute float64, burst float64) *rateLimiter {
	return &rateLimiter{buckets: map[string]*bucket{}, rate: perMinute / 60.0, burst: burst}
}

func (l *rateLimiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// rateLimitMiddleware rejects over-limit callers with 429 problem+json.
func (s *Server) rateLimitMiddleware(getKey func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			now := time.Now()
			if !s.limiter.allow(getKey(r), now) {
				writeProblem(w, requestID(r), http.StatusTooManyRequests, codeRateLimited,
					"too many requests; slow down and retry")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func requestID(r *http.Request) string {
	v, _ := r.Context().Value(requestIDKey).(string)
	return v
}

func randomHexID() string {
	var buf [8]byte
	if _, err := cryptoRandRead(buf[:]); err != nil {
		// crypto/rand failure is unrecoverable for an id; panic like fsutil.
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmtHex(buf[:])
}

func fmtHex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0xf]
	}
	return string(out)
}

// auditLog is the append-only, in-memory audit trail (A09: every security
// decision is recorded with a request id; never the token or fp raw bytes).
type auditLog struct {
	mu      sync.Mutex
	entries []auditEntry
}

type auditEntry struct {
	At        string `json:"at"`
	Event     string `json:"event"`
	Detail    string `json:"detail,omitempty"`
	RequestID string `json:"requestId,omitempty"`
	Remote    string `json:"remote,omitempty"`
}

func (a *auditLog) add(event, detail, rid, remote string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.entries = append(a.entries, auditEntry{
		At: time.Now().UTC().Format(time.RFC3339), Event: event,
		Detail: detail, RequestID: rid, Remote: remote,
	})
	if len(a.entries) > 10000 {
		a.entries = a.entries[len(a.entries)-10000:]
	}
}

// Snapshot returns a copy of the audit trail for tests and operators.
func (a *auditLog) Snapshot() []auditEntry {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]auditEntry, len(a.entries))
	copy(out, a.entries)
	return out
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// bearerToken extracts the session token from the Authorization header.
func bearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(auth, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(auth, "Bearer "))
}

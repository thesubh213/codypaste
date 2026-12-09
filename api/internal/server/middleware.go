package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"strconv"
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

// rateLimiter is a bounded per-key token bucket used for per-IP, per-account,
// and webhook rate limits.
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

// allow checks and consumes one token. When denied it returns the Retry-After
// duration in whole seconds (>= 1).
func (l *rateLimiter) allow(key string, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 1024 {
		staleCutoff := now.Add(-15 * time.Minute)
		for k, v := range l.buckets {
			if v.last.Before(staleCutoff) {
				delete(l.buckets, k)
			}
		}
	}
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
		waitSec := 1
		if l.rate > 0 {
			if s := int(math.Ceil((1.0 - b.tokens) / l.rate)); s > waitSec {
				waitSec = s
			}
		}
		return false, waitSec
	}
	b.tokens--
	return true, 0
}

// rateLimitWith rejects over-limit callers with 429 problem+json and Retry-After.
func (s *Server) rateLimitWith(limiter *rateLimiter, getKey func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			now := s.now()
			if ok, waitSec := limiter.allow(getKey(r), now); !ok {
				w.Header().Set("Retry-After", strconv.Itoa(waitSec))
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

// AuditEntry is one security-relevant event persisted via Store.
type AuditEntry struct {
	At        string `json:"at"`
	Event     string `json:"event"`
	Detail    string `json:"detail,omitempty"`
	RequestID string `json:"requestId,omitempty"`
	Remote    string `json:"remote,omitempty"`
}

func (s *Server) recordAudit(event, detail, rid string, r *http.Request) {
	remote := ""
	if r != nil {
		remote = s.clientIP(r)
	}
	_ = s.store.AppendAudit(AuditEntry{
		At:        s.now().UTC().Format(time.RFC3339),
		Event:     event,
		Detail:    detail,
		RequestID: rid,
		Remote:    remote,
	})
}

func (s *Server) clientIP(r *http.Request) string {
	if s.trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			for _, part := range strings.Split(xff, ",") {
				cand := strings.TrimSpace(part)
				if ip := net.ParseIP(cand); ip != nil {
					return ip.String()
				}
			}
		}
		if xri := strings.TrimSpace(r.Header.Get("X-Real-IP")); xri != "" {
			if ip := net.ParseIP(xri); ip != nil {
				return ip.String()
			}
		}
	}
	return remoteIP(r)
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

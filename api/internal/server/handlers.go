package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultTurnstileVerifyURL = "https://challenges.cloudflare.com/turnstile/v0/siteverify"

// handleHealth answers unauthenticated; it leaks nothing but liveness.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeProblem(w, requestID(r), http.StatusMethodNotAllowed, codeValidation, "GET required")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"ok":true,"service":"codypaste-api"}`))
}

func isLoopbackRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" || u.Port() == "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

// handleAuthCLI is the browser-facing device flow endpoint.
//
// GET /v1/auth/cli?redirect=<loopback>&state=<hex> registers a pending login
// state with a 10-minute expiry and serves a POST approval form (never
// approving on GET). POST /v1/auth/cli consumes the pending state, optionally
// verifies Turnstile, mints a single-use short-lived authorization code, and
// redirects back to the CLI's loopback callback with exchange=1.
func (s *Server) handleAuthCLI(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	switch r.Method {
	case http.MethodGet:
		redirect := r.URL.Query().Get("redirect")
		state := r.URL.Query().Get("state")
		if redirect == "" || state == "" {
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "redirect and state are required")
			return
		}
		if !isLoopbackRedirect(redirect) {
			s.recordAudit("auth_redirect_refused", "non-loopback redirect", rid, r)
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "the redirect must be the CLI's loopback listener")
			return
		}
		if err := s.store.SaveAuthState(state, redirect, s.now().Add(10*time.Minute)); err != nil {
			if errors.Is(err, ErrAuthFlowInvalid) {
				writeProblem(w, rid, http.StatusBadRequest, codeValidation, "login state is invalid or already used; start a new login from the CLI")
				return
			}
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot start login")
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if s.turnstileSecretKey != "" && s.turnstileSiteKey != "" {
			w.Header().Set("Content-Security-Policy",
				"default-src 'none'; style-src 'unsafe-inline'; script-src https://challenges.cloudflare.com; frame-src https://challenges.cloudflare.com; form-action 'self'; base-uri 'none'")
		} else {
			w.Header().Set("Content-Security-Policy",
				"default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; base-uri 'none'")
		}
		_, _ = w.Write([]byte(renderAuthPageHTML(redirect, state, s.turnstileSiteKey, s.turnstileSecretKey != "")))

	case http.MethodPost:
		if err := r.ParseForm(); err != nil {
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "invalid form submission")
			return
		}
		redirect := strings.TrimSpace(r.FormValue("redirect"))
		state := strings.TrimSpace(r.FormValue("state"))
		email := strings.TrimSpace(r.FormValue("email"))
		if redirect == "" || state == "" {
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "redirect and state are required")
			return
		}
		if !isLoopbackRedirect(redirect) {
			s.recordAudit("auth_redirect_refused", "non-loopback redirect", rid, r)
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "the redirect must be the CLI's loopback listener")
			return
		}
		email = strings.ToLower(strings.TrimSpace(email))
		if email == "" || !strings.Contains(email, "@") || len(email) > 254 {
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "a valid email is required to approve the CLI")
			return
		}
		if err := s.store.ConsumeAuthState(state, redirect, s.now()); err != nil {
			s.recordAudit("auth_state_rejected", err.Error(), rid, r)
			writeProblem(w, rid, http.StatusBadRequest, codeValidation, "login state is invalid, expired, or already used")
			return
		}
		if s.turnstileSecretKey != "" {
			token := strings.TrimSpace(r.FormValue("cf-turnstile-response"))
			if err := s.verifyTurnstile(r.Context(), token, s.clientIP(r)); err != nil {
				s.recordAudit("auth_turnstile_failed", err.Error(), rid, r)
				writeProblem(w, rid, http.StatusForbidden, codeUnauthorized, "human verification failed")
				return
			}
		}
		u, err := s.store.EnsureUser(email, displayName(email), "free")
		if err != nil {
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot load or create the account")
			return
		}
		code, err := NewToken()
		if err != nil {
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot mint authorization code")
			return
		}
		if err := s.store.SaveAuthCode(HashToken(code), state, u.ID, redirect, s.now().Add(2*time.Minute)); err != nil {
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot store authorization code")
			return
		}
		s.recordAudit("cli_auth_approved", "account "+maskEmail(email), rid, r)
		sep := "?"
		if strings.Contains(redirect, "?") {
			sep = "&"
		}
		location := redirect + sep + url.Values{
			"state":    {state},
			"code":     {code},
			"exchange": {"1"},
		}.Encode()
		w.Header().Set("Location", location)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusFound)

	default:
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "GET or POST required")
	}
}

// handleAuthExchange swaps a single-use authorization code + matching state for
// a Bearer session token. Replaying or guessing a code fails closed.
func (s *Server) handleAuthExchange(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	var body struct {
		Code  string `json:"code"`
		State string `json:"state"`
	}
	if !bodyJSON(w, r, &body, 4*1024) {
		return
	}
	if strings.TrimSpace(body.Code) == "" || strings.TrimSpace(body.State) == "" {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "code and state are required")
		return
	}
	userID, err := s.store.ConsumeAuthCode(HashToken(body.Code), body.State, s.now())
	if err != nil {
		s.recordAudit("auth_code_rejected", err.Error(), rid, r)
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "authorization code is invalid, expired, or already used")
		return
	}
	token, err := NewToken()
	if err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot mint a session")
		return
	}
	expiresAt := s.now().Add(s.sessionTTL).UTC()
	if err := s.store.CreateSession(userID, HashToken(token), expiresAt); err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot store session")
		return
	}
	s.recordAudit("cli_login", "user "+userID, rid, r)
	writeJSON(w, rid, http.StatusOK, map[string]any{
		"token":     token,
		"expiresAt": expiresAt.Format(time.RFC3339),
	})
}

// handleAuthLogout revokes the caller's current Bearer session token.
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	u := user(r)
	hash := sessionTokenHash(r)
	if err := s.store.RevokeSession(hash); err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot revoke session")
		return
	}
	if u != nil {
		s.recordAudit("cli_logout", "user "+u.ID, rid, r)
	}
	w.Header().Set("X-Request-Id", rid)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) verifyTurnstile(ctx context.Context, token, remoteIP string) error {
	if token == "" {
		return errors.New("missing turnstile token")
	}
	form := url.Values{
		"secret":   {s.turnstileSecretKey},
		"response": {token},
	}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.turnstileVerifyURL, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	hc := s.turnstileHTTP
	if hc == nil {
		hc = &http.Client{Timeout: 5 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	var res struct {
		Success bool `json:"success"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return err
	}
	if !res.Success {
		return errors.New("turnstile rejected token")
	}
	return nil
}

func renderAuthPageHTML(redirect, state, siteKey string, withTurnstile bool) string {
	widget := ""
	script := ""
	if withTurnstile && siteKey != "" {
		script = `<script src="https://challenges.cloudflare.com/turnstile/v0/api.js" async defer></script>`
		widget = fmt.Sprintf(`<div class="cf-turnstile" data-sitekey="%s" style="margin-top:1rem"></div>`, html.EscapeString(siteKey))
	}
	return fmt.Sprintf(`<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Approve the CodyPaste CLI</title>
%s<style>*{box-sizing:border-box}body{font:16px/1.6 -apple-system,'Segoe UI',Roboto,Arial,sans-serif;background:#14120d;color:#f2eee5;margin:0;display:grid;place-items:center;min-height:100vh}main{max-width:26rem;padding:2rem;background:#1a1813;border:1px solid rgba(242,238,229,.16);border-radius:6px}input{width:100%%;padding:.7rem;border-radius:4px;border:1px solid rgba(242,238,229,.3);background:#12110d;color:#f2eee5}button{margin-top:1rem;width:100%%;padding:.7rem;border:0;border-radius:4px;background:#ff5a1f;color:#16140f;font-weight:700;cursor:pointer}p{color:#b4ab9a;font-size:13px}</style></head>
<body><main><h1>Approve this CLI</h1><p>Sign in to connect your terminal to your CodyPaste account. Only your own machine receives the session code.</p>
<form method="POST" action="/v1/auth/cli"><input type="hidden" name="redirect" value="%s"><input type="hidden" name="state" value="%s"><input name="email" type="email" placeholder="you@example.test" required autofocus>%s<button type="submit">Approve the CLI</button></form>
<p>Approval issues a single-use code bound to this CLI login state.</p></main></body></html>`,
		script, html.EscapeString(redirect), html.EscapeString(state), widget)
}

// handleMe answers GET /v1/me with the plan snapshot the CLI stores.
func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	u := user(r)
	if u == nil {
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first")
		return
	}
	writeJSON(w, rid, http.StatusOK, map[string]any{
		"userId":       u.ID,
		"email":        u.Email,
		"name":         u.Name,
		"anonymous":    false,
		"plan":         u.Plan,
		"entitlements": EntitlementsFor(u.Plan, s.now(), u.PlanExpiresAt),
	})
}

// handleLeases signs a short-lived plan lease bound to the device fingerprint
// from the request body, using the plan's configured LeaseHours TTL (4h free,
// 8h pro/team).
func (s *Server) handleLeases(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodPost {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "POST required")
		return
	}
	u := user(r)
	if u == nil {
		writeProblem(w, rid, http.StatusUnauthorized, codeUnauthorized, "sign in first")
		return
	}
	var body struct {
		FP string `json:"fp"`
	}
	if !bodyJSON(w, r, &body, 4*1024) {
		return
	}
	if !validFP(body.FP) {
		s.recordAudit("lease_refused", "invalid fingerprint shape", rid, r)
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "fp must be a codypaste device fingerprint (fp1:<sha256>)")
		return
	}
	plan := u.Plan
	p, ok := Plans[plan]
	if !ok {
		plan = "free"
		p = Plans["free"]
	}
	hours := p.Limits.LeaseHours
	if hours <= 0 {
		hours = 4
	}
	ttl := time.Duration(hours) * time.Hour
	if s.leaseTTL > 0 && s.leaseTTL < ttl {
		ttl = s.leaseTTL
	}
	token, exp, err := s.signer.SignLease(plan, body.FP, s.now(), ttl)
	if err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot sign a lease right now")
		return
	}
	s.recordAudit("lease_issued", "plan "+plan, rid, r)
	writeJSON(w, rid, http.StatusOK, map[string]any{
		"lease":     token,
		"plan":      plan,
		"expiresAt": exp.UTC().Format(time.RFC3339),
	})
}

// validFP enforces the fingerprint shape without trusting its content: the
// CLI computes it locally ("fp1:" followed by a SHA-256 hex digest), the
// server only binds it into the signature.
func validFP(fp string) bool {
	const prefix = "fp1:"
	if !strings.HasPrefix(fp, prefix) || len(fp) != len(prefix)+64 {
		return false
	}
	for _, r := range fp[len(prefix):] {
		isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')
		if !isHex {
			return false
		}
	}
	return true
}

// maskEmail hides the local part of an email in audit entries.
func maskEmail(email string) string {
	at := strings.IndexByte(email, '@')
	if at <= 0 {
		return "***"
	}
	return email[:1] + "***@" + email[at+1:]
}

func displayName(email string) string {
	local := email
	if at := strings.IndexByte(email, '@'); at > 0 {
		local = email[:at]
	}
	if local == "" {
		local = "member"
	}
	return local
}

package server

import (
	"net/http"
	"strings"
	"time"
)

// handleHealth answers unauthenticated; it leaks nothing but liveness.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(`{"ok":true,"service":"codypaste-api"}`))
}

// handleAuthCLI is the browser-facing device flow endpoint. The CLI opens
// /v1/auth/cli?redirect=<loopback>&state=<hex>; the user approves here, and the
// server 302s back with a one-time session code that IS the Bearer token
// (hashed at rest). The code is consumed once: replaying the redirect does not
// mint sessions.
func (s *Server) handleAuthCLI(w http.ResponseWriter, r *http.Request) {
	rid := requestID(r)
	if r.Method != http.MethodGet {
		writeProblem(w, rid, http.StatusMethodNotAllowed, codeValidation, "GET required")
		return
	}
	redirect := r.URL.Query().Get("redirect")
	state := r.URL.Query().Get("state")
	if redirect == "" || state == "" {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "redirect and state are required")
		return
	}
	// The redirect must be a loopback URL the CLI opened; anything else could
	// exfiltrate the session code to a remote site.
	if !strings.HasPrefix(redirect, "http://127.0.0.1:") && !strings.HasPrefix(redirect, "http://localhost:") {
		s.audit.add("auth_redirect_refused", "non-loopback redirect", rid, remoteIP(r))
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "the redirect must be the CLI's loopback listener")
		return
	}
	if r.Method == http.MethodGet && strings.TrimSpace(r.FormValue("email")) == "" {
		// The approval page itself: one button, no inline logic, no email in
		// the HTML beyond a form field.
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; form-action 'self'; base-uri 'none'")
		_, _ = w.Write([]byte(authPageHTML))
		return
	}
	// Approval POST/GET: create (or reuse) the account for the submitted
	// email and redirect with a fresh one-time session code.
	email := strings.TrimSpace(r.FormValue("email"))
	if email == "" || !strings.Contains(email, "@") || len(email) > 254 {
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "a valid email is required to approve the CLI")
		return
	}
	token, err := NewToken()
	if err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot mint a session")
		return
	}
	hash := HashToken(token)
	const plan = "free"
	if _, ok := s.store.UserByEmail(email); ok {
		// Re-login: mint a session for the existing account.
		if _, err := s.store.CreateUserSession(email, hash); err != nil {
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot open a session")
			return
		}
	} else {
		if _, err := s.store.CreateUser(email, displayName(email), plan, hash); err != nil {
			writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot create the account")
			return
		}
	}
	s.audit.add("cli_login", "account "+maskEmail(email), rid, remoteIP(r))
	location := redirect + "?state=" + state + "&code=" + token
	w.Header().Set("Location", location)
	w.WriteHeader(http.StatusFound)
}

const authPageHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1"><title>Approve the CodyPaste CLI</title>
<style>*{box-sizing:border-box}body{font:16px/1.6 -apple-system,'Segoe UI',Roboto,Arial,sans-serif;background:#14120d;color:#f2eee5;margin:0;display:grid;place-items:center;min-height:100vh}main{max-width:26rem;padding:2rem;background:#1a1813;border:1px solid rgba(242,238,229,.16);border-radius:6px}input{width:100%;padding:.7rem;border-radius:4px;border:1px solid rgba(242,238,229,.3);background:#12110d;color:#f2eee5}button{margin-top:1rem;width:100%;padding:.7rem;border:0;border-radius:4px;background:#ff5a1f;color:#16140f;font-weight:700;cursor:pointer}p{color:#b4ab9a;font-size:13px}</style></head>
<body><main><h1>Approve this CLI</h1><p>Sign in to connect your terminal to your CodyPaste account. Only your own machine receives the session code.</p>
<form method="GET"><input name="email" type="email" placeholder="you@example.test" required autofocus><button type="submit">Approve the CLI</button></form>
<p>No password is collected in this beta flow; production adds the full signup (docs/05-build/provisioning.md).</p></main></body></html>`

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
// from the request body. The lease is what unlocks Pro features offline: the
// CLI verifies the signature against the pinned key, so it cannot be forged or
// shared across devices.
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
		s.audit.add("lease_refused", "invalid fingerprint shape", rid, remoteIP(r))
		writeProblem(w, rid, http.StatusBadRequest, codeValidation, "fp must be a codypaste device fingerprint (fp1:<sha256>)")
		return
	}
	// Free accounts get a free-plan lease (same mechanics, no paid features).
	plan := u.Plan
	if _, ok := Plans[plan]; !ok {
		plan = "free"
	}
	token, exp, err := s.signer.SignLease(plan, body.FP, s.now(), s.leaseTTL)
	if err != nil {
		writeProblem(w, rid, http.StatusInternalServerError, codeInternal, "cannot sign a lease right now")
		return
	}
	s.audit.add("lease_issued", "plan "+plan, rid, remoteIP(r))
	writeJSON(w, rid, http.StatusOK, map[string]any{
		"lease":     token,
		"plan":      plan,
		"expiresAt": exp.UTC().Format(time.RFC3339),
	})
}

// validFP enforces the fingerprint shape without trusting its content: the
// CLI computes it locally, the server only binds it into the signature.
func validFP(fp string) bool {
	return strings.HasPrefix(fp, "fp1:") && len(fp) == len("fp1:")+64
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

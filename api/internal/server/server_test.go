package server

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) (*Server, string, *http.Client) {
	t.Helper()
	s, err := New(Config{Store: NewMemoryStore(), WebhookSecret: "whsec-test"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv.URL, srv.Client()
}

// approveCLI walks the real POST browser approval and single-use code exchange.
func approveCLI(t *testing.T, client *http.Client, base, redirect, state, email string) string {
	t.Helper()
	res, err := client.Get(base + "/v1/auth/cli?redirect=" + url.QueryEscape(redirect) + "&state=" + url.QueryEscape(state))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), `method="POST"`) {
		t.Fatalf("auth page = %d %s", res.StatusCode, body)
	}

	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	form := url.Values{"redirect": {redirect}, "state": {state}, "email": {email}}
	res2, err := noRedirect.PostForm(base+"/v1/auth/cli", form)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusFound {
		raw, _ := readAll(res2.Body)
		t.Fatalf("approve = %d %s", res2.StatusCode, raw)
	}
	loc := res2.Header.Get("Location")
	u, err := url.Parse(loc)
	if err != nil {
		t.Fatalf("bad redirect Location %q: %v", loc, err)
	}
	q := u.Query()
	if q.Get("state") != state || q.Get("code") == "" || q.Get("exchange") != "1" {
		t.Fatalf("redirect query = %q", loc)
	}
	exBody, _ := json.Marshal(map[string]string{"code": q.Get("code"), "state": state})
	res3, err := client.Post(base+"/v1/auth/exchange", "application/json", bytes.NewReader(exBody))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := readAll(res3.Body)
	res3.Body.Close()
	if res3.StatusCode != http.StatusOK {
		t.Fatalf("exchange = %d %s", res3.StatusCode, raw)
	}
	var ex struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(raw, &ex); err != nil || ex.Token == "" {
		t.Fatalf("exchange JSON = %s err=%v", raw, err)
	}
	return ex.Token
}

func readAll(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 1<<20))
}

func TestAuthCLIFlowAndMe(t *testing.T) {
	s, base, client := testServer(t)
	token := approveCLI(t, client, base, "http://127.0.0.1:9/callback", "abc123", "dev@example.test")

	// /v1/me resolves the exchanged session token.
	req, _ := http.NewRequest(http.MethodGet, base+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("me = %d %s", res.StatusCode, raw)
	}
	var actor struct {
		Plan         string       `json:"plan"`
		Email        string       `json:"email"`
		Entitlements Entitlements `json:"entitlements"`
	}
	if err := json.Unmarshal(raw, &actor); err != nil {
		t.Fatalf("me JSON: %v", err)
	}
	if actor.Plan != "free" || actor.Entitlements.Limits.Snapshots != 5 || actor.Entitlements.Source != "server" {
		t.Fatalf("actor = %+v", actor)
	}

	// GET with email in query must never approve or mint a session.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	getEmailRes, err := noRedirect.Get(base + "/v1/auth/cli?redirect=http://127.0.0.1:9/c&state=s99&email=evil@example.test")
	if err != nil {
		t.Fatal(err)
	}
	getEmailRes.Body.Close()
	if getEmailRes.StatusCode == http.StatusFound {
		t.Fatal("GET /v1/auth/cli must never approve or redirect on query email")
	}

	// Forged token -> 401 problem+json.
	req, _ = http.NewRequest(http.MethodGet, base+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer deadbeef")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 401 || !strings.Contains(string(raw), `"code":"unauthorized"`) {
		t.Fatalf("forged token = %d %s", res.StatusCode, raw)
	}

	// Non-loopback or host-prefix spoofed redirects are refused and audited.
	for _, bad := range []string{"https://evil.example/c", "http://127.0.0.1.evil.example:80/c"} {
		res3, err := client.Get(base + "/v1/auth/cli?redirect=" + url.QueryEscape(bad) + "&state=s")
		if err != nil {
			t.Fatal(err)
		}
		raw, _ = readAll(res3.Body)
		res3.Body.Close()
		if res3.StatusCode != http.StatusBadRequest {
			t.Fatalf("bad redirect %s = %d %s", bad, res3.StatusCode, raw)
		}
	}
	if len(s.store.AuditSnapshot()) == 0 {
		t.Fatal("refused redirects were not audited")
	}
}

func TestAuthStateCodeSingleUseLogoutAndTTL(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s, err := New(Config{
		Store:      NewMemoryStore(),
		Now:        func() time.Time { return now },
		SessionTTL: time.Hour,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	client := srv.Client()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Unregistered state cannot approve.
	res, err := noRedirect.PostForm(srv.URL+"/v1/auth/cli", url.Values{
		"redirect": {"http://127.0.0.1:9/cb"}, "state": {"unregistered"}, "email": {"a@example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unregistered state = %d", res.StatusCode)
	}

	// Register state, approve once, replay approval fails.
	rGet, _ := client.Get(srv.URL + "/v1/auth/cli?redirect=" + url.QueryEscape("http://127.0.0.1:9/cb") + "&state=st1")
	rGet.Body.Close()
	res1, err := noRedirect.PostForm(srv.URL+"/v1/auth/cli", url.Values{
		"redirect": {"http://127.0.0.1:9/cb"}, "state": {"st1"}, "email": {"a@example.test"},
	})
	if err != nil {
		t.Fatal(err)
	}
	res1.Body.Close()
	if res1.StatusCode != http.StatusFound {
		t.Fatalf("first approval = %d", res1.StatusCode)
	}
	loc, _ := url.Parse(res1.Header.Get("Location"))
	code := loc.Query().Get("code")

	resReplay, _ := noRedirect.PostForm(srv.URL+"/v1/auth/cli", url.Values{
		"redirect": {"http://127.0.0.1:9/cb"}, "state": {"st1"}, "email": {"a@example.test"},
	})
	resReplay.Body.Close()
	if resReplay.StatusCode != http.StatusBadRequest {
		t.Fatalf("replayed state approval = %d, want 400", resReplay.StatusCode)
	}

	// Exchange works once; second exchange with same code fails 401.
	exBody, _ := json.Marshal(map[string]string{"code": code, "state": "st1"})
	ex1, _ := client.Post(srv.URL+"/v1/auth/exchange", "application/json", bytes.NewReader(exBody))
	raw1, _ := readAll(ex1.Body)
	ex1.Body.Close()
	if ex1.StatusCode != http.StatusOK {
		t.Fatalf("first exchange = %d %s", ex1.StatusCode, raw1)
	}
	var tokResp struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(raw1, &tokResp)

	ex2, _ := client.Post(srv.URL+"/v1/auth/exchange", "application/json", bytes.NewReader(exBody))
	ex2.Body.Close()
	if ex2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("replayed code exchange = %d, want 401", ex2.StatusCode)
	}

	// Logout revokes the session token.
	logoutReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/auth/logout", nil)
	logoutReq.Header.Set("Authorization", "Bearer "+tokResp.Token)
	logoutRes, _ := client.Do(logoutReq)
	logoutRes.Body.Close()
	if logoutRes.StatusCode != http.StatusNoContent {
		t.Fatalf("logout = %d, want 204", logoutRes.StatusCode)
	}
	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+tokResp.Token)
	meRes, _ := client.Do(meReq)
	meRes.Body.Close()
	if meRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/v1/me after logout = %d, want 401", meRes.StatusCode)
	}

	// Fresh session expires after SessionTTL.
	tok2 := approveCLI(t, client, srv.URL, "http://127.0.0.1:9/cb", "st2", "a@example.test")
	now = now.Add(2 * time.Hour)
	meReq2, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/me", nil)
	meReq2.Header.Set("Authorization", "Bearer "+tok2)
	meRes2, _ := client.Do(meReq2)
	meRes2.Body.Close()
	if meRes2.StatusCode != http.StatusUnauthorized {
		t.Fatalf("/v1/me after session TTL = %d, want 401", meRes2.StatusCode)
	}
}

func TestAuthTurnstileVerification(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		_ = json.NewEncoder(w).Encode(map[string]bool{
			"success": r.FormValue("response") == "pass-token",
		})
	}))
	defer ts.Close()

	s, err := New(Config{
		Store:              NewMemoryStore(),
		TurnstileSiteKey:   "site-1",
		TurnstileSecretKey: "sec-1",
		TurnstileVerifyURL: ts.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// Page renders Turnstile widget.
	pageRes, _ := srv.Client().Get(srv.URL + "/v1/auth/cli?redirect=" + url.QueryEscape("http://127.0.0.1:9/cb") + "&state=ts1")
	pageBody, _ := readAll(pageRes.Body)
	pageRes.Body.Close()
	if !strings.Contains(string(pageBody), "cf-turnstile") || !strings.Contains(string(pageBody), "site-1") {
		t.Fatalf("auth page missing turnstile widget")
	}

	// Bad Turnstile token refused.
	badRes, _ := noRedirect.PostForm(srv.URL+"/v1/auth/cli", url.Values{
		"redirect":              {"http://127.0.0.1:9/cb"},
		"state":                 {"ts1"},
		"email":                 {"t@example.test"},
		"cf-turnstile-response": {"bad-token"},
	})
	badRes.Body.Close()
	if badRes.StatusCode != http.StatusForbidden {
		t.Fatalf("bad turnstile = %d, want 403", badRes.StatusCode)
	}

	// Good Turnstile token succeeds.
	r2, _ := srv.Client().Get(srv.URL + "/v1/auth/cli?redirect=" + url.QueryEscape("http://127.0.0.1:9/cb") + "&state=ts2")
	r2.Body.Close()
	okRes, _ := noRedirect.PostForm(srv.URL+"/v1/auth/cli", url.Values{
		"redirect":              {"http://127.0.0.1:9/cb"},
		"state":                 {"ts2"},
		"email":                 {"t@example.test"},
		"cf-turnstile-response": {"pass-token"},
	})
	okRes.Body.Close()
	if okRes.StatusCode != http.StatusFound {
		t.Fatalf("valid turnstile = %d, want 302", okRes.StatusCode)
	}
}

func TestSigningKeyPersistenceAndJWKS(t *testing.T) {
	_, priv1, _ := ed25519.GenerateKey(rand.Reader)
	_, priv2, _ := ed25519.GenerateKey(rand.Reader)
	b1 := base64.StdEncoding.EncodeToString(priv1)
	b2 := base64.StdEncoding.EncodeToString(priv2)

	if _, err := LoadSigningKey("not-base64"); err == nil {
		t.Fatal("malformed key must fail")
	}
	signerA, err := LoadSigningKeys(b1, b2)
	if err != nil {
		t.Fatal(err)
	}
	signerB, err := LoadSigningKeys(b1, "")
	if err != nil {
		t.Fatal(err)
	}
	jwksA := signerA.Public()
	jwksB := signerB.Public()
	if len(jwksA.Keys) != 2 || len(jwksB.Keys) != 1 {
		t.Fatalf("jwks lengths = %d / %d", len(jwksA.Keys), len(jwksB.Keys))
	}
	if jwksA.Keys[0].Kid != jwksB.Keys[0].Kid || jwksA.Keys[0].X != jwksB.Keys[0].X {
		t.Fatalf("persistent signing key kid changed across loads: %+v vs %+v", jwksA.Keys[0], jwksB.Keys[0])
	}

	// Before Promote(), SignLease must use curr (jwksA.Keys[0]), NOT next.
	fp := "fp1:" + strings.Repeat("c", 64)
	tok, _, err := signerA.SignLease("free", fp, time.Now(), 4*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !verifyLeaseAgainstKey(tok, jwksA.Keys[0].X, fp) {
		t.Fatal("lease did not sign with current key before Promote")
	}
	if verifyLeaseAgainstKey(tok, jwksA.Keys[1].X, fp) {
		t.Fatal("lease must not sign with unpromoted next key")
	}

	// Promote() switches signing to the staged key and clears next.
	signerA.Promote(time.Now())
	jwksAfter := signerA.Public()
	if len(jwksAfter.Keys) != 1 || jwksAfter.Keys[0].Kid != jwksA.Keys[1].Kid {
		t.Fatalf("jwks after promote = %+v", jwksAfter)
	}
	tok2, _, err := signerA.SignLease("pro", fp, time.Now(), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if !verifyLeaseAgainstKey(tok2, jwksA.Keys[1].X, fp) {
		t.Fatal("lease after Promote did not verify against promoted key")
	}
}

func TestLeaseIssuanceBindsDeviceAndPlanTTL(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s, err := New(Config{Store: NewMemoryStore(), Now: func() time.Time { return now }, WebhookSecret: "whsec-test"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	client := srv.Client()

	token := approveCLI(t, client, srv.URL, "http://127.0.0.1:9/callback", "s1", "dev@example.test")

	fp := "fp1:" + strings.Repeat("a", 64)
	body, _ := json.Marshal(map[string]string{"fp": fp})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/leases", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Fatalf("leases = %d %s", res.StatusCode, raw)
	}
	var lease struct {
		Lease     string `json:"lease"`
		Plan      string `json:"plan"`
		ExpiresAt string `json:"expiresAt"`
	}
	if err := json.Unmarshal(raw, &lease); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(lease.Lease, ".") || lease.Plan != "free" {
		t.Fatalf("lease = %+v", lease)
	}
	exp, _ := time.Parse(time.RFC3339, lease.ExpiresAt)
	if exp.Sub(now) != 4*time.Hour {
		t.Fatalf("free lease TTL = %v, want 4h", exp.Sub(now))
	}

	jwksRes, err := client.Get(srv.URL + "/v1/keys")
	if err != nil {
		t.Fatal(err)
	}
	jwksRaw, _ := readAll(jwksRes.Body)
	jwksRes.Body.Close()
	var keys struct {
		Keys []struct {
			Kid string `json:"kid"`
			X   string `json:"x"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(jwksRaw, &keys); err != nil || len(keys.Keys) != 1 {
		t.Fatalf("jwks = %s err=%v", jwksRaw, err)
	}
	if !verifyLeaseAgainstKey(lease.Lease, keys.Keys[0].X, fp) {
		t.Fatal("the issued lease does not verify under the published key")
	}
	if verifyLeaseAgainstKey(lease.Lease, keys.Keys[0].X, fp+"-other") {
		t.Fatal("the lease verified under another device fingerprint")
	}

	bad, _ := json.Marshal(map[string]string{"fp": "not-a-fp"})
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/v1/leases", bytes.NewReader(bad))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad fp = %d %s", res.StatusCode, raw)
	}
}

func TestBillingWebhookSecurityAndGrace(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var gotPortalCustomer string
	fakeStripe := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/billing_portal/sessions" {
			_ = r.ParseForm()
			gotPortalCustomer = r.FormValue("customer")
			_ = json.NewEncoder(w).Encode(map[string]string{"url": "https://billing.stripe.test/session"})
			return
		}
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer fakeStripe.Close()

	billing := &StripeBilling{
		SecretKey:        "sk_test_1",
		PriceProMonthly:  "price_pro_m",
		PriceTeamMonthly: "price_team_m",
		BaseURL:          fakeStripe.URL,
	}
	s, err := New(Config{
		Store:         NewMemoryStore(),
		Billing:       billing,
		Now:           func() time.Time { return now },
		WebhookSecret: "whsec-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	client := srv.Client()

	token := approveCLI(t, client, srv.URL, "http://127.0.0.1:9/callback", "s2", "dev@example.test")
	uid := uID(t, s, "dev@example.test")

	// Failed apply (unknown user) must release event claim so retry with valid payload succeeds.
	badCheckout, _ := json.Marshal(map[string]any{
		"id": "evt_retry", "type": "checkout.session.completed",
		"data": map[string]any{"object": map[string]any{"price_id": "price_team_m"}},
	})
	resRetry1, _ := client.Do(signWebhook(t, srv.URL, badCheckout, "whsec-test", now))
	resRetry1.Body.Close()
	if resRetry1.StatusCode != http.StatusInternalServerError {
		t.Fatalf("failed apply = %d, want 500", resRetry1.StatusCode)
	}

	periodEnd := now.Add(30 * 24 * time.Hour).Unix()
	event := map[string]any{
		"id":   "evt_retry",
		"type": "checkout.session.completed",
		"data": map[string]any{
			"object": map[string]any{
				"client_reference_id": uid,
				"customer":            "cus_123",
				"subscription":        "sub_123",
				"price_id":            "price_team_m",
				"current_period_end":  periodEnd,
			},
		},
	}
	payload, _ := json.Marshal(event)

	// Unsigned: refused.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/billing/webhook", bytes.NewReader(payload))
	res, _ := client.Do(req)
	raw, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "webhook_signature") {
		t.Fatalf("unsigned webhook = %d %s", res.StatusCode, raw)
	}

	// Future timestamp (>5m ahead): refused.
	resFuture, _ := client.Do(signWebhook(t, srv.URL, payload, "whsec-test", now.Add(10*time.Minute)))
	resFuture.Body.Close()
	if resFuture.StatusCode != http.StatusBadRequest {
		t.Fatalf("future webhook = %d, want 400", resFuture.StatusCode)
	}

	// Signed now with same evt_retry ID succeeds and maps price_team_m -> team.
	resOK, _ := client.Do(signWebhook(t, srv.URL, payload, "whsec-test", now))
	rawOK, _ := readAll(resOK.Body)
	resOK.Body.Close()
	if resOK.StatusCode != 200 || !strings.Contains(string(rawOK), "granted:team") {
		t.Fatalf("signed webhook = %d %s", resOK.StatusCode, rawOK)
	}

	// Idempotent: replaying succeeded event returns already-processed.
	resDup, _ := client.Do(signWebhook(t, srv.URL, payload, "whsec-test", now))
	rawDup, _ := readAll(resDup.Body)
	resDup.Body.Close()
	if !strings.Contains(string(rawDup), "already-processed") {
		t.Fatalf("replayed event = %d %s", resDup.StatusCode, rawDup)
	}

	// Portal uses StripeCustomerID ("cus_123"), NOT subscription id ("sub_123").
	pReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/billing/portal", nil)
	pReq.Header.Set("Authorization", "Bearer "+token)
	pRes, _ := client.Do(pReq)
	pRes.Body.Close()
	if pRes.StatusCode != http.StatusOK || gotPortalCustomer != "cus_123" {
		t.Fatalf("portal = %d customer=%q", pRes.StatusCode, gotPortalCustomer)
	}

	// GET /v1/billing/subscription reflects active team plan + currentPeriodEnd.
	subReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/billing/subscription", nil)
	subReq.Header.Set("Authorization", "Bearer "+token)
	subRes, _ := client.Do(subReq)
	subRaw, _ := readAll(subRes.Body)
	subRes.Body.Close()
	if subRes.StatusCode != http.StatusOK || !strings.Contains(string(subRaw), `"plan":"team"`) || !strings.Contains(string(subRaw), `"status":"active"`) {
		t.Fatalf("subscription = %d %s", subRes.StatusCode, subRaw)
	}

	// invoice.payment_failed enters past_due grace (keeps team plan within grace).
	failEv, _ := json.Marshal(map[string]any{
		"id": "evt_fail1", "type": "invoice.payment_failed",
		"data": map[string]any{"object": map[string]any{"subscription": "sub_123", "customer": "cus_123"}},
	})
	failRes, _ := client.Do(signWebhook(t, srv.URL, failEv, "whsec-test", now))
	failRaw, _ := readAll(failRes.Body)
	failRes.Body.Close()
	if failRes.StatusCode != http.StatusOK || !strings.Contains(string(failRaw), "past_due") {
		t.Fatalf("payment_failed = %d %s", failRes.StatusCode, failRaw)
	}
	meReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+token)
	meRes, _ := client.Do(meReq)
	meRaw, _ := readAll(meRes.Body)
	meRes.Body.Close()
	if !strings.Contains(string(meRaw), `"plan":"team"`) {
		t.Fatalf("plan should stay team during past_due grace: %s", meRaw)
	}

	// Advancing past periodEnd + grace expires the 30-day CLI session and drops
	// the account to free (audited as plan_expired) on fresh authentication.
	now = time.Unix(periodEnd, 0).Add(8 * 24 * time.Hour)
	meReqExpired, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/me", nil)
	meReqExpired.Header.Set("Authorization", "Bearer "+token)
	meResExpired, _ := client.Do(meReqExpired)
	meResExpired.Body.Close()
	if meResExpired.StatusCode != http.StatusUnauthorized {
		t.Fatalf("stale 38d session = %d, want 401", meResExpired.StatusCode)
	}
	token2 := approveCLI(t, client, srv.URL, "http://127.0.0.1:9/callback", "s2-renewed", "dev@example.test")
	meReq2, _ := http.NewRequest(http.MethodGet, srv.URL+"/v1/me", nil)
	meReq2.Header.Set("Authorization", "Bearer "+token2)
	meRes2, _ := client.Do(meReq2)
	meRaw2, _ := readAll(meRes2.Body)
	meRes2.Body.Close()
	if !strings.Contains(string(meRaw2), `"plan":"free"`) {
		t.Fatalf("plan after grace expiry = %s", meRaw2)
	}
	hasExpiredAudit := false
	for _, e := range s.store.AuditSnapshot() {
		if e.Event == "plan_expired" {
			hasExpiredAudit = true
		}
	}
	if !hasExpiredAudit {
		t.Fatal("expiry downgrade in authed was not audited")
	}
}

func TestRateLimitRetryAfterPerAccountAndTrustProxy(t *testing.T) {
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	s, err := New(Config{
		Store:      NewMemoryStore(),
		Now:        func() time.Time { return now },
		TrustProxy: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	s.accountLimiter = newRateLimiter(60, 2)
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	client := srv.Client()

	token := approveCLI(t, client, srv.URL, "http://127.0.0.1:9/cb", "rl1", "rl@example.test")
	fp := "fp1:" + strings.Repeat("d", 64)
	body, _ := json.Marshal(map[string]string{"fp": fp})

	// 2 allowed per account, 3rd hits per-account 429 with Retry-After even with spoofed X-Forwarded-For.
	for i := 0; i < 3; i++ {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+"/v1/leases", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		res, _ := client.Do(req)
		res.Body.Close()
		if i < 2 && res.StatusCode != http.StatusOK {
			t.Fatalf("lease req %d = %d", i, res.StatusCode)
		}
		if i == 2 {
			if res.StatusCode != http.StatusTooManyRequests || res.Header.Get("Retry-After") == "" {
				t.Fatalf("expected 429 with Retry-After, got %d Retry-After=%q", res.StatusCode, res.Header.Get("Retry-After"))
			}
		}
	}

	// Verify TrustProxy false ignores X-Forwarded-For while TrustProxy true honors it.
	rNoTrust := httptest.NewRequest(http.MethodGet, "/v1/me", nil)
	rNoTrust.RemoteAddr = "10.0.0.1:1234"
	rNoTrust.Header.Set("X-Forwarded-For", "198.51.100.7")
	if got := s.clientIP(rNoTrust); got != "10.0.0.1" {
		t.Fatalf("TrustProxy=false used X-Forwarded-For: %q", got)
	}
	s.trustProxy = true
	if got := s.clientIP(rNoTrust); got != "198.51.100.7" {
		t.Fatalf("TrustProxy=true ignored X-Forwarded-For: %q", got)
	}
}

func signWebhook(t *testing.T, base string, payload []byte, secret string, when time.Time) *http.Request {
	t.Helper()
	ts := when.Unix()
	mac := stripeMAC([]byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d.", ts)))
	mac.Write(payload)
	sig := hexEncode(mac.Sum(nil))
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/billing/webhook", bytes.NewReader(payload))
	req.Header.Set("Stripe-Signature", fmt.Sprintf("t=%d,v1=%s", ts, sig))
	return req
}

func uID(t *testing.T, s *Server, email string) string {
	t.Helper()
	u, ok := s.store.UserByEmail(email)
	if !ok {
		t.Fatal("test user missing")
	}
	return u.ID
}

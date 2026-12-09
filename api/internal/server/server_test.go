package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testServer(t *testing.T) (*Server, string, *http.Client) {
	t.Helper()
	s, err := New(Config{Store: NewMemoryStore(), Now: nil, WebhookSecret: "whsec-test"})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv.URL, srv.Client()
}

// approveCLI walks the browser approval: GET the page, then approve with an
// email, and capture the session code from the loopback redirect.
func approveCLI(t *testing.T, client *http.Client, base, redirect, state, email string) string {
	t.Helper()
	res, err := client.Get(base + "/v1/auth/cli?redirect=" + redirect + "&state=" + state)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(body), "Approve the CLI") {
		t.Fatalf("auth page = %d %s", res.StatusCode, body)
	}
	form := fmt.Sprintf("/v1/auth/cli?redirect=%s&state=%s&email=%s", redirect, state, email)
	// Never follow the redirect: it targets the loopback listener, which only
	// the real CLI runs.
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	res2, err := noRedirect.Get(base + form)
	if err != nil {
		t.Fatal(err)
	}
	defer res2.Body.Close()
	if res2.StatusCode != http.StatusFound {
		raw, _ := readAll(res2.Body)
		t.Fatalf("approve = %d %s", res2.StatusCode, raw)
	}
	loc := res2.Header.Get("Location")
	if !strings.HasPrefix(loc, redirect+"?state="+state+"&code=") {
		t.Fatalf("redirect Location = %q", loc)
	}
	return strings.TrimPrefix(loc, redirect+"?state="+state+"&code=")
}

func readAll(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, 1<<20))
}

func TestAuthCLIFlowAndMe(t *testing.T) {
	s, base, client := testServer(t)
	token := approveCLI(t, client, base, "http://127.0.0.1:9/callback", "abc123", "dev@example.test")
	if token == "" {
		t.Fatal("no session code issued")
	}

	// The code IS the session token: /v1/me resolves the account.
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

	// A forged token is 401 problem+json, never 200.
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

	// The redirect target is constrained to the CLI's loopback: anything else
	// is refused before a session is minted.
	res3, err := client.Get(base + "/v1/auth/cli?redirect=https://evil.example/c&state=s")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res3.Body)
	res3.Body.Close()
	if res3.StatusCode != http.StatusBadRequest {
		t.Fatalf("non-loopback redirect = %d %s", res3.StatusCode, raw)
	}
	if len(s.audit.Snapshot()) == 0 {
		t.Fatal("the refused redirect was not audited")
	}
}

func TestLeaseIssuanceBindsDevice(t *testing.T) {
	_, base, client := testServer(t)
	token := approveCLI(t, client, base, "http://127.0.0.1:9/callback", "s1", "dev@example.test")

	fp := "fp1:" + strings.Repeat("a", 64)
	body, _ := json.Marshal(map[string]string{"fp": fp})
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/leases", bytes.NewReader(body))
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

	// The two-part token must verify under the published JWKS key for the
	// exact device fingerprint, and fail for another device.
	jwksRes, err := client.Get(base + "/v1/keys")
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
	if err := json.Unmarshal(jwksRaw, &keys); err != nil || len(keys.Keys) == 0 {
		t.Fatalf("jwks = %s err=%v", jwksRaw, err)
	}
	if !verifyLeaseAgainstKey(lease.Lease, keys.Keys[0].X, fp) {
		t.Fatal("the issued lease does not verify under the published key")
	}
	if verifyLeaseAgainstKey(lease.Lease, keys.Keys[0].X, fp+"-other") {
		t.Fatal("the lease verified under another device fingerprint")
	}

	// A malformed fingerprint is refused outright.
	bad, _ := json.Marshal(map[string]string{"fp": "not-a-fp"})
	req, _ = http.NewRequest(http.MethodPost, base+"/v1/leases", bytes.NewReader(bad))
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

func TestBillingWebhookSecurity(t *testing.T) {
	s, base, client := testServer(t)
	token := approveCLI(t, client, base, "http://127.0.0.1:9/callback", "s2", "dev@example.test")

	// Pro features before payment: /v1/leases for a free account issues the
	// free plan (no paid unlock without a subscription).
	event := map[string]any{
		"id":   "evt_1",
		"type": "checkout.session.completed",
		"data": map[string]any{
			"object": map[string]any{
				"client_reference_id": uID(t, s, "dev@example.test"),
				"subscription":        "sub_123",
			},
		},
	}
	payload, _ := json.Marshal(event)

	// Unsigned: refused.
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/billing/webhook", bytes.NewReader(payload))
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest || !strings.Contains(string(raw), "webhook_signature") {
		t.Fatalf("unsigned webhook = %d %s", res.StatusCode, raw)
	}

	// Correctly signed but with a stale timestamp: refused (replay guard).
	req = signWebhook(t, base, payload, "whsec-test", time.Now().Add(-10*time.Minute))
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("stale webhook = %d %s", res.StatusCode, raw)
	}

	// Signed now: grants pro.
	req = signWebhook(t, base, payload, "whsec-test", time.Now())
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if res.StatusCode != 200 || !strings.Contains(string(raw), "granted:pro") {
		t.Fatalf("signed webhook = %d %s", res.StatusCode, raw)
	}

	// Idempotent: the same event id is a no-op the second time.
	req = signWebhook(t, base, payload, "whsec-test", time.Now())
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(raw), "already-processed") {
		t.Fatalf("replayed event = %d %s", res.StatusCode, raw)
	}

	// The granted plan flows into /v1/me and /v1/leases now signs pro.
	req, _ = http.NewRequest(http.MethodGet, base+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(raw), `"plan":"pro"`) {
		t.Fatalf("me after webhook = %s", raw)
	}
	leaseBody, _ := json.Marshal(map[string]string{"fp": "fp1:" + strings.Repeat("b", 64)})
	req, _ = http.NewRequest(http.MethodPost, base+"/v1/leases", bytes.NewReader(leaseBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(raw), `"plan":"pro"`) {
		t.Fatalf("pro lease = %s", raw)
	}

	// Downgrade event drops the account back to free.
	down := map[string]any{
		"id":   "evt_2",
		"type": "customer.subscription.deleted",
		"data": map[string]any{"object": map[string]any{"client_reference_id": uID(t, s, "dev@example.test"), "subscription": "sub_123"}},
	}
	downRaw, _ := json.Marshal(down)
	req = signWebhook(t, base, downRaw, "whsec-test", time.Now())
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(raw), "downgraded") {
		t.Fatalf("downgrade = %d %s", res.StatusCode, raw)
	}
	req, _ = http.NewRequest(http.MethodGet, base+"/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	res, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ = readAll(res.Body)
	res.Body.Close()
	if !strings.Contains(string(raw), `"plan":"free"`) {
		t.Fatalf("me after downgrade = %s", raw)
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

// uID finds a user id by email through the store.
func uID(t *testing.T, s *Server, email string) string {
	t.Helper()
	u, ok := s.store.UserByEmail(email)
	if !ok {
		t.Fatal("test user missing")
	}
	return u.ID
}

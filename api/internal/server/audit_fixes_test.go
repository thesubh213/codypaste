package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Emails that differ only in case or surrounding whitespace must resolve to
// one account, never two.
func TestEnsureUserNormalizesEmailCase(t *testing.T) {
	store := NewMemoryStore()
	a, err := store.EnsureUser("Dev@Example.Test", "dev", "free")
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.EnsureUser(" dev@example.test ", "dev", "free")
	if err != nil {
		t.Fatal(err)
	}
	if a.ID != b.ID {
		t.Fatalf("case variants minted two accounts: %q vs %q", a.ID, b.ID)
	}
	if got, ok := store.UserByEmail("DEV@EXAMPLE.TEST"); !ok || got.ID != a.ID {
		t.Fatalf("lookup by upper-case email = %v, %v", got, ok)
	}
}

// A consumed login state must never be resurrected by re-registering it, and
// a live state must not be rebound to a different redirect.
func TestSaveAuthStateCannotResurrectConsumed(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC()
	redirect := "http://127.0.0.1:9/callback"
	if err := store.SaveAuthState("state1", redirect, now.Add(10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	// Idempotent re-registration of the live flow is fine.
	if err := store.SaveAuthState("state1", redirect, now.Add(10*time.Minute)); err != nil {
		t.Fatalf("idempotent re-register: %v", err)
	}
	// Rebinding a live state to another redirect is refused.
	if err := store.SaveAuthState("state1", "http://127.0.0.1:10/callback", now.Add(10*time.Minute)); err == nil {
		t.Fatal("rebinding a live state to a new redirect must fail")
	}
	if err := store.ConsumeAuthState("state1", redirect, now); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveAuthState("state1", redirect, now.Add(10*time.Minute)); err == nil {
		t.Fatal("resurrecting a consumed state must fail")
	}
	// And the consumed state stays consumed.
	if err := store.ConsumeAuthState("state1", redirect, now); err == nil {
		t.Fatal("consumed state must stay consumed")
	}
}

// The unauthenticated state-registration endpoint must surface the refusal
// as a 400 rather than rendering a fresh approval form for a dead state.
func TestAuthCLIGetRefusesConsumedState(t *testing.T) {
	_, base, client := testServer(t)
	_ = approveCLI(t, client, base, "http://127.0.0.1:9/callback", "deadstate", "dev@example.test")
	res, err := client.Get(base + "/v1/auth/cli?redirect=" + url.QueryEscape("http://127.0.0.1:9/callback") + "&state=deadstate")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		raw, _ := readAll(res.Body)
		t.Fatalf("re-registering a consumed state = %d %s", res.StatusCode, raw)
	}
}

// CleanupExpired removes expired states, codes, and sessions but keeps live
// ones, so the hourly sweep can never log anyone out early.
func TestCleanupExpiredRemovesOnlyExpired(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now().UTC()
	if _, err := store.EnsureUser("clean@example.test", "clean", "free"); err != nil {
		t.Fatal(err)
	}
	u, ok := store.UserByEmail("clean@example.test")
	if !ok {
		t.Fatal("user missing")
	}
	// Live rows first: registering an already-expired state afterwards must
	// not sweep the live ones (its sweep cutoff is in the past).
	_ = store.SaveAuthState("live-state", "http://127.0.0.1:9/cb", now.Add(time.Hour))
	_ = store.SaveAuthCode(HashToken("live-code"), "live-state", u.ID, "http://127.0.0.1:9/cb", now.Add(time.Hour))
	_ = store.SaveAuthState("old-state", "http://127.0.0.1:9/cb", now.Add(-time.Hour))
	_ = store.SaveAuthCode(HashToken("old-code"), "old-state", u.ID, "http://127.0.0.1:9/cb", now.Add(-time.Minute))
	_ = store.CreateSession(u.ID, HashToken("old-session"), now.Add(-time.Hour))
	_ = store.CreateSession(u.ID, HashToken("live-session"), now.Add(time.Hour))

	removed, err := store.CleanupExpired(now)
	if err != nil {
		t.Fatal(err)
	}
	// The opportunistic registration sweeps may already have removed the
	// expired state, so assert the contract (expired gone, live intact)
	// rather than an exact count. The expired code and session can only be
	// removed here.
	if removed < 2 {
		t.Fatalf("removed = %d, want at least the expired code and session", removed)
	}
	if _, ok := store.UserByTokenHash(HashToken("old-session"), now); ok {
		t.Fatal("expired session survived cleanup")
	}
	if err := store.ConsumeAuthState("live-state", "http://127.0.0.1:9/cb", now); err != nil {
		t.Fatalf("live state wrongly removed: %v", err)
	}
	if _, ok := store.UserByTokenHash(HashToken("live-session"), now); !ok {
		t.Fatal("live session wrongly removed")
	}
}

// validFP demands the exact CLI shape: "fp1:" plus 64 lowercase hex chars.
func TestValidFPRequiresHex(t *testing.T) {
	good := "fp1:" + strings.Repeat("a1", 32)
	if !validFP(good) {
		t.Fatalf("valid fingerprint refused: %q", good)
	}
	for _, bad := range []string{
		"fp1:" + strings.Repeat("g", 64),       // non-hex
		"fp1:" + strings.Repeat("A", 64),       // uppercase is not the CLI shape
		"fp1:" + strings.Repeat("a", 63),       // short
		"fp1:" + strings.Repeat("a", 65),       // long
		"fp2:" + strings.Repeat("a", 64),       // wrong version
		strings.Repeat("a", 68),                // no prefix
		"fp1:" + strings.Repeat("a", 63) + " ", // trailing space
	} {
		if validFP(bad) {
			t.Fatalf("invalid fingerprint accepted: %q", bad)
		}
	}
}

// The /v1/leases endpoint must refuse a fingerprint that is merely the right
// length but not a SHA-256 hex digest.
func TestLeaseRefusesNonHexFingerprint(t *testing.T) {
	_, base, client := testServer(t)
	token := approveCLI(t, client, base, "http://127.0.0.1:9/callback", "fpstate", "fp@example.test")
	req, _ := http.NewRequest(http.MethodPost, base+"/v1/leases", strings.NewReader(`{"fp":"fp1:`+strings.Repeat("z", 64)+`"}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusBadRequest {
		raw, _ := readAll(res.Body)
		t.Fatalf("non-hex fp = %d %s", res.StatusCode, raw)
	}
}

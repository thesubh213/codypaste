package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

func signLease(t *testing.T, kid string, priv ed25519.PrivateKey, claims LeaseClaims) string {
	t.Helper()
	raw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	sig := ed25519.Sign(priv, raw)
	return base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func leaseFixture(t *testing.T, mutate func(*LeaseClaims)) (*LeaseVerifier, ed25519.PrivateKey, LeaseClaims) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	claims := LeaseClaims{
		V:               1,
		JTI:             "01J9Z6V7DQ3FK9S0B2M4R8TXKD",
		ISS:             "https://codypaste.link",
		KID:             "k1",
		WorkspaceID:     "01J9Z6V7DQ3FK9S0B2M4R8TXKA",
		Docs:            []string{"d1", "d2"},
		Role:            RoleEditor,
		IAT:             now.Add(-time.Minute).Format(time.RFC3339),
		EXP:             now.Add(4 * time.Hour).Format(time.RFC3339),
		ContractVersion: ContractVersion,
	}
	if mutate != nil {
		mutate(&claims)
	}
	v, err := NewLeaseVerifier(map[string]string{"k1": base64.StdEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return v, priv, claims
}

func TestLeaseVerifies(t *testing.T) {
	v, priv, claims := leaseFixture(t, nil)
	token := signLease(t, "k1", priv, claims)
	got, err := v.Verify(token, "d1", time.Now())
	if err != nil {
		t.Fatalf("valid lease rejected: %v", err)
	}
	if got.Role != RoleEditor {
		t.Fatalf("role = %q", got.Role)
	}
}

func TestLeaseRejectsUnlistedDoc(t *testing.T) {
	v, priv, claims := leaseFixture(t, nil)
	token := signLease(t, "k1", priv, claims)
	if _, err := v.Verify(token, "d3", time.Now()); err == nil {
		t.Fatal("expected a doc outside the lease scope to be rejected")
	}
}

func TestLeaseRejectsExpired(t *testing.T) {
	v, priv, claims := leaseFixture(t, func(c *LeaseClaims) {
		c.IAT = time.Now().Add(-2 * time.Hour).Format(time.RFC3339)
		c.EXP = time.Now().Add(-time.Hour).Format(time.RFC3339)
	})
	if _, err := v.Verify(signLease(t, "k1", priv, claims), "d1", time.Now()); err == nil {
		t.Fatal("expected expired lease to be rejected")
	}
}

func TestLeaseRejectsFutureIAT(t *testing.T) {
	v, priv, claims := leaseFixture(t, func(c *LeaseClaims) {
		c.IAT = time.Now().Add(10 * time.Minute).Format(time.RFC3339)
		c.EXP = time.Now().Add(2 * time.Hour).Format(time.RFC3339)
	})
	if _, err := v.Verify(signLease(t, "k1", priv, claims), "d1", time.Now()); err == nil {
		t.Fatal("expected clock-skewed lease to be rejected")
	}
}

func TestLeaseRejectsOverlongTTL(t *testing.T) {
	v, priv, claims := leaseFixture(t, func(c *LeaseClaims) {
		c.EXP = time.Now().Add(9 * time.Hour).Format(time.RFC3339)
	})
	if _, err := v.Verify(signLease(t, "k1", priv, claims), "d1", time.Now()); err == nil {
		t.Fatal("expected a TTL above 8h to be rejected")
	}
}

func TestLeaseRejectsBadSignatureAndVersion(t *testing.T) {
	v, priv, claims := leaseFixture(t, nil)
	token := signLease(t, "k1", priv, claims)
	tampered := token[:len(token)-6] + "AAAAAA"
	if _, err := v.Verify(tampered, "d1", time.Now()); err == nil {
		t.Fatal("expected a tampered signature to fail")
	}

	_, priv2, claims2 := leaseFixture(t, nil)
	if _, err := v.Verify(signLease(t, "k1", priv2, claims2), "d1", time.Now()); err == nil {
		t.Fatal("expected a foreign key to fail")
	}

	v3, priv3, claims3 := leaseFixture(t, func(c *LeaseClaims) { c.ContractVersion = 99 })
	if _, err := v3.Verify(signLease(t, "k1", priv3, claims3), "d1", time.Now()); err == nil {
		t.Fatal("expected a contract mismatch to fail")
	}
}

func TestPINHashing(t *testing.T) {
	claim := HashPIN("4821")
	if !PINMatches("4821", claim) {
		t.Fatal("matching PIN rejected")
	}
	if PINMatches("1234", claim) {
		t.Fatal("wrong PIN accepted")
	}
	if !PINMatches("", "") {
		t.Fatal("empty claim should not require a PIN")
	}
}

func TestPINLockoutAfterFiveFailures(t *testing.T) {
	l := newPINLimiter()
	ip := "192.168.1.10"
	now := time.Now()
	for i := 0; i < 5; i++ {
		ok, _ := l.Allowed(ip, now)
		if !ok {
			t.Fatalf("locked before the fifth attempt at %d", i)
		}
		l.Fail(ip, now)
	}
	ok, wait := l.Allowed(ip, now)
	if ok {
		t.Fatal("expected lockout after five failures")
	}
	if wait < 9*time.Minute {
		t.Fatalf("lockout too short: %s", wait)
	}
	// A different address is unaffected.
	if ok, _ := l.Allowed("192.168.1.11", now); !ok {
		t.Fatal("lockout leaked across addresses")
	}
}

func TestRefusesPublicBindWithoutOverride(t *testing.T) {
	if _, _, err := ResolveListen("0.0.0.0", false); err == nil {
		t.Fatal("expected a public bind to be refused")
	}
	if _, _, err := ResolveListen("8.8.8.8", false); err == nil {
		t.Fatal("expected a public IP to be refused")
	}
	bind, _, err := ResolveListen("127.0.0.1", false)
	if err != nil || bind != "127.0.0.1" {
		t.Fatalf("loopback bind failed: %v", err)
	}
	if _, urls, err := ResolveListen("0.0.0.0", true); err != nil || len(urls) == 0 {
		t.Fatalf("override should allow the bind: %v", err)
	}
}

func TestSpillRecoversUpdates(t *testing.T) {
	dir, err := fsutil.TempDir("spill-test-*")
	if err != nil {
		t.Fatal(err)
	}
	defer fsutil.RemoveAll(dir)

	s, err := OpenSpill(dir, "s1")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range [][]byte{[]byte("one"), []byte("two"), []byte("three")} {
		if err := s.Append(u); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || string(got[2]) != "three" {
		t.Fatalf("recovered %d updates", len(got))
	}
}

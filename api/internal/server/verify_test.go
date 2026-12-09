package server

import (
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// verifyLeaseAgainstKey checks a two-part lease token (payload.signature)
// against one base64url Ed25519 public key, mirroring the CLI's verifier.
func verifyLeaseAgainstKey(token, pub64, fp string) bool {
	parts := strings.SplitN(token, ".", 2)
	if len(parts) != 2 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	pub, err := base64.RawURLEncoding.DecodeString(pub64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return false
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), payload, sig) {
		return false
	}
	var claims leaseClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return false
	}
	return claims.FP == fp && claims.Plan != ""
}

func hexEncode(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0xf]
	}
	return string(out)
}

// hashMAC is the hmac.Hash alias for readability in the test helpers.
type hashMAC = interface {
	Write([]byte) (int, error)
	Sum([]byte) []byte
}

// stripeMAC builds the HMAC used by Stripe's signature scheme.
func stripeMAC(key []byte) hashMAC {
	return hmac.New(sha256.New, key)
}

// Stripe's documented scheme: HMAC-SHA256("t.payload") with the webhook
// secret; VerifyStripeWebhook must accept a fresh signature and refuse a
// forged or stale one.
func TestStripeSignatureVerification(t *testing.T) {
	payload := []byte(`{"id":"evt_x"}`)
	secret := "whsec_abc"
	now := time.Now()
	ts := now.Unix()
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(fmt.Sprintf("%d.", ts)))
	mac.Write(payload)
	sig := hexEncode(mac.Sum(nil))
	header := fmt.Sprintf("t=%d,v1=%s", ts, sig)
	if !VerifyStripeWebhook(payload, header, secret, now) {
		t.Fatal("a valid signature must verify")
	}
	forged := fmt.Sprintf("t=%d,v1=%s", ts, hexEncode([]byte("not the mac")))
	if VerifyStripeWebhook(payload, forged, secret, now) {
		t.Fatal("a forged signature must not verify")
	}
	if VerifyStripeWebhook(payload, header, "whsec_other", now) {
		t.Fatal("a signature under another secret must not verify")
	}
	stale := fmt.Sprintf("t=%d,v1=%s", now.Add(-6*time.Minute).Unix(), sig)
	if VerifyStripeWebhook(payload, stale, secret, now) {
		t.Fatal("a stale signature must not verify (replay guard)")
	}
	if VerifyStripeWebhook(payload, "", secret, now) {
		t.Fatal("an empty header must not verify")
	}
}

// errReader is an io.Reader that fails, for the webhook read-error path.
type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

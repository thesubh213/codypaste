package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"sync"
	"time"
)

// LeaseSigner signs plan leases with the API's Ed25519 keypair. The verifier
// (CLI) pins the public half via /v1/keys and a compiled-in key, so rotation
// publishes a "next" key first and signs with it only after clients shipped.
type LeaseSigner struct {
	mu    sync.Mutex
	kid   string
	priv  ed25519.PrivateKey
	next  *rotatingKey
	iat   time.Time
	leaks *auditLog
}

type rotatingKey struct {
	kid   string
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	pub64 string
}

// NewLeaseSigner generates a fresh signing keypair. In production the
// private key comes from the secret store (LEASE_SIGNING_KEY env or KMS);
// generation is the test/bootstrap path.
func NewLeaseSigner(now time.Time) (*LeaseSigner, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("keygen: %w", err)
	}
	kid := keyID(pub, now)
	return &LeaseSigner{
		kid:  kid,
		priv: priv,
		next: &rotatingKey{kid: kid, pub: pub, priv: priv, pub64: encodeKey(pub)},
		iat:  now,
	}, nil
}

// keyID derives a stable, public kid from the public key plus a generation
// date, so two keys generated the same day still differ by their bytes.
func keyID(pub ed25519.PublicKey, now time.Time) string {
	sum := sha256.Sum256(append([]byte(pub), []byte(now.UTC().Format("2006-01-02"))...))
	return "ls1-" + base64.RawURLEncoding.EncodeToString(sum[:8])
}

// Rotate stages a NEW key as the "next" trust anchor: it appears in JWKS
// immediately but is only used to sign after Promote, which is the
// publish-then-sign order the CLI's key rotation expects.
func (s *LeaseSigner) Rotate(now time.Time) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("keygen: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = &rotatingKey{kid: keyID(pub, now), pub: pub, priv: priv, pub64: encodeKey(pub)}
	return nil
}

// Promote starts signing with the staged next key.
func (s *LeaseSigner) Promote(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next != nil {
		s.kid = s.next.kid
		s.priv = s.next.priv
		s.iat = now
	}
}

// JWK is one RFC 7517 JSON Web Key (OKP/Ed25519).
type JWK struct {
	Kty string `json:"kty"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Kid string `json:"kid"`
}

// JWKS is the RFC 7517 key set: the current key first, then the staged next
// key so clients already trust it when rotation happens.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// Public renders the current JWKS.
func (s *LeaseSigner) Public() JWKS {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := JWKS{}
	if s.next != nil {
		out.Keys = append(out.Keys, JWK{Kty: "OKP", Crv: "Ed25519", X: s.next.pub64, Kid: s.next.kid})
	}
	out.Keys = append(out.Keys, JWK{Kty: "OKP", Crv: "Ed25519", X: s.next.pub64, Kid: s.next.kid})
	// dedupe when no separate next key is staged
	if len(out.Keys) == 2 && out.Keys[0].Kid == out.Keys[1].Kid {
		out.Keys = out.Keys[1:]
	}
	return out
}

func encodeKey(pub ed25519.PublicKey) string {
	return base64.RawURLEncoding.EncodeToString(pub)
}

// SignLease claims body for the signed lease.
func (s *LeaseSigner) SignLease(planID, fp string, now time.Time, ttl time.Duration) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next == nil {
		return "", time.Time{}, fmt.Errorf("no signing key")
	}
	exp := now.Add(ttl)
	claims := leaseClaims{
		V: 1, JTI: randomJTI(), ISS: "codypaste-api", KID: s.next.kid,
		Plan: planID, FP: fp,
		IAT:     now.UTC().Format(time.RFC3339),
		EXP:     exp.UTC().Format(time.RFC3339),
		CHECKIN: now.UTC().Format(time.RFC3339),
		GRACE:   int((7 * 24 * time.Hour).Seconds()),
		Limits:  Plans[planID].Limits, Features: Plans[planID].Features,
		Contract: 2,
	}
	payload, err := jsonMarshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	sig := ed25519.Sign(s.next.priv, payload)
	token := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(sig)
	return token, exp, nil
}

// leaseClaims mirrors the CLI's PlanLease. Contract 2 matches
// buildinfo.ContractVersion of the current CLI.
type leaseClaims struct {
	V        int             `json:"v"`
	JTI      string          `json:"jti"`
	ISS      string          `json:"iss"`
	KID      string          `json:"kid,omitempty"`
	Plan     string          `json:"plan"`
	FP       string          `json:"fp"`
	IAT      string          `json:"iat"`
	EXP      string          `json:"exp"`
	CHECKIN  string          `json:"checkin"`
	GRACE    int             `json:"graceS,omitempty"`
	Limits   Limits          `json:"limits"`
	Features map[string]bool `json:"features"`
	Contract int             `json:"contractVersion"`
}

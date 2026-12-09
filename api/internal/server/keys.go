package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// LeaseSigner signs plan leases with the API's Ed25519 keypair. The verifier
// (CLI) pins the public half via a compiled-in key (and /v1/keys JWKS
// announcement for rotation discovery), so rotation publishes a staged "next"
// key first and signs with it only after promotion.
type LeaseSigner struct {
	mu   sync.Mutex
	curr *rotatingKey
	next *rotatingKey
	iat  time.Time
}

type rotatingKey struct {
	kid   string
	pub   ed25519.PublicKey
	priv  ed25519.PrivateKey
	pub64 string
}

// NewLeaseSigner generates a fresh ephemeral signing keypair (dev/test only).
func NewLeaseSigner(now time.Time) (*LeaseSigner, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("keygen: %w", err)
	}
	return &LeaseSigner{
		curr: makeRotatingKey(priv, pub),
		iat:  now,
	}, nil
}

// LoadSigningKey validates a base64 Ed25519 private key (64-byte private key
// or 32-byte seed) and returns a persistent LeaseSigner.
func LoadSigningKey(raw string) (*LeaseSigner, error) {
	return LoadSigningKeys(raw, "")
}

// LoadSigningKeys validates the active signing key and an optional staged next
// key (for zero-downtime key rotation via /v1/keys JWKS).
func LoadSigningKeys(currentRaw, nextRaw string) (*LeaseSigner, error) {
	priv, pub, err := parsePrivateKey(currentRaw)
	if err != nil {
		return nil, fmt.Errorf("LEASE_SIGNING_KEY: %w", err)
	}
	signer := &LeaseSigner{
		curr: makeRotatingKey(priv, pub),
		iat:  time.Now().UTC(),
	}
	if strings.TrimSpace(nextRaw) != "" {
		if err := signer.StageNextKey(nextRaw); err != nil {
			return nil, fmt.Errorf("LEASE_SIGNING_NEXT_KEY: %w", err)
		}
	}
	return signer, nil
}

// StageNextKey validates and stages a future rotation key in JWKS without
// signing with it until promoted.
func (s *LeaseSigner) StageNextKey(raw string) error {
	priv, pub, err := parsePrivateKey(raw)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = makeRotatingKey(priv, pub)
	return nil
}

func makeRotatingKey(priv ed25519.PrivateKey, pub ed25519.PublicKey) *rotatingKey {
	return &rotatingKey{
		kid:   keyID(pub),
		pub:   pub,
		priv:  priv,
		pub64: encodeKey(pub),
	}
}

func parsePrivateKey(raw string) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil, errors.New("empty private key")
	}
	var decoded []byte
	var err error
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		decoded, err = enc.DecodeString(s)
		if err == nil {
			break
		}
	}
	if err != nil {
		return nil, nil, errors.New("not valid base64")
	}
	var priv ed25519.PrivateKey
	switch len(decoded) {
	case ed25519.PrivateKeySize:
		priv = ed25519.PrivateKey(decoded)
	case ed25519.SeedSize:
		priv = ed25519.NewKeyFromSeed(decoded)
	default:
		return nil, nil, fmt.Errorf("expected %d or %d bytes, got %d", ed25519.PrivateKeySize, ed25519.SeedSize, len(decoded))
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok || len(pub) != ed25519.PublicKeySize {
		return nil, nil, errors.New("invalid Ed25519 public half")
	}
	return priv, pub, nil
}

// keyID derives a deterministic, stable kid from the public key bytes alone so
// restarts with the same persistent signing key emit the exact same kid.
func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "ls1-" + base64.RawURLEncoding.EncodeToString(sum[:8])
}

// Rotate generates and stages a NEW key as the "next" trust anchor: it appears
// in JWKS immediately after the current key, but is only used to sign after
// Promote.
func (s *LeaseSigner) Rotate(_ time.Time) error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("keygen: %w", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next = makeRotatingKey(priv, pub)
	return nil
}

// Promote starts signing with the staged next key and clears next.
func (s *LeaseSigner) Promote(now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.next != nil {
		s.curr = s.next
		s.next = nil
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

// JWKS is the RFC 7517 key set: the current signing key first, followed by the
// staged next key (when one is staged) so clients see it before rotation.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// Public renders the current JWKS.
func (s *LeaseSigner) Public() JWKS {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := JWKS{Keys: make([]JWK, 0, 2)}
	if s.curr != nil {
		out.Keys = append(out.Keys, JWK{Kty: "OKP", Crv: "Ed25519", X: s.curr.pub64, Kid: s.curr.kid})
	}
	if s.next != nil && (s.curr == nil || s.next.kid != s.curr.kid) {
		out.Keys = append(out.Keys, JWK{Kty: "OKP", Crv: "Ed25519", X: s.next.pub64, Kid: s.next.kid})
	}
	return out
}

func encodeKey(pub ed25519.PublicKey) string {
	return base64.RawURLEncoding.EncodeToString(pub)
}

// SignLease signs the lease payload with the current active signing key.
func (s *LeaseSigner) SignLease(planID, fp string, now time.Time, ttl time.Duration) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.curr == nil {
		return "", time.Time{}, fmt.Errorf("no signing key")
	}
	exp := now.Add(ttl)
	plan, known := Plans[planID]
	if !known {
		planID = "free"
		plan = Plans["free"]
	}
	claims := leaseClaims{
		V: 1, JTI: randomJTI(), ISS: "codypaste-api", KID: s.curr.kid,
		Plan: planID, FP: fp,
		IAT:     now.UTC().Format(time.RFC3339),
		EXP:     exp.UTC().Format(time.RFC3339),
		CHECKIN: now.UTC().Format(time.RFC3339),
		GRACE:   int((7 * 24 * time.Hour).Seconds()),
		Limits:  plan.Limits, Features: plan.Features,
		Contract: 2,
	}
	payload, err := jsonMarshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	sig := ed25519.Sign(s.curr.priv, payload)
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

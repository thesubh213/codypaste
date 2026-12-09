package entitlements

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/machineid"
)

// PlanVerifyKeysEnv holds a JSON object of kid -> base64 Ed25519 public key.
// Keys pin the lease publisher exactly like the release signer: there is no
// network trust, only a compiled-in key plus this explicit override.
const PlanVerifyKeysEnv = "CODYPASTE_PLAN_VERIFY_KEYS"

// DefaultPublisherKey is the base64 Ed25519 public key (or a JSON object of
// kid -> public key) of the hosted API's lease signer, injected at release
// build time via -ldflags "-X ...DefaultPublisherKey=...". Deployments and
// tests can override or supplement it via CODYPASTE_PLAN_VERIFY_KEYS.
var DefaultPublisherKey = ""

// LeaseFileName is the signed plan lease stored in the config directory.
const LeaseFileName = "plan.lease"

// ClockWatermarkFile records the newest time the CLI has ever observed, so a
// rolled-back system clock cannot stretch a lease past its check-in window.
const ClockWatermarkFile = "plan-clock"

// Lease claims. The lease is a signed statement, not a secret: it travels and
// sits on disk as base64url JSON and only the signature makes it authority.
type PlanLease struct {
	V        int             `json:"v"` // 1
	JTI      string          `json:"jti"`
	ISS      string          `json:"iss"`
	KID      string          `json:"kid,omitempty"`
	Plan     string          `json:"plan"`
	FP       string          `json:"fp"` // SHA-256(machine id ‖ product), never the raw id
	IAT      string          `json:"iat"`
	EXP      string          `json:"exp"`              // hard expiry
	CHECKIN  string          `json:"checkin"`          // revalidation deadline
	GRACE    int             `json:"graceS,omitempty"` // offline grace beyond checkin, seconds
	Limits   Limits          `json:"limits"`
	Features map[string]bool `json:"features"`
	Contract int             `json:"contractVersion"`
}

// ErrLeaseRejected wraps every lease verification failure so callers can
// distinguish a forged or stale lease from an I/O error.
var ErrLeaseRejected = errors.New("plan lease rejected")

// SignPlanLease signs the lease payload with the publisher key. kid names the
// key so rotation can add a second key without breaking installed clients.
func SignPlanLease(priv ed25519.PrivateKey, kid string, l PlanLease) (string, error) {
	if l.V == 0 {
		l.V = 1
	}
	l.KID = kid
	payload, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	sig := ed25519.Sign(priv, payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(sig), nil
}

// PlanVerifier verifies plan leases against trusted publisher keys.
type PlanVerifier struct {
	Keys map[string]ed25519.PublicKey
}

// DerivedKeyID computes the deterministic key id ("ls1-<b64url>") for an
// Ed25519 public key, matching the hosted API's keyID derivation.
func DerivedKeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "ls1-" + base64.RawURLEncoding.EncodeToString(sum[:8])
}

func decodePubKey(s string) (ed25519.PublicKey, error) {
	s = strings.TrimSpace(s)
	for _, enc := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if raw, err := enc.DecodeString(s); err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	return nil, errors.New("invalid Ed25519 public key")
}

// NewPlanVerifier builds a verifier from kid -> base64 public key pairs.
func NewPlanVerifier(keys map[string]string) (*PlanVerifier, error) {
	out := map[string]ed25519.PublicKey{}
	for kid, b64 := range keys {
		pub, err := decodePubKey(b64)
		if err != nil {
			return nil, fmt.Errorf("plan key %q is not a valid Ed25519 public key", kid)
		}
		out[kid] = pub
	}
	if len(out) == 0 {
		return nil, errors.New("no plan verification keys configured")
	}
	return &PlanVerifier{Keys: out}, nil
}

// VerifierFromEnv loads the trusted publisher keys: the compiled-in publisher
// key (if any) plus any overrides in CODYPASTE_PLAN_VERIFY_KEYS. /v1/keys JWKS
// is announcement-only; this loader never auto-trusts keys fetched over HTTP.
func VerifierFromEnv() (*PlanVerifier, error) {
	keys := map[string]string{}
	if def := strings.TrimSpace(DefaultPublisherKey); def != "" {
		if strings.HasPrefix(def, "{") {
			if err := json.Unmarshal([]byte(def), &keys); err != nil {
				return nil, fmt.Errorf("DefaultPublisherKey is invalid JSON: %w", err)
			}
		} else {
			keys["default"] = def
			if pub, err := decodePubKey(def); err == nil {
				keys[DerivedKeyID(pub)] = def
			}
		}
	}
	if raw := strings.TrimSpace(os.Getenv(PlanVerifyKeysEnv)); raw != "" {
		envKeys := map[string]string{}
		if err := json.Unmarshal([]byte(raw), &envKeys); err != nil {
			return nil, fmt.Errorf("%s is not a JSON object of kid -> public key: %w", PlanVerifyKeysEnv, err)
		}
		for k, v := range envKeys {
			keys[k] = v
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	return NewPlanVerifier(keys)
}

// Verify checks the lease in a fixed order and stops at the first failure, so
// every refusal has exactly one reason. fp is this device's fingerprint.
func (v *PlanVerifier) Verify(token, fp string, now time.Time) (*PlanLease, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, fmt.Errorf("%w: not a signed lease", ErrLeaseRejected)
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("%w: payload is not base64url", ErrLeaseRejected)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("%w: signature is not base64url", ErrLeaseRejected)
	}
	var l PlanLease
	if err := json.Unmarshal(payload, &l); err != nil {
		return nil, fmt.Errorf("%w: claims are invalid", ErrLeaseRejected)
	}
	// Single algorithm, fixed version, pinned key: no algorithm confusion and
	// no unknown signers.
	if l.V != 1 {
		return nil, fmt.Errorf("%w: unsupported lease version %d", ErrLeaseRejected, l.V)
	}
	key, ok := v.Keys[l.KID]
	if !ok {
		// An empty kid is accepted when exactly one key is trusted.
		if l.KID == "" && len(v.Keys) == 1 {
			for _, k := range v.Keys {
				key, ok = k, true
			}
		}
	}
	if !ok {
		return nil, fmt.Errorf("%w: signing key %q is not trusted", ErrLeaseRejected, l.KID)
	}
	if !ed25519.Verify(key, payload, sig) {
		return nil, fmt.Errorf("%w: signature does not verify", ErrLeaseRejected)
	}
	if l.Contract != buildinfo.ContractVersion {
		return nil, fmt.Errorf("%w: lease contract %d, this binary speaks %d", ErrLeaseRejected, l.Contract, buildinfo.ContractVersion)
	}
	if subtleNotEqual(l.FP, fp) {
		return nil, fmt.Errorf("%w: lease is bound to another device", ErrLeaseRejected)
	}
	iat, err := time.Parse(time.RFC3339, l.IAT)
	if err != nil {
		return nil, fmt.Errorf("%w: iat is invalid", ErrLeaseRejected)
	}
	exp, err := time.Parse(time.RFC3339, l.EXP)
	if err != nil {
		return nil, fmt.Errorf("%w: exp is invalid", ErrLeaseRejected)
	}
	if iat.After(now.Add(5 * time.Minute)) {
		return nil, fmt.Errorf("%w: issued in the future; check clock sync (NTP)", ErrLeaseRejected)
	}
	if !exp.After(now) {
		return nil, fmt.Errorf("%w: lease expired %s; refresh with `codypaste lease refresh`", ErrLeaseRejected, humanAgo(now.Sub(exp)))
	}
	checkin, err := time.Parse(time.RFC3339, l.CHECKIN)
	if err != nil {
		return nil, fmt.Errorf("%w: checkin is invalid", ErrLeaseRejected)
	}
	grace := time.Duration(l.GRACE) * time.Second
	if l.GRACE <= 0 {
		grace = 7 * 24 * time.Hour
	}
	if now.After(checkin.Add(grace)) {
		return nil, fmt.Errorf("%w: offline grace over; the lease must be renewed online", ErrLeaseRejected)
	}
	if exp.Sub(iat) > 8*time.Hour+time.Minute {
		return nil, fmt.Errorf("%w: lease TTL exceeds the 8h maximum", ErrLeaseRejected)
	}
	if l.Plan == "" {
		return nil, fmt.Errorf("%w: lease names no plan", ErrLeaseRejected)
	}
	return &l, nil
}

// Entitlements renders the lease as the plan snapshot it authorizes.
func (l *PlanLease) Entitlements() Entitlements {
	e := Entitlements{
		Plan:      l.Plan,
		Source:    "lease",
		FetchedAt: time.Now().UTC(),
		ExpiresAt: mustParseTime(l.EXP),
		Limits:    l.Limits,
		Features:  l.Features,
	}
	if e.Features == nil {
		e.Features = map[string]bool{}
	}
	if e.Limits.Snapshots == 0 {
		e.Limits.Snapshots = 5
	}
	if e.Limits.HistoryDays == 0 {
		e.Limits.HistoryDays = 7
	}
	return e
}

// ClockGuard persists the newest wall-clock time the process has ever seen.
// A lease check that lands more than a day behind the watermark means the
// system clock was rolled back, and paid features stop until the next online
// check.
type ClockGuard struct {
	Path string
}

// Saw records now when it is newer than the watermark.
func (g *ClockGuard) Saw(now time.Time) {
	raw, _ := os.ReadFile(g.Path)
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err == nil && last.After(now) {
		return
	}
	out := now.UTC().Format(time.RFC3339)
	_ = fsutil.WriteFileAtomic(g.Path, []byte(out+"\n"), 0o600)
}

// Suspect reports that now sits more than a day behind the watermark.
func (g *ClockGuard) Suspect(now time.Time) bool {
	raw, err := os.ReadFile(g.Path)
	if err != nil {
		return false
	}
	last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
	if err != nil {
		return false
	}
	return last.Sub(now) > 24*time.Hour
}

// LoadPlanLease reads and verifies the lease stored in dir. It is the
// offline-authoritative path: a valid lease unlocks its plan without any
// network call until exp, with the check-in window bounded by grace.
func LoadPlanLease(dir string, verifier *PlanVerifier, now time.Time) (*PlanLease, error) {
	if verifier == nil {
		return nil, errors.New("no plan verification keys configured")
	}
	token, err := os.ReadFile(filepath.Join(dir, LeaseFileName))
	if err != nil {
		return nil, err
	}
	fp, ferr := machineid.Fingerprint()
	if ferr != nil {
		fp = machineid.FingerprintOrHostname()
	}
	guard := ClockGuard{Path: filepath.Join(dir, ClockWatermarkFile)}
	if guard.Suspect(now) {
		return nil, fmt.Errorf("%w: the system clock is behind the last recorded time; fix the clock and refresh the lease", ErrLeaseRejected)
	}
	l, err := verifier.Verify(strings.TrimSpace(string(token)), fp, now)
	if err != nil {
		return nil, err
	}
	guard.Saw(now)
	return l, nil
}

// SavePlanLease stores a fresh lease token in dir.
func SavePlanLease(dir, token string) error {
	return fsutil.WriteFileAtomic(filepath.Join(dir, LeaseFileName), append([]byte(token), '\n'), 0o600)
}

// ProLeaseTemplate returns a fully-featured Pro lease for dir's device,
// starting now. The hosted API signs the real thing; tests and tooling use
// the same shape.
func ProLeaseTemplate(dir string, now time.Time, ttl time.Duration) (PlanLease, error) {
	fp, err := machineid.Fingerprint()
	if err != nil {
		fp = machineid.FingerprintOrHostname()
	}
	limits := Limits{
		Projects:          -1,
		FilesPerProject:   200,
		BindFiles:         50,
		ConcurrentEditors: 50,
		HistoryDays:       90,
		Snapshots:         100,
		ConcurrentServes:  4,
		LeaseHours:        8,
		PeersPerServe:     50,
		Sandbox:           "container",
	}
	features := map[string]bool{
		"watch": true, "diff": true, "restore": true, "import": true,
		"sandbox": true, "guest_leases": false, "multi_site": false,
		"sso": false, "audit_export": false,
	}
	return PlanLease{
		V: 1, JTI: randomJTI(), ISS: "codypaste-api",
		Plan: "pro", FP: fp,
		IAT:     now.UTC().Format(time.RFC3339),
		EXP:     now.Add(ttl).UTC().Format(time.RFC3339),
		CHECKIN: now.UTC().Format(time.RFC3339),
		GRACE:   int((7 * 24 * time.Hour).Seconds()),
		Limits:  limits, Features: features,
		Contract: buildinfo.ContractVersion,
	}, nil
}

func randomJTI() string {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%x", buf[:])
}

// subtleNotEqual is a constant-time equality check for the device binding.
func subtleNotEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) != 1
}

func mustParseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

func humanAgo(d time.Duration) string {
	d = d.Round(time.Minute)
	if d < time.Hour {
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh%02dm ago", int(d.Hours()), int(d.Minutes())%60)
}

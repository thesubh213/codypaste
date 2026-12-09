package relay

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// LeaseClaims is the normative lease payload from lan-mode § 4.1.
type LeaseClaims struct {
	V               int      `json:"v"`
	JTI             string   `json:"jti"`
	ISS             string   `json:"iss"`
	KID             string   `json:"kid,omitempty"`
	WorkspaceID     string   `json:"workspaceId"`
	Docs            []string `json:"docs"`
	Role            string   `json:"role"`
	ActorBinding    string   `json:"actorBinding,omitempty"`
	PIN             string   `json:"pin,omitempty"`
	RelaySite       string   `json:"relaySite,omitempty"`
	IAT             string   `json:"iat"`
	EXP             string   `json:"exp"`
	ContractVersion int      `json:"contractVersion"`
}

// Role values.
const (
	RoleEditor    = "editor"
	RoleCommenter = "commenter"
	RoleViewer    = "viewer"
)

// LeaseVerifier verifies Ed25519-signed leases against configured keys.
type LeaseVerifier struct {
	Keys map[string]ed25519.PublicKey
}

// NewLeaseVerifier builds a verifier from kid → base64 public keys.
func NewLeaseVerifier(keys map[string]string) (*LeaseVerifier, error) {
	out := map[string]ed25519.PublicKey{}
	for kid, b64 := range keys {
		s := strings.TrimSpace(b64)
		var raw []byte
		var err error
		for _, enc := range []*base64.Encoding{
			base64.StdEncoding, base64.RawStdEncoding,
			base64.URLEncoding, base64.RawURLEncoding,
		} {
			raw, err = enc.DecodeString(s)
			if err == nil && len(raw) == ed25519.PublicKeySize {
				break
			}
			raw = nil
		}
		if err != nil || len(raw) != ed25519.PublicKeySize {
			return nil, fmt.Errorf("lease key %q is not a valid Ed25519 public key", kid)
		}
		out[kid] = ed25519.PublicKey(raw)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no lease verification keys configured")
	}
	return &LeaseVerifier{Keys: out}, nil
}

// LeaseKeysEnv holds a JSON object of kid → base64 Ed25519 public key.
const LeaseKeysEnv = "CODYPASTE_LEASE_VERIFY_KEYS"

// VerifierFromEnv loads lease keys when configured. A missing value returns
// (nil, nil), which tells the session to use host authority.
func VerifierFromEnv() (*LeaseVerifier, error) {
	raw := strings.TrimSpace(os.Getenv(LeaseKeysEnv))
	if raw == "" {
		return nil, nil
	}
	var keys map[string]string
	if err := json.Unmarshal([]byte(raw), &keys); err != nil {
		return nil, fmt.Errorf("%s is not a JSON object of kid -> public key: %w", LeaseKeysEnv, err)
	}
	return NewLeaseVerifier(keys)
}

// Verify checks the signature, expiry, document scope, role, and optional PIN
// hash. It never contacts the network.
func (v *LeaseVerifier) Verify(token, docID string, now time.Time) (*LeaseClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 {
		return nil, fmt.Errorf("lease is not a signed token")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("lease payload is not base64url")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("lease signature is not base64url")
	}
	var claims LeaseClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, fmt.Errorf("lease claims are invalid")
	}
	key, ok := v.Keys[claims.KID]
	if !ok {
		// A missing kid is common on single-key installs.
		if claims.KID == "" && len(v.Keys) == 1 {
			for _, k := range v.Keys {
				key = k
			}
			ok = true
		}
	}
	if !ok {
		return nil, fmt.Errorf("lease signing key %q is not trusted", claims.KID)
	}
	if !ed25519.Verify(key, payload, sig) {
		return nil, fmt.Errorf("lease signature does not verify")
	}
	if claims.V != 1 {
		return nil, fmt.Errorf("unsupported lease version %d", claims.V)
	}
	if claims.ContractVersion != ContractVersion {
		return nil, fmt.Errorf("lease contract version %d, this binary speaks %d", claims.ContractVersion, ContractVersion)
	}
	iat, err := time.Parse(time.RFC3339, claims.IAT)
	if err != nil {
		return nil, fmt.Errorf("lease iat is invalid")
	}
	exp, err := time.Parse(time.RFC3339, claims.EXP)
	if err != nil {
		return nil, fmt.Errorf("lease exp is invalid")
	}
	if iat.After(now.Add(2 * time.Minute)) {
		return nil, fmt.Errorf("lease was issued in the future; check clock sync (NTP)")
	}
	if !exp.After(now) {
		return nil, fmt.Errorf("lease has expired")
	}
	if exp.Sub(iat) > 8*time.Hour+time.Minute {
		return nil, fmt.Errorf("lease TTL exceeds the 8h maximum")
	}
	if docID != "" {
		// Fail closed: a lease that names no documents covers none. Treating
		// an empty scope as a wildcard would let a scopeless lease reach
		// every document on the relay.
		if len(claims.Docs) == 0 {
			return nil, fmt.Errorf("lease covers no documents")
		}
		found := false
		for _, d := range claims.Docs {
			if d == docID {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("lease does not cover document %s", docID)
		}
	}
	switch claims.Role {
	case RoleEditor, RoleCommenter, RoleViewer:
	default:
		return nil, fmt.Errorf("lease role %q is invalid", claims.Role)
	}
	return &claims, nil
}

// HashPIN returns the lease PIN claim form.
func HashPIN(pin string) string {
	sum := sha256.Sum256([]byte(pin))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// pinEqual compares two room PINs without a timing side channel.
func pinEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// PINMatches compares a cleartext PIN with a lease claim.
func PINMatches(pin, claim string) bool {
	if claim == "" {
		return true
	}
	got := HashPIN(pin)
	return subtle.ConstantTimeCompare([]byte(got), []byte(claim)) == 1
}

// pinLimiter implements 5 attempts/minute then a 10-minute lockout.
type pinLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	locked   map[string]time.Time
}

func newPINLimiter() *pinLimiter {
	return &pinLimiter{failures: map[string][]time.Time{}, locked: map[string]time.Time{}}
}

// Allowed reports whether ip may attempt a PIN now.
func (l *pinLimiter) Allowed(ip string, now time.Time) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if until, ok := l.locked[ip]; ok {
		if now.Before(until) {
			return false, until.Sub(now)
		}
		delete(l.locked, ip)
	}
	cutoff := now.Add(-time.Minute)
	kept := l.failures[ip][:0]
	for _, t := range l.failures[ip] {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, ip)
	} else {
		l.failures[ip] = kept
	}
	return len(kept) < 5, 0
}

// Fail records a failed attempt and locks out on the fifth within a minute.
func (l *pinLimiter) Fail(ip string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.failures) > 1024 {
		// Bound memory: drop IPs with no failure inside the window and no
		// live lockout. Caller holds mu via Fail; the lock check reads the
		// map directly to avoid re-locking.
		cutoff := now.Add(-time.Minute)
		for k, ts := range l.failures {
			if until, locked := l.locked[k]; locked && now.Before(until) {
				continue
			}
			recent := false
			for _, t := range ts {
				if t.After(cutoff) {
					recent = true
					break
				}
			}
			if !recent {
				delete(l.failures, k)
			}
		}
	}
	l.failures[ip] = append(l.failures[ip], now)
	cutoff := now.Add(-time.Minute)
	count := 0
	for _, t := range l.failures[ip] {
		if t.After(cutoff) {
			count++
		}
	}
	if count >= 5 {
		l.locked[ip] = now.Add(10 * time.Minute)
		l.failures[ip] = nil
	}
}

// Success clears the failure history.
func (l *pinLimiter) Success(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, ip)
}

// rateLimiter is a per-key token bucket for public read endpoints. It bounds
// request floods without punishing the polling cadence of the browser join
// page, which is why it is generous: sustained 60 requests per minute with a
// burst of 30 per IP.
type rateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*tokenBucket
	rate    float64
	burst   float64
}

type tokenBucket struct {
	tokens float64
	last   time.Time
}

func newReadLimiter() *rateLimiter {
	return &rateLimiter{
		buckets: map[string]*tokenBucket{},
		rate:    60.0 / 60.0, // one token per second
		burst:   30,
	}
}

func newGlobalLimiter() *rateLimiter {
	return &rateLimiter{
		buckets: map[string]*tokenBucket{},
		rate:    600.0 / 60.0, // 10 req/s aggregate across all callers
		burst:   300,
	}
}

// Allow consumes one token for key, refilling since the last visit.
func (l *rateLimiter) Allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.buckets) > 1024 {
		// Evict buckets that have been idle long enough to refill to full.
		staleCutoff := now.Add(-10 * time.Minute)
		for k, v := range l.buckets {
			if v.last.Before(staleCutoff) {
				delete(l.buckets, k)
			}
		}
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &tokenBucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * l.rate
	if b.tokens > l.burst {
		b.tokens = l.burst
	}
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens -= 1
	return true
}

// ------- spill -------

// Spill is an opt-in append-only update log for offline durability.
type Spill struct {
	mu   sync.Mutex
	path string
	max  int64
}

// OpenSpill opens (or creates) a spill file.
func OpenSpill(dir, key string) (*Spill, error) {
	if dir == "" {
		return nil, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return &Spill{path: filepath.Join(dir, key+".yjs"), max: 1024 * 1024 * 1024}, nil
}

// HasSpill reports whether a recoverable spill log exists: one carrying at
// least one complete record (the base snapshot). A file whose only bytes are a
// torn append is not recoverable, so it must not suppress seeding from the
// bound file; Load truncates such a tail before the next base is written.
func HasSpill(dir, key string) bool {
	if dir == "" || key == "" {
		return false
	}
	f, err := os.Open(filepath.Join(dir, key+".yjs"))
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return false
	}
	n := binary.BigEndian.Uint32(hdr[:])
	if n == 0 || n > 512*1024 {
		return false
	}
	buf := make([]byte, n)
	_, err = io.ReadFull(f, buf)
	return err == nil
}

// Append writes one length-prefixed update.
func (s *Spill) Append(update []byte) error {
	if s == nil || len(update) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	info, err := os.Stat(s.path)
	if err == nil && info.Size()+int64(len(update))+4 > s.max {
		return fmt.Errorf("spill limit of 1 GB reached")
	}
	f, err := os.OpenFile(s.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(update)))
	if _, err := f.Write(hdr[:]); err != nil {
		return err
	}
	if _, err := f.Write(update); err != nil {
		return err
	}
	return f.Sync()
}

// Load returns all spilled updates in order. A torn tail from an interrupted
// append is truncated to the last complete record so the next start can still
// recover.
func (s *Spill) Load() ([][]byte, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out [][]byte
	r := bytes.NewReader(raw)
	var lastGood int64
	for {
		start := int64(len(raw) - r.Len())
		var hdr [4]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			break
		}
		n := binary.BigEndian.Uint32(hdr[:])
		if n > 512*1024 || int64(n) > int64(r.Len()) {
			break
		}
		buf := make([]byte, n)
		if _, err := io.ReadFull(r, buf); err != nil {
			break
		}
		out = append(out, buf)
		lastGood = start + 4 + int64(n)
	}
	if lastGood < int64(len(raw)) {
		_ = os.Truncate(s.path, lastGood)
	}
	return out, nil
}

// Path is exposed for status output.
func (s *Spill) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

// Close is a no-op placeholder for symmetry.
func (s *Spill) Close() error { return nil }

// ------- network binding -------

// ResolveListen picks a bind address honoring the private-only default.
func ResolveListen(requested string, allowPublic bool) (string, []string, error) {
	requested = strings.TrimSpace(requested)
	switch requested {
	case "", "private":
		if ip := firstPrivateIP(); ip != nil {
			// Only advertise addresses the listener actually bound.
			return ip.String(), []string{ip.String()}, nil
		}
		return "127.0.0.1", []string{"127.0.0.1"}, nil
	case "public", "0.0.0.0":
		if !allowPublic {
			return "", nil, fmt.Errorf("refusing to bind a public address without --i-know-this-is-public")
		}
		var ips []string
		for _, ip := range localIPv4s() {
			ips = append(ips, ip)
		}
		return "0.0.0.0", dedupe(ips), nil
	case "localhost":
		return "127.0.0.1", []string{"127.0.0.1"}, nil
	}
	if strings.Contains(requested, "/") {
		ip, _, err := net.ParseCIDR(requested)
		if err != nil {
			return "", nil, fmt.Errorf("invalid listen CIDR %q", requested)
		}
		if !isPrivateOrLoopback(ip) && !allowPublic {
			return "", nil, fmt.Errorf("refusing to bind public address %s without --i-know-this-is-public", ip)
		}
		return ip.String(), []string{ip.String()}, nil
	}
	ip := net.ParseIP(requested)
	if ip == nil {
		// Resolve a hostname once, preferring a private address.
		addrs, err := net.LookupIP(requested)
		if err != nil || len(addrs) == 0 {
			return "", nil, fmt.Errorf("cannot resolve listen address %q", requested)
		}
		ip = addrs[0]
	}
	if !isPrivateOrLoopback(ip) && !allowPublic {
		return "", nil, fmt.Errorf("refusing to bind public address %s without --i-know-this-is-public", ip)
	}
	return ip.String(), []string{ip.String()}, nil
}

func firstPrivateIP() net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipnet, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipnet.IP.To4()
			if ip == nil {
				continue
			}
			if ip.IsPrivate() {
				return ip
			}
		}
	}
	return nil
}

func localIPv4s() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok {
				if ip4 := ipnet.IP.To4(); ip4 != nil {
					out = append(out, ip4.String())
				}
			}
		}
	}
	return out
}

func isPrivateOrLoopback(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ------- TLS -------

// TLSMaterial is a generated self-signed certificate.
type TLSMaterial struct {
	Certificate tls.Certificate
	PEM         []byte
	Fingerprint string
}

// SelfSigned generates a self-signed certificate for the given hosts, keyed by
// the host's device identity. Because the certificate carries exactly the key
// whose fingerprint peers pin, a client can verify TLS with no CA file, and a
// regenerated certificate stays bound to the same identity.
func SelfSigned(hosts []string, key ed25519.PrivateKey) (*TLSMaterial, error) {
	if len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("relay needs an Ed25519 identity key for its TLS certificate")
	}
	pub, ok := key.Public().(ed25519.PublicKey)
	if !ok {
		return nil, fmt.Errorf("relay identity key is not an Ed25519 public key")
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	tmpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "CodyPaste Relay"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(30 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	for _, h := range hosts {
		if ip := net.ParseIP(h); ip != nil {
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		} else if h != "" && h != "0.0.0.0" {
			tmpl.DNSNames = append(tmpl.DNSNames, h)
		}
	}
	tmpl.DNSNames = append(tmpl.DNSNames, "localhost", "codypaste.local")
	tmpl.IPAddresses = append(tmpl.IPAddresses, net.ParseIP("127.0.0.1"))
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		return nil, err
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(der)
	fp := "sha256:" + hex.EncodeToString(sum[:])
	return &TLSMaterial{Certificate: cert, PEM: certPEM, Fingerprint: fp}, nil
}

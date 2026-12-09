package entitlements

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
)

// FP is a placeholder device fingerprint for tests that do not care about the
// binding; the real fingerprint comes from the machineid package.
func FP(dir string) string {
	l, _ := ProLeaseTemplate(dir, time.Now(), time.Hour)
	return l.FP
}

// fp is shorthand for the fixture's own device fingerprint.
func (f *leaseFixture) FP() string {
	return FP(f.dir)
}

type leaseFixture struct {
	verifier *PlanVerifier
	priv     ed25519.PrivateKey
	kid      string
	pub      string
	dir      string
	now      time.Time
}

func newLeaseFixture(t *testing.T) *leaseFixture {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := "k1"
	verifier, err := NewPlanVerifier(map[string]string{kid: base64.StdEncoding.EncodeToString(pub)})
	if err != nil {
		t.Fatal(err)
	}
	return &leaseFixture{
		verifier: verifier, priv: priv, kid: kid,
		pub: base64.StdEncoding.EncodeToString(pub),
		dir: t.TempDir(), now: time.Now(),
	}
}

func (f *leaseFixture) sign(t *testing.T, mutate func(*PlanLease)) string {
	t.Helper()
	l, err := ProLeaseTemplate(f.dir, f.now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&l)
	}
	token, err := SignPlanLease(f.priv, f.kid, l)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestValidLeaseVerifiesAndUnlocks(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	l, err := f.verifier.Verify(token, f.FP(), f.now)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if l.Plan != "pro" || !l.Entitlements().Feature("diff") {
		t.Fatalf("lease = plan %q features %+v", l.Plan, l.Features)
	}
	if e := l.Entitlements(); e.Source != "lease" {
		t.Fatalf("source = %q", e.Source)
	}
}

func TestLeaseDeviceBinding(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	l, err := ProLeaseTemplate(f.dir, f.now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.verifier.Verify(token, l.FP+"-other", f.now); err == nil {
		t.Fatal("a lease from another device must be refused")
	}
	if _, err := f.verifier.Verify(token, l.FP, f.now); err != nil {
		t.Fatalf("own device refused: %v", err)
	}
}

func TestLeaseExpiryAndFutureIAT(t *testing.T) {
	f := newLeaseFixture(t)
	expired := f.sign(t, func(l *PlanLease) {
		l.EXP = f.now.Add(-time.Minute).UTC().Format(time.RFC3339)
	})
	if _, err := f.verifier.Verify(expired, f.FP(), f.now); err == nil {
		t.Fatal("an expired lease must be refused")
	}
	future := f.sign(t, func(l *PlanLease) {
		l.IAT = f.now.Add(time.Hour).UTC().Format(time.RFC3339)
	})
	if _, err := f.verifier.Verify(future, f.FP(), f.now); err == nil {
		t.Fatal("a future-issued lease must be refused")
	}
}

func TestLeaseGraceWindow(t *testing.T) {
	f := newLeaseFixture(t)
	stale := f.sign(t, func(l *PlanLease) {
		l.CHECKIN = f.now.Add(-8 * 24 * time.Hour).UTC().Format(time.RFC3339)
		l.GRACE = int((7 * 24 * time.Hour).Seconds())
	})
	if _, err := f.verifier.Verify(stale, f.FP(), f.now); err == nil {
		t.Fatal("past the check-in deadline plus grace the lease must stop working")
	}
}

func TestLeaseSignatureTamperAndUnknownKey(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	parts := strings.Split(token, ".")
	badPayload, _ := base64.RawURLEncoding.DecodeString(parts[0])
	badPayload[0] ^= 0x01
	if _, err := f.verifier.Verify(
		base64.RawURLEncoding.EncodeToString(badPayload)+"."+parts[1], f.FP(), f.now); err == nil {
		t.Fatal("a modified payload must break the signature")
	}

	// A lease signed by a key we do not trust is refused.
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	l, err := ProLeaseTemplate(f.dir, f.now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := SignPlanLease(otherPriv, f.kid, l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.verifier.Verify(foreign, l.FP, f.now); err == nil {
		t.Fatal("a foreign signature must be refused")
	}
}

func TestLeaseContractVersion(t *testing.T) {
	f := newLeaseFixture(t)
	wrong := f.sign(t, func(l *PlanLease) { l.Contract = buildinfo.ContractVersion + 1 })
	if _, err := f.verifier.Verify(wrong, f.FP(), f.now); err == nil {
		t.Fatal("a lease for another contract must be refused")
	}
}

func TestVerifierFromEnvRejectsGarbage(t *testing.T) {
	t.Setenv(PlanVerifyKeysEnv, "{not json")
	if _, err := VerifierFromEnv(); err == nil {
		t.Fatal("garbage keys JSON must be rejected")
	}
	t.Setenv(PlanVerifyKeysEnv, "")
	t.Setenv("CODYPASTE_PLAN_VERIFY_KEYS_DISABLED", "1")
	// Empty env with an empty publisher default must yield no verifier.
	DefaultPublisherKey = ""
	defer func() { DefaultPublisherKey = "" }()
	if v, err := VerifierFromEnv(); err != nil || v != nil {
		t.Fatalf("no keys configured: verifier = %+v err=%v", v, err)
	}
}

func TestStoredLeaseRoundTrip(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	if err := SavePlanLease(f.dir, token); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(f.dir, LeaseFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 && os.PathSeparator != '\\' {
		t.Fatalf("lease mode = %o", info.Mode().Perm())
	}
	l, err := LoadPlanLease(f.dir, f.verifier, f.now)
	if err != nil {
		t.Fatalf("stored lease refused: %v", err)
	}
	if l.Plan != "pro" {
		t.Fatalf("plan = %q", l.Plan)
	}
	// The clock watermark was written by the successful check.
	if _, err := os.Stat(filepath.Join(f.dir, ClockWatermarkFile)); err != nil {
		t.Fatalf("clock watermark missing: %v", err)
	}
}

func TestClockRollbackRefusesLease(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	if err := SavePlanLease(f.dir, token); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlanLease(f.dir, f.verifier, f.now); err != nil {
		t.Fatalf("first check: %v", err)
	}
	// The clock jumps backwards by two days: the lease stops working.
	if _, err := LoadPlanLease(f.dir, f.verifier, f.now.Add(-48*time.Hour)); err == nil {
		t.Fatal("a rolled-back clock must stop the lease")
	}
}

func TestNoVerifierConfiguredMeansNoLease(t *testing.T) {
	f := newLeaseFixture(t)
	token := f.sign(t, nil)
	if err := SavePlanLease(f.dir, token); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlanLease(f.dir, nil, f.now); err == nil {
		t.Fatal("a lease without trusted keys must not verify")
	}
}

func TestKeyJSONRoundTrip(t *testing.T) {
	f := newLeaseFixture(t)
	raw, err := json.Marshal(map[string]string{f.kid: f.pub})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(PlanVerifyKeysEnv, string(raw))
	v, err := VerifierFromEnv()
	if err != nil || v == nil {
		t.Fatalf("verifier = %+v err=%v", v, err)
	}
	token := f.sign(t, nil)
	l, err := ProLeaseTemplate(f.dir, f.now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(token, l.FP, f.now); err != nil {
		t.Fatalf("env-loaded verifier refused a valid lease: %v", err)
	}
}

func TestDefaultPublisherKeyMatchesDerivedKID(t *testing.T) {
	t.Setenv(PlanVerifyKeysEnv, "")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	old := DefaultPublisherKey
	t.Cleanup(func() { DefaultPublisherKey = old })
	DefaultPublisherKey = base64.StdEncoding.EncodeToString(pub)

	v, err := VerifierFromEnv()
	if err != nil || v == nil {
		t.Fatalf("VerifierFromEnv = %+v err=%v", v, err)
	}
	dir := t.TempDir()
	now := time.Now()
	l, err := ProLeaseTemplate(dir, now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, err := SignPlanLease(priv, DerivedKeyID(pub), l)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := v.Verify(token, l.FP, now); err != nil {
		t.Fatalf("compiled-in DefaultPublisherKey did not match DerivedKeyID: %v", err)
	}
}

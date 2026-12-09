package entitlements

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func TestFreeDefaultsDenyUnknownFeatures(t *testing.T) {
	e := Free()
	if e.Feature("nonexistent_feature") {
		t.Fatal("an unknown feature must deny")
	}
	if e.Feature("watch") || e.Feature("diff") {
		t.Fatal("free must not have Pro features")
	}
	if err := e.Require("diff"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected exit 9, got %d", exitcode.CodeOf(err))
	}
	ce, ok := exitcode.As(e.Require("restore"))
	if !ok || !ce.Premium || ce.UpgradeURL != exitcode.UpgradeURL {
		t.Fatalf("paywall error = %+v", ce)
	}
	if err := e.Require("export"); err != nil {
		t.Fatal("export must never be gated in this model")
	}
}

func TestSnapshotAllowance(t *testing.T) {
	e := Free()
	for i := 0; i < 5; i++ {
		if err := e.SnapshotCheck(i); err != nil {
			t.Fatalf("snapshot %d should be allowed on free: %v", i, err)
		}
	}
	if err := e.SnapshotCheck(5); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatal("the sixth snapshot must be a paywall")
	}
}

func TestLeaseAndPeerClamps(t *testing.T) {
	e := Free()
	if e.LeaseHours() != 4 {
		t.Fatalf("lease = %d", e.LeaseHours())
	}
	if e.PeersPerServe() != 25 {
		t.Fatalf("peers = %d", e.PeersPerServe())
	}
}

func TestCacheRoundTripIsDisplayOnly(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, time.Minute)
	pro := Free()
	pro.Plan = "pro"
	pro.Limits.Snapshots = 100
	pro.Features["diff"] = true
	if err := m.Save(&pro); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, "entitlements.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 && os.PathSeparator != '\\' {
		t.Fatalf("cache mode = %o", info.Mode().Perm())
	}

	// The cache loads for display, flagged as a cache source.
	m2 := NewManager(dir, time.Minute)
	got, err := m2.LoadCached()
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan != "pro" || !got.Feature("diff") || got.Source != "cache" {
		t.Fatalf("cache = %+v", got)
	}

	// A hand-edited cache can never unlock a gated feature: Require consults
	// only authoritative sources (live server or signed lease).
	m2.cached = nil
	if err := m2.Require(context.Background(), "diff"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("a cache-only plan must not unlock Pro: got %d", exitcode.CodeOf(err))
	}
	if err := m2.Require(context.Background(), "watch"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("a cache-only plan must not unlock watch: got %d", exitcode.CodeOf(err))
	}
	// The same is true with a fresh fetcher absent: Current falls to lease-or-free.
	if got := m2.Current(context.Background()); got.Plan != "free" || got.Source != "default" {
		t.Fatalf("current without authority = %+v", got)
	}
}

func TestServerValueBeatsCache(t *testing.T) {
	dir := t.TempDir()
	m := NewManager(dir, time.Minute)
	pro := Free()
	pro.Plan = "pro"
	pro.Features["diff"] = true
	if err := m.Save(&pro); err != nil {
		t.Fatal(err)
	}
	m.cached = nil
	server := Free()
	server.Plan = "free"
	m.Fetcher = func(ctx context.Context) (*Entitlements, error) { return &server, nil }
	if got := m.Current(context.Background()); got.Plan != "free" {
		t.Fatalf("plan = %q", got.Plan)
	}
}

func TestPublicShapeMatchesSpec(t *testing.T) {
	pub := Free().Public()
	for _, key := range []string{"plan", "source", "limits", "features"} {
		if _, ok := pub[key]; !ok {
			t.Fatalf("missing %q in %+v", key, pub)
		}
	}
	limits := pub["limits"].(map[string]any)
	for _, key := range []string{"bind_files", "historyDays", "snapshots", "concurrent_serves", "leaseHours", "sandbox"} {
		if _, ok := limits[key]; !ok {
			t.Fatalf("missing limits.%q", key)
		}
	}
	if limits["bind_files"] != 1 {
		t.Fatalf("free bind_files = %v", limits["bind_files"])
	}
}

// A valid stored lease is the offline-authoritative path: it unlocks gated
// features through the manager without any network fetch.
func TestManagerGrantsViaLease(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := "k1"
	t.Setenv(PlanVerifyKeysEnv, fmt.Sprintf(`{%q:%q}`, kid, base64.StdEncoding.EncodeToString(pub)))
	dir := t.TempDir()
	m := NewManager(dir, time.Minute)
	l, err := ProLeaseTemplate(dir, time.Now(), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	token, err := SignPlanLease(priv, kid, l)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SaveLease(token); err != nil {
		t.Fatal(err)
	}
	// No fetcher at all: pure offline.
	if e, lerr := m.LoadLease(); lerr != nil || e.Plan != "pro" || !e.Feature("restore") {
		t.Fatalf("lease plan = %+v err=%v", e, lerr)
	}
	if err := m.Require(context.Background(), "import"); err != nil {
		t.Fatalf("lease must unlock import offline: %v", err)
	}
	if got := m.Local(); got.Plan != "pro" || got.Source != "lease" {
		t.Fatalf("local plan = %+v", got)
	}
	// An expired lease falls back to free.
	expired, err := ProLeaseTemplate(dir, time.Now().Add(-9*time.Hour), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	expToken, err := SignPlanLease(priv, kid, expired)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.SaveLease(expToken); err != nil {
		t.Fatal(err)
	}
	if err := m.Require(context.Background(), "import"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("an expired lease must fail closed: got %d (%v)", exitcode.CodeOf(err), err)
	}
}

func TestManagerAutoRefreshesLeaseNearExpiryAndPastCheckin(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := DerivedKeyID(pub)
	t.Setenv(PlanVerifyKeysEnv, fmt.Sprintf(`{%q:%q}`, kid, base64.StdEncoding.EncodeToString(pub)))
	dir := t.TempDir()
	now := time.Now().UTC()

	// Seed a lease that has 30 minutes left (within the 1h refresh window).
	nearExp, err := ProLeaseTemplate(dir, now.Add(-7*time.Hour-30*time.Minute), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	nearToken, err := SignPlanLease(priv, kid, nearExp)
	if err != nil {
		t.Fatal(err)
	}
	if err := SavePlanLease(dir, nearToken); err != nil {
		t.Fatal(err)
	}

	fresh, err := ProLeaseTemplate(dir, now, 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	freshToken, err := SignPlanLease(priv, kid, fresh)
	if err != nil {
		t.Fatal(err)
	}

	m := NewManager(dir, time.Minute)
	m.now = func() time.Time { return now }
	calls := 0
	m.LeaseFetcher = func(ctx context.Context) (string, error) {
		calls++
		return freshToken, nil
	}
	got := m.Current(context.Background())
	if calls != 1 || got.Plan != "pro" || got.Source != "lease" {
		t.Fatalf("near-expiry refresh: calls=%d got=%+v", calls, got)
	}
	if got.ExpiresAt.Sub(now) < 7*time.Hour {
		t.Fatalf("stored lease was not refreshed: exp=%v", got.ExpiresAt)
	}

	// Past check-in (within grace) also triggers a refresh on Current().
	m2 := NewManager(dir, time.Minute)
	m2.now = func() time.Time { return now.Add(24 * time.Hour) }
	pastCheckin, err := ProLeaseTemplate(dir, now.Add(20*time.Hour), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	pastCheckin.CHECKIN = now.Add(22 * time.Hour).Format(time.RFC3339)
	pastToken, _ := SignPlanLease(priv, kid, pastCheckin)
	_ = SavePlanLease(dir, pastToken)

	renewed, _ := ProLeaseTemplate(dir, now.Add(24*time.Hour), 8*time.Hour)
	renewedToken, _ := SignPlanLease(priv, kid, renewed)
	calls2 := 0
	m2.LeaseFetcher = func(ctx context.Context) (string, error) {
		calls2++
		return renewedToken, nil
	}
	got2 := m2.Current(context.Background())
	if calls2 != 1 || got2.ExpiresAt.Sub(now) < 30*time.Hour {
		t.Fatalf("past-checkin refresh: calls=%d exp=%v", calls2, got2.ExpiresAt)
	}

	// Offline failure leaves the still-valid lease intact (does not overwrite).
	m3 := NewManager(dir, time.Minute)
	m3.now = func() time.Time { return now.Add(24 * time.Hour) }
	m3.LeaseFetcher = func(ctx context.Context) (string, error) {
		return "", fmt.Errorf("offline")
	}
	if got3 := m3.Current(context.Background()); got3.Plan != "pro" || got3.Source != "lease" {
		t.Fatalf("offline fallback should keep valid lease: %+v", got3)
	}
}

func TestPlansGoldenFileMatchesCLI(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "plans.json"))
	if err != nil {
		t.Fatal(err)
	}
	var golden map[string]struct {
		Limits   Limits          `json:"limits"`
		Features map[string]bool `json:"features"`
	}
	if err := json.Unmarshal(raw, &golden); err != nil {
		t.Fatal(err)
	}
	free := Free()
	pro, err := ProLeaseTemplate(t.TempDir(), time.Now(), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]struct {
		limits   Limits
		features map[string]bool
	}{
		"free": {free.Limits, free.Features},
		"pro":  {pro.Limits, pro.Features},
	} {
		got, ok := golden[name]
		if !ok {
			t.Fatalf("golden missing %q", name)
		}
		if got.Limits != want.limits {
			t.Fatalf("%s limits drift: golden=%+v cli=%+v", name, got.Limits, want.limits)
		}
		if !reflect.DeepEqual(got.Features, want.features) {
			t.Fatalf("%s features drift: golden=%+v cli=%+v", name, got.Features, want.features)
		}
	}
}

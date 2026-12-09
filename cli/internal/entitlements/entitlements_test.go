package entitlements

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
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

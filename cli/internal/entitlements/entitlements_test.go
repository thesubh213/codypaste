package entitlements

import (
	"context"
	"encoding/json"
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

func TestCacheRoundTripAndStaleness(t *testing.T) {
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

	m2 := NewManager(dir, time.Minute)
	got, err := m2.LoadCached()
	if err != nil {
		t.Fatal(err)
	}
	if got.Plan != "pro" || !got.Feature("diff") || got.Source != "cache" {
		t.Fatalf("cache = %+v", got)
	}

	// Rewrite the cache with a 25h-old timestamp: it must go stale.
	got.FetchedAt = time.Now().Add(-25 * time.Hour)
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "entitlements.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	m3 := NewManager(dir, time.Minute)
	stale, err := m3.LoadCached()
	if err != nil {
		t.Fatal(err)
	}
	if !stale.Stale {
		t.Fatal("a 25h-old cache must be stale")
	}
	// Gated actions fail closed when the cache is stale.
	m3.cached = stale
	if err := m3.Require(context.Background(), "diff"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected exit 9 on a stale cache, got %d", exitcode.CodeOf(err))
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

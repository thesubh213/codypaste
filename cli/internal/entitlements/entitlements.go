// Package entitlements implements the CLI's advisory plan checks. The server is
// always the authority; this package exists to fail early with a good message.
package entitlements

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

// Limits mirror the server's limits object. Null means unlimited, represented
// with -1 internally.
type Limits struct {
	Projects          int    `json:"projects"`
	FilesPerProject   int    `json:"files_per_project"`
	BindFiles         int    `json:"bind_files"`
	ConcurrentEditors int    `json:"concurrent_editors"`
	HistoryDays       int    `json:"history_days"`
	Snapshots         int    `json:"snapshots"`
	ConcurrentServes  int    `json:"concurrent_serves"`
	LeaseHours        int    `json:"lease_hours"`
	PeersPerServe     int    `json:"peers_per_serve"`
	Sandbox           string `json:"sandbox"`
}

// Entitlements is the plan snapshot shared with the web app.
type Entitlements struct {
	Plan      string          `json:"plan"`
	Source    string          `json:"source"`
	FetchedAt time.Time       `json:"fetchedAt"`
	ExpiresAt time.Time       `json:"expiresAt,omitempty"`
	Limits    Limits          `json:"limits"`
	Features  map[string]bool `json:"features"`

	// Stale marks a cache older than 24 h; gated actions fail closed.
	Stale bool `json:"stale,omitempty"`
}

// Free is the local default used before any server response.
func Free() Entitlements {
	return Entitlements{
		Plan:      "free",
		Source:    "default",
		FetchedAt: time.Now().UTC(),
		Limits: Limits{
			Projects:          5,
			FilesPerProject:   20,
			BindFiles:         1,
			ConcurrentEditors: 10,
			HistoryDays:       7,
			Snapshots:         5,
			ConcurrentServes:  1,
			LeaseHours:        4,
			PeersPerServe:     25,
			Sandbox:           "wasm",
		},
		Features: map[string]bool{
			"watch": false, "diff": false, "restore": false, "import": false,
			"sandbox": false, "guest_leases": false, "multi_site": false,
			"sso": false, "audit_export": false,
		},
	}
}

// Feature reports whether f is enabled. Unknown features deny.
func (e Entitlements) Feature(f string) bool {
	if e.Features == nil {
		return false
	}
	v, ok := e.Features[f]
	return ok && v
}

// FeatureLabel is the user-facing name for a gated feature.
func FeatureLabel(f string) string {
	switch f {
	case "watch":
		return "watch (multi-file binding)"
	case "diff":
		return "diff"
	case "restore":
		return "restore"
	case "import":
		return "import"
	case "sandbox":
		return "sandbox execution"
	}
	return f
}

// neverGated are the commitments from entitlements § 6: these must never be
// blocked, on any plan, at any cache age.
var neverGated = map[string]bool{
	"export":        true,
	"accessibility": true,
	"security":      true,
	"local_run":     true,
	"history":       true,
	"delete":        true,
}

// Require returns a premium error when f is not enabled. The staleness check
// runs first: a cached plan older than 24h fails closed even when it claimed
// the feature, because the server is the authority and the cache is expired.
func (e Entitlements) Require(f string) error {
	if neverGated[f] {
		return nil
	}
	if e.Stale {
		return exitcode.Premiumf("%s needs a current entitlement check, but the cached plan is older than 24h; connect and retry", FeatureLabel(f))
	}
	if e.Feature(f) {
		return nil
	}
	return exitcode.Premiumf("%s is a Pro feature", FeatureLabel(f))
}

// SnapshotCheck verifies that another snapshot fits the plan.
func (e Entitlements) SnapshotCheck(existing int) error {
	limit := e.Limits.Snapshots
	if limit < 0 {
		return nil
	}
	if limit == 0 {
		return exitcode.Premiumf("snapshots are a Pro feature")
	}
	if existing >= limit {
		return exitcode.Premiumf("snapshots are a Pro feature · this session's %d free snapshots are full", limit)
	}
	return nil
}

// LeaseHours returns the effective lease duration.
func (e Entitlements) LeaseHours() int {
	if e.Limits.LeaseHours <= 0 {
		return 4
	}
	return e.Limits.LeaseHours
}

// PeersPerServe returns the effective peer cap.
func (e Entitlements) PeersPerServe() int {
	if e.Limits.PeersPerServe <= 0 {
		return 25
	}
	return e.Limits.PeersPerServe
}

// Public is the shape emitted by `status --json`.
func (e Entitlements) Public() map[string]any {
	limits := map[string]any{
		"bind_files":        e.Limits.BindFiles,
		"historyDays":       e.Limits.HistoryDays,
		"snapshots":         e.Limits.Snapshots,
		"concurrent_serves": e.Limits.ConcurrentServes,
		"leaseHours":        e.LeaseHours(),
		"peersPerServe":     e.PeersPerServe(),
		"sandbox":           e.Limits.Sandbox,
	}
	features := map[string]bool{}
	for _, k := range []string{"watch", "diff", "restore", "import", "sandbox", "guest_leases", "multi_site", "sso", "audit_export"} {
		features[k] = e.Feature(k)
	}
	out := map[string]any{
		"plan":     e.Plan,
		"source":   e.Source,
		"features": features,
		"limits":   limits,
	}
	if !e.FetchedAt.IsZero() {
		out["fetchedAt"] = e.FetchedAt.UTC().Format(time.RFC3339)
	}
	if e.Stale {
		out["stale"] = true
	}
	return out
}

// Manager loads, caches, and refreshes entitlements.
type Manager struct {
	Path string
	TTL  time.Duration
	// Fetcher is supplied by the cloud client. It may be nil offline.
	Fetcher func(context.Context) (*Entitlements, error)

	cached *Entitlements
}

// NewManager builds a manager rooted at dir.
func NewManager(dir string, ttl time.Duration) *Manager {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &Manager{Path: filepath.Join(dir, "entitlements.json"), TTL: ttl}
}

// LoadCached reads the cache, marking entries older than 24 h stale.
func (m *Manager) LoadCached() (*Entitlements, error) {
	if m.cached != nil {
		return m.cached, nil
	}
	raw, err := os.ReadFile(m.Path)
	if err != nil {
		if os.IsNotExist(err) {
			free := Free()
			return &free, nil
		}
		return nil, err
	}
	var e Entitlements
	if err := json.Unmarshal(raw, &e); err != nil {
		return nil, fmt.Errorf("entitlements cache is corrupt: %w", err)
	}
	if e.Features == nil {
		e.Features = map[string]bool{}
	}
	if e.Plan == "" {
		e.Plan = "free"
	}
	e.Source = "cache"
	if time.Since(e.FetchedAt) > 24*time.Hour {
		e.Stale = true
	}
	m.cached = &e
	return &e, nil
}

// Save writes the cache with 0600 permissions.
func (m *Manager) Save(e *Entitlements) error {
	if e == nil {
		return nil
	}
	e.Source = "server"
	e.Stale = false
	raw, err := json.MarshalIndent(e, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(m.Path, append(raw, '\n'), 0o600); err != nil {
		return err
	}
	m.cached = e
	return nil
}

// Current returns the server value when fresh enough, else the cache. A failed
// fetch is not fatal for non-gated work.
func (m *Manager) Current(ctx context.Context) Entitlements {
	if m.cached != nil && time.Since(m.cached.FetchedAt) < m.TTL && !m.cached.Stale {
		return *m.cached
	}
	if m.Fetcher != nil && ctx != nil {
		if e, err := m.Fetcher(ctx); err == nil && e != nil {
			_ = m.Save(e)
			return *e
		}
	}
	if e, err := m.LoadCached(); err == nil {
		return *e
	}
	return Free()
}

// Require is a convenience wrapper for a single feature check.
func (m *Manager) Require(ctx context.Context, feature string) error {
	e := m.Current(ctx)
	return e.Require(feature)
}

// SnapshotCheck checks the plan's named-snapshot allowance.
func (m *Manager) SnapshotCheck(ctx context.Context, existing int) error {
	e := m.Current(ctx)
	return e.SnapshotCheck(existing)
}

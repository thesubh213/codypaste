// Package server implements the CodyPaste hosted API: the authority for
// identity, plans, and lease signing, and the only place a paid feature can be
// granted. The plan table below is the single source (FR-GATE-12): the CLI's
// entitlements and the marketing site mirror it, never the other way around.
package server

import (
	"time"
)

// Limits mirrors cli/internal/entitlements Limits. Null means unlimited,
// represented with -1.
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

// Feature set: every known feature, always serialized so the CLI never sees a
// nil map.
var featureOrder = []string{
	"watch", "diff", "restore", "import", "sandbox",
	"guest_leases", "multi_site", "sso", "audit_export",
}

// neverGated are the contractual commitments from entitlements § 6: the server
// must always grant these, on every plan, at every cache age.
var neverGated = map[string]bool{
	"export": true, "accessibility": true, "security": true,
	"local_run": true, "history": true, "delete": true,
}

// Plan is one row of the canonical plan table.
type Plan struct {
	ID       string
	Name     string
	Limits   Limits
	Features map[string]bool

	// Price is USD/month; 0 means free. Prices are the placeholders from
	// docs/00-product/entitlements.md § 7 pending real pricing.
	PriceMonthly int
}

// Plans is the canonical table. It mirrors docs/00-product/entitlements.md § 3
// and web/src/data/plans.ts; changing it requires an ADR.
var Plans = map[string]Plan{
	"free": {
		ID: "free", Name: "Free",
		PriceMonthly: 0,
		Limits: Limits{
			Projects: 5, FilesPerProject: 20, BindFiles: 1,
			ConcurrentEditors: 10, HistoryDays: 7, Snapshots: 5,
			ConcurrentServes: 1, LeaseHours: 4, PeersPerServe: 25,
			Sandbox: "wasm",
		},
		Features: map[string]bool{
			"watch": false, "diff": false, "restore": false, "import": false,
			"sandbox": false, "guest_leases": false, "multi_site": false,
			"sso": false, "audit_export": false,
		},
	},
	"pro": {
		ID: "pro", Name: "Pro",
		PriceMonthly: 9,
		Limits: Limits{
			Projects: -1, FilesPerProject: 200, BindFiles: 50,
			ConcurrentEditors: 50, HistoryDays: 90, Snapshots: 100,
			ConcurrentServes: 4, LeaseHours: 8, PeersPerServe: 50,
			Sandbox: "container",
		},
		Features: map[string]bool{
			"watch": true, "diff": true, "restore": true, "import": true,
			"sandbox": true, "guest_leases": false, "multi_site": false,
			"sso": false, "audit_export": false,
		},
	},
	"team": {
		ID: "team", Name: "Team",
		PriceMonthly: 24,
		Limits: Limits{
			Projects: -1, FilesPerProject: 500, BindFiles: 50,
			ConcurrentEditors: 100, HistoryDays: 365, Snapshots: -1,
			ConcurrentServes: 8, LeaseHours: 8, PeersPerServe: 50,
			Sandbox: "container",
		},
		Features: map[string]bool{
			"watch": true, "diff": true, "restore": true, "import": true,
			"sandbox": true, "guest_leases": true, "multi_site": true,
			"sso": true, "audit_export": true,
		},
	},
}

// Entitlements is the /v1/me payload shape the CLI parses.
type Entitlements struct {
	Plan      string          `json:"plan"`
	Source    string          `json:"source"`
	FetchedAt time.Time       `json:"fetchedAt"`
	ExpiresAt time.Time       `json:"expiresAt,omitempty"`
	Limits    Limits          `json:"limits"`
	Features  map[string]bool `json:"features"`
	Stale     bool            `json:"stale,omitempty"`
}

// EntitlementsFor renders the plan as the snapshot the CLI stores.
func EntitlementsFor(planID string, now time.Time, expires time.Time) Entitlements {
	p, ok := Plans[planID]
	if !ok {
		p = Plans["free"]
	}
	features := map[string]bool{}
	for _, f := range featureOrder {
		features[f] = p.Features[f]
	}
	e := Entitlements{
		Plan: p.ID, Source: "server", FetchedAt: now.UTC(),
		Limits: p.Limits, Features: features,
	}
	if !expires.IsZero() {
		e.ExpiresAt = expires.UTC()
	}
	return e
}

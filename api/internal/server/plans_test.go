package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// FR-GATE-12: API plan limits and features must stay identical to the CLI's
// golden entitlement snapshot. Any divergence fails CI immediately.
func TestPlansMatchCLIGolden(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "cli", "internal", "entitlements", "testdata", "plans.json"))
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
	for _, id := range []string{"free", "pro"} {
		g, ok := golden[id]
		if !ok {
			t.Fatalf("golden missing plan %q", id)
		}
		p, ok := Plans[id]
		if !ok {
			t.Fatalf("server missing plan %q", id)
		}
		if g.Limits != p.Limits {
			t.Fatalf("FR-GATE-12 drift on %s limits:\n  golden: %+v\n  server: %+v", id, g.Limits, p.Limits)
		}
		if !reflect.DeepEqual(g.Features, p.Features) {
			t.Fatalf("FR-GATE-12 drift on %s features:\n  golden: %+v\n  server: %+v", id, g.Features, p.Features)
		}
	}
}


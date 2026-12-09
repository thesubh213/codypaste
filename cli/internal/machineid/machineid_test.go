package machineid

import (
	"strings"
	"testing"
)

// The fingerprint is stable across calls and never carries the raw
// identifier.
func TestFingerprintStableAndOpaque(t *testing.T) {
	fp, err := Fingerprint()
	if err != nil {
		// No OS machine id on this platform: the hostname fallback must still
		// be stable and opaque.
		fp = FingerprintOrHostname()
	}
	if !strings.HasPrefix(fp, "fp1:") || len(fp) != len("fp1:")+64 {
		t.Fatalf("fingerprint shape = %q", fp)
	}
	again, err := Fingerprint()
	if err != nil {
		again = FingerprintOrHostname()
	}
	if again != fp {
		t.Fatalf("fingerprint changed: %q vs %q", again, fp)
	}
	if strings.Contains(strings.ToLower(fp), "machineguid") || strings.Contains(fp, "-") {
		// A raw GUID carries dashes; the hex digest cannot.
		t.Fatalf("fingerprint leaks raw material: %q", fp)
	}
}

func TestFallbackUsesHostname(t *testing.T) {
	fp := FingerprintOrHostname()
	if !strings.HasPrefix(fp, "fp1:") {
		t.Fatalf("fallback shape = %q", fp)
	}
	if again := FingerprintOrHostname(); again != fp {
		t.Fatal("fallback fingerprint is not stable")
	}
}

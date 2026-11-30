package exitcode

import (
	"errors"
	"testing"
)

func TestStableCodes(t *testing.T) {
	want := map[int]string{
		0:  "OK",
		1:  "Generic",
		2:  "Usage",
		3:  "Auth",
		4:  "Network",
		5:  "Refused",
		6:  "NotFound",
		7:  "Constraint",
		8:  "Incompatible",
		9:  "Premium",
		10: "Pairing",
		11: "Lease",
	}
	got := map[int]string{
		OK: "OK", Generic: "Generic", Usage: "Usage", Auth: "Auth",
		Network: "Network", Refused: "Refused", NotFound: "NotFound",
		Constraint: "Constraint", Incompatible: "Incompatible",
		Premium: "Premium", Pairing: "Pairing", Lease: "Lease",
	}
	for code, name := range want {
		if got[code] != name {
			t.Fatalf("code %d should be %s, got %q", code, name, got[code])
		}
	}
}

func TestUpgradeURLUsesCanonicalDomain(t *testing.T) {
	if UpgradeURL != "https://codypaste.link/pricing" {
		t.Fatalf("UpgradeURL = %q", UpgradeURL)
	}
	if err := ValidateUpgradeURL(UpgradeURL); err != nil {
		t.Fatalf("ValidateUpgradeURL: %v", err)
	}
	ce := Premiumf("gated")
	if ce.UpgradeURL != "https://codypaste.link/pricing" {
		t.Fatalf("premium upgrade URL = %q", ce.UpgradeURL)
	}
}

func TestCodeOf(t *testing.T) {
	if CodeOf(nil) != OK {
		t.Fatal("nil must be OK")
	}
	if CodeOf(errors.New("boom")) != Generic {
		t.Fatal("plain error must be generic")
	}
	if CodeOf(Constraintf("too big")) != Constraint {
		t.Fatal("constraint mapping")
	}
	if CodeOf(Wrap(NotFound, errors.New("inner"), "missing")) != NotFound {
		t.Fatal("wrap mapping")
	}
}

func TestPremiumCarriesUpgradeURL(t *testing.T) {
	err := Premiumf("snapshots are a Pro feature")
	ce, ok := As(err)
	if !ok || !ce.Premium {
		t.Fatal("expected a premium error")
	}
	if ce.UpgradeURL == "" {
		t.Fatal("missing upgrade URL")
	}
	if ValidateUpgradeURL(ce.UpgradeURL) != nil {
		t.Fatalf("invalid upgrade URL %q", ce.UpgradeURL)
	}
	if CodeOf(err) == Generic {
		t.Fatal("premium must not be generic")
	}
}

func TestWithUpgrade(t *testing.T) {
	plain := New(Generic, "something")
	with := WithUpgrade(plain)
	ce, ok := As(with)
	if !ok || ce.UpgradeURL == "" {
		t.Fatal("expected an upgrade URL to be attached")
	}
}

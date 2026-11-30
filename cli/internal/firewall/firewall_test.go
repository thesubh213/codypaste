package firewall

import (
	"errors"
	"strings"
	"testing"
)

func TestParseMode(t *testing.T) {
	for _, in := range []string{"", "auto", "AUTO", " on ", "off"} {
		if _, err := ParseMode(in); err != nil {
			t.Errorf("ParseMode(%q) = %v", in, err)
		}
	}
	if _, err := ParseMode("yes"); err == nil {
		t.Fatal("expected an error for an unknown mode")
	}
}

func TestRuleName(t *testing.T) {
	if got := RuleName(7331); got != "CodyPaste TCP 7331" {
		t.Fatalf("RuleName = %q", got)
	}
}

func TestGuidanceMentionsPort(t *testing.T) {
	if !strings.Contains(Guidance(7444), "7444") {
		t.Fatalf("Guidance = %q", Guidance(7444))
	}
}

func TestEnsureOffNeverRuns(t *testing.T) {
	called := false
	old := runCommand
	runCommand = func(name string, args ...string) ([]byte, error) {
		called = true
		return nil, errors.New("should not run")
	}
	defer func() { runCommand = old }()
	res, err := EnsureTCP(7331, Off)
	if err != nil || called {
		t.Fatalf("EnsureTCP(off) = %+v, %v (called=%v)", res, err, called)
	}
	if res.Action != "skipped" {
		t.Fatalf("action = %q", res.Action)
	}
}

func TestEnsureAutoFallsBackToManualWithoutPrivilege(t *testing.T) {
	if isElevated() {
		t.Skip("running elevated; the manual path cannot be observed")
	}
	old := runCommand
	runCommand = func(name string, args ...string) ([]byte, error) {
		return []byte("No rules match the specified criteria."), errors.New("exit 1")
	}
	defer func() { runCommand = old }()
	res, err := EnsureTCP(7331, Auto)
	if err != nil {
		t.Fatalf("auto should not error: %v", err)
	}
	if res.Action != "manual" && res.Action != "unsupported" {
		t.Fatalf("action = %q", res.Action)
	}
	if res.Command == "" {
		t.Fatal("manual guidance should include a command")
	}
}

func TestEnsureOnFailsWithoutPrivilege(t *testing.T) {
	if isElevated() {
		t.Skip("running elevated")
	}
	old := runCommand
	runCommand = func(name string, args ...string) ([]byte, error) {
		return nil, errors.New("denied")
	}
	defer func() { runCommand = old }()
	if _, err := EnsureTCP(7331, On); err == nil {
		t.Fatal("on should fail when the rule cannot be added")
	}
}

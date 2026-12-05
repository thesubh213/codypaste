package output

import (
	"bytes"
	"strings"
	"testing"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func testOutput(json, quiet bool, color bool) (*Output, *bytes.Buffer, *bytes.Buffer) {
	var out, errBuf bytes.Buffer
	o := New(Options{JSON: json, Quiet: quiet, NoColor: !color, Out: &out, Err: &errBuf})
	return o, &out, &errBuf
}

func TestStatusLineClearsAndRedrawsAroundLines(t *testing.T) {
	o, out, _ := testOutput(false, false, true)
	o.TTY = true
	o.NoColor = false
	o.color = true
	if !o.EnableStatus() {
		t.Fatal("status should be enabled on a TTY")
	}
	o.SetStatus("  ✓ synced")
	if !strings.Contains(out.String(), "  ✓ synced") {
		t.Fatalf("status not drawn: %q", out.String())
	}
	before := out.Len()
	o.Human("hello")
	o.ClearStatus()
	written := out.String()[before:]
	if !strings.HasPrefix(written, clearLine) {
		t.Fatalf("a log line must clear the footer first: %q", written)
	}
	if !strings.Contains(written, "hello\n") {
		t.Fatalf("human line missing: %q", written)
	}
	if strings.Count(written, "✓ synced") != 1 {
		t.Fatalf("expected the footer to be redrawn exactly once: %q", written)
	}
	if !strings.HasSuffix(out.String(), clearLine) {
		t.Fatalf("ClearStatus did not erase the footer: %q", out.String())
	}
}

func TestStatusDisabledInJSONQuietAndNonTTY(t *testing.T) {
	o, _, _ := testOutput(true, false, true)
	o.TTY = true
	if o.EnableStatus() {
		t.Fatal("status must be off in JSON mode")
	}
	o2, _, _ := testOutput(false, true, true)
	o2.TTY = true
	if o2.EnableStatus() {
		t.Fatal("status must be off with --quiet")
	}
	o3, _, _ := testOutput(false, false, true)
	if o3.EnableStatus() {
		t.Fatal("status must be off when stdout is not a TTY")
	}
}

func TestHumanGoesToStderrInJSONMode(t *testing.T) {
	o, out, errBuf := testOutput(true, false, false)
	o.Event("x", map[string]any{"k": "v"})
	o.Human("note")
	if !strings.Contains(out.String(), `"event":"x"`) || !strings.Contains(out.String(), `"schema":1`) {
		t.Fatalf("stdout = %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "note") {
		t.Fatalf("human note should go to stderr in JSON mode: %q", errBuf.String())
	}
}

func TestQuietSuppressesInfoAndWarn(t *testing.T) {
	o, out, errBuf := testOutput(false, true, false)
	o.Info("info")
	o.Warn("warn")
	o.Verbosef("verbose")
	if out.Len() != 0 || errBuf.Len() != 0 {
		t.Fatalf("quiet output: out=%q err=%q", out.String(), errBuf.String())
	}
	o.Errorf("boom")
	if !strings.Contains(errBuf.String(), "boom") {
		t.Fatalf("errors must still print under --quiet: %q", errBuf.String())
	}
}

func TestPrintErrorJSONCarriesCodeAndPremium(t *testing.T) {
	o, out, errBuf := testOutput(true, false, false)
	code := o.PrintError(exitcode.Premiumf("pay up"))
	if code != exitcode.Premium {
		t.Fatalf("code = %d", code)
	}
	got := out.String()
	for _, want := range []string{`"code":9`, `"message":"pay up"`, `"premium":true`, exitcode.UpgradeURL} {
		if !strings.Contains(got, want) {
			t.Fatalf("JSON error missing %q: %s", want, got)
		}
	}
	if !strings.Contains(errBuf.String(), "pay up") {
		t.Fatalf("stderr missing the message: %s", errBuf.String())
	}
}

func TestNoColorDisablesStyling(t *testing.T) {
	o, _, _ := testOutput(false, false, false)
	if got := o.Bold("x"); got != "x" {
		t.Fatalf("Bold leaked ANSI: %q", got)
	}
}

func TestRedact(t *testing.T) {
	if Redact("") != "" || Redact("short") != "***" {
		t.Fatal("Redact short values")
	}
	got := Redact("0123456789abcdef")
	if strings.Contains(got, "6789abcd") {
		t.Fatalf("Redact leaked the middle: %q", got)
	}
}

func TestVisibleLenAndTruncate(t *testing.T) {
	cases := []struct {
		s    string
		want int
	}{
		{"", 0},
		{"abc", 3},
		{"✓ synced", 8},
		{"\x1b[2mabc\x1b[0m", 3},
		{"\x1b[32m●\x1b[0m \x1b[1mCodyPaste\x1b[0m", 11},
	}
	for _, c := range cases {
		if got := VisibleLen(c.s); got != c.want {
			t.Fatalf("VisibleLen(%q) = %d, want %d", c.s, got, c.want)
		}
	}
	styled := "\x1b[32m✓ synced and then some more\x1b[0m"
	cut := TruncateVisible(styled, 8)
	if got := VisibleLen(cut); got != 8 {
		t.Fatalf("truncated visible length = %d (%q)", got, cut)
	}
	if !strings.HasPrefix(cut, "\x1b[32m") || !strings.HasSuffix(cut, "\x1b[0m") || !strings.Contains(cut, "…") {
		t.Fatalf("truncation lost styling/reset/ellipsis: %q", cut)
	}
	if got := TruncateVisible("short", 10); got != "short" {
		t.Fatalf("fitting string changed: %q", got)
	}
	if got := TruncateVisible("anything", 0); got != "anything" {
		t.Fatalf("zero width changed the string: %q", got)
	}
}

func TestWidthFromColumns(t *testing.T) {
	t.Setenv("COLUMNS", "42")
	o, _, _ := testOutput(false, false, false)
	if got := o.Width(); got != 42 {
		t.Fatalf("Width = %d, want 42", got)
	}
	t.Setenv("COLUMNS", "not-a-number")
	if got := o.Width(); got != 0 {
		t.Fatalf("invalid COLUMNS should be ignored, got %d", got)
	}
}

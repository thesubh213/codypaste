package qr

import (
	"strings"
	"testing"
)

func TestPrint(t *testing.T) {
	var b strings.Builder
	if err := Print(&b, "https://codypaste.link/p/ABCD"); err != nil {
		t.Fatal(err)
	}
	if b.Len() == 0 {
		t.Fatal("QR output is empty")
	}
	out := b.String()
	if len(out) < 40 || !strings.ContainsAny(out, "█▀▄") {
		t.Fatalf("QR output does not look like block art: %q", out)
	}
}

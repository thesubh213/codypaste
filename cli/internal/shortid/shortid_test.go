package shortid

import (
	"strings"
	"testing"
)

func TestNewCode(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 2000; i++ {
		code := NewCode()
		if len(code) != Length {
			t.Fatalf("length = %d, want %d", len(code), Length)
		}
		if !Valid(code) {
			t.Fatalf("%q is not valid", code)
		}
		seen[code] = true
	}
	if len(seen) < 1990 {
		t.Fatalf("suspiciously many collisions: %d unique of 2000", len(seen))
	}
}

func TestNormalize(t *testing.T) {
	cases := map[string]string{
		"abc-def":  "ABCDEF",
		" abc def": "ABCDEF",
		"o0O":      "000",
		"iLl":      "111",
		"K7M2QX":   "K7M2QX",
		"ab.cd":    "ABCD",
	}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValid(t *testing.T) {
	valid := []string{"ABCDEF", "abc-def", "K7M2QX", "0000", "ZZZZZZZZZZ"}
	for _, code := range valid {
		if !Valid(code) {
			t.Errorf("Valid(%q) = false", code)
		}
	}
	invalid := []string{"", "ABC", "ABCDEFGHJKM", "ABC!DEF", "_", "https://codypaste.link"}
	for _, code := range invalid {
		if Valid(code) {
			t.Errorf("Valid(%q) = true", code)
		}
	}
}

func TestValidRejectsAmbiguousOnly(t *testing.T) {
	// I, L and O are not in the alphabet, but they fold to 1/1/0, so their
	// normalized forms are legal. U has no mapping and stays invalid.
	if !Valid("IIII") {
		t.Fatal("I should fold to 1 and remain valid")
	}
	if Valid("UUUU") {
		t.Fatal("U is not part of the alphabet and must be rejected")
	}
}

func TestFormat(t *testing.T) {
	if got := Format("abcdef"); got != "ABC-DEF" {
		t.Fatalf("Format = %q", got)
	}
	if got := Format("abcdefghj"); got != "ABC-DEF-GHJ" {
		t.Fatalf("Format = %q", got)
	}
	if got := Format("abcde"); got != "ABCDE" {
		t.Fatalf("Format(5) = %q", got)
	}
}

func TestEncodeDeterministic(t *testing.T) {
	a := Encode([]byte{0, 1, 2, 31}, 6)
	b := Encode([]byte{0, 1, 2, 31}, 6)
	if a != b {
		t.Fatalf("%q != %q", a, b)
	}
	if !Valid(a) {
		t.Fatalf("encoded %q is not valid", a)
	}
	if strings.ContainsAny(a, "ILOU") {
		t.Fatalf("encoded %q contains ambiguous letters", a)
	}
}

func TestNewZero(t *testing.T) {
	if New(0) != "" || New(-1) != "" {
		t.Fatal("expected empty code for non-positive length")
	}
	if Encode(nil, 6) != "" || Encode([]byte{}, 6) != "" {
		t.Fatal("expected empty code for empty input")
	}
}

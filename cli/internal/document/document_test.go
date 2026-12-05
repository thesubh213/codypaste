package document

import (
	"errors"
	"testing"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func TestNewTextAndUTF16(t *testing.T) {
	d := New("héllo 😀")
	if got := d.Text(); got != "héllo 😀" {
		t.Fatalf("Text = %q", got)
	}
	if got := d.UTF16Len(); got != 8 {
		t.Fatalf("UTF16Len = %d", got)
	}
	if RuneLen("😀") != 2 {
		t.Fatalf("RuneLen(emoji) = %d", RuneLen("😀"))
	}
}

func TestApplyDiffAndDivergence(t *testing.T) {
	d := New("abc")
	update, err := d.ApplyDiff("abc", "abd")
	if err != nil {
		t.Fatal(err)
	}
	if len(update) == 0 || d.Text() != "abd" {
		t.Fatalf("update=%d text=%q", len(update), d.Text())
	}
	if _, err := d.ApplyDiff("abc", "nope"); !errors.Is(err, ErrDiverged) {
		t.Fatalf("expected ErrDiverged, got %v", err)
	}
	if _, err := d.ApplyDiff("abd", "abd"); err != nil {
		t.Fatalf("no-op diff returned %v", err)
	}
}

func TestApplyAndEncodeSince(t *testing.T) {
	a := New("shared\n")
	b := New("")
	if err := b.Apply(a.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	if b.Text() != "shared\n" {
		t.Fatalf("b = %q", b.Text())
	}
	if _, err := a.ApplyDiff("shared\n", "shared and more\n"); err != nil {
		t.Fatal(err)
	}
	// A's state vector lets B ask for exactly what it is missing.
	update, err := a.EncodeSince(b.StateVector())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Apply(update); err != nil {
		t.Fatal(err)
	}
	if b.Text() != "shared and more\n" {
		t.Fatalf("converged text = %q", b.Text())
	}
	if _, err := b.EncodeSince([]byte{0xff, 0xff, 0xff}); err == nil {
		t.Fatal("invalid state vector was accepted")
	} else if exitcode.CodeOf(err) != exitcode.Incompatible {
		t.Fatalf("invalid state vector code = %d", exitcode.CodeOf(err))
	}
	if err := b.Apply([]byte{0xff, 0xff}); err == nil {
		t.Fatal("invalid update was accepted")
	} else if exitcode.CodeOf(err) != exitcode.Incompatible {
		t.Fatalf("invalid update code = %d", exitcode.CodeOf(err))
	}
	if err := b.Apply(nil); err != nil {
		t.Fatalf("empty update: %v", err)
	}
}

func TestReplaceAll(t *testing.T) {
	d := New("one\ntwo\nthree")
	if _, err := d.ReplaceAll("one\nthree"); err != nil {
		t.Fatal(err)
	}
	if d.Text() != "one\nthree" {
		t.Fatalf("ReplaceAll = %q", d.Text())
	}
	if u, err := d.ReplaceAll("one\nthree"); err != nil || u != nil {
		t.Fatalf("no-op replace = %v err=%v", u, err)
	}
}

func TestComputeEdit(t *testing.T) {
	cases := []struct{ old, next string }{
		{"", ""},
		{"abc", "abc"},
		{"abc", ""},
		{"", "abc"},
		{"abc", "xbc"},
		{"abc", "abx"},
		{"a😀b", "a😀c"},
		{"😀", "😁"},
		{"line\nline\n", "line\nchanged\n"},
	}
	for _, c := range cases {
		idx, del, ins := ComputeEdit(c.old, c.next)
		if got := apply(t, c.old, idx, del, ins); got != c.next {
			t.Fatalf("ComputeEdit(%q,%q) = idx %d del %d ins %q -> %q", c.old, c.next, idx, del, ins, got)
		}
	}
}

func apply(t *testing.T, s string, index, del int, insert string) string {
	t.Helper()
	start := byteIndex(s, index)
	end := byteIndex(s, index+del)
	return s[:start] + insert + s[end:]
}

func byteIndex(s string, units int) int {
	n := 0
	for i, r := range s {
		if n >= units {
			return i
		}
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return len(s)
}

func TestIsValidUTF8(t *testing.T) {
	if valid, utf16 := IsValidUTF8([]byte("hello")); !valid || utf16 {
		t.Fatal("valid UTF-8 rejected")
	}
	if valid, utf16 := IsValidUTF8([]byte{0xff}); valid || utf16 {
		t.Fatal("invalid UTF-8 accepted")
	}
	if valid, utf16 := IsValidUTF8([]byte{0xFF, 0xFE, 'a', 0}); valid || !utf16 {
		t.Fatal("UTF-16 BOM not detected")
	}
}

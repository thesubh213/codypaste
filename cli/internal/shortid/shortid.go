// Package shortid generates and normalizes short, human-friendly session codes.
//
// Codes use Crockford's Base32 alphabet (no I, L, O, or U) so they survive
// being read aloud, typed on a phone, or copied from a whiteboard. A 6-character
// code carries 30 bits of entropy (about 1.07 billion values).
package shortid

import (
	"crypto/rand"
	"errors"
	"strings"
)

// Alphabet is Crockford's Base32: digits and letters without I, L, O, U.
const Alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// Length is the canonical display length.
const Length = 6

// MinLength and MaxLength bound accepted input after normalization.
const (
	MinLength = 4
	MaxLength = 10
)

// ErrInvalid reports input that is not a short code.
var ErrInvalid = errors.New("not a short code")

// New returns a random code of n characters. It returns "" when n <= 0.
func New(n int) string {
	if n <= 0 {
		return ""
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand failure is unrecoverable for a security-relevant id.
		panic("shortid: crypto/rand failed: " + err.Error())
	}
	out := make([]byte, n)
	for i, b := range buf {
		// 32 divides 256 exactly, so masking five bits is uniform.
		out[i] = Alphabet[int(b)&31]
	}
	return string(out)
}

// NewCode returns a canonical six-character code.
func NewCode() string { return New(Length) }

// Normalize uppercases a code, drops spaces and dashes, and folds the
// characters people habitually confuse: O→0, I/L→1. It does not validate.
func Normalize(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToUpper(strings.TrimSpace(raw)) {
		switch r {
		case ' ', '\t', '-', '_', '.':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Valid reports whether raw is a short code after normalization.
func Valid(raw string) bool {
	code := Normalize(raw)
	if len(code) < MinLength || len(code) > MaxLength {
		return false
	}
	for _, r := range code {
		if !strings.ContainsRune(Alphabet, r) {
			return false
		}
	}
	return true
}

// LooksLike reports whether raw could be a short code: normalized length in
// range and every character in the alphabet. It is the cheap gate used before
// treating a bare join argument as a code.
func LooksLike(raw string) bool { return Valid(raw) }

// Format groups a canonical code for display: ABC-DEF. Codes whose length is
// not a multiple of the group size are returned unchanged.
func Format(code string) string {
	code = Normalize(code)
	if len(code) < 4 || len(code) > MaxLength || len(code)%3 != 0 {
		return code
	}
	parts := make([]string, 0, len(code)/3)
	for i := 0; i < len(code); i += 3 {
		parts = append(parts, code[i:i+3])
	}
	return strings.Join(parts, "-")
}

// Encode converts a byte slice into a code of the requested length, useful for
// deterministic derivation (sessions, tests).
func Encode(data []byte, n int) string {
	if n <= 0 || len(data) == 0 {
		return ""
	}
	out := make([]byte, n)
	for i := 0; i < n; i++ {
		out[i] = Alphabet[int(data[i%len(data)])&31]
	}
	return string(out)
}

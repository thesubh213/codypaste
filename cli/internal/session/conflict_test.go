package session

import (
	"strings"
	"testing"
)

// plainStyle is a no-color diff.Colorizer, so the assertions match the bytes a
// --no-color terminal would actually show.
type plainStyle struct{}

func (plainStyle) Dim(s string) string   { return s }
func (plainStyle) Red(s string) string   { return s }
func (plainStyle) Green(s string) string { return s }

func TestConflictPreviewShowsUnifiedDiff(t *testing.T) {
	local := "alpha\nbeta\ngamma\n"
	remote := "alpha\nBETA\ngamma\ndelta\n"

	lines := conflictPreview(local, remote, plainStyle{})
	text := strings.Join(lines, "\n")

	if !strings.Contains(text, "local file and session content differ") {
		t.Fatalf("missing the header:\n%s", text)
	}
	if !strings.Contains(text, "local:  17 bytes") || !strings.Contains(text, "remote: 23 bytes") {
		t.Fatalf("missing the size summary:\n%s", text)
	}
	// The preview must contain the actual edits, not just a count.
	if !strings.Contains(text, "- beta") {
		t.Fatalf("the removed line is not shown:\n%s", text)
	}
	if !strings.Contains(text, "+ BETA") {
		t.Fatalf("the inserted line is not shown:\n%s", text)
	}
	if !strings.Contains(text, "+ delta") {
		t.Fatalf("the second inserted line is not shown:\n%s", text)
	}
	if !strings.Contains(text, "  alpha") {
		t.Fatalf("context is missing:\n%s", text)
	}
}

func TestConflictPreviewCountsAndTruncation(t *testing.T) {
	lines := conflictPreview("a\n", "b\n", plainStyle{})
	joined := strings.Join(lines, "\n")
	if !strings.Contains(joined, "+1 −1") {
		t.Fatalf("the changed-line count is wrong:\n%s", joined)
	}

	// Identical text yields the header but no hunks.
	same := strings.Join(conflictPreview("same\n", "same\n", plainStyle{}), "\n")
	if strings.Contains(same, "+ same") || strings.Contains(same, "- same") {
		t.Fatalf("identical text must not show a diff:\n%s", same)
	}
}

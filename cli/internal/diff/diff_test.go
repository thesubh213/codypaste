package diff

import (
	"strings"
	"testing"
)

type plain struct{}

func (plain) Dim(s string) string   { return "  " + s }
func (plain) Red(s string) string   { return "- " + s }
func (plain) Green(s string) string { return "+ " + s }

func TestIdenticalTextsProduceNoHunks(t *testing.T) {
	res := Compute("a\nb\nc\n", "a\nb\nc\n", Options{})
	if len(res.Hunks) != 0 || res.Added != 0 || res.Removed != 0 {
		t.Fatalf("%+v", res)
	}
}

func TestInsertAndDeleteCounts(t *testing.T) {
	res := Compute("a\nb\n", "a\nB\nc\n", Options{})
	if res.Added != 2 || res.Removed != 1 {
		t.Fatalf("added=%d removed=%d", res.Added, res.Removed)
	}
	var marked int
	for _, h := range res.Hunks {
		if h.Type != Context {
			marked++
		}
	}
	if marked == 0 {
		t.Fatal("expected change hunks")
	}
}

func TestRenderShowsEveryChange(t *testing.T) {
	res := Compute("keep\nold line\nkeep2\n", "keep\nnew line\nkeep2\n", Options{})
	out := Render(res, plain{})
	if !strings.Contains(out, "new line") || !strings.Contains(out, "old line") {
		t.Fatalf("render = %q", out)
	}
	if !strings.Contains(out, "+") || !strings.Contains(out, "-") {
		t.Fatalf("render lost markers: %q", out)
	}
}

func TestContextCollapsingKeepsEditsVisible(t *testing.T) {
	var oldB, newB strings.Builder
	for i := 0; i < 40; i++ {
		oldB.WriteString("line\n")
		newB.WriteString("line\n")
	}
	oldB.WriteString("changed\n")
	newB.WriteString("CHANGED\n")
	for i := 0; i < 40; i++ {
		oldB.WriteString("tail\n")
		newB.WriteString("tail\n")
	}
	res := Compute(oldB.String(), newB.String(), Options{Context: 2})
	var lines int
	for _, h := range res.Hunks {
		lines += len(h.Lines)
	}
	if lines > 12 {
		t.Fatalf("expected collapsed context, got %d lines", lines)
	}
	foundChange := false
	for _, h := range res.Hunks {
		for _, l := range h.Lines {
			if l == "changed\n" || l == "CHANGED\n" {
				foundChange = true
			}
		}
	}
	if !foundChange {
		t.Fatal("the actual change was collapsed away")
	}
}

func TestFinalNewlineDifferenceIsVisible(t *testing.T) {
	res := Compute("a\nb\n", "a\nb", Options{})
	if res.Added == 0 && res.Removed == 0 {
		t.Fatal("a final-newline change must show up in the diff")
	}
}

func TestEmptyInputs(t *testing.T) {
	res := Compute("", "", Options{})
	if len(res.Hunks) != 0 {
		t.Fatalf("hunks = %+v", res.Hunks)
	}
	res = Compute("", "one\n", Options{})
	if res.Added != 1 {
		t.Fatalf("added = %d", res.Added)
	}
	res = Compute("one\n", "", Options{})
	if res.Removed != 1 {
		t.Fatalf("removed = %d", res.Removed)
	}
}

func TestLargeInputStaysBounded(t *testing.T) {
	var a, b strings.Builder
	for i := 0; i < 5000; i++ {
		a.WriteString("same\n")
		b.WriteString("same\n")
	}
	a.WriteString("x\n")
	b.WriteString("y\n")
	res := Compute(a.String(), b.String(), Options{MaxLines: 50, Context: 1})
	if !res.Truncated {
		// Truncation is checked against hunk count, so a small context may
		// legitimately stay under the bound; verify the result is still small.
		var lines int
		for _, h := range res.Hunks {
			lines += len(h.Lines)
		}
		if lines > 20 {
			t.Fatalf("expected a bounded diff, got %d lines", lines)
		}
	}
}

package diff

import (
	"fmt"
	"runtime"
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

// A large all-changed diff used to allocate a full V snapshot per edit
// distance (hundreds of MB at a few thousand lines). The linear-space split
// must keep this in the low tens of MB.
func TestLargeDiffDoesNotBlowUpMemory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping memory check in -short")
	}
	var a, b strings.Builder
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&a, "alpha-%d\n", i)
		fmt.Fprintf(&b, "beta-%d\n", i)
	}
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res := Compute(a.String(), b.String(), Options{})
	runtime.ReadMemStats(&after)
	if res.Added != 4000 || res.Removed != 4000 {
		t.Fatalf("added=%d removed=%d", res.Added, res.Removed)
	}
	used := int64(after.TotalAlloc - before.TotalAlloc)
	if used > 64<<20 {
		t.Fatalf("diff allocated %d MB for 4000 changed lines; want < 64 MB", used>>20)
	}
}

// scriptCost counts the non-context operations in a script.
func scriptCost(ops []op) int {
	n := 0
	for _, o := range ops {
		if o.kind != ' ' {
			n++
		}
	}
	return n
}

// lcsLen is a straightforward O(nm) LCS for the oracle.
func lcsLen(a, b []string) int {
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			switch {
			case a[i-1] == b[j-1]:
				cur[j] = prev[j-1] + 1
			case prev[j] >= cur[j-1]:
				cur[j] = prev[j]
			default:
				cur[j] = cur[j-1]
			}
		}
		copy(prev, cur)
	}
	return prev[len(b)]
}

// The script must be a valid transform of a into b and be a shortest one.
func TestMyersProducesValidOptimalScript(t *testing.T) {
	cases := [][2][]string{
		{{"a", "b", "c"}, {"a", "b", "c"}},
		{{"a", "b", "c"}, {}},
		{{}, {"a", "b"}},
		{{"a", "b", "c"}, {"x", "y", "z"}},
		{{"a", "b", "c", "d"}, {"a", "x", "c", "y"}},
		{{"a"}, {"b", "a"}},
		{{"a", "b"}, {"b", "a"}},
		{{"1", "2", "3", "4", "5"}, {"1", "3", "5", "6"}},
		{{"a", "a", "a"}, {"a"}},
		{{"a", "b", "a", "b"}, {"b", "a", "b", "a"}},
	}
	for i, c := range cases {
		a, b := c[0], c[1]
		ops := myers(a, b)
		// Replay the script.
		var gotA, gotB, gotOut []string
		for _, o := range ops {
			switch o.kind {
			case ' ':
				gotA = append(gotA, a[o.ai])
				gotB = append(gotB, b[o.bi])
				gotOut = append(gotOut, a[o.ai])
			case '-':
				gotA = append(gotA, a[o.ai])
			case '+':
				gotB = append(gotB, b[o.bi])
				gotOut = append(gotOut, b[o.bi])
			}
		}
		if strings.Join(gotA, ",") != strings.Join(a, ",") || strings.Join(gotB, ",") != strings.Join(b, ",") {
			t.Fatalf("case %d: script does not consume both sides\n a=%v -> %v\n b=%v -> %v", i, a, gotA, b, gotB)
		}
		if strings.Join(gotOut, ",") != strings.Join(b, ",") {
			t.Fatalf("case %d: replay = %v, want %v", i, gotOut, b)
		}
		want := len(a) + len(b) - 2*lcsLen(a, b)
		if got := scriptCost(ops); got != want {
			t.Fatalf("case %d: script cost %d, optimal is %d (a=%v b=%v)", i, got, want, a, b)
		}
	}
}

// Package diff computes bounded-memory line diffs for `codypaste diff`.
package diff

import (
	"fmt"
	"strings"
)

// HunkType is one of context, insert, delete.
type HunkType string

const (
	Context HunkType = "context"
	Insert  HunkType = "insert"
	Delete  HunkType = "delete"
)

// Hunk mirrors the API's DiffHunk payload.
type Hunk struct {
	Type     HunkType `json:"type"`
	OldStart int      `json:"oldStart"`
	NewStart int      `json:"newStart"`
	Lines    []string `json:"lines"`
}

// Result is a whole-file diff.
type Result struct {
	Hunks     []Hunk `json:"hunks"`
	Added     int    `json:"added"`
	Removed   int    `json:"removed"`
	Truncated bool   `json:"truncated"`
}

// Options bound the computation.
type Options struct {
	Context  int
	MaxLines int
}

// Lines splits text into lines keeping each line's terminator, as `diff` does.
// "a\nb\n" yields ["a\n","b\n"] while "a\nb" yields ["a\n","b"], so a change to
// the final newline is visible instead of being normalised away.
func Lines(text string) []string {
	if text == "" {
		return nil
	}
	out := make([]string, 0, 16)
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			out = append(out, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		out = append(out, text[start:])
	}
	return out
}

// trimLine drops a trailing newline for display.
func trimLine(s string) string {
	switch {
	case strings.HasSuffix(s, "\r\n"):
		return strings.TrimSuffix(s, "\r\n")
	case strings.HasSuffix(s, "\n"):
		return strings.TrimSuffix(s, "\n")
	}
	return s
}

// Compute returns a unified-style diff of oldText → newText using a Myers
// diff over lines, bounded to MaxLines output lines.
func Compute(oldText, newText string, opts Options) Result {
	if opts.Context <= 0 {
		opts.Context = 3
	}
	if opts.MaxLines <= 0 {
		opts.MaxLines = 20000
	}
	a, b := Lines(oldText), Lines(newText)
	ops := myers(a, b)
	res := Result{}
	type raw struct {
		kind HunkType
		text string
		oldI int
		newI int
	}
	raws := make([]raw, 0, len(ops))
	oldNo, newNo := 1, 1
	for _, op := range ops {
		switch op.kind {
		case ' ':
			raws = append(raws, raw{Context, a[op.ai], oldNo, newNo})
			oldNo++
			newNo++
		case '-':
			raws = append(raws, raw{Delete, a[op.ai], oldNo, newNo})
			res.Removed++
			oldNo++
		case '+':
			raws = append(raws, raw{Insert, b[op.bi], oldNo, newNo})
			res.Added++
			newNo++
		}
	}

	// Drop leading/trailing context and collapse long context runs.
	first, last := -1, -1
	for i, r := range raws {
		if r.kind != Context {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return res
	}
	start := first - opts.Context
	if start < 0 {
		start = 0
	}
	end := last + opts.Context
	if end >= len(raws) {
		end = len(raws) - 1
	}

	var cur *Hunk
	flush := func() {
		if cur != nil && len(cur.Lines) > 0 {
			res.Hunks = append(res.Hunks, *cur)
		}
		cur = nil
	}
	contextRun := 0
	for i := start; i <= end; i++ {
		r := raws[i]
		if r.kind == Context {
			contextRun++
			if cur == nil {
				cur = &Hunk{Type: Context, OldStart: r.oldI, NewStart: r.newI, Lines: []string{}}
			}
			if len(cur.Lines) == 0 {
				cur.OldStart = r.oldI
				cur.NewStart = r.newI
			}
			cur.Lines = append(cur.Lines, r.text)
			if contextRun > opts.Context && i < last-opts.Context {
				flush()
				contextRun = 0
			}
			continue
		}
		contextRun = 0
		if cur != nil && cur.Type != r.kind {
			flush()
		}
		if cur == nil {
			cur = &Hunk{Type: r.kind, OldStart: r.oldI, NewStart: r.newI}
		}
		cur.Lines = append(cur.Lines, r.text)
		if len(res.Hunks) > opts.MaxLines {
			res.Truncated = true
			break
		}
	}
	flush()
	return res
}

// Render prints the diff in unified form with ANSI coloring applied by style.
func Render(r Result, style Colorizer) string {
	var b strings.Builder
	for _, h := range r.Hunks {
		switch h.Type {
		case Context:
			fmt.Fprintf(&b, "%s\n", style.Dim(fmt.Sprintf("  %d,%d", h.OldStart, h.NewStart)))
		case Insert:
			fmt.Fprintf(&b, "%s\n", style.Green(fmt.Sprintf("+ %d,%d", h.OldStart, h.NewStart)))
		case Delete:
			fmt.Fprintf(&b, "%s\n", style.Red(fmt.Sprintf("- %d,%d", h.OldStart, h.NewStart)))
		}
		for _, line := range h.Lines {
			switch h.Type {
			case Insert:
				fmt.Fprintf(&b, "%s\n", style.Green("+ "+trimLine(line)))
			case Delete:
				fmt.Fprintf(&b, "%s\n", style.Red("- "+trimLine(line)))
			default:
				fmt.Fprintf(&b, "  %s\n", trimLine(line))
			}
		}
	}
	if r.Truncated {
		b.WriteString("… diff truncated\n")
	}
	return b.String()
}

// Colorizer lets the command layer supply styling without a cycle.
type Colorizer interface {
	Dim(s string) string
	Red(s string) string
	Green(s string) string
}

type op struct {
	kind byte
	ai   int
	bi   int
}

// myers computes a shortest edit script over lines with the linear-space
// refinement (Myers 1986, § 4b): each split costs O(N+M) memory instead of
// storing a full V snapshot per edit distance, which kept the old version
// quadratic in memory (hundreds of MB for a few thousand changed lines).
func myers(a, b []string) []op {
	var out []op
	appendScript(&out, a, b, 0, 0)
	return out
}

// appendScript emits the edit script for a[aOff:] → b[bOff:], in order.
func appendScript(out *[]op, a, b []string, aOff, bOff int) {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	for i := 0; i < prefix; i++ {
		*out = append(*out, op{kind: ' ', ai: aOff + i, bi: bOff + i})
	}
	a, b = a[prefix:], b[prefix:]
	aOff += prefix
	bOff += prefix

	suffix := 0
	for suffix < len(a) && suffix < len(b) && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}
	ac, bc := a[:len(a)-suffix], b[:len(b)-suffix]

	switch {
	case len(ac) == 0:
		for i := range bc {
			*out = append(*out, op{kind: '+', bi: bOff + i})
		}
	case len(bc) == 0:
		for i := range ac {
			*out = append(*out, op{kind: '-', ai: aOff + i})
		}
	default:
		x, y := middleSnake(ac, bc)
		if (x <= 0 && y <= 0) || (x >= len(ac) && y >= len(bc)) {
			// No usable split (a degenerate or all-different block): one
			// delete run followed by one insert run is a valid script.
			for i := range ac {
				*out = append(*out, op{kind: '-', ai: aOff + i})
			}
			for i := range bc {
				*out = append(*out, op{kind: '+', bi: bOff + i})
			}
		} else {
			appendScript(out, ac[:x], bc[:y], aOff, bOff)
			appendScript(out, ac[x:], bc[y:], aOff+x, bOff+y)
		}
	}
	for i := 0; i < suffix; i++ {
		*out = append(*out, op{kind: ' ', ai: aOff + len(ac) + i, bi: bOff + len(bc) + i})
	}
}

// middleSnake returns an interior point (x, y) on an optimal edit path from
// (0,0) to (n,m), found by running the forward and reverse searches until they
// overlap. It returns (0,0) when no split can be found.
func middleSnake(a, b []string) (int, int) {
	n, m := len(a), len(b)
	delta := n - m
	odd := delta%2 != 0
	maxD := (n + m + 1) / 2
	offset := maxD + 1
	size := 2*maxD + 3
	vf := make([]int, size)
	vr := make([]int, size)
	for i := range vf {
		vf[i] = -1
		vr[i] = -1
	}
	vf[offset+1] = 0
	vr[offset+1] = 0

	for d := 0; d <= maxD; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vf[offset+k-1] < vf[offset+k+1]) {
				x = vf[offset+k+1]
			} else {
				x = vf[offset+k-1] + 1
			}
			y := x - k
			for x < n && y < m && x >= 0 && y >= 0 && a[x] == b[y] {
				x++
				y++
			}
			vf[offset+k] = x
			if odd {
				rk := delta - k
				if rk+offset >= 0 && rk+offset < size && vr[offset+rk] != -1 && x+vr[offset+rk] >= n {
					return x, y
				}
			}
		}
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && vr[offset+k-1] < vr[offset+k+1]) {
				x = vr[offset+k+1]
			} else {
				x = vr[offset+k-1] + 1
			}
			y := x - k
			// Compare the two sequences from the end.
			for x < n && y < m && x >= 0 && y >= 0 && a[n-1-x] == b[m-1-y] {
				x++
				y++
			}
			vr[offset+k] = x
			if !odd {
				fk := delta - k
				if fk+offset >= 0 && fk+offset < size && vf[offset+fk] != -1 && x+vf[offset+fk] >= n {
					return n - x, m - y
				}
			}
		}
	}
	return 0, 0
}

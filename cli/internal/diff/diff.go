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

// myers computes a shortest edit script over lines.
func myers(a, b []string) []op {
	n, m := len(a), len(b)
	max := n + m
	if max == 0 {
		return nil
	}
	size := 2*max + 1
	v := make([]int, size)
	trace := make([][]int, 0, max+1)
	for d := 0; d <= max; d++ {
		snapshot := make([]int, size)
		copy(snapshot, v)
		trace = append(trace, snapshot)
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[max+k-1] < v[max+k+1]) {
				x = v[max+k+1]
			} else {
				x = v[max+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x++
				y++
			}
			v[max+k] = x
			if x >= n && y >= m {
				return backtrack(trace, a, b, d, max)
			}
		}
	}
	return nil
}

func backtrack(trace [][]int, a, b []string, d, max int) []op {
	var out []op
	x, y := len(a), len(b)
	for step := d; step > 0; step-- {
		v := trace[step]
		k := x - y
		var prevK int
		if k == -step || (k != step && v[max+k-1] < v[max+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[max+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			out = append(out, op{kind: ' ', ai: x - 1, bi: y - 1})
			x--
			y--
		}
		if x > prevX {
			out = append(out, op{kind: '-', ai: x - 1})
			x--
		} else if y > prevY {
			out = append(out, op{kind: '+', bi: y - 1})
			y--
		}
	}
	for x > 0 && y > 0 {
		out = append(out, op{kind: ' ', ai: x - 1, bi: y - 1})
		x--
		y--
	}
	for i := 0; i < len(out)/2; i++ {
		out[i], out[len(out)-1-i] = out[len(out)-1-i], out[i]
	}
	return out
}

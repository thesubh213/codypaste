// Package output implements the CLI's two output modes: human text and
// versioned NDJSON events. In JSON mode, structured events go to stdout and
// all human/log lines go to stderr.
package output

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"golang.org/x/term"
)

// ANSI styles.
const (
	reset   = "\x1b[0m"
	dim     = "\x1b[2m"
	bold    = "\x1b[1m"
	red     = "\x1b[31m"
	green   = "\x1b[32m"
	yellow  = "\x1b[33m"
	blue    = "\x1b[34m"
	magenta = "\x1b[35m"
	cyan    = "\x1b[36m"
)

// Output routes human and structured output.
type Output struct {
	JSON    bool
	Quiet   bool
	Verbose bool
	NoColor bool
	TTY     bool
	Out     io.Writer
	Err     io.Writer

	mu        sync.Mutex
	color     bool
	statusOn  bool
	statusTxt string
	statusAt  bool // a status line is currently drawn on Out
}

const (
	clearLine = "\r\x1b[K"
	hideCur   = "\x1b[?25l"
	showCur   = "\x1b[?25h"
)

// Options configure an Output.
type Options struct {
	JSON    bool
	Quiet   bool
	Verbose bool
	NoColor bool
	Out     io.Writer
	Err     io.Writer
}

// New builds an Output with terminal detection.
func New(opts Options) *Output {
	out := opts.Out
	if out == nil {
		out = os.Stdout
	}
	errw := opts.Err
	if errw == nil {
		errw = os.Stderr
	}
	tty := isTerminal(out)
	noColor := opts.NoColor || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" || !tty
	return &Output{
		JSON:    opts.JSON,
		Quiet:   opts.Quiet,
		Verbose: opts.Verbose,
		NoColor: noColor,
		TTY:     tty,
		Out:     out,
		Err:     errw,
		color:   !noColor,
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

// IsTerminal reports whether w is a character device.
func IsTerminal(w io.Writer) bool { return isTerminal(w) }

// Width returns the terminal width in columns, or 0 when it cannot be
// determined. COLUMNS wins so tests and wrappers can override the real size.
func (o *Output) Width() int {
	if v := strings.TrimSpace(os.Getenv("COLUMNS")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 1 {
			return n
		}
	}
	f, ok := o.Out.(*os.File)
	if !ok {
		return 0
	}
	if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 1 {
		return w
	}
	return 0
}

// ansiEnd returns the index just past a CSI sequence starting at i, or i when
// there is none.
func ansiEnd(s string, i int) int {
	if i+1 >= len(s) || s[i] != 0x1b || s[i+1] != '[' {
		return i
	}
	j := i + 2
	for j < len(s) && !(s[j] >= '@' && s[j] <= '~') {
		j++
	}
	if j < len(s) {
		j++
	}
	return j
}

// VisibleLen counts printable runes, ignoring ANSI CSI sequences.
func VisibleLen(s string) int {
	n := 0
	for i := 0; i < len(s); {
		if end := ansiEnd(s, i); end > i {
			i = end
			continue
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
		n++
	}
	return n
}

// TruncateVisible cuts s to at most max printable columns, preserving ANSI
// sequences and appending an ellipsis plus a reset when anything was cut.
func TruncateVisible(s string, max int) string {
	if max <= 0 || VisibleLen(s) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	var b strings.Builder
	cols := 0
	styled := false
	for i := 0; i < len(s); {
		if end := ansiEnd(s, i); end > i {
			b.WriteString(s[i:end])
			styled = true
			i = end
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if cols >= max-1 {
			break
		}
		b.WriteRune(r)
		i += size
		cols++
	}
	b.WriteString("…")
	if styled {
		b.WriteString(reset)
	}
	return b.String()
}

// Style wraps s in an ANSI style when color is enabled.
func (o *Output) Style(style, s string) string {
	if !o.color || s == "" {
		return s
	}
	return style + s + reset
}

// Dim, Bold, Red, Green, Yellow, Cyan, Magenta are small styling helpers.
func (o *Output) Dim(s string) string     { return o.Style(dim, s) }
func (o *Output) Bold(s string) string    { return o.Style(bold, s) }
func (o *Output) Red(s string) string     { return o.Style(red, s) }
func (o *Output) Green(s string) string   { return o.Style(green, s) }
func (o *Output) Yellow(s string) string  { return o.Style(yellow, s) }
func (o *Output) Cyan(s string) string    { return o.Style(cyan, s) }
func (o *Output) Magenta(s string) string { return o.Style(magenta, s) }

// EnableStatus prepares an in-place status footer. It returns false when the
// destination is not an interactive, color-capable terminal (pipes, --json,
// --quiet, NO_COLOR and TERM=dumb all disable it).
func (o *Output) EnableStatus() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.JSON || o.Quiet || !o.TTY || o.NoColor {
		return false
	}
	o.statusOn = true
	return true
}

// SetStatus replaces the footer text and redraws it in place.
func (o *Output) SetStatus(text string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.statusOn {
		return
	}
	o.statusTxt = text
	o.drawStatusLocked()
}

// ClearStatus removes the footer and stops further redraws.
func (o *Output) ClearStatus() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	o.statusOn = false
	o.statusTxt = ""
}

// hideCursor and showCursor are used by the full-screen `status --watch` mode.
func (o *Output) HideCursor() {
	if !o.TTY || o.NoColor {
		return
	}
	o.mu.Lock()
	_, _ = io.WriteString(o.Out, hideCur)
	o.mu.Unlock()
}

func (o *Output) ShowCursor() {
	if !o.TTY || o.NoColor {
		return
	}
	o.mu.Lock()
	_, _ = io.WriteString(o.Out, showCur)
	o.mu.Unlock()
}

// clearStatusLocked erases a drawn footer; the caller holds o.mu.
func (o *Output) clearStatusLocked() {
	if !o.statusAt {
		return
	}
	_, _ = io.WriteString(o.Out, clearLine)
	o.statusAt = false
}

// drawStatusLocked repaints the footer; the caller holds o.mu.
func (o *Output) drawStatusLocked() {
	if !o.statusOn || o.statusTxt == "" {
		return
	}
	_, _ = io.WriteString(o.Out, clearLine+o.statusTxt)
	o.statusAt = true
}

// Event emits one structured NDJSON event on stdout. It is a no-op in text mode.
func (o *Output) Event(event string, fields map[string]any) {
	if !o.JSON {
		return
	}
	payload := make(map[string]any, len(fields)+2)
	for k, v := range fields {
		payload[k] = v
	}
	if _, ok := payload["schema"]; !ok {
		payload["schema"] = buildinfo.JSONSchema
	}
	if _, ok := payload["event"]; !ok {
		payload["event"] = event
	}
	o.writeJSON(payload)
}

// Result emits a final structured event in JSON mode.
func (o *Output) Result(event string, fields map[string]any) {
	o.Event(event, fields)
}

func (o *Output) writeJSON(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		fmt.Fprintf(o.Err, "codypaste: failed to encode JSON: %v\n", err)
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	_, _ = o.Out.Write(append(b, '\n'))
	o.drawStatusLocked()
}

// Human prints a line to stdout in text mode, and to stderr in JSON mode.
func (o *Output) Human(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	if o.JSON {
		fmt.Fprintln(o.Err, line)
	} else {
		fmt.Fprintln(o.Out, line)
	}
	o.drawStatusLocked()
}

// Info is a human line suppressed by --quiet.
func (o *Output) Info(format string, args ...any) {
	if o.Quiet {
		return
	}
	o.Human(format, args...)
}

// Warn prints a warning to stderr. Quiet suppresses warnings except errors.
func (o *Output) Warn(format string, args ...any) {
	if o.Quiet {
		return
	}
	prefix := o.Yellow("!")
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	fmt.Fprintf(o.Err, "%s %s\n", prefix, fmt.Sprintf(format, args...))
	o.drawStatusLocked()
}

// Verbosef prints protocol diagnostics; never file content or tokens.
func (o *Output) Verbosef(format string, args ...any) {
	if !o.Verbose || o.Quiet {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	fmt.Fprintf(o.Err, "%s %s\n", o.Dim("·"), fmt.Sprintf(format, args...))
	o.drawStatusLocked()
}

// Errorf prints an error line to stderr.
func (o *Output) Errorf(format string, args ...any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clearStatusLocked()
	fmt.Fprintf(o.Err, "%s %s\n", o.Red("codypaste:"), fmt.Sprintf(format, args...))
	o.drawStatusLocked()
}

// PrintError renders an error in both modes and returns its exit code.
func (o *Output) PrintError(err error) int {
	if err == nil {
		return exitcode.OK
	}
	code := exitcode.CodeOf(err)
	msg := err.Error()
	ce, ok := exitcode.As(err)
	if o.JSON {
		fields := map[string]any{"code": code, "message": msg}
		if ok && ce.Premium {
			fields["premium"] = true
			fields["upgradeUrl"] = ce.UpgradeURL
		}
		o.Event("error", fields)
	}
	o.mu.Lock()
	o.clearStatusLocked()
	o.statusOn = false
	fmt.Fprintf(o.Err, "%s %s\n", o.Red("codypaste:"), msg)
	if ok && ce.Premium && ce.UpgradeURL != "" {
		fmt.Fprintf(o.Err, "  %s %s\n", o.Cyan("upgrade:"), ce.UpgradeURL)
	}
	if code == exitcode.Usage {
		fmt.Fprintf(o.Err, "  %s codypaste --help\n", o.Dim("usage:"))
	}
	o.mu.Unlock()
	return code
}

// Redact hides secrets from diagnostic strings.
func Redact(s string) string {
	if s == "" {
		return s
	}
	if len(s) <= 8 {
		return "***"
	}
	return s[:4] + "…" + s[len(s)-4:]
}

// TrimDot removes a trailing period for consistent log lines.
func TrimDot(s string) string { return strings.TrimSuffix(s, ".") }

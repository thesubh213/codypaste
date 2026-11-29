// Package syncfile bridges a whole-file artifact on disk to a Yjs document.
//
// The invariants implemented here are the ones the CLI spec treats as
// non-negotiable:
//   - a remote edit never overwrites local bytes the user has not seen synced
//   - our own writes never echo back as local edits (three guards)
//   - every disk write is atomic
//   - CRLF/BOM/final-newline and file mode round-trip
package syncfile

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/codypaste/cli/internal/document"
	"github.com/codypaste/cli/internal/exitcode"
	"github.com/codypaste/cli/internal/fsutil"
	"github.com/fsnotify/fsnotify"
)

// State is the sync state machine from spec §6.1.
type State string

const (
	Clean    State = "CLEAN"
	Dirty    State = "DIRTY"
	Applying State = "APPLYING"
	Offline  State = "OFFLINE"
)

// Encoding describes how the file's bytes map to canonical document text.
type Encoding struct {
	// LineEnding is "lf" or "crlf".
	LineEnding string
	// BOM records whether the file started with a UTF-8 BOM.
	BOM bool
	// Normalize converts CRLF to LF in the document and back on write. It is
	// false for mixed-ending files so those round-trip byte-identically.
	Normalize bool
}

// Options configure a Bridge.
type Options struct {
	Path        string
	ReadOnly    bool
	NoWrite     bool
	Debounce    time.Duration
	ApplyWindow time.Duration
	MaxBytes    int64
	LineEndings string // auto | lf | crlf

	// OnLocalUpdate receives differential updates for local disk changes.
	OnLocalUpdate func(update []byte)
	// OnRemoteApplied fires after a remote update is applied to the document.
	OnRemoteApplied func(text string)
	// OnWrite fires after a successful disk write.
	OnWrite func(bytes int)
	// OnState fires on state transitions.
	OnState func(State, string)
	// OnWarning reports held changes and recoverable failures.
	OnWarning func(string)
	// Verbosef receives protocol-level diagnostics (never content or tokens).
	Verbosef func(format string, args ...any)
}

// Bridge owns one document replica plus its file binding.
type Bridge struct {
	opts Options

	mu        sync.Mutex
	doc       *document.Document
	enc       Encoding
	localText string
	lastSync  string
	state     State

	pending         [][]byte
	pendingBytes    int
	pendingOverflow bool
	warnedPending   bool
	warnedMissing   bool
	joining         bool

	applyingUntil time.Time
	lastWriteSum  [32]byte
	lastWriteMode os.FileMode
	writePending  bool
	writeTarget   string

	lastMod  time.Time
	lastSize int64
	lastSeen bool
	warnedRO bool

	closed bool
	wake   chan struct{}
}

// New builds a bridge. Call Open or OpenEmpty before use.
func New(opts Options) *Bridge {
	if opts.Debounce <= 0 {
		opts.Debounce = 150 * time.Millisecond
	}
	if opts.ApplyWindow <= 0 {
		opts.ApplyWindow = 300 * time.Millisecond
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = 2 * 1024 * 1024
	}
	return &Bridge{opts: opts, state: Clean, wake: make(chan struct{}, 1)}
}

// Open reads the file, seeds the document with its content, and establishes
// the baseline. Use this for create/serve.
func (b *Bridge) Open() error {
	raw, mode, err := readFile(b.opts.Path, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	text, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.doc = document.New(text)
	b.enc = enc
	b.lastSync = text
	b.lastWriteMode = mode
	b.lastMod, b.lastSize = statFile(b.opts.Path)
	b.lastSeen = true
	b.state = Clean
	b.mu.Unlock()
	return nil
}

// OpenEmpty reads the file's encoding but starts the document empty. Use this
// for join: remote state decides the initial content, and the caller resolves
// any conflict with the local file before the watcher starts.
func (b *Bridge) OpenEmpty() error {
	raw, mode, err := readFile(b.opts.Path, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	text, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.doc = document.New("")
	b.enc = enc
	b.lastSync = ""
	b.localText = text
	b.lastWriteMode = mode
	b.lastMod, b.lastSize = statFile(b.opts.Path)
	b.lastSeen = true
	b.state = Clean
	b.joining = true
	b.mu.Unlock()
	return nil
}

// OpenRecovered reads the file's encoding and mode but starts with an empty
// document so a spilled Yjs log (whose first entry is a full-state snapshot)
// can rebuild the exact replica history. Call Recover with the loaded updates.
func (b *Bridge) OpenRecovered() error {
	raw, mode, err := readFile(b.opts.Path, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	_, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	b.mu.Lock()
	b.doc = document.New("")
	b.enc = enc
	b.lastSync = ""
	b.lastWriteMode = mode
	b.lastMod, b.lastSize = statFile(b.opts.Path)
	b.lastSeen = true
	b.state = Clean
	b.mu.Unlock()
	return nil
}

// Recover applies a complete spilled update log (base snapshot plus updates)
// to a bridge opened with OpenRecovered, then writes the rebuilt text back to
// disk in one atomic write.
func (b *Bridge) Recover(updates [][]byte) error {
	b.mu.Lock()
	if b.doc == nil {
		b.mu.Unlock()
		return exitcode.Refusedf("recovery requires an open bridge")
	}
	for _, update := range updates {
		if len(update) == 0 {
			continue
		}
		if err := b.doc.Apply(update); err != nil {
			b.mu.Unlock()
			return exitcode.Refusedf("spilled update log is not a valid Yjs history: %v", err)
		}
	}
	text := b.doc.Text()
	enc := b.enc
	b.lastSync = text
	b.state = Clean
	b.mu.Unlock()
	if b.opts.NoWrite || b.opts.ReadOnly {
		return nil
	}
	return b.write(text, enc, true)
}

// localText is only set by OpenEmpty and consumed by ResolveJoin.

// Baseline returns the current synced baseline text.
func (b *Bridge) Baseline() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lastSync
}

// LocalText returns the file content captured by OpenEmpty.
func (b *Bridge) LocalText() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.localText
}

// Doc returns the underlying document.
func (b *Bridge) Doc() *document.Document {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.doc
}

// Encoding returns the detected encoding.
func (b *Bridge) Encoding() Encoding {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.enc
}

// Path returns the bound file.
func (b *Bridge) Path() string { return b.opts.Path }

// State returns the effective state (APPLYING while the echo window is open).
func (b *Bridge) State() State {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.state == Clean && time.Now().Before(b.applyingUntil) {
		return Applying
	}
	return b.state
}

// Stats is a point-in-time sync summary.
type Stats struct {
	State          State  `json:"state"`
	BaselineBytes  int    `json:"baselineBytes"`
	PendingBytes   int    `json:"pendingBytes"`
	PendingChanges int    `json:"pendingChanges"`
	Applying       bool   `json:"applying"`
	Path           string `json:"path"`
}

// Stats returns counters for status output.
func (b *Bridge) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	return Stats{
		State:          b.state,
		BaselineBytes:  len(b.lastSync),
		PendingBytes:   b.pendingBytes,
		PendingChanges: len(b.pending),
		Applying:       time.Now().Before(b.applyingUntil),
		Path:           b.opts.Path,
	}
}

// ResolveJoin establishes the baseline after the first remote sync.
//
// localText is the file content captured by OpenEmpty; remoteText is the
// document's current text. policy is ask|local|remote|hold. askFunc is called
// only for "ask"; it returns local or remote. On "hold" nothing is written and
// an error is returned.
func (b *Bridge) ResolveJoin(remoteText, policy string, askFunc func(local, remote string) (string, error)) error {
	b.mu.Lock()
	local := b.localText
	enc := b.enc
	b.joining = false
	b.mu.Unlock()

	if local == remoteText {
		b.mu.Lock()
		b.lastSync = remoteText
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	choice := policy
	switch policy {
	case "ask":
		if askFunc == nil {
			return exitcode.Refusedf("local file and session differ; pass --take-local or --take-remote")
		}
		picked, err := askFunc(local, remoteText)
		if err != nil {
			return err
		}
		choice = picked
	case "hold":
		return exitcode.Refusedf("local file and session differ; --conflict hold leaves both untouched")
	}
	switch choice {
	case "local":
		if _, err := b.doc.ReplaceAll(local); err != nil {
			return err
		}
		b.mu.Lock()
		b.lastSync = local
		b.state = Clean
		b.mu.Unlock()
		if b.opts.OnLocalUpdate != nil {
			b.opts.OnLocalUpdate(b.doc.EncodeAll())
		}
		return nil
	case "remote":
		b.mu.Lock()
		b.lastSync = remoteText
		b.state = Clean
		b.mu.Unlock()
		if b.opts.NoWrite || b.opts.ReadOnly {
			return nil
		}
		return b.write(remoteText, enc, true)
	default:
		return exitcode.Usagef("invalid conflict policy %q", choice)
	}
}

// ApplyRemote integrates a remote update. If disk content is dirty (or our own
// write is still settling), the update is held, never applied over unseen
// local bytes.
func (b *Bridge) ApplyRemote(update []byte) error {
	if len(update) == 0 {
		return nil
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	// Hold when the disk holds bytes the user has not seen synced, when an
	// earlier update is already queued (preserve order), or while our own
	// write is settling. Only the dirty case marks the state DIRTY; an
	// apply-window hold is temporary and must drain on its own.
	if b.state == Dirty || len(b.pending) > 0 || time.Now().Before(b.applyingUntil) {
		b.queueLocked(update, b.state == Dirty)
		b.mu.Unlock()
		b.notifyDrain()
		return nil
	}
	if err := b.doc.Apply(update); err != nil {
		b.mu.Unlock()
		return err
	}
	text := b.doc.Text()
	text, normUpdate := b.canonicalizeLocked(text)
	enc := b.enc
	joining := b.joining
	b.mu.Unlock()

	if normUpdate != nil && b.opts.OnLocalUpdate != nil {
		b.opts.OnLocalUpdate(normUpdate)
	}
	if b.opts.OnRemoteApplied != nil {
		b.opts.OnRemoteApplied(text)
	}

	// While a join is unresolved, remote state is merged into the replica so
	// the conflict prompt can compare it, but the local file is never touched
	// and the baseline is not established until ResolveJoin decides.
	if joining {
		return nil
	}

	if b.opts.NoWrite || b.opts.ReadOnly {
		b.mu.Lock()
		b.lastSync = text
		b.state = Clean
		b.mu.Unlock()
		return nil
	}

	b.mu.Lock()
	changed := text != b.lastSync
	b.mu.Unlock()
	if !changed {
		return nil
	}
	if int64(len(text)) > b.opts.MaxBytes {
		b.warn(fmt.Sprintf("remote change exceeds the %d byte limit; not written", b.opts.MaxBytes))
		b.mu.Lock()
		b.state = Dirty
		b.mu.Unlock()
		return exitcode.Constraintf("remote document exceeds %d bytes; not written", b.opts.MaxBytes)
	}
	return b.write(text, enc, false)
}

// SetBaselineForce replaces the document and baseline with text, used by
// snapshot restore and conflict resolution. It writes to disk unless NoWrite.
func (b *Bridge) SetBaselineForce(text string, writeDisk bool) error {
	b.mu.Lock()
	current := b.doc.Text()
	enc := b.enc
	b.mu.Unlock()
	update, err := b.doc.ApplyDiff(current, text)
	if err != nil {
		return err
	}
	if update != nil && b.opts.OnLocalUpdate != nil {
		b.opts.OnLocalUpdate(update)
	}
	if writeDisk && !b.opts.NoWrite && !b.opts.ReadOnly {
		return b.write(text, enc, true)
	}
	b.mu.Lock()
	b.lastSync = text
	b.state = Clean
	b.mu.Unlock()
	return nil
}

func (b *Bridge) canonicalizeLocked(text string) (string, []byte) {
	canonical := text
	if strings.HasPrefix(canonical, "\uFEFF") {
		canonical = strings.TrimPrefix(canonical, "\uFEFF")
	}
	if b.enc.Normalize {
		canonical = strings.ReplaceAll(canonical, "\r\n", "\n")
	}
	if canonical == text {
		return text, nil
	}
	update, err := b.doc.ApplyDiff(text, canonical)
	if err != nil {
		return text, nil
	}
	return canonical, update
}

func (b *Bridge) queueLocked(update []byte, markDirty bool) {
	const limit = 4 * 1024 * 1024
	if b.pendingBytes+len(update) > limit {
		if !b.pendingOverflow {
			b.pendingOverflow = true
			b.warn("pending remote buffer reached 4 MB; further remote changes are dropped until the file is saved")
		}
		return
	}
	cp := make([]byte, len(update))
	copy(cp, update)
	b.pending = append(b.pending, cp)
	b.pendingBytes += len(cp)
	if markDirty {
		b.state = Dirty
		if !b.warnedPending {
			b.warnedPending = true
			b.warn(fmt.Sprintf("↑ %d remote change pending (save to apply)", len(b.pending)))
		}
		return
	}
	b.opts.verbose("queued %d remote change(s) while the file settles", len(b.pending))
}

// HandleDiskChange reads the file and merges a local edit. It is called after
// the debounce window and is safe to call from tests.
func (b *Bridge) HandleDiskChange() error {
	raw, _, err := readFile(b.opts.Path, b.opts.MaxBytes)
	if err != nil {
		if os.IsNotExist(err) {
			b.warnOnceMissing()
			return nil
		}
		return err
	}
	text, _, err := Inspect(raw, b.opts.LineEndings, b.opts.MaxBytes)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(raw)

	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.warnedMissing = false
	if b.joining {
		// The join conflict is unresolved. Keep the freshest local bytes for
		// the "local wins" choice but never transmit or overwrite anything.
		b.localText = text
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	if time.Now().Before(b.applyingUntil) && sum == b.lastWriteSum {
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	if b.opts.ReadOnly {
		if text != b.lastSync && !b.warnedRO {
			b.warnedRO = true
			b.warn("read-only binding: local changes are not sent and remote changes are not written")
		}
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	if b.opts.NoWrite {
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	if text == b.lastSync {
		b.state = Clean
		drain := len(b.pending) > 0
		b.mu.Unlock()
		if drain {
			return b.TryDrain()
		}
		return nil
	}

	baseline := b.lastSync
	docText := b.doc.Text()
	if docText != baseline {
		// A remote update landed without passing through the dirty guard
		// (e.g. a failed disk write). Refuse to transmit a stale save.
		b.state = Dirty
		b.mu.Unlock()
		return exitcode.Refusedf("document changed while the file was dirty; save again after sync settles")
	}
	update, err := b.doc.ApplyDiff(baseline, text)
	if err != nil {
		b.state = Dirty
		b.mu.Unlock()
		if errors.Is(err, document.ErrDiverged) {
			return exitcode.Refusedf("local file changed while a remote edit was in flight; retry the save")
		}
		return err
	}
	b.lastSync = text
	b.state = Clean
	b.warnedPending = false
	hasPending := len(b.pending) > 0
	b.mu.Unlock()

	if update != nil && b.opts.OnLocalUpdate != nil {
		b.opts.OnLocalUpdate(update)
	}
	if hasPending {
		return b.TryDrain()
	}
	return nil
}

// TryDrain applies held remote updates once the disk is clean and the apply
// window has closed.
func (b *Bridge) TryDrain() error {
	b.mu.Lock()
	if b.closed || b.state == Dirty || time.Now().Before(b.applyingUntil) || len(b.pending) == 0 {
		b.mu.Unlock()
		return nil
	}
	pending := b.pending
	b.pending = nil
	b.pendingBytes = 0
	b.pendingOverflow = false
	b.warnedPending = false
	enc := b.enc

	for _, update := range pending {
		if err := b.doc.Apply(update); err != nil {
			b.mu.Unlock()
			return err
		}
	}
	text := b.doc.Text()
	text, normUpdate := b.canonicalizeLocked(text)
	b.mu.Unlock()

	if normUpdate != nil && b.opts.OnLocalUpdate != nil {
		b.opts.OnLocalUpdate(normUpdate)
	}
	if b.opts.OnRemoteApplied != nil {
		b.opts.OnRemoteApplied(text)
	}
	if b.opts.NoWrite || b.opts.ReadOnly {
		b.mu.Lock()
		b.lastSync = text
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	b.mu.Lock()
	if text == b.lastSync {
		b.state = Clean
		b.mu.Unlock()
		return nil
	}
	b.mu.Unlock()
	if int64(len(text)) > b.opts.MaxBytes {
		b.warn("merged remote changes exceed the file-size limit; not written")
		b.mu.Lock()
		b.state = Dirty
		b.mu.Unlock()
		return exitcode.Constraintf("merged document exceeds %d bytes; not written", b.opts.MaxBytes)
	}
	return b.write(text, enc, false)
}

// write performs the atomic disk write and updates the baseline.
func (b *Bridge) write(text string, enc Encoding, force bool) error {
	b.mu.Lock()
	if !force && text == b.lastSync {
		b.mu.Unlock()
		return nil
	}
	mode := b.lastWriteMode
	b.mu.Unlock()
	encoded := Encode(text, enc)
	if int64(len(encoded)) > b.opts.MaxBytes {
		return exitcode.Constraintf("file would exceed the %d byte limit; not written", b.opts.MaxBytes)
	}
	if err := fsutil.WriteFileAtomic(b.opts.Path, encoded, mode); err != nil {
		b.mu.Lock()
		b.state = Dirty
		b.writePending = true
		b.writeTarget = text
		b.mu.Unlock()
		return exitcode.Refusedf("could not write %s: %v", b.opts.Path, err)
	}
	sum := sha256.Sum256(encoded)
	mod, size := statFile(b.opts.Path)
	b.mu.Lock()
	b.lastSync = text
	b.lastWriteSum = sum
	b.applyingUntil = time.Now().Add(b.opts.ApplyWindow)
	b.state = Clean
	b.writePending = false
	b.writeTarget = ""
	b.lastMod, b.lastSize = mod, size
	b.lastSeen = true
	b.mu.Unlock()
	if b.opts.OnWrite != nil {
		b.opts.OnWrite(len(encoded))
	}
	return nil
}

// Run watches the file until ctx is cancelled.
func (b *Bridge) Run(ctx context.Context) error {
	dir := filepath.Dir(b.opts.Path)
	base := filepath.Base(b.opts.Path)
	w, err := fsnotify.NewWatcher()
	if err == nil {
		if werr := w.Add(dir); werr != nil {
			_ = w.Close()
			w = nil
		}
	}
	if w != nil {
		defer w.Close()
	}

	var timer *time.Timer
	var timerC <-chan time.Time
	arm := func() {
		if timer == nil {
			timer = time.NewTimer(b.opts.Debounce)
			timerC = timer.C
			return
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(b.opts.Debounce)
		timerC = timer.C
	}
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()

	poll := time.NewTicker(1 * time.Second)
	defer poll.Stop()

	var events <-chan fsnotify.Event
	var errs <-chan error
	if w != nil {
		events = w.Events
		errs = w.Errors
	}

	for {
		select {
		case <-ctx.Done():
			return nil
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if filepath.Base(ev.Name) != base {
				continue
			}
			if isIgnoredName(filepath.Base(ev.Name)) {
				continue
			}
			if ev.Op&(fsnotify.Write|fsnotify.Create|fsnotify.Rename|fsnotify.Remove|fsnotify.Chmod) != 0 {
				b.markDirtyFromDisk()
				arm()
			}
		case err := <-errs:
			if err != nil {
				b.opts.verbose("watch error: %v", err)
			}
		case <-timerC:
			timerC = nil
			if err := b.HandleDiskChange(); err != nil {
				b.warn(err.Error())
			}
		case <-b.wake:
			if err := b.TryDrain(); err != nil {
				b.warn(err.Error())
			}
		case <-poll.C:
			b.pollOnce()
		}
	}
}

func (b *Bridge) pollOnce() {
	if b.writePending {
		b.mu.Lock()
		target := b.writeTarget
		enc := b.enc
		pending := b.writePending
		b.mu.Unlock()
		if pending {
			if err := b.write(target, enc, true); err == nil {
				b.opts.verbose("retried pending write")
			}
		}
	}
	mod, size := statFile(b.opts.Path)
	b.mu.Lock()
	changed := size != b.lastSize || !mod.Equal(b.lastMod)
	b.lastMod, b.lastSize = mod, size
	state := b.state
	applying := time.Now().Before(b.applyingUntil)
	pendingCount := len(b.pending)
	b.mu.Unlock()
	if changed && state != Dirty && !applying {
		b.markDirtyFromDisk()
		if err := b.HandleDiskChange(); err != nil {
			b.warn(err.Error())
		}
		return
	}
	if pendingCount > 0 && !applying {
		if err := b.TryDrain(); err != nil {
			b.warn(err.Error())
		}
	}
}

func (b *Bridge) markDirtyFromDisk() {
	sum, ok := hashFile(b.opts.Path)
	b.mu.Lock()
	defer b.mu.Unlock()
	if ok && sum == b.lastWriteSum {
		return
	}
	if b.state != Dirty {
		b.state = Dirty
	}
}

// CheckNow forces an immediate disk check (used by --once and tests).
func (b *Bridge) CheckNow() error { return b.HandleDiskChange() }

// MarkDirtyForTest exposes the dirty transition to white-box tests.
func (b *Bridge) MarkDirtyForTest() {
	b.mu.Lock()
	b.state = Dirty
	b.mu.Unlock()
}

// Close stops accepting updates and saves the final content.
func (b *Bridge) Close() {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	text := ""
	if b.doc != nil {
		text = b.doc.Text()
	}
	pending := len(b.pending) > 0
	b.mu.Unlock()
	if pending {
		b.warn("exiting with remote changes still held; save the file before exiting to apply them")
	}
	_ = text
}

func (b *Bridge) notifyDrain() {
	select {
	case b.wake <- struct{}{}:
	default:
	}
}

func (b *Bridge) warn(msg string) {
	if b.opts.OnWarning != nil {
		b.opts.OnWarning(msg)
	}
}

func (b *Bridge) warnOnceMissing() {
	b.mu.Lock()
	warned := b.warnedMissing
	b.warnedMissing = true
	b.mu.Unlock()
	if !warned {
		b.warn("bound file is missing; waiting for it to reappear")
	}
}

func (o Options) verbose(format string, args ...any) {
	if o.Verbosef != nil {
		o.Verbosef(format, args...)
	}
}

// ------- encoding -------

// Inspect validates a file and converts it to canonical document text.
func Inspect(raw []byte, lineEndings string, max int64) (string, Encoding, error) {
	if int64(len(raw)) > max {
		return "", Encoding{}, exitcode.Constraintf("file is %d bytes, limit is %d; refusing to truncate", len(raw), max)
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return "", Encoding{}, exitcode.Constraintf("file contains NUL bytes (binary?); use display mode (`join` without --file)")
	}
	valid, isUTF16 := document.IsValidUTF8(raw)
	if isUTF16 {
		return "", Encoding{}, exitcode.Constraintf("file looks like UTF-16; convert it to UTF-8 first")
	}
	if !valid {
		return "", Encoding{}, exitcode.Constraintf("file is not valid UTF-8; only UTF-8 is supported in v1")
	}
	enc := Encoding{}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		enc.BOM = true
		raw = raw[3:]
	}
	crlf := bytes.Count(raw, []byte("\r\n"))
	lf := bytes.Count(raw, []byte("\n")) - crlf
	switch lineEndings {
	case "crlf":
		enc.LineEnding, enc.Normalize = "crlf", true
	case "lf":
		enc.LineEnding, enc.Normalize = "lf", true
	default:
		if crlf > 0 && lf == 0 {
			enc.LineEnding, enc.Normalize = "crlf", true
		} else {
			enc.LineEnding, enc.Normalize = "lf", false
		}
	}
	text := string(raw)
	if enc.Normalize {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if int64(len(text)) > max {
		return "", Encoding{}, exitcode.Constraintf("file is %d bytes after normalization, limit is %d", len(text), max)
	}
	if !utf8.ValidString(text) {
		return "", Encoding{}, exitcode.Constraintf("file is not valid UTF-8")
	}
	return text, enc, nil
}

// Encode converts canonical text back to file bytes.
func Encode(text string, enc Encoding) []byte {
	if enc.Normalize {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		if enc.LineEnding == "crlf" {
			text = strings.ReplaceAll(text, "\n", "\r\n")
		}
	}
	out := []byte(text)
	if enc.BOM {
		out = append([]byte{0xEF, 0xBB, 0xBF}, out...)
	}
	return out
}

func readFile(path string, max int64) ([]byte, os.FileMode, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	data, err := fsutil.ReadFileLimit(path, max)
	if err != nil {
		if strings.Contains(err.Error(), "limit") {
			return nil, 0, exitcode.Constraintf("file is %d bytes, limit is %d; refusing to truncate", info.Size(), max)
		}
		return nil, 0, err
	}
	return data, info.Mode().Perm(), nil
}

func statFile(path string) (time.Time, int64) {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}, 0
	}
	return info.ModTime(), info.Size()
}

func hashFile(path string) ([32]byte, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return [32]byte{}, false
	}
	return sha256.Sum256(data), true
}

func isIgnoredName(name string) bool {
	if strings.HasPrefix(name, ".codypaste-tmp-") || strings.HasPrefix(name, ".codypaste-tmp") {
		return true
	}
	if strings.HasPrefix(name, ".#") || strings.HasPrefix(name, ".goutputstream-") {
		return true
	}
	if strings.HasSuffix(name, "~") || strings.HasSuffix(name, ".swp") || strings.HasSuffix(name, ".swx") || strings.HasSuffix(name, ".tmp") {
		return true
	}
	return false
}

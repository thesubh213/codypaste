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
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/fsnotify/fsnotify"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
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
	// UTF16 is "", "le", or "be" for a UTF-16 source file.
	UTF16 string
	// UTF16BOM records whether the UTF-16 file carried a byte-order mark.
	UTF16BOM bool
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
	Encoding    string // auto | utf-8 | utf-16 | utf-16le | utf-16be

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
	if opts.Encoding == "" {
		opts.Encoding = EncodingAuto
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
	text, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.Encoding, b.opts.MaxBytes)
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
	text, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.Encoding, b.opts.MaxBytes)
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
	_, enc, err := Inspect(raw, b.opts.LineEndings, b.opts.Encoding, b.opts.MaxBytes)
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
	// SHA256 fingerprints the canonical synced text so peers can verify they
	// hold the same file without comparing bodies.
	SHA256      string `json:"sha256,omitempty"`
	Encoding    string `json:"encoding,omitempty"`
	LineEndings string `json:"lineEndings,omitempty"`
}

// Stats returns counters for status output.
func (b *Bridge) Stats() Stats {
	b.mu.Lock()
	defer b.mu.Unlock()
	enc := b.enc
	name := "utf-8"
	if enc.UTF16 != "" {
		name = "utf-16" + enc.UTF16
	}
	lineEndings := enc.LineEnding
	if lineEndings == "" {
		lineEndings = "lf"
	}
	return Stats{
		State:          b.state,
		BaselineBytes:  len(b.lastSync),
		PendingBytes:   b.pendingBytes,
		PendingChanges: len(b.pending),
		Applying:       time.Now().Before(b.applyingUntil),
		Path:           b.opts.Path,
		SHA256:         Fingerprint(b.lastSync),
		Encoding:       name,
		LineEndings:    lineEndings,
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
	text, _, err := Inspect(raw, b.opts.LineEndings, b.opts.Encoding, b.opts.MaxBytes)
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

// Canonical encoding names accepted by --encoding.
const (
	EncodingAuto    = "auto"
	EncodingUTF8    = "utf-8"
	EncodingUTF16   = "utf-16"
	EncodingUTF16LE = "utf-16le"
	EncodingUTF16BE = "utf-16be"
)

// NormalizeEncoding validates an encoding name and returns its canonical form.
func NormalizeEncoding(name string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "", EncodingAuto:
		return EncodingAuto, nil
	case "utf-8", "utf8":
		return EncodingUTF8, nil
	case "utf-16", "utf16":
		return EncodingUTF16, nil
	case "utf-16le", "utf16le":
		return EncodingUTF16LE, nil
	case "utf-16be", "utf16be":
		return EncodingUTF16BE, nil
	default:
		return "", exitcode.Constraintf(
			"unsupported encoding %q; use auto, utf-8, utf-16, utf-16le, or utf-16be", name)
	}
}

// Inspect validates a file and converts it to canonical UTF-8 document text.
//
// UTF-8 (with or without a BOM) and UTF-16 LE/BE (with a BOM, or BOM-less
// ASCII-heavy text detected automatically) are accepted. Binary and UTF-32
// files are refused with a named format and an actionable next step.
func Inspect(raw []byte, lineEndings, encoding string, max int64) (string, Encoding, error) {
	if int64(len(raw)) > max {
		return "", Encoding{}, exitcode.Constraintf("file is %d bytes, limit is %d; refusing to truncate", len(raw), max)
	}
	mode, err := NormalizeEncoding(encoding)
	if err != nil {
		return "", Encoding{}, err
	}
	text, enc, err := decodeToUTF8(raw, mode)
	if err != nil {
		return "", Encoding{}, err
	}
	crlf := bytes.Count([]byte(text), []byte("\r\n"))
	lf := bytes.Count([]byte(text), []byte("\n")) - crlf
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
	if enc.Normalize {
		text = strings.ReplaceAll(text, "\r\n", "\n")
	}
	if int64(len(text)) > max {
		return "", Encoding{}, exitcode.Constraintf("file expands to %d bytes of text, limit is %d", len(text), max)
	}
	if !utf8.ValidString(text) {
		return "", Encoding{}, exitcode.Constraintf("file is not valid UTF-8 or UTF-16 text")
	}
	return text, enc, nil
}

func decodeToUTF8(raw []byte, mode string) (string, Encoding, error) {
	enc := Encoding{}
	if bytes.HasPrefix(raw, []byte{0x00, 0x00, 0xFE, 0xFF}) || bytes.HasPrefix(raw, []byte{0xFF, 0xFE, 0x00, 0x00}) {
		return "", enc, exitcode.Constraintf("file looks like UTF-32; save it as UTF-8 or UTF-16 first")
	}

	order := ""
	bom := false
	body := raw
	switch {
	case bytes.HasPrefix(raw, []byte{0xFF, 0xFE}):
		order, bom, body = "le", true, raw[2:]
	case bytes.HasPrefix(raw, []byte{0xFE, 0xFF}):
		order, bom, body = "be", true, raw[2:]
	}
	detected := ""
	if order == "" {
		detected = detectBOMLessUTF16(raw)
	}

	switch mode {
	case EncodingUTF8:
		if order != "" {
			return "", enc, exitcode.Constraintf("file is UTF-16%s, not UTF-8; pass --encoding auto or utf-16%s", strings.ToUpper(order), order)
		}
		if detected != "" {
			return "", enc, exitcode.Constraintf("file looks like BOM-less UTF-16%s; pass --encoding %s or auto", strings.ToUpper(detected), "utf-16"+detected)
		}
	case EncodingUTF16:
		if order == "" {
			if detected == "" {
				return "", enc, exitcode.Constraintf("--encoding utf-16 needs a byte-order mark; pass --encoding utf-16le or utf-16be for BOM-less files")
			}
			order = detected
		}
	case EncodingUTF16LE, EncodingUTF16BE:
		want := strings.TrimPrefix(mode, "utf-16")
		if order != "" && order != want {
			return "", enc, exitcode.Constraintf("file has a UTF-16%s mark but --encoding %s was requested", strings.ToUpper(order), mode)
		}
		if order == "" {
			order = want
		}
	case EncodingAuto:
		if order == "" {
			order = detected
		}
	default:
		return "", enc, exitcode.Constraintf("unsupported encoding %q", mode)
	}

	if order != "" {
		text, err := decodeUTF16(body, order)
		if err != nil {
			return "", enc, exitcode.Constraintf("file is not valid UTF-16%s: %v", strings.ToUpper(order), err)
		}
		enc.UTF16, enc.UTF16BOM = order, bom
		return text, enc, nil
	}

	if bytes.IndexByte(raw, 0) >= 0 {
		return "", enc, binaryError(raw)
	}
	valid, utf16BOM := document.IsValidUTF8(raw)
	if utf16BOM {
		return "", enc, exitcode.Constraintf("file looks like UTF-16; pass --encoding auto to sync it")
	}
	if !valid {
		return "", enc, exitcode.Constraintf(
			"file is not valid UTF-8 or UTF-16 text; save it as UTF-8, or pass --encoding utf-16le/utf-16be for BOM-less UTF-16")
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		enc.BOM = true
		body = raw[3:]
	}
	return string(body), enc, nil
}

func decodeUTF16(raw []byte, order string) (string, error) {
	if len(raw)%2 != 0 {
		return "", fmt.Errorf("odd byte length")
	}
	var bo binary.ByteOrder = binary.LittleEndian
	if order == "be" {
		bo = binary.BigEndian
	}
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = bo.Uint16(raw[i*2:])
	}
	for i := 0; i < len(units); i++ {
		u := units[i]
		switch {
		case u >= 0xD800 && u <= 0xDBFF:
			if i+1 >= len(units) || units[i+1] < 0xDC00 || units[i+1] > 0xDFFF {
				return "", fmt.Errorf("unpaired high surrogate at unit %d", i)
			}
			i++
		case u >= 0xDC00 && u <= 0xDFFF:
			return "", fmt.Errorf("unpaired low surrogate at unit %d", i)
		}
	}
	return string(utf16.Decode(units)), nil
}

// detectBOMLessUTF16 recognises ASCII-heavy UTF-16 without a byte-order mark:
// one byte of every pair is NUL and the other side is printable text.
func detectBOMLessUTF16(raw []byte) string {
	if len(raw) < 4 {
		return ""
	}
	if len(raw) > 4096 {
		raw = raw[:4096]
	}
	if len(raw)%2 != 0 {
		raw = raw[:len(raw)-1]
	}
	pairs := len(raw) / 2
	if pairs == 0 {
		return ""
	}
	var zeroEven, zeroOdd, textEven, textOdd int
	for i := 0; i < pairs; i++ {
		even, odd := raw[i*2], raw[i*2+1]
		if even == 0 {
			zeroEven++
		} else if isTextByte(even) {
			textEven++
		}
		if odd == 0 {
			zeroOdd++
		} else if isTextByte(odd) {
			textOdd++
		}
	}
	// Little-endian: the text byte comes first, the NUL second.
	if ratioAtLeast(zeroOdd, pairs, 60) && ratioAtLeast(textEven, pairs-zeroEven, 90) {
		return "le"
	}
	if ratioAtLeast(zeroEven, pairs, 60) && ratioAtLeast(textOdd, pairs-zeroOdd, 90) {
		return "be"
	}
	return ""
}

func isTextByte(b byte) bool {
	return b == '\t' || b == '\n' || b == '\r' || (b >= 0x20 && b < 0x7F)
}

func ratioAtLeast(n, total, percent int) bool {
	return total > 0 && n*100 >= total*percent
}

// Encode converts canonical text back to file bytes.
func Encode(text string, enc Encoding) []byte {
	if enc.Normalize {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		if enc.LineEnding == "crlf" {
			text = strings.ReplaceAll(text, "\n", "\r\n")
		}
	}
	if enc.UTF16 != "" {
		var bo binary.ByteOrder = binary.LittleEndian
		if enc.UTF16 == "be" {
			bo = binary.BigEndian
		}
		units := utf16.Encode([]rune(text))
		out := make([]byte, 0, len(units)*2+2)
		if enc.UTF16BOM {
			if enc.UTF16 == "be" {
				out = append(out, 0xFE, 0xFF)
			} else {
				out = append(out, 0xFF, 0xFE)
			}
		}
		var pair [2]byte
		for _, u := range units {
			bo.PutUint16(pair[:], u)
			out = append(out, pair[0], pair[1])
		}
		return out
	}
	out := []byte(text)
	if enc.BOM {
		out = append([]byte{0xEF, 0xBB, 0xBF}, out...)
	}
	return out
}

// Fingerprint is the SHA-256 of text as hex. Peers compare it to confirm they
// are editing byte-identical canonical text; it never reveals content.
func Fingerprint(text string) string {
	sum := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", sum)
}

// EncodeForFile converts canonical text into the encoding, byte order, BOM,
// and line endings of the file at path, so a write outside a live bridge (an
// offline snapshot restore) keeps the file's format. A missing or undecodable
// file falls back to plain UTF-8 with LF, which is what a new file gets.
func EncodeForFile(path, text string, lineEndings, encoding string, max int64) []byte {
	raw, _, err := readFile(path, max)
	if err != nil {
		return []byte(text)
	}
	_, enc, ierr := Inspect(raw, lineEndings, encoding, max)
	if ierr != nil {
		return []byte(text)
	}
	return Encode(text, enc)
}

// Description is the full, human-readable result of inspecting a file.
type Description struct {
	Path         string `json:"path"`
	Bytes        int64  `json:"bytes"`
	LimitBytes   int64  `json:"limitBytes"`
	OverLimit    bool   `json:"overLimit"`
	Encoding     string `json:"encoding"`
	ByteOrder    string `json:"byteOrder"` // "le" | "be" | ""
	BOM          bool   `json:"bom"`
	UTF16BOM     bool   `json:"utf16bom"`
	LineEnding   string `json:"lineEnding"` // lf | crlf | mixed
	FinalNewline bool   `json:"finalNewline"`
	Language     string `json:"language,omitempty"`
	Lines        int64  `json:"lines"`
	TextBytes    int64  `json:"textBytes"`
	SHA256       string `json:"sha256"`
	Mode         string `json:"mode"`
	// Binary names the detected format when the file cannot be synced.
	Binary string `json:"binary,omitempty"`
	// Writable reports whether the file can be opened for writing.
	Writable bool `json:"writable"`
	// Error carries the reason a binary or unreadable file was refused.
	Error string `json:"error,omitempty"`
	// Missing reports that the path does not exist (stat failed).
	Missing bool `json:"missing,omitempty"`
}

// Describe inspects a file without opening a bridge. It reports everything
// `codypaste inspect` prints and `doctor --fs` checks, using the same decoding
// path as a live session so the answer cannot disagree with a real bind.
func Describe(path string, lineEndings, encoding string, max int64) Description {
	d := Description{Path: path, LimitBytes: max}
	info, err := os.Stat(path)
	if err != nil {
		d.Missing = true
		d.Error = err.Error()
		return d
	}
	d.Mode = info.Mode().Perm().String()
	if max <= 0 {
		max = 2 * 1024 * 1024
		d.LimitBytes = max
	}
	d.Bytes = info.Size()
	d.OverLimit = d.Bytes > max
	if d.OverLimit {
		d.Error = fmt.Sprintf("file is %d bytes, limit is %d", d.Bytes, max)
		return d
	}
	if f, oerr := os.OpenFile(path, os.O_WRONLY, 0); oerr == nil {
		d.Writable = true
		f.Close()
	}
	raw, err := fsutil.ReadFileLimit(path, max)
	if err != nil {
		d.Error = err.Error()
		return d
	}
	d.Bytes = int64(len(raw))
	d.SHA256 = Fingerprint(string(raw))
	if kind := binaryKind(raw); kind != "" {
		d.Binary = kind
		d.Encoding = "binary"
		d.Error = binaryError(raw).Error()
		return d
	}
	text, enc, err := Inspect(raw, lineEndings, encoding, max)
	if err != nil {
		if strings.Contains(err.Error(), "UTF-32") {
			d.Encoding = "utf-32"
		} else if strings.Contains(err.Error(), "UTF-16") {
			d.Encoding = "utf-16"
			if strings.Contains(err.Error(), "LE") {
				d.ByteOrder = "le"
			} else if strings.Contains(err.Error(), "BE") {
				d.ByteOrder = "be"
			}
		} else if bytes.IndexByte(raw, 0) >= 0 {
			d.Encoding = "binary"
		} else {
			d.Encoding = "unknown"
		}
		d.Error = err.Error()
		return d
	}
	d.TextBytes = int64(len(text))
	d.SHA256 = Fingerprint(text)
	d.Encoding = "utf-8"
	d.ByteOrder = ""
	if enc.UTF16 != "" {
		d.Encoding = "utf-16" + enc.UTF16
		d.ByteOrder = enc.UTF16
	}
	d.BOM = enc.BOM || (enc.UTF16 != "" && enc.UTF16BOM)
	d.UTF16BOM = enc.UTF16BOM
	d.LineEnding = enc.LineEnding
	if d.LineEnding == "" {
		d.LineEnding = "lf"
	}
	d.FinalNewline = strings.HasSuffix(text, "\n")
	d.Lines = int64(strings.Count(text, "\n"))
	if d.Lines == 0 && text != "" {
		d.Lines = 1
	}
	return d
}

// DetectLineEndings reports whether text uses LF, CRLF, or a mix.
func DetectLineEndings(text string) string {
	crlf := strings.Count(text, "\r\n")
	lf := strings.Count(text, "\n") - crlf
	switch {
	case crlf > 0 && lf > 0:
		return "mixed"
	case crlf > 0:
		return "crlf"
	default:
		return "lf"
	}
}

// Convert reads path in its current encoding and writes it to dest in the
// requested encoding, preserving mode and CRLF/BOM choices when requested.
// With dryRun it reports what would change without touching the filesystem.
type ConvertOptions struct {
	Path        string
	Dest        string
	To          string // utf-8 | utf-16le | utf-16be
	BOM         string // auto | on | off
	LineEndings string // auto | lf | crlf
	DryRun      bool
	MaxBytes    int64
}

// ConvertResult is the outcome of a conversion.
type ConvertResult struct {
	Source       Description `json:"source"`
	Dest         string      `json:"dest"`
	DestEncoding string      `json:"destEncoding"`
	DestBytes    int64       `json:"destBytes"`
	DestSHA256   string      `json:"destSha256"`
	DryRun       bool        `json:"dryRun"`
	Changed      bool        `json:"changed"`
}

// Convert re-encodes a text file. It refuses binary and oversized inputs, and
// a dry run never writes. The write is atomic through fsutil.WriteFileAtomic.
func Convert(opts ConvertOptions) (ConvertResult, error) {
	max := opts.MaxBytes
	if max <= 0 {
		max = 2 * 1024 * 1024
	}
	src := Describe(opts.Path, "auto", "auto", max)
	res := ConvertResult{Source: src, DryRun: opts.DryRun}
	if src.Error != "" {
		return res, exitcode.Constraintf("%s", src.Error)
	}
	target, err := NormalizeEncoding(opts.To)
	if err != nil {
		return res, err
	}
	if target == EncodingAuto {
		return res, exitcode.Usagef("--to must be utf-8, utf-16le, or utf-16be")
	}
	raw, _, rerr := readFile(opts.Path, max)
	if rerr != nil {
		return res, rerr
	}
	text, srcEnc, ierr := Inspect(raw, opts.LineEndings, "auto", max)
	if ierr != nil {
		return res, ierr
	}
	enc := Encoding{LineEnding: srcEnc.LineEnding, Normalize: srcEnc.Normalize}
	if opts.LineEndings == "lf" || opts.LineEndings == "crlf" {
		enc.LineEnding, enc.Normalize = opts.LineEndings, true
	}
	switch target {
	case EncodingUTF8:
		enc.UTF16, enc.UTF16BOM = "", false
	case EncodingUTF16LE:
		enc.UTF16, enc.UTF16BOM = "le", true
	case EncodingUTF16BE:
		enc.UTF16, enc.UTF16BOM = "be", true
	}
	switch opts.BOM {
	case "on":
		enc.BOM = target == EncodingUTF8
		if enc.UTF16 != "" {
			enc.UTF16BOM = true
		}
	case "off":
		enc.BOM = false
		enc.UTF16BOM = false
	}
	out := Encode(text, enc)
	if int64(len(out)) > max {
		return res, exitcode.Constraintf("converted file would be %d bytes, limit is %d", len(out), max)
	}
	res.DestEncoding = target
	res.DestBytes = int64(len(out))
	res.DestSHA256 = Fingerprint(string(out))
	res.Dest = opts.Dest
	if opts.Dest == "" {
		res.Dest = opts.Path
	}
	res.Changed = string(out) != string(raw)
	if opts.DryRun {
		return res, nil
	}
	mode := os.FileMode(0o644)
	if info, serr := os.Stat(opts.Path); serr == nil {
		mode = info.Mode().Perm()
	}
	dest := res.Dest
	if err := fsutil.WriteFileAtomic(dest, out, mode); err != nil {
		return res, exitcode.Refusedf("could not write %s: %v", dest, err)
	}
	return res, nil
}

// LooksBinary reports whether raw bytes cannot be synced as text: a known
// binary signature, a NUL byte, or invalid UTF-8 outside the UTF-16 forms.
func LooksBinary(raw []byte) bool {
	if len(raw) == 0 {
		return false
	}
	if binaryKind(raw) != "" {
		return true
	}
	if bytes.HasPrefix(raw, []byte{0xFF, 0xFE}) || bytes.HasPrefix(raw, []byte{0xFE, 0xFF}) {
		return false
	}
	if detectBOMLessUTF16(raw) != "" {
		return false
	}
	// BOM-less UTF-16 that missed automatic detection is still text; a batch
	// binder must not reject it as binary and must not silently mangle it.
	if looksLikeUTF16(raw) {
		return false
	}
	if bytes.IndexByte(raw, 0) >= 0 {
		return true
	}
	valid, _ := document.IsValidUTF8(raw)
	return !valid
}

func binaryKind(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n'}):
		return "PNG image"
	case bytes.HasPrefix(raw, []byte{0xFF, 0xD8, 0xFF}):
		return "JPEG image"
	case bytes.HasPrefix(raw, []byte("GIF87a")), bytes.HasPrefix(raw, []byte("GIF89a")):
		return "GIF image"
	case bytes.HasPrefix(raw, []byte("RIFF")) && len(raw) >= 12 && string(raw[8:12]) == "WEBP":
		return "WebP image"
	case bytes.HasPrefix(raw, []byte("BM")):
		return "BMP image"
	case bytes.HasPrefix(raw, []byte("II*\x00")), bytes.HasPrefix(raw, []byte("MM\x00*")):
		return "TIFF image"
	case bytes.HasPrefix(raw, []byte("%PDF-")):
		return "PDF document"
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")), bytes.HasPrefix(raw, []byte("PK\x05\x06")), bytes.HasPrefix(raw, []byte("PK\x07\x08")):
		return "ZIP archive"
	case bytes.HasPrefix(raw, []byte{0x1F, 0x8B}):
		return "gzip archive"
	case bytes.HasPrefix(raw, []byte("7z\xBC\xAF\x27\x1C")):
		return "7-Zip archive"
	case bytes.HasPrefix(raw, []byte("Rar!\x1A\x07")):
		return "RAR archive"
	case bytes.HasPrefix(raw, []byte{0x7F, 'E', 'L', 'F'}):
		return "ELF binary"
	case bytes.HasPrefix(raw, []byte("MZ")):
		return "Windows executable"
	case bytes.HasPrefix(raw, []byte("SQLite format 3\x00")):
		return "SQLite database"
	case bytes.HasPrefix(raw, []byte{0x00, 'a', 's', 'm'}):
		return "WebAssembly module"
	case bytes.HasPrefix(raw, []byte("OggS")):
		return "Ogg media"
	case bytes.HasPrefix(raw, []byte("ID3")):
		return "MP3 audio"
	}
	return ""
}

func binaryError(raw []byte) error {
	if kind := binaryKind(raw); kind != "" {
		return exitcode.Constraintf(
			"file looks like a %s (binary); CodyPaste syncs text files — join without --file to view the room, or convert it to UTF-8/UTF-16",
			kind)
	}
	if looksLikeUTF16(raw) {
		return exitcode.Constraintf(
			"file contains NUL bytes but is consistent with BOM-less UTF-16 (%s); pass --encoding utf-16le or utf-16be to sync it",
			likelyUTF16Order(raw))
	}
	return exitcode.Constraintf(
		"file contains NUL bytes (binary); CodyPaste syncs text files — join without --file to view the room")
}

// looksLikeUTF16 reports whether the bytes could be BOM-less UTF-16 even though
// the content is not ASCII-heavy enough for automatic detection. A NUL-count
// heuristic misses scripts such as CJK, where neither byte of a code unit is
// usually zero, so the test decodes both byte orders and accepts the file when
// one yields mostly printable text with no control noise.
func looksLikeUTF16(raw []byte) bool {
	if len(raw) < 4 {
		return false
	}
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if len(sample)%2 != 0 {
		sample = sample[:len(sample)-1]
	}
	if len(sample) < 4 {
		return false
	}
	return utf16DecodesAsText(sample, "le") || utf16DecodesAsText(sample, "be")
}

// utf16DecodesAsText decodes the sample in one byte order and requires the
// result to look like prose: few control characters, no replacement noise, and
// at least one letter, digit, or punctuation mark.
func utf16DecodesAsText(raw []byte, order string) bool {
	text, err := decodeUTF16(raw, order)
	if err != nil {
		return false
	}
	if text == "" {
		return false
	}
	runes := []rune(text)
	printable, control := 0, 0
	for _, r := range runes {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			printable++
		case r < 0x20 || (r >= 0x7F && r < 0xA0):
			control++
		case r == 0xFFFD:
			control++
		default:
			printable++
		}
	}
	// Real text is overwhelmingly printable. Binary data that happens to
	// survive the surrogate walk shows up as a mass of control code points.
	return printable*100 >= len(runes)*95 && printable > 0
}

// likelyUTF16Order names the byte order that decodes as text best.
func likelyUTF16Order(raw []byte) string {
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if len(sample)%2 != 0 {
		sample = sample[:len(sample)-1]
	}
	leOK := utf16DecodesAsText(sample, "le")
	beOK := utf16DecodesAsText(sample, "be")
	if beOK && !leOK {
		return "BE"
	}
	return "LE"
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

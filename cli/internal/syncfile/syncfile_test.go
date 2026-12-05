package syncfile

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "syncfile-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// clone builds a peer replica that shares the source's history, exactly as a
// real peer does after the handshake. Two independent documents would each
// hold their own inserts and merge to duplicated text, which is correct CRDT
// behaviour but not what a peer ever sees.
func clone(t *testing.T, src *document.Document) *document.Document {
	t.Helper()
	peer := document.New("")
	if err := peer.Apply(src.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	return peer
}

// A local save must reach the document as a differential edit.
func TestLocalEditBecomesUpdate(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "a.txt")
	writeFile(t, path, "hello world\n")

	var updates [][]byte
	b := New(Options{Path: path, OnLocalUpdate: func(u []byte) { updates = append(updates, u) }})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())

	writeFile(t, path, "hello there world\n")
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if len(updates) != 1 {
		t.Fatalf("want exactly one update, got %d", len(updates))
	}
	if err := peer.Apply(updates[0]); err != nil {
		t.Fatal(err)
	}
	if got := peer.Text(); got != "hello there world\n" {
		t.Fatalf("peer text = %q", got)
	}
	b.Close()
}

// A remote update is applied atomically to disk and does not echo back.
func TestRemoteAppliedNoEcho(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "b.txt")
	writeFile(t, path, "base\n")

	var local [][]byte
	b := New(Options{Path: path, OnLocalUpdate: func(u []byte) { local = append(local, u) }})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("base\n", "remote change\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "remote change\n" {
		t.Fatalf("file = %q", got)
	}

	// The watcher must see no local change: the file matches the baseline.
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if len(local) != 0 {
		t.Fatalf("echo: %d local updates after a remote write", len(local))
	}
	b.Close()
}

// A remote update must not overwrite unsynced local bytes.
func TestDirtyHold(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "c.txt")
	writeFile(t, path, "v1\n")

	var warnings []string
	b := New(Options{
		Path:      path,
		OnWarning: func(m string) { warnings = append(warnings, m) },
	})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("v1\n", "remote edit\n")
	if err != nil {
		t.Fatal(err)
	}

	// Local edit lands on disk before the merge: the disk is dirty now.
	writeFile(t, path, "local edit\n")
	b.MarkDirtyForTest()

	// Remote update arrives while dirty: it must be held, not written.
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "local edit\n" {
		t.Fatalf("remote overwrote local bytes: %q", got)
	}
	stats := b.Stats()
	if stats.PendingChanges == 0 {
		t.Fatal("expected a held remote change")
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], "pending") {
		t.Fatalf("expected a pending warning, got %v", warnings)
	}

	// Saving the local edit merges, then the held change is applied.
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if err := b.TryDrain(); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got == "local edit\n" {
		t.Fatalf("held change never applied: %q", got)
	}
	b.Close()
}

// CRLF and a missing final newline round-trip byte-identically.
func TestLineEndingsRoundTrip(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "crlf.txt")
	writeFile(t, path, "one\r\ntwo\r\nthree")

	b := New(Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if got := b.Doc().Text(); got != "one\ntwo\nthree" {
		t.Fatalf("canonical text = %q", got)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("one\ntwo\nthree", "one\ntwo\nTHREE")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "one\r\ntwo\r\nTHREE" {
		t.Fatalf("file = %q", got)
	}
	b.Close()
}

func TestRefusesBinaryAndOversize(t *testing.T) {
	dir := tempDir(t)
	bin := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(bin, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := New(Options{Path: bin})
	if err := b.Open(); err == nil {
		t.Fatal("expected NUL-byte file to be refused")
	}

	big := filepath.Join(dir, "big.txt")
	writeFile(t, big, strings.Repeat("x", 2048))
	b2 := New(Options{Path: big, MaxBytes: 1024})
	if err := b2.Open(); err == nil {
		t.Fatal("expected oversize file to be refused")
	}

	utf16 := filepath.Join(dir, "u16.txt")
	if err := os.WriteFile(utf16, []byte{0xFF, 0xFE, 'a', 0, 'b', 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	b3 := New(Options{Path: utf16})
	if err := b3.Open(); err != nil {
		t.Fatalf("UTF-16 LE file was refused: %v", err)
	}
	if got := b3.Doc().Text(); got != "ab" {
		t.Fatalf("UTF-16 text = %q", got)
	}
	b3.Close()
}

func TestAtomicWriteNeverLeavesFragment(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "d.txt")
	writeFile(t, path, "original\n")

	b := New(Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if err := b.SetBaselineForce("replaced\n", true); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "replaced\n" {
		t.Fatalf("file = %q", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".codypaste-tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
	b.Close()
}

func TestReadOnlyNeverWrites(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "ro.txt")
	writeFile(t, path, "mine\n")

	b := New(Options{Path: path, ReadOnly: true})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("mine\n", "theirs\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "mine\n" {
		t.Fatalf("read-only binding wrote: %q", got)
	}
	b.Close()
}

// A join must never overwrite the local file before conflict resolution, even
// though remote updates are merged into the replica for the comparison.
func TestJoinDoesNotWriteBeforeResolve(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "join.txt")
	writeFile(t, path, "local content\n")

	var localUpdates int
	b := New(Options{Path: path, OnLocalUpdate: func([]byte) { localUpdates++ }})
	if err := b.OpenEmpty(); err != nil {
		t.Fatal(err)
	}
	remote := clone(t, document.New("remote content\n"))
	if _, err := remote.ApplyDiff("remote content\n", "remote content v2\n"); err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(remote.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "local content\n" {
		t.Fatalf("join overwrote the local file before resolution: %q", got)
	}
	if got := b.Doc().Text(); got != "remote content v2\n" {
		t.Fatalf("replica text = %q", got)
	}
	if localUpdates != 0 {
		t.Fatalf("join transmitted %d local updates before resolution", localUpdates)
	}

	if err := b.ResolveJoin(b.Doc().Text(), "remote", nil); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "remote content v2\n" {
		t.Fatalf("remote choice did not write: %q", got)
	}
	b.Close()
}

func TestJoinLocalWinsKeepsDisk(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "joinlocal.txt")
	writeFile(t, path, "mine\n")

	b := New(Options{Path: path})
	if err := b.OpenEmpty(); err != nil {
		t.Fatal(err)
	}
	remote := clone(t, document.New("theirs\n"))
	if err := b.ApplyRemote(remote.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	// A save that lands during the prompt must become the local choice.
	writeFile(t, path, "mine, edited\n")
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if err := b.ResolveJoin(b.Doc().Text(), "local", nil); err != nil {
		t.Fatal(err)
	}
	if got := b.Doc().Text(); got != "mine, edited\n" {
		t.Fatalf("local choice text = %q", got)
	}
	if got := readText(t, path); got != "mine, edited\n" {
		t.Fatalf("file = %q", got)
	}
	// After resolution, remote updates apply normally.
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("mine, edited\n", "merged\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "merged\n" {
		t.Fatalf("post-resolution write = %q", got)
	}
	b.Close()
}

func TestJoinConflictWithoutPolicyFails(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "conflict.txt")
	writeFile(t, path, "local\n")
	b := New(Options{Path: path})
	if err := b.OpenEmpty(); err != nil {
		t.Fatal(err)
	}
	remote := clone(t, document.New("remote\n"))
	if err := b.ApplyRemote(remote.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	if err := b.ResolveJoin(b.Doc().Text(), "ask", nil); err == nil {
		t.Fatal("expected ask without a prompt to fail")
	}
	if got := readText(t, path); got != "local\n" {
		t.Fatalf("failed resolution wrote the file: %q", got)
	}
}

func TestMissingFileWarnsOnce(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "gone.txt")
	writeFile(t, path, "here\n")
	var warnings []string
	b := New(Options{Path: path, OnWarning: func(m string) { warnings = append(warnings, m) }})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_ = b.HandleDiskChange()
	_ = b.HandleDiskChange()
	count := 0
	for _, w := range warnings {
		if strings.Contains(w, "missing") {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("missing-file warning printed %d times: %v", count, warnings)
	}
	writeFile(t, path, "back\n")
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	_ = b.HandleDiskChange()
	count = 0
	for _, w := range warnings {
		if strings.Contains(w, "missing") {
			count++
		}
	}
	if count != 2 {
		t.Fatalf("expected one warning per disappearance, got %d: %v", count, warnings)
	}
	b.Close()
}

// An update that arrives during the echo-suppression window is queued but
// must drain by itself once the window closes; it is not a dirty hold.
func TestApplyWindowQueueDrains(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "window.txt")
	writeFile(t, path, "base\n")

	b := New(Options{Path: path, ApplyWindow: 40 * time.Millisecond})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	first, err := peer.ApplyDiff("base\n", "one\n")
	if err != nil {
		t.Fatal(err)
	}
	second, err := peer.ApplyDiff("one\n", "two\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(first); err != nil {
		t.Fatal(err)
	}
	// Immediately after our own write, the second update is held.
	if err := b.ApplyRemote(second); err != nil {
		t.Fatal(err)
	}
	if stats := b.Stats(); stats.PendingChanges != 1 || stats.State == Dirty {
		t.Fatalf("apply-window queue stats = %+v", stats)
	}
	time.Sleep(80 * time.Millisecond)
	if err := b.TryDrain(); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "two\n" {
		t.Fatalf("drained file = %q", got)
	}
	if stats := b.Stats(); stats.PendingChanges != 0 || stats.State != Clean {
		t.Fatalf("post-drain stats = %+v", stats)
	}
	b.Close()
}

func TestNoWriteNeverTouchesDisk(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "nw.txt")
	writeFile(t, path, "mine\n")

	var local int
	b := New(Options{Path: path, NoWrite: true, OnLocalUpdate: func([]byte) { local++ }})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("mine\n", "theirs\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "mine\n" {
		t.Fatalf("--no-write wrote the file: %q", got)
	}
	if got := b.Doc().Text(); got != "theirs\n" {
		t.Fatalf("replica text = %q", got)
	}
	// Local saves are display-only too: nothing is transmitted.
	writeFile(t, path, "local edit\n")
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if local != 0 {
		t.Fatalf("--no-write transmitted %d updates", local)
	}
	b.Close()
}

func TestAtomicSaveRename(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "atomic-save.txt")
	writeFile(t, path, "v1\n")

	var updates atomic.Int32
	b := New(Options{
		Path:     path,
		Debounce: 20 * time.Millisecond,
		OnLocalUpdate: func(u []byte) {
			updates.Add(1)
		},
	})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = b.Run(ctx)
		close(done)
	}()
	time.Sleep(80 * time.Millisecond)
	// The editor writes a sibling temp file and renames it over the bound
	// path. The parent-directory watch must catch it.
	tmp := path + ".tmp-edit"
	writeFile(t, tmp, "v2\n")
	if err := os.Rename(tmp, path); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && updates.Load() == 0 {
		time.Sleep(20 * time.Millisecond)
	}
	if updates.Load() != 1 {
		t.Fatalf("updates = %d after an atomic save", updates.Load())
	}
	if got := b.Doc().Text(); got != "v2\n" {
		t.Fatalf("doc = %q", got)
	}
	// No echo after the write settles.
	time.Sleep(350 * time.Millisecond)
	if err := b.HandleDiskChange(); err != nil {
		t.Fatal(err)
	}
	if updates.Load() != 1 {
		t.Fatalf("echo: %d updates", updates.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not stop")
	}
	b.Close()
}

func TestForcedLineEndings(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "force-crlf.txt")
	writeFile(t, path, "one\ntwo\n")
	b := New(Options{Path: path, LineEndings: "crlf"})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("one\ntwo\n", "one\nTWO")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "one\r\nTWO" {
		t.Fatalf("forced CRLF file = %q", got)
	}
	b.Close()

	path2 := filepath.Join(dir, "force-lf.txt")
	writeFile(t, path2, "a\r\nb\r\n")
	b2 := New(Options{Path: path2, LineEndings: "lf"})
	if err := b2.Open(); err != nil {
		t.Fatal(err)
	}
	if got := b2.Doc().Text(); got != "a\nb\n" {
		t.Fatalf("forced LF canonical text = %q", got)
	}
	peer2 := clone(t, b2.Doc())
	update2, err := peer2.ApplyDiff("a\nb\n", "a\nB\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b2.ApplyRemote(update2); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path2); got != "a\nB\n" {
		t.Fatalf("forced LF file = %q", got)
	}
	b2.Close()
}

func TestFileSizeBoundary(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "exact.txt")
	writeFile(t, path, strings.Repeat("x", 1024))
	b := New(Options{Path: path, MaxBytes: 1024})
	if err := b.Open(); err != nil {
		t.Fatalf("a file exactly at the limit was refused: %v", err)
	}
	b.Close()

	writeFile(t, path, strings.Repeat("x", 1025))
	b2 := New(Options{Path: path, MaxBytes: 1024})
	err := b2.Open()
	if err == nil {
		t.Fatal("a file one byte over the limit was accepted")
	}
	if exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("oversize code = %d", exitcode.CodeOf(err))
	}
}

func TestBOMRoundTrip(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "bom.txt")
	if err := os.WriteFile(path, append([]byte{0xEF, 0xBB, 0xBF}, []byte("hello\n")...), 0o644); err != nil {
		t.Fatal(err)
	}
	b := New(Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if got := b.Doc().Text(); got != "hello\n" {
		t.Fatalf("canonical text = %q", got)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("hello\n", "hello there\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 3 || raw[0] != 0xEF || raw[1] != 0xBB || raw[2] != 0xBF {
		t.Fatalf("BOM was not preserved: %x", raw)
	}
	if string(raw[3:]) != "hello there\n" {
		t.Fatalf("content = %q", raw[3:])
	}
	b.Close()
}

func TestFinalNewlineChangeRoundTrip(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "final.txt")
	writeFile(t, path, "no newline")
	b := New(Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("no newline", "no newline\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "no newline\n" {
		t.Fatalf("file = %q", got)
	}
	b.Close()
}

func TestWatchDetectsEditorSave(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "w.txt")
	writeFile(t, path, "start\n")

	synced := make(chan string, 4)
	b := New(Options{
		Path:     path,
		Debounce: 20 * time.Millisecond,
		OnLocalUpdate: func(u []byte) {
			select {
			case synced <- "update":
			default:
			}
		},
	})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		_ = b.Run(ctx)
		close(done)
	}()

	time.Sleep(100 * time.Millisecond)
	writeFile(t, path, "start and more\n")
	select {
	case <-synced:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not report the save")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("watcher did not stop")
	}
	b.Close()
}

func TestComputeEditMinimal(t *testing.T) {
	cases := []struct{ old, next string }{
		{"abc", "abd"},
		{"abc", "xabc"},
		{"abc", "abcx"},
		{"abc", ""},
		{"", "abc"},
		{"a😀b", "a😀c"},
		{"multi\nline\ntext", "multi\nLINE\ntext"},
	}
	for _, c := range cases {
		idx, del, ins := document.ComputeEdit(c.old, c.next)
		got := applyEdit(c.old, idx, del, ins)
		if got != c.next {
			t.Fatalf("ComputeEdit(%q,%q) -> %q, want %q (idx %d del %d ins %q)",
				c.old, c.next, got, c.next, idx, del, ins)
		}
	}
}

func applyEdit(s string, index, deleteLen int, insert string) string {
	start := utf16ToByteIndex(s, index)
	end := utf16ToByteIndex(s, index+deleteLen)
	return s[:start] + insert + s[end:]
}

// utf16ToByteIndex converts a UTF-16 offset (as Y.Text uses) to a byte offset.
func utf16ToByteIndex(s string, units int) int {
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

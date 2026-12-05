// Package document wraps a Yjs Y.Text document and exposes the operations the
// file bridge needs: whole-text reads, differential edits, state vectors, and
// update encoding/decoding.
package document

import (
	"fmt"
	"sync"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/reearth/ygo/crdt"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

// ErrDiverged means the caller's expected baseline no longer matches the
// document. Applying an edit in that state could revert a peer's change.
var ErrDiverged = fmt.Errorf("document changed since the expected baseline")

// Document is one Y.Text CRDT replica.
type Document struct {
	mu   sync.Mutex
	doc  *crdt.Doc
	text *crdt.YText
}

// New creates a document containing initial.
func New(initial string) *Document {
	doc := crdt.New()
	text := doc.GetText("content")
	if initial != "" {
		doc.Transact(func(txn *crdt.Transaction) {
			text.Insert(txn, 0, initial, nil)
		})
	}
	return &Document{doc: doc, text: text}
}

// Text returns the current text.
func (d *Document) Text() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.text.ToString()
}

// UTF16Len returns the number of UTF-16 code units in s, matching Y.Text
// indices and JavaScript's String.length.
func (d *Document) UTF16Len() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.text.Len()
}

// StateVector returns the encoded Yjs state vector.
func (d *Document) StateVector() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return crdt.EncodeStateVectorV1(d.doc)
}

// EncodeAll returns a full-state update.
func (d *Document) EncodeAll() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return crdt.EncodeStateAsUpdateV1(d.doc, nil)
}

// EncodeSince returns the update a peer with state vector sv is missing.
func (d *Document) EncodeSince(sv []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(sv) == 0 {
		return crdt.EncodeStateAsUpdateV1(d.doc, nil), nil
	}
	parsed, err := crdt.DecodeStateVectorV1(sv)
	if err != nil {
		return nil, exitcode.Incompatiblef("invalid state vector: %v", err)
	}
	return crdt.EncodeStateAsUpdateV1(d.doc, parsed), nil
}

// Apply integrates a Yjs update.
func (d *Document) Apply(update []byte) error {
	if len(update) == 0 {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := crdt.ApplyUpdateV1(d.doc, update, nil); err != nil {
		return exitcode.Incompatiblef("invalid sync update: %v", err)
	}
	return nil
}

// ApplyDiff turns a whole-text change into a single differential Yjs
// transaction and returns the incremental update to broadcast.
//
// expected is the text the caller believed was current. If the document has
// moved on, ErrDiverged is returned and nothing is applied. This is the guard
// that stops a stale local save from reverting a peer's edit (FR-CLI-09).
func (d *Document) ApplyDiff(expected, next string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()

	current := d.text.ToString()
	if current != expected {
		return nil, ErrDiverged
	}
	if current == next {
		return nil, nil
	}
	index, deleteLen, insert := ComputeEdit(expected, next)
	before := d.doc.StateVector()
	d.doc.Transact(func(txn *crdt.Transaction) {
		if deleteLen > 0 {
			d.text.Delete(txn, index, deleteLen)
		}
		if insert != "" {
			d.text.Insert(txn, index, insert, nil)
		}
	})
	return crdt.EncodeStateAsUpdateV1(d.doc, before), nil
}

// ReplaceAll replaces the whole document with next, returning the update.
func (d *Document) ReplaceAll(next string) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	current := d.text.ToString()
	if current == next {
		return nil, nil
	}
	before := d.doc.StateVector()
	index, deleteLen, insert := ComputeEdit(current, next)
	d.doc.Transact(func(txn *crdt.Transaction) {
		if deleteLen > 0 {
			d.text.Delete(txn, index, deleteLen)
		}
		if insert != "" {
			d.text.Insert(txn, index, insert, nil)
		}
	})
	return crdt.EncodeStateAsUpdateV1(d.doc, before), nil
}

// ComputeEdit returns a minimal single-range edit (common prefix and suffix
// trimming) in UTF-16 code units: delete deleteLen units at index, then insert
// text. The result always transforms old into next.
func ComputeEdit(oldText, nextText string) (index, deleteLen int, insert string) {
	oldRunes := []rune(oldText)
	nextRunes := []rune(nextText)

	prefix := 0
	maxPrefix := len(oldRunes)
	if len(nextRunes) < maxPrefix {
		maxPrefix = len(nextRunes)
	}
	for prefix < maxPrefix && oldRunes[prefix] == nextRunes[prefix] {
		prefix++
	}

	suffix := 0
	maxSuffix := len(oldRunes) - prefix
	if len(nextRunes)-prefix < maxSuffix {
		maxSuffix = len(nextRunes) - prefix
	}
	for suffix < maxSuffix && oldRunes[len(oldRunes)-1-suffix] == nextRunes[len(nextRunes)-1-suffix] {
		suffix++
	}

	removed := string(oldRunes[prefix : len(oldRunes)-suffix])
	added := string(nextRunes[prefix : len(nextRunes)-suffix])
	return utf16Len(string(oldRunes[:prefix])), utf16Len(removed), added
}

func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// IsValidUTF8 reports whether data is valid UTF-8, and whether it looks like
// UTF-16 (a common editor mistake).
func IsValidUTF8(data []byte) (valid bool, utf16 bool) {
	if len(data) >= 2 {
		if (data[0] == 0xFF && data[1] == 0xFE) || (data[0] == 0xFE && data[1] == 0xFF) {
			return false, true
		}
	}
	return utf8.Valid(data), false
}

// RuneLen is exposed for tests and display.
func RuneLen(s string) int { return len(utf16.Encode([]rune(s))) }

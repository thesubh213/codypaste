// Package protocol implements the Yjs sync/awareness framing used by the
// gateway and relay, plus the CLI's control, chat, and RTT messages.
package protocol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"unicode/utf8"
)

// Top-level message types. 0 and 1 match y-websocket exactly.
const (
	MsgSync      = 0
	MsgAwareness = 1
	MsgPing      = 2
	MsgPong      = 3
	MsgControl   = 4
	MsgChat      = 5
	MsgRun       = 6
	MsgRTT       = 7
	// MsgSeal carries the app-layer AEAD handshake (JSON) and, after it, the
	// sealed envelope of every other frame.
	MsgSeal = 8
)

// Sync sub-types.
const (
	SyncStep1  = 0
	SyncStep2  = 1
	SyncUpdate = 2
)

// MaxFrame is the protocol frame limit from the API spec.
const MaxFrame = 512 * 1024

// ErrMalformed reports an invalid frame.
var ErrMalformed = errors.New("malformed protocol frame")

// ReadVarUint reads a lib0 variable-length unsigned integer.
func ReadVarUint(r *bytes.Reader) (uint64, error) {
	var num uint64
	var shift uint
	for {
		b, err := r.ReadByte()
		if err != nil {
			return 0, err
		}
		num |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return num, nil
		}
		shift += 7
		if shift > 63 {
			return 0, ErrMalformed
		}
	}
}

// WriteVarUint writes a lib0 variable-length unsigned integer.
func WriteVarUint(w *bytes.Buffer, num uint64) {
	for num > 0x7f {
		w.WriteByte(byte(num&0x7f) | 0x80)
		num >>= 7
	}
	w.WriteByte(byte(num))
}

// ReadVarBytes reads a length-prefixed byte slice.
func ReadVarBytes(r *bytes.Reader) ([]byte, error) {
	n, err := ReadVarUint(r)
	if err != nil {
		return nil, err
	}
	if n > uint64(r.Len()) || n > MaxFrame {
		return nil, ErrMalformed
	}
	out := make([]byte, n)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// WriteVarBytes writes a length-prefixed byte slice.
func WriteVarBytes(w *bytes.Buffer, data []byte) {
	WriteVarUint(w, uint64(len(data)))
	w.Write(data)
}

// ReadVarString reads a UTF-8 length-prefixed string.
func ReadVarString(r *bytes.Reader) (string, error) {
	raw, err := ReadVarBytes(r)
	if err != nil {
		return "", err
	}
	if !utf8.Valid(raw) {
		return "", ErrMalformed
	}
	return string(raw), nil
}

// WriteVarString writes a UTF-8 length-prefixed string.
func WriteVarString(w *bytes.Buffer, s string) {
	WriteVarBytes(w, []byte(s))
}

// EncodeSync frames a sync message.
func EncodeSync(subType int, payload []byte) []byte {
	var buf bytes.Buffer
	WriteVarUint(&buf, MsgSync)
	WriteVarUint(&buf, uint64(subType))
	buf.Write(payload)
	return buf.Bytes()
}

// EncodeSimple frames an empty ping/pong.
func EncodeSimple(msgType int) []byte {
	var buf bytes.Buffer
	WriteVarUint(&buf, uint64(msgType))
	return buf.Bytes()
}

// EncodeJSON frames a JSON payload as a string message.
func EncodeJSON(msgType int, v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	WriteVarUint(&buf, uint64(msgType))
	WriteVarString(&buf, string(raw))
	return buf.Bytes(), nil
}

// DecodeMessage splits a frame into its type and remaining payload.
func DecodeMessage(data []byte) (int, []byte, error) {
	r := bytes.NewReader(data)
	t, err := ReadVarUint(r)
	if err != nil {
		return 0, nil, ErrMalformed
	}
	if t > 32 {
		return 0, nil, ErrMalformed
	}
	rest := make([]byte, r.Len())
	if _, err := io.ReadFull(r, rest); err != nil {
		return 0, nil, err
	}
	return int(t), rest, nil
}

// DecodeSync splits a sync payload into its sub-type and bytes.
func DecodeSync(payload []byte) (int, []byte, error) {
	r := bytes.NewReader(payload)
	sub, err := ReadVarUint(r)
	if err != nil {
		return 0, nil, ErrMalformed
	}
	if sub > 2 {
		return 0, nil, ErrMalformed
	}
	rest := make([]byte, r.Len())
	if _, err := io.ReadFull(r, rest); err != nil {
		return 0, nil, err
	}
	return int(sub), rest, nil
}

// DecodeJSON decodes a JSON-framed message payload.
func DecodeJSON(payload []byte, v any) error {
	r := bytes.NewReader(payload)
	s, err := ReadVarString(r)
	if err != nil {
		return err
	}
	if r.Len() != 0 {
		return ErrMalformed
	}
	return json.Unmarshal([]byte(s), v)
}

// AwarenessEntry is one peer's presence record.
type AwarenessEntry struct {
	ClientID uint32
	Clock    uint32
	State    json.RawMessage
}

// EncodeAwareness encodes awareness entries using y-protocols' layout.
func EncodeAwareness(entries []AwarenessEntry) []byte {
	var buf bytes.Buffer
	WriteVarUint(&buf, uint64(len(entries)))
	for _, e := range entries {
		WriteVarUint(&buf, uint64(e.ClientID))
		WriteVarUint(&buf, uint64(e.Clock))
		WriteVarBytes(&buf, e.State)
	}
	return buf.Bytes()
}

// DecodeAwareness decodes a y-protocols awareness payload.
func DecodeAwareness(data []byte) ([]AwarenessEntry, error) {
	r := bytes.NewReader(data)
	n, err := ReadVarUint(r)
	if err != nil {
		return nil, ErrMalformed
	}
	if n > 1000 || n > uint64(r.Len()) {
		return nil, ErrMalformed
	}
	out := make([]AwarenessEntry, 0, n)
	for i := uint64(0); i < n; i++ {
		id, err := ReadVarUint(r)
		if err != nil {
			return nil, ErrMalformed
		}
		clock, err := ReadVarUint(r)
		if err != nil {
			return nil, ErrMalformed
		}
		state, err := ReadVarBytes(r)
		if err != nil {
			return nil, ErrMalformed
		}
		out = append(out, AwarenessEntry{ClientID: uint32(id), Clock: uint32(clock), State: state})
	}
	if r.Len() != 0 {
		return nil, ErrMalformed
	}
	return out, nil
}

// WrapAwareness frames an awareness payload.
func WrapAwareness(payload []byte) []byte {
	return WrapMessage(MsgAwareness, payload)
}

// WrapMessage frames an arbitrary payload under a message type.
func WrapMessage(msgType int, payload []byte) []byte {
	var buf bytes.Buffer
	WriteVarUint(&buf, uint64(msgType))
	buf.Write(payload)
	return buf.Bytes()
}

// Control is a server-to-client control frame.
type Control struct {
	Type         string `json:"type"`
	Role         string `json:"role,omitempty"`
	Reason       string `json:"reason,omitempty"`
	RetryAfterMS int    `json:"retryAfterMs,omitempty"`
	Scope        string `json:"scope,omitempty"`
	Epoch        int    `json:"epoch,omitempty"`
	Resync       bool   `json:"resyncRequired,omitempty"`
	Message      string `json:"message,omitempty"`
}

// Control types.
const (
	ControlPermission = "permission_changed"
	ControlCompacted  = "doc_compacted"
	ControlRateLimit  = "rate_limited"
	ControlReload     = "force_reload"
	ControlLease      = "lease_expiring"
	ControlReadOnly   = "read_only"
	ControlKicked     = "kicked"
)

// ChatMessage is multiplexed on the session socket.
type ChatMessage struct {
	ID   string `json:"id,omitempty"`
	From string `json:"from,omitempty"`
	Kind string `json:"kind,omitempty"` // chat | run | system
	Body string `json:"body"`
	TS   string `json:"ts,omitempty"`
}

// RunOutput is a chunk of local or sandboxed execution output.
type RunOutput struct {
	RunID  string `json:"runId,omitempty"`
	Stream string `json:"stream"` // stdout | stderr
	Data   string `json:"data"`
	Seq    int    `json:"seq"`
	Done   bool   `json:"done,omitempty"`
	Code   *int   `json:"code,omitempty"`
}

// RTT probes relay latency.
type RTT struct {
	Seq uint64 `json:"seq"`
	T1  int64  `json:"t1"`
	T2  int64  `json:"t2,omitempty"`
}

// Presence is the CLI's awareness state payload.
type Presence struct {
	User   PresenceUser    `json:"user"`
	Cursor *PresenceCursor `json:"cursor,omitempty"`
	File   string          `json:"file,omitempty"`
	Mode   string          `json:"mode,omitempty"`
	Typing bool            `json:"typing,omitempty"`
}

// PresenceUser identifies a participant.
type PresenceUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Color string `json:"color,omitempty"`
	Kind  string `json:"kind"` // cli | browser
}

// PresenceCursor is a UTF-16 offset pair.
type PresenceCursor struct {
	Anchor int `json:"anchor"`
	Head   int `json:"head"`
}

// Peer describes a connected participant in status output.
type Peer struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Role     string `json:"role"`
	Editing  int    `json:"editingLine,omitempty"`
	Typing   bool   `json:"typing,omitempty"`
	JoinedAt string `json:"joinedAt,omitempty"`
	LastSeen string `json:"lastSeen,omitempty"`
}

// Errorf is a helper for wrapped protocol errors.
func Errorf(format string, args ...any) error {
	return fmt.Errorf("protocol: "+format, args...)
}

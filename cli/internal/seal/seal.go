// Package seal provides the application-layer AEAD channel for relay sync
// traffic. An X25519+Ed25519 handshake binds one AES-256-GCM key per
// connection; every frame after the handshake is sealed with a monotonic
// sequence number as associated data, so replays, reordering, and tampering
// are refused. The channel is mandatory by default: a relay closes peers that
// cannot seal, with plaintext allowed only by explicit opt-in.
//
// Trust chain: the client verifies the host accept signature with the Ed25519
// identity key that /relay-info publishes (the same key device pinning and TLS
// verification are anchored to), and the verified signature covers the host's
// X25519 key. The host verifies the client hello signature and optionally
// binds it to the paired device key.
package seal

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"golang.org/x/crypto/hkdf"
)

// LabelVersion prefixes every transcript so keys are never valid for another
// protocol generation.
const LabelVersion = "codypaste-seal2"

// KeySize and NonceSize are the derived key and base-nonce lengths.
const (
	KeySize   = 32
	NonceSize = 12
)

// MaxSeq caps one channel at 2^32 sealed frames, orders of magnitude beyond
// anything an 8-hour session can push, so the counter can never approach
// nonce reuse. A channel refuses to seal past the cap.
const MaxSeq = 1 << 32

// ErrChannelExhausted reports that the send counter hit its bound.
var ErrChannelExhausted = errors.New("seal: channel sequence exhausted")

// ErrRejected wraps every handshake failure so callers can distinguish a bad
// handshake from an I/O error.
var ErrRejected = errors.New("seal: handshake rejected")

// Hello is one side of the handshake, exchanged as JSON before any sealed
// traffic. The client signs its X25519 key with its Ed25519 device identity;
// the host signs the whole client transcript with its own identity.
type Hello struct {
	Kind  string `json:"kind"` // "hello" (client) | "accept" (host)
	V     int    `json:"v"`
	EDPub string `json:"ed,omitempty"` // base64 Ed25519 public key (client only)
	XPub  string `json:"x"`            // base64 X25519 public key
	Sig   string `json:"sig,omitempty"`
	Nonce string `json:"nonce,omitempty"` // client random, hex
}

// EncodeJSON renders a handshake message as a plain JSON object; callers frame
// it with protocol.EncodeJSON (varstring), so parsing is protocol.DecodeJSON.
func (h Hello) EncodeJSON() ([]byte, error) { return json.Marshal(h) }

// ClientOffer builds the client hello. The channel is per-connection: the sync
// document is already scoped by the authenticated WebSocket URL.
func ClientOffer(xk *ecdh.PrivateKey, ed ed25519.PrivateKey) (Hello, error) {
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return Hello{}, fmt.Errorf("seal: %w", err)
	}
	h := Hello{
		Kind:  "hello",
		V:     1,
		EDPub: base64.StdEncoding.EncodeToString(ed.Public().(ed25519.PublicKey)),
		XPub:  base64.StdEncoding.EncodeToString(xk.PublicKey().Bytes()),
		Nonce: fmt.Sprintf("%x", nonce),
	}
	h.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(ed, clientTranscript(h)))
	return h, nil
}

// HostAccept verifies a client hello, signs the accept, and derives the shared
// channel. When deviceKey is non-empty it must match the client's Ed25519 key,
// binding the handshake to the paired device.
func HostAccept(hostX *ecdh.PrivateKey, hostEd ed25519.PrivateKey, client Hello, deviceKey string) (Hello, *Channel, error) {
	if client.Kind != "hello" || client.V != 1 {
		return Hello{}, nil, fmt.Errorf("%w: unsupported hello", ErrRejected)
	}
	clientXPub, err := decodeX25519(client.XPub)
	if err != nil {
		return Hello{}, nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	clientEd, err := decodeEd25519(client.EDPub)
	if err != nil {
		return Hello{}, nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	if deviceKey != "" && subtle.ConstantTimeCompare([]byte(client.EDPub), []byte(deviceKey)) != 1 {
		return Hello{}, nil, fmt.Errorf("%w: handshake key does not match the paired device", ErrRejected)
	}
	sig, err := decodeB64(client.Sig)
	if err != nil {
		return Hello{}, nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	if !ed25519.Verify(clientEd, clientTranscript(client), sig) {
		return Hello{}, nil, fmt.Errorf("%w: client signature does not verify", ErrRejected)
	}
	accept := Hello{
		Kind: "accept",
		V:    1,
		XPub: base64.StdEncoding.EncodeToString(hostX.PublicKey().Bytes()),
	}
	accept.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(hostEd, hostTranscript(client, accept)))
	shared, err := hostX.ECDH(clientXPub)
	if err != nil {
		return Hello{}, nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	ch, err := deriveChannel(shared, client, accept, true)
	if err != nil {
		return Hello{}, nil, err
	}
	return accept, ch, nil
}

// ClientFinish verifies the host accept and derives the client side of the
// same channel. hostEdPub is the host's Ed25519 identity key as published by
// /relay-info; the verified signature covers the host's X25519 key, so both
// are authenticated in one step.
func ClientFinish(xk *ecdh.PrivateKey, offer Hello, accept Hello, hostEdPub string) (*Channel, error) {
	if accept.Kind != "accept" || accept.V != 1 {
		return nil, fmt.Errorf("%w: unsupported accept", ErrRejected)
	}
	hostXPub, err := decodeX25519(accept.XPub)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	hostEd, err := decodeEd25519(hostEdPub)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	sig, err := decodeB64(accept.Sig)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	if !ed25519.Verify(hostEd, hostTranscript(offer, accept), sig) {
		return nil, fmt.Errorf("%w: host signature does not verify", ErrRejected)
	}
	shared, err := xk.ECDH(hostXPub)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrRejected, err)
	}
	return deriveChannel(shared, offer, accept, false)
}

// Channel seals and opens frames in order with AES-256-GCM.
// Outbound frames (Seal) and inbound frames (Open) use distinct directional
// keys and base nonces (client-to-host and host-to-client), so identical
// sequence numbers in opposite directions never reuse a (key, nonce) pair.
type Channel struct {
	sendMu    sync.Mutex
	recvMu    sync.Mutex
	aead      cipher.AEAD // outbound (Seal)
	aeadIn    cipher.AEAD // inbound (Open)
	sendNonce [NonceSize]byte
	recvNonce [NonceSize]byte
	send      uint64
	recv      uint64
}

// Seal wraps one frame: varint(seq) || AEAD(frame) with the encoded sequence
// as associated data.
func (c *Channel) Seal(frame []byte) ([]byte, error) {
	c.sendMu.Lock()
	defer c.sendMu.Unlock()
	seq := c.send
	if seq >= MaxSeq {
		return nil, ErrChannelExhausted
	}
	c.send++
	aad := appendSeq(nil, seq)
	nonce := c.sendNonce
	xorCounter(nonce[4:], seq)
	ct := c.aead.Seal(nil, nonce[:], frame, aad)
	return append(aad, ct...), nil
}

// Open unwraps a sealed frame. The sequence must match the receive counter
// exactly: replays and gaps are tampering.
func (c *Channel) Open(payload []byte) ([]byte, error) {
	c.recvMu.Lock()
	defer c.recvMu.Unlock()
	seq, n := decodeSeq(payload)
	if n <= 0 {
		return nil, errors.New("seal: malformed sealed frame")
	}
	if seq != c.recv {
		if seq < c.recv {
			return nil, fmt.Errorf("seal: replayed sequence %d (expected %d)", seq, c.recv)
		}
		return nil, fmt.Errorf("seal: sequence gap %d (expected %d)", seq, c.recv)
	}
	nonce := c.recvNonce
	xorCounter(nonce[4:], seq)
	frame, err := c.aeadIn.Open(nil, nonce[:], payload[n:], payload[:n])
	if err != nil {
		return nil, fmt.Errorf("seal: frame failed to open: %w", err)
	}
	c.recv++
	return frame, nil
}

// deriveChannel expands the ECDH secret into distinct client-to-host and
// host-to-client keys and base nonces, wiring send/receive by role.
func deriveChannel(shared []byte, client, host Hello, isHost bool) (*Channel, error) {
	salt := sha256.Sum256(append(append([]byte(client.XPub), []byte(client.Nonce)...), []byte(host.XPub)...))
	derive := func(info string, n int) ([]byte, error) {
		kdf := hkdf.New(sha256.New, shared, salt[:], []byte(info))
		out := make([]byte, n)
		if _, err := io.ReadFull(kdf, out); err != nil {
			return nil, fmt.Errorf("seal: key derivation failed: %w", err)
		}
		return out, nil
	}
	kC2H, err := derive(LabelVersion+"|c2h|key", KeySize)
	if err != nil {
		return nil, err
	}
	nC2H, err := derive(LabelVersion+"|c2h|nonce", NonceSize)
	if err != nil {
		return nil, err
	}
	kH2C, err := derive(LabelVersion+"|h2c|key", KeySize)
	if err != nil {
		return nil, err
	}
	nH2C, err := derive(LabelVersion+"|h2c|nonce", NonceSize)
	if err != nil {
		return nil, err
	}
	sendKey, sendBase := kC2H, nC2H
	recvKey, recvBase := kH2C, nH2C
	if isHost {
		sendKey, sendBase = kH2C, nH2C
		recvKey, recvBase = kC2H, nC2H
	}
	outBlock, err := aes.NewCipher(sendKey)
	if err != nil {
		return nil, fmt.Errorf("seal: %w", err)
	}
	inBlock, err := aes.NewCipher(recvKey)
	if err != nil {
		return nil, fmt.Errorf("seal: %w", err)
	}
	aead, err := cipher.NewGCM(outBlock)
	if err != nil {
		return nil, fmt.Errorf("seal: %w", err)
	}
	aeadIn, err := cipher.NewGCM(inBlock)
	if err != nil {
		return nil, fmt.Errorf("seal: %w", err)
	}
	ch := &Channel{aead: aead, aeadIn: aeadIn}
	copy(ch.sendNonce[:], sendBase)
	copy(ch.recvNonce[:], recvBase)
	return ch, nil
}

// clientTranscript binds the client's X25519 key to a fresh nonce.
func clientTranscript(h Hello) []byte {
	return []byte(LabelVersion + "|client|" + h.XPub + "|" + h.Nonce)
}

// hostTranscript binds the host's key to the full client offer.
func hostTranscript(client, host Hello) []byte {
	return []byte(LabelVersion + "|host|" + client.XPub + "|" + client.Nonce + "|" + host.XPub)
}

func appendSeq(dst []byte, seq uint64) []byte {
	// lib0 varint, matching the protocol's framing.
	for seq > 0x7f {
		dst = append(dst, byte(seq&0x7f)|0x80)
		seq >>= 7
	}
	return append(dst, byte(seq))
}

func decodeSeq(payload []byte) (uint64, int) {
	var seq uint64
	var shift uint
	for i, b := range payload {
		if i > 9 {
			return 0, -1
		}
		seq |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			if shift > 63 {
				return 0, -1
			}
			return seq, i + 1
		}
		shift += 7
	}
	return 0, -1
}

// xorCounter mixes the sequence into the low 8 nonce bytes.
func xorCounter(dst []byte, seq uint64) {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], seq)
	for i := range dst {
		dst[i] ^= buf[i]
	}
}

var errBadKey = errors.New("seal: invalid key encoding")

func decodeX25519(s string) (*ecdh.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return nil, errBadKey
	}
	return ecdh.X25519().NewPublicKey(raw)
}

func decodeEd25519(s string) (ed25519.PublicKey, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, errBadKey
	}
	return ed25519.PublicKey(raw), nil
}

func decodeB64(s string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return nil, errBadKey
	}
	return raw, nil
}

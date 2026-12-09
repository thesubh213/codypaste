// Package client implements the CLI's connections to a relay or the cloud
// gateway: the Yjs handshake, presence, chat, run output, and reconnect.
package client

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/seal"
)

// Target describes where to sync.
type Target struct {
	URL   string // ws:// or wss:// base, e.g. http://192.168.1.42:7331
	DocID string
	// Token is a relay device token (Authorization: Bearer), not printed.
	Token string
	// Lease is a server-signed lease, not printed.
	Lease string
	// PIN unlocks an offline relay, not printed.
	PIN string
	// Cookie is a cloud session cookie header value.
	Cookie string
	// ShareToken is a link token for a password/share protected session.
	ShareToken string
	// Password unlocks a password-protected share link.
	Password string
	// Name is shown to peers.
	Name string
	// PeerID is the CLI's stable peer id for this session.
	PeerID string
	// Fingerprint pins the relay identity key ("ed25519:<hex>") for TLS
	// dials. The relay's certificate must carry exactly this key.
	Fingerprint string
	// Identity is this device's keypair, used to seal the app-layer channel.
	Identity *identity.Identity
	// HostEDPub is the relay's Ed25519 identity key as published by
	// /relay-info; the seal accept must be signed by exactly this key.
	HostEDPub string
}

// PeerInfo is a participant as seen by the client.
type PeerInfo struct {
	ID       string
	Name     string
	Role     string
	Typing   bool
	LastSeen time.Time
}

// Session is a live sync connection.
type Session struct {
	Target Target

	mu        sync.Mutex
	wmu       sync.Mutex
	conn      *websocket.Conn
	connected bool
	synced    bool
	syncCh    chan struct{}
	syncOnce  sync.Once
	tls       tlsPin
	ch        *seal.Channel
	role      string
	lastErr   error
	peers     map[string]PeerInfo
	doc       DocumentSink
	chatLog   []protocol.ChatMessage
	closed    atomic.Bool

	// OnRemoteUpdate receives binary updates from the server.
	OnRemoteUpdate func([]byte)
	// OnControl receives control frames.
	OnControl func(protocol.Control)
	// OnPeerChange fires when the peer set changes.
	OnPeerChange func([]PeerInfo)
	// OnChat receives chat messages.
	OnChat func(protocol.ChatMessage)

	rttSeq atomic.Uint64
	rttsMu sync.Mutex
	rtts   []time.Duration
	status chan StateChange
	done   chan struct{}

	clientID       uint32
	awarenessMu    sync.Mutex
	awarenessClock uint32
}

// DocumentSink supplies the local state vector and absorbs updates.
type DocumentSink interface {
	StateVector() []byte
	EncodeAll() []byte
	EncodeSince(sv []byte) ([]byte, error)
	Apply(update []byte) error
	Text() string
}

// StateChange reports transport transitions.
type StateChange struct {
	Connected bool
	Attempt   int
	Err       error
	At        time.Time
}

// New builds a session (not yet connected).
func New(target Target) *Session {
	if target.PeerID == "" {
		target.PeerID = newClientIDString()
	}
	return &Session{
		Target:   target,
		peers:    map[string]PeerInfo{},
		status:   make(chan StateChange, 32),
		syncCh:   make(chan struct{}),
		done:     make(chan struct{}),
		clientID: newClientID(),
	}
}

// newClientID returns a non-zero y-protocols awareness client id.
func newClientID() uint32 {
	for {
		var b [4]byte
		if _, err := rand.Read(b[:]); err != nil {
			return 1
		}
		id := binary.BigEndian.Uint32(b[:])
		if id != 0 {
			return id
		}
	}
}

func newClientIDString() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(fmt.Sprintf("crypto/rand failed: %v", err))
	}
	return fmt.Sprintf("%08x", binary.BigEndian.Uint32(b[:]))
}

// isPermanentStatus reports failures that reconnecting will not fix. 429 and
// 503 are deliberately retryable.
func isPermanentStatus(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden,
		http.StatusNotFound, http.StatusConflict, http.StatusGone,
		http.StatusUpgradeRequired, http.StatusUnsupportedMediaType:
		return true
	}
	return false
}

// SetSink attaches the document replica.
func (s *Session) SetSink(sink DocumentSink) {
	s.mu.Lock()
	s.doc = sink
	s.mu.Unlock()
}

// Connected reports whether the socket is up.
func (s *Session) Connected() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.connected
}

// Synced reports whether the first server state has been applied.
func (s *Session) Synced() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.synced
}

// WaitSynced blocks until the first sync completes or ctx/timeout ends.
func (s *Session) WaitSynced(ctx context.Context, timeout time.Duration) bool {
	select {
	case <-s.syncCh:
		return true
	case <-ctx.Done():
		return false
	case <-time.After(timeout):
		return false
	}
}

func (s *Session) markSynced() {
	s.mu.Lock()
	s.synced = true
	s.mu.Unlock()
	s.syncOnce.Do(func() { close(s.syncCh) })
}

// Role returns the negotiated role.
func (s *Session) Role() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.role
}

// SetRole records the role returned by an HTTP join before the socket opens.
func (s *Session) SetRole(role string) {
	if role == "" {
		return
	}
	s.mu.Lock()
	s.role = role
	s.mu.Unlock()
}

// Peers returns a snapshot of the peer list.
func (s *Session) Peers() []PeerInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]PeerInfo, 0, len(s.peers))
	for _, p := range s.peers {
		out = append(out, p)
	}
	return out
}

// LastError returns the most recent transport error.
func (s *Session) LastError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

// RTTStats returns the observed p50 and p99 round-trip times.
func (s *Session) RTTStats() (time.Duration, time.Duration) {
	s.rttsMu.Lock()
	defer s.rttsMu.Unlock()
	if len(s.rtts) == 0 {
		return 0, 0
	}
	cp := append([]time.Duration(nil), s.rtts...)
	for i := 1; i < len(cp); i++ {
		for j := i; j > 0 && cp[j] < cp[j-1]; j-- {
			cp[j], cp[j-1] = cp[j-1], cp[j]
		}
	}
	p50 := cp[len(cp)*50/100]
	p99 := cp[len(cp)*99/100]
	if p99 < p50 {
		p99 = p50
	}
	return p50, p99
}

// Status returns the transport transition channel.
func (s *Session) StatusChan() <-chan StateChange { return s.status }

// Done closes when Run exits.
func (s *Session) Done() <-chan struct{} { return s.done }

// PermanentError is a transport failure that reconnecting cannot fix:
// authentication, a missing document, a bad PIN, or a protocol mismatch.
type PermanentError struct {
	Status int
	Reason string
}

func (e *PermanentError) Error() string {
	if e.Reason != "" {
		return e.Reason
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// AsPermanent extracts a PermanentError.
func AsPermanent(err error) (*PermanentError, bool) {
	var p *PermanentError
	if errors.As(err, &p) {
		return p, true
	}
	return nil, false
}

// Run maintains the connection until ctx is cancelled. Reconnect uses backoff
// 0.5→1→2→4→8→15 s with jitter, indefinitely, unless the failure is permanent.
func (s *Session) Run(ctx context.Context) error {
	backoff := []time.Duration{
		500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second,
		8 * time.Second, 15 * time.Second,
	}
	attempt := 0
	for {
		if ctx.Err() != nil {
			break
		}
		err := s.connectOnce(ctx)
		if ctx.Err() != nil || s.closed.Load() {
			break
		}
		if _, permanent := AsPermanent(err); permanent {
			close(s.done)
			return err
		}
		attempt++
		s.mu.Lock()
		s.connected = false
		s.lastErr = err
		s.mu.Unlock()
		s.notify(StateChange{Connected: false, Attempt: attempt, Err: err, At: time.Now()})
		wait := backoff[len(backoff)-1]
		if attempt <= len(backoff) {
			wait = backoff[attempt-1]
		}
		jitter := time.Duration(float64(wait) * 0.2 * (randFloat() - 0.5))
		select {
		case <-ctx.Done():
			break
		case <-time.After(wait + jitter):
		}
	}
	close(s.done)
	return nil
}

func randFloat() float64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return float64(binary.BigEndian.Uint64(b[:])>>11) / float64(1<<53)
}

// Stop closes the active socket.
func (s *Session) Stop() {
	s.closed.Store(true)
	s.mu.Lock()
	conn := s.conn
	s.mu.Unlock()
	if conn != nil {
		_ = conn.Close(websocket.StatusNormalClosure, "client stopping")
	}
}

// Closed reports whether Stop was called.
func (s *Session) Closed() bool { return s.closed.Load() }

// SendChat sends a chat message to the session.
func (s *Session) SendChat(msg protocol.ChatMessage) error {
	frame, err := protocol.EncodeJSON(protocol.MsgChat, msg)
	if err != nil {
		return err
	}
	return s.write(frame)
}

// SendRunOutput streams command output to collaborators.
func (s *Session) SendRunOutput(out protocol.RunOutput) error {
	frame, err := protocol.EncodeJSON(protocol.MsgRun, out)
	if err != nil {
		return err
	}
	return s.write(frame)
}

// SendLocalUpdate broadcasts a local document update.
func (s *Session) SendLocalUpdate(update []byte) error {
	if len(update) == 0 {
		return nil
	}
	return s.write(protocol.EncodeSync(protocol.SyncUpdate, update))
}

// SendPresence announces this participant through the y-protocols awareness
// channel so browser and other CLI peers can render it.
func (s *Session) SendPresence(presence protocol.Presence) error {
	state, err := json.Marshal(presence)
	if err != nil {
		return err
	}
	s.awarenessMu.Lock()
	s.awarenessClock++
	clock := s.awarenessClock
	s.awarenessMu.Unlock()
	payload := protocol.EncodeAwareness([]protocol.AwarenessEntry{{
		ClientID: s.clientID,
		Clock:    clock,
		State:    state,
	}})
	return s.write(protocol.WrapAwareness(payload))
}

func (s *Session) write(frame []byte) error {
	s.mu.Lock()
	conn := s.conn
	connected := s.connected
	s.mu.Unlock()
	if !connected || conn == nil {
		return fmt.Errorf("not connected")
	}
	return s.writeFrame(conn, frame, 10*time.Second)
}

// writeFrame serialises writes: the library permits one writer at a time, and
// the ping, RTT, handshake-reply, and update paths all share the socket.
// Post-handshake frames are sealed with the app-layer AEAD channel.
func (s *Session) writeFrame(conn *websocket.Conn, frame []byte, timeout time.Duration) error {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	if s.ch != nil {
		sealed, err := s.ch.Seal(frame)
		if err != nil {
			return err
		}
		frame = protocol.WrapMessage(protocol.MsgSeal, sealed)
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return conn.Write(ctx, websocket.MessageBinary, frame)
}

func (s *Session) notify(sc StateChange) {
	select {
	case s.status <- sc:
	default:
	}
}

// currentChannel returns the seal channel under the write lock.
func (s *Session) currentChannel() *seal.Channel {
	s.wmu.Lock()
	defer s.wmu.Unlock()
	return s.ch
}

// sealChannel performs the client side of the app-layer AEAD handshake. The
// accept signature is verified against the relay identity published by
// /relay-info (falling back to the announce's own claim on first contact).
func (s *Session) sealChannel(conn *websocket.Conn, ann seal.Hello) error {
	// A fresh ephemeral X25519 key per connection: compromise of the device
	// identity seed no longer decrypts recorded sessions.
	xk, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	offer, err := seal.ClientOffer(xk, s.Target.Identity.PrivateKey())
	if err != nil {
		return err
	}
	offerFrame, err := protocol.EncodeJSON(protocol.MsgSeal, offer)
	if err != nil {
		return err
	}
	wctx, wcancel := context.WithTimeout(context.Background(), 15*time.Second)
	err = conn.Write(wctx, websocket.MessageBinary, offerFrame)
	wcancel()
	if err != nil {
		return fmt.Errorf("seal hello write failed: %w", err)
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 15*time.Second)
	_, data, err := conn.Read(rctx)
	rcancel()
	if err != nil {
		return fmt.Errorf("seal accept read failed: %w", err)
	}
	mt, payload, err := protocol.DecodeMessage(data)
	if err != nil || mt != protocol.MsgSeal {
		return &PermanentError{Status: http.StatusBadRequest, Reason: "relay did not answer the seal handshake"}
	}
	var accept seal.Hello
	if aerr := protocol.DecodeJSON(payload, &accept); aerr != nil {
		return &PermanentError{Status: http.StatusBadRequest, Reason: "relay seal accept is invalid"}
	}
	expected := s.Target.HostEDPub
	if expected == "" {
		expected = ann.EDPub
	}
	ch, err := seal.ClientFinish(xk, offer, accept, expected)
	if err != nil {
		return &PermanentError{Status: http.StatusBadRequest, Reason: err.Error()}
	}
	s.wmu.Lock()
	s.ch = ch
	s.wmu.Unlock()
	return nil
}

// connectOnce runs one socket lifecycle.
func (s *Session) connectOnce(ctx context.Context) error {
	wsURL, err := syncURL(s.Target)
	if err != nil {
		return err
	}
	headers := http.Header{}
	headers.Set("X-Codypaste-Peer-Id", s.Target.PeerID)
	headers.Set("X-Codypaste-Name", encodeName(s.Target.Name))
	headers.Set("User-Agent", buildinfo.UserAgent)
	if s.Target.Token != "" {
		headers.Set("Authorization", "Bearer "+s.Target.Token)
	}
	if s.Target.Lease != "" {
		headers.Set("X-Codypaste-Lease", s.Target.Lease)
	}
	if s.Target.PIN != "" {
		headers.Set("X-Codypaste-PIN", s.Target.PIN)
	}
	if s.Target.Cookie != "" {
		headers.Set("Cookie", s.Target.Cookie)
	}
	if s.Target.ShareToken != "" {
		headers.Set("X-Codypaste-Share-Token", s.Target.ShareToken)
	}
	if s.Target.Password != "" {
		headers.Set("X-Codypaste-Share-Password", s.Target.Password)
	}

	dialCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	opts := &websocket.DialOptions{
		HTTPHeader:      headers,
		CompressionMode: websocket.CompressionDisabled,
	}
	// TLS dials verify the relay identity key: the certificate must carry the
	// pinned fingerprint when one is set, and any first contact is recorded
	// for the Info cross-check.
	if s.Target.Fingerprint != "" || relayRootCAs() != nil {
		opts.HTTPClient = fingerprintHTTPClient(s.Target.Fingerprint, &s.tls)
	}
	conn, resp, err := websocket.Dial(dialCtx, wsURL, opts)
	cancel()
	if err != nil {
		if resp != nil && resp.Body != nil {
			defer resp.Body.Close()
			var body struct {
				Detail string `json:"detail"`
				Error  string `json:"error"`
			}
			_ = json.NewDecoder(resp.Body).Decode(&body)
			msg := body.Detail
			if msg == "" {
				msg = body.Error
			}
			if isPermanentStatus(resp.StatusCode) {
				reason := msg
				if reason == "" {
					reason = fmt.Sprintf("HTTP %d", resp.StatusCode)
				}
				return &PermanentError{Status: resp.StatusCode, Reason: reason}
			}
			if msg != "" {
				return fmt.Errorf("%s (HTTP %d)", msg, resp.StatusCode)
			}
		}
		return fmt.Errorf("cannot reach %s: %w", wsURL, err)
	}
	conn.SetReadLimit(protocol.MaxFrame + 1024)

	// The relay announces its transport before any sync traffic. A seal
	// announcement completes the app-layer AEAD handshake; a legacy announce
	// keeps the unsealed protocol (explicit opt-in on the host). The dial
	// context is already canceled after Dial, so the handshake gets its own.
	announceCtx, acancel := context.WithTimeout(context.Background(), 15*time.Second)
	atype, adata, aerr := conn.Read(announceCtx)
	acancel()
	if aerr != nil {
		_ = conn.Close(websocket.StatusProtocolError, "no transport announce")
		return fmt.Errorf("relay did not announce its transport: %w", aerr)
	}
	if atype != websocket.MessageBinary {
		_ = conn.Close(websocket.StatusProtocolError, "binary frames only")
		return &PermanentError{Status: http.StatusBadRequest, Reason: "relay announce is not binary"}
	}
	amt, apayload, derr := protocol.DecodeMessage(adata)
	if derr != nil || amt != protocol.MsgSeal {
		_ = conn.Close(websocket.StatusProtocolError, "no transport announce")
		return &PermanentError{Status: http.StatusBadRequest, Reason: "relay did not announce its transport protocol"}
	}
	var ann seal.Hello
	if perr := protocol.DecodeJSON(apayload, &ann); perr != nil {
		_ = conn.Close(websocket.StatusProtocolError, "bad announce")
		return &PermanentError{Status: http.StatusBadRequest, Reason: "relay transport announce is invalid"}
	}
	switch ann.Kind {
	case "required":
		if s.Target.Identity == nil {
			_ = conn.Close(websocket.StatusPolicyViolation, "no device identity")
			return &PermanentError{Status: http.StatusBadRequest, Reason: "this relay requires sealed sync frames; this client has no device identity"}
		}
		if err := s.sealChannel(conn, ann); err != nil {
			_ = conn.Close(websocket.StatusPolicyViolation, "seal handshake failed")
			return err
		}
	case "legacy":
		// Plaintext frames: the host explicitly opted out of sealing.
		s.wmu.Lock()
		s.ch = nil
		s.wmu.Unlock()
	default:
		_ = conn.Close(websocket.StatusProtocolError, "unknown transport announce")
		return &PermanentError{Status: http.StatusBadRequest, Reason: "unknown transport announce"}
	}

	s.mu.Lock()
	s.conn = conn
	s.connected = true
	s.lastErr = nil
	s.mu.Unlock()
	s.notify(StateChange{Connected: true, At: time.Now()})

	err = s.pump(ctx, conn)

	s.mu.Lock()
	s.connected = false
	if s.conn == conn {
		s.conn = nil
	}
	s.mu.Unlock()
	_ = conn.Close(websocket.StatusNormalClosure, "")
	if err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}

func (s *Session) pump(ctx context.Context, conn *websocket.Conn) error {
	rttTicker := time.NewTicker(5 * time.Second)
	defer rttTicker.Stop()
	pingTicker := time.NewTicker(20 * time.Second)
	defer pingTicker.Stop()

	writeCtx, cancelWrite := context.WithCancel(ctx)
	defer cancelWrite()
	send := func(frame []byte) error {
		select {
		case <-writeCtx.Done():
			return writeCtx.Err()
		default:
		}
		return s.writeFrame(conn, frame, 10*time.Second)
	}

	readDone := make(chan error, 1)
	go func() {
		for {
			typ, data, err := conn.Read(ctx)
			if err != nil {
				readDone <- err
				return
			}
			if typ != websocket.MessageBinary {
				continue
			}
			if ch := s.currentChannel(); ch != nil {
				mt, payload, derr := protocol.DecodeMessage(data)
				if derr != nil || mt != protocol.MsgSeal {
					readDone <- errors.New("relay sent an unsealed frame after the handshake")
					return
				}
				inner, oerr := ch.Open(payload)
				if oerr != nil {
					readDone <- oerr
					return
				}
				data = inner
			}
			s.handleFrame(data)
		}
	}()

	// Answer the relay's state vector with ours.
	s.mu.Lock()
	sink := s.doc
	s.mu.Unlock()
	if sink != nil {
		if err := send(protocol.EncodeSync(protocol.SyncStep1, sink.StateVector())); err != nil {
			return err
		}
	}
	go s.rttLoop(ctx, send, rttTicker)

	for {
		select {
		case <-ctx.Done():
			return nil
		case err := <-readDone:
			return err
		case <-pingTicker.C:
			if err := send(protocol.EncodeSimple(protocol.MsgPing)); err != nil {
				return err
			}
		}
	}
}

func (s *Session) rttLoop(ctx context.Context, send func([]byte) error, ticker *time.Ticker) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			seq := s.rttSeq.Add(1)
			frame, err := protocol.EncodeJSON(protocol.MsgRTT, protocol.RTT{Seq: seq, T1: time.Now().UnixNano()})
			if err == nil {
				if err := send(frame); err != nil {
					return
				}
			}
		}
	}
}

func (s *Session) handleFrame(data []byte) {
	msgType, payload, err := protocol.DecodeMessage(data)
	if err != nil {
		return
	}
	switch msgType {
	case protocol.MsgSync:
		sub, body, err := protocol.DecodeSync(payload)
		if err != nil {
			return
		}
		s.mu.Lock()
		sink := s.doc
		s.mu.Unlock()
		if sink == nil {
			return
		}
		switch sub {
		case protocol.SyncStep1:
			update, err := sink.EncodeSince(body)
			if err != nil {
				return
			}
			frame := protocol.EncodeSync(protocol.SyncStep2, update)
			s.mu.Lock()
			conn := s.conn
			s.mu.Unlock()
			if conn != nil {
				_ = s.writeFrame(conn, frame, 10*time.Second)
			}
		case protocol.SyncStep2, protocol.SyncUpdate:
			if s.OnRemoteUpdate != nil {
				s.OnRemoteUpdate(body)
			} else if err := sink.Apply(body); err != nil {
				return
			}
			s.markSynced()
		}
	case protocol.MsgAwareness:
		entries, err := protocol.DecodeAwareness(payload)
		if err != nil {
			return
		}
		for _, e := range entries {
			var pres protocol.Presence
			if len(e.State) == 0 || string(e.State) == "null" {
				s.mu.Lock()
				delete(s.peers, fmt.Sprintf("%d", e.ClientID))
				changed := true
				s.mu.Unlock()
				if changed && s.OnPeerChange != nil {
					s.OnPeerChange(s.Peers())
				}
				continue
			}
			if json.Unmarshal(e.State, &pres) != nil {
				continue
			}
			name := pres.User.Name
			if name == "" {
				name = fmt.Sprintf("peer-%d", e.ClientID)
			}
			s.mu.Lock()
			s.peers[fmt.Sprintf("%d", e.ClientID)] = PeerInfo{ID: fmt.Sprintf("%d", e.ClientID), Name: name, LastSeen: time.Now(), Typing: pres.Typing}
			s.mu.Unlock()
			if s.OnPeerChange != nil {
				s.OnPeerChange(s.Peers())
			}
		}
	case protocol.MsgControl:
		var ctrl protocol.Control
		if protocol.DecodeJSON(payload, &ctrl) != nil {
			return
		}
		if ctrl.Type == protocol.ControlPermission || ctrl.Type == protocol.ControlReadOnly {
			if ctrl.Role != "" {
				s.mu.Lock()
				s.role = ctrl.Role
				s.mu.Unlock()
			}
		}
		if s.OnControl != nil {
			s.OnControl(ctrl)
		}
	case protocol.MsgChat:
		var msg protocol.ChatMessage
		if protocol.DecodeJSON(payload, &msg) == nil {
			s.mu.Lock()
			s.chatLog = append(s.chatLog, msg)
			if len(s.chatLog) > 500 {
				s.chatLog = s.chatLog[len(s.chatLog)-500:]
			}
			s.mu.Unlock()
			if s.OnChat != nil {
				s.OnChat(msg)
			}
		}
	case protocol.MsgRun:
		var out protocol.RunOutput
		if protocol.DecodeJSON(payload, &out) == nil {
			if s.OnChat != nil {
				s.OnChat(protocol.ChatMessage{Kind: "run", Body: out.Data, From: out.Stream})
			}
		}
	case protocol.MsgRTT:
		var rtt protocol.RTT
		if protocol.DecodeJSON(payload, &rtt) == nil && rtt.T2 > 0 && rtt.T1 > 0 {
			d := time.Duration(rtt.T2 - rtt.T1)
			if d > 0 && d < 30*time.Second {
				s.rttsMu.Lock()
				s.rtts = append(s.rtts, d)
				if len(s.rtts) > 120 {
					s.rtts = s.rtts[len(s.rtts)-120:]
				}
				s.rttsMu.Unlock()
			}
		}
	case protocol.MsgPing:
		frame := protocol.EncodeSimple(protocol.MsgPong)
		s.mu.Lock()
		conn := s.conn
		s.mu.Unlock()
		if conn != nil {
			_ = s.writeFrame(conn, frame, 5*time.Second)
		}
	}
}

// syncURL builds the WebSocket sync endpoint.
func syncURL(t Target) (string, error) {
	u, err := url.Parse(t.URL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("unsupported transport scheme %q", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("target URL has no host")
	}
	if !strings.HasSuffix(u.Path, "/sync") {
		u.Path = strings.TrimSuffix(u.Path, "/") + "/sync"
	}
	q := u.Query()
	if t.DocID != "" {
		q.Set("doc", t.DocID)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func encodeName(name string) string {
	if name == "" {
		return ""
	}
	return base64RawURL(name)
}

// base64RawURL avoids pulling an extra package into hot paths.
func base64RawURL(s string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	var b strings.Builder
	data := []byte(s)
	for i := 0; i < len(data); i += 3 {
		var chunk [3]byte
		n := len(data) - i
		if n > 3 {
			n = 3
		}
		copy(chunk[:], data[i:i+n])
		b.WriteByte(alphabet[chunk[0]>>2])
		b.WriteByte(alphabet[(chunk[0]&0x03)<<4|chunk[1]>>4])
		if n > 1 {
			b.WriteByte(alphabet[(chunk[1]&0x0f)<<2|chunk[2]>>6])
		}
		if n > 2 {
			b.WriteByte(alphabet[chunk[2]&0x3f])
		}
	}
	return b.String()
}

// ErrNotConnected reports a send on a down socket.
var ErrNotConnected = errors.New("not connected")

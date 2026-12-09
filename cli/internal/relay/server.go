// Package relay implements the LAN relay: a WebSocket server that speaks the
// Yjs sync protocol, enforces roles, PINs, leases, and peer caps, and keeps a
// durable replica.
package relay

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/discovery"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/seal"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// ContractVersion is the lease/protocol contract this relay speaks.
const ContractVersion = buildinfo.ContractVersion

// Mode is the authority model.
type Mode string

const (
	ModeOnline  Mode = "cloud"
	ModeOffline Mode = "offline"
)

// DocConfig describes one document served by the relay.
type DocConfig struct {
	ID       string
	Name     string
	Language string
	Bridge   *syncfile.Bridge
	Initial  string
}

// Config configures a relay server.
type Config struct {
	Mode        Mode
	SessionID   string
	SessionName string
	HostName    string
	Docs        []DocConfig
	Bind        string
	Port        int
	Pin         string
	MaxPeers    int
	DefaultRole string
	TLS         bool
	SpillDir    string
	// SpillKey names the spill log. Empty falls back to sessionID-docID.
	SpillKey string
	// Recover tells the relay to rebuild file bridges from their spill logs.
	// The caller must have opened those bridges with OpenRecovered.
	Recover     bool
	TTL         time.Duration
	Leases      *LeaseVerifier
	Identity    *identity.Identity
	AllowPublic bool
	// ShortID is the human-friendly join code. Empty means "generate one".
	ShortID string
	// Discover advertises the session over mDNS and in the local index.
	Discover bool
	// DiscoveryDir is the config directory for the local index (optional).
	DiscoveryDir string
	// PortFallback lets Start try the next free port when the requested one is
	// reserved (Hyper-V/WSL on Windows) or already in use.
	PortFallback bool
	// AllowPlaintext serves legacy unsealed sync frames. It is a debugging
	// opt-out of the app-layer AEAD channel; TLS and access control still
	// apply, and the announce tells peers the relay is legacy.
	AllowPlaintext bool
}

// Info is the public /relay-info payload.
type Info struct {
	Version     string    `json:"version"`
	Protocol    int       `json:"protocol"`
	Contract    int       `json:"contractVersion"`
	Mode        Mode      `json:"mode"`
	Authority   string    `json:"authority"`
	SessionID   string    `json:"sessionId"`
	Session     string    `json:"session"`
	ShortID     string    `json:"shortId"`
	JoinURL     string    `json:"joinUrl"`
	ShortURL    string    `json:"shortUrl"`
	Docs        []DocInfo `json:"docs"`
	Peers       int       `json:"peers"`
	MaxPeers    int       `json:"maxPeers"`
	PinRequired bool      `json:"pinRequired"`
	PublicKey   string    `json:"publicKey"`
	Fingerprint string    `json:"keyFingerprint"`
	TLS         bool      `json:"tls"`
	StartedAt   string    `json:"startedAt"`
	ExpiresAt   string    `json:"expiresAt"`
	URLs        []string  `json:"urls"`
	// DocsHidden reports that document metadata was withheld from an
	// unauthenticated caller; the fields are still present for authorized ones.
	DocsHidden bool `json:"docsHidden,omitempty"`
	// SealRequired reports that sync frames must be app-layer sealed.
	SealRequired bool `json:"sealRequired"`
	// Stats carries operational counters for authorized callers only; it is
	// withheld from anonymous /relay-info responses like document metadata.
	Stats *StatsView `json:"stats,omitempty"`
}

// StatsView is the relay's cumulative traffic counters since start. Counts
// are monotonic and process-local; they reset on restart.
type StatsView struct {
	FramesIn          int64 `json:"framesIn"`
	SyncFramesIn      int64 `json:"syncFramesIn"`
	Step1Served       int64 `json:"step1Served"`
	RateLimited       int64 `json:"rateLimited"`
	ChatMessages      int64 `json:"chatMessages"`
	ChatPersistErrors int64 `json:"chatPersistErrors"`
}

// relayStats is the atomic counter backing StatsView.
type relayStats struct {
	framesIn          atomic.Int64
	syncFramesIn      atomic.Int64
	step1Served       atomic.Int64
	rateLimited       atomic.Int64
	chatMessages      atomic.Int64
	chatPersistErrors atomic.Int64
}

func (st *relayStats) view() StatsView {
	return StatsView{
		FramesIn:          st.framesIn.Load(),
		SyncFramesIn:      st.syncFramesIn.Load(),
		Step1Served:       st.step1Served.Load(),
		RateLimited:       st.rateLimited.Load(),
		ChatMessages:      st.chatMessages.Load(),
		ChatPersistErrors: st.chatPersistErrors.Load(),
	}
}

// DocInfo describes one document.
type DocInfo struct {
	ID       string `json:"id"`
	Name     string `json:"name,omitempty"`
	Language string `json:"language,omitempty"`
	Bytes    int64  `json:"bytes"`
	Lines    int64  `json:"lines"`
	SHA256   string `json:"sha256,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	Peers    int    `json:"peers"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

type docState struct {
	id       string
	name     string
	language string
	bridge   *syncfile.Bridge
	doc      *document.Document
	spill    *Spill
	mu       sync.Mutex
	peers    map[*peer]struct{}
}

func (d *docState) text() string {
	if d.bridge != nil {
		if doc := d.bridge.Doc(); doc != nil {
			return doc.Text()
		}
	}
	if d.doc != nil {
		return d.doc.Text()
	}
	return ""
}

func (d *docState) stateVector() []byte {
	if d.bridge != nil {
		if doc := d.bridge.Doc(); doc != nil {
			return doc.StateVector()
		}
	}
	if d.doc != nil {
		return d.doc.StateVector()
	}
	return nil
}

func (d *docState) encodeSince(sv []byte) ([]byte, error) {
	if d.bridge != nil {
		if doc := d.bridge.Doc(); doc != nil {
			return doc.EncodeSince(sv)
		}
	}
	if d.doc != nil {
		return d.doc.EncodeSince(sv)
	}
	return nil, nil
}

func (d *docState) applyPeer(update []byte) error {
	if d.bridge != nil {
		if err := d.bridge.ApplyRemote(update); err != nil {
			return err
		}
	} else if d.doc != nil {
		if err := d.doc.Apply(update); err != nil {
			return err
		}
	}
	if d.spill != nil {
		_ = d.spill.Append(update)
	}
	return nil
}

// Server is a running relay.
type Server struct {
	cfg Config
	inf *identity.Identity

	mu            sync.Mutex
	http          *http.Server
	listener      net.Listener
	started       time.Time
	expires       time.Time
	urls          []string
	host          string
	port          int
	docs          map[string]*docState
	peers         map[*peer]struct{}
	devices       map[string]*deviceToken
	pairs         map[string]*pairToken
	limiter       *pinLimiter
	readLimiter   *rateLimiter
	globalLimiter *rateLimiter
	advertiser    *discovery.Advertiser
	index         *discovery.Index
	closed        atomic.Bool
	done          chan struct{}
	stopOnce      sync.Once
	tlsInfo       *TLSMaterial
	chatLog       *chatRing
	chatHist      *chatHistoryFile
	stats         relayStats
	// ttlTimer enforces expires; ExtendTTL resets it so an extension actually
	// postpones the stop instead of only moving the reported deadline.
	ttlTimer *time.Timer
}

type deviceToken struct {
	Name      string `json:"name"`
	PublicKey string `json:"publicKey"`
	Role      string `json:"role"`
	Expires   time.Time
	Created   time.Time
	Revoked   bool
	// pinBound binds browser unlock cookies to the room PIN active when issued,
	// so rotating the room PIN invalidates prior browser unlock cookies.
	pinBound string
	hasPin   bool
}

// DeviceView is the safe host-side description of a paired device: the token
// itself is never exposed.
type DeviceView struct {
	Name      string `json:"name"`
	Role      string `json:"role"`
	Created   string `json:"created,omitempty"`
	Expires   string `json:"expires,omitempty"`
	Revoked   bool   `json:"revoked,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

type pairToken struct {
	Expires time.Time
	Used    bool
}

// New validates configuration and prepares documents, spill files, and routes.
func New(cfg Config) (*Server, error) {
	if cfg.SessionID == "" {
		return nil, fmt.Errorf("relay session id is required")
	}
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = 25
	}
	if cfg.MaxPeers > 50 {
		return nil, fmt.Errorf("max peers cannot exceed 50")
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 8 * time.Hour
	}
	if cfg.TTL > 8*time.Hour {
		return nil, fmt.Errorf("relay TTL cannot exceed 8h")
	}
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = RoleEditor
	}
	if cfg.Mode != ModeOnline && cfg.Mode != ModeOffline {
		return nil, fmt.Errorf("unknown relay mode %q", cfg.Mode)
	}
	if cfg.ShortID == "" {
		cfg.ShortID = shortid.NewCode()
	} else {
		cfg.ShortID = shortid.Normalize(cfg.ShortID)
		if !shortid.Valid(cfg.ShortID) {
			return nil, fmt.Errorf("invalid short session code %q", cfg.ShortID)
		}
	}
	if len(cfg.Docs) == 0 {
		return nil, fmt.Errorf("relay needs at least one document")
	}
	bind, urls, err := ResolveListen(cfg.Bind, cfg.AllowPublic)
	if err != nil {
		return nil, err
	}
	cfg.Bind = bind
	s := &Server{
		cfg:           cfg,
		started:       time.Now(),
		expires:       time.Now().Add(cfg.TTL),
		urls:          urls,
		docs:          map[string]*docState{},
		peers:         map[*peer]struct{}{},
		devices:       map[string]*deviceToken{},
		pairs:         map[string]*pairToken{},
		limiter:       newPINLimiter(),
		readLimiter:   newReadLimiter(),
		globalLimiter: newGlobalLimiter(),
		chatLog:       newChatRing(),
		done:          make(chan struct{}),
	}
	for _, dc := range cfg.Docs {
		if dc.ID == "" {
			return nil, fmt.Errorf("document id is required")
		}
		if _, exists := s.docs[dc.ID]; exists {
			return nil, fmt.Errorf("duplicate document id %q", dc.ID)
		}
		var spill *Spill
		var updates [][]byte
		if cfg.SpillDir != "" {
			var serr error
			key := cfg.SpillKey
			if key == "" {
				key = cfg.SessionID + "-" + dc.ID
			}
			spill, serr = OpenSpill(cfg.SpillDir, key)
			if serr != nil {
				return nil, serr
			}
			updates, serr = spill.Load()
			if serr != nil {
				return nil, serr
			}
		}
		ds := &docState{id: dc.ID, name: dc.Name, language: dc.Language, bridge: dc.Bridge, spill: spill, peers: map[*peer]struct{}{}}
		if dc.Bridge == nil {
			if len(updates) > 0 {
				// A non-empty log starts with a full snapshot: rebuild from it
				// rather than seeding a second, conflicting history.
				ds.doc = document.New("")
			} else {
				ds.doc = document.New(dc.Initial)
			}
		}
		if spill != nil {
			if len(updates) > 0 {
				if ds.bridge != nil {
					if !cfg.Recover {
						return nil, fmt.Errorf("spill log for %s exists; reopen the session with recovery enabled", dc.ID)
					}
					if err := ds.bridge.Recover(updates); err != nil {
						return nil, err
					}
				} else {
					for _, u := range updates {
						if err := ds.doc.Apply(u); err != nil {
							return nil, fmt.Errorf("spilled update log for %s is invalid: %w", dc.ID, err)
						}
					}
				}
			} else {
				if cfg.Recover {
					// Recover was requested but the log carries no complete
					// record (a torn append). The bridge was opened empty for
					// replay, so seeding a base here would replace the file's
					// content with that empty state on the next restart.
					return nil, fmt.Errorf(
						"spill log for %s is not recoverable; remove it to start from the bound file, or restore the file first", dc.ID)
				}
				// The log always starts with a full-state snapshot so a later
				// restart can rebuild history exactly, not just the text.
				var base []byte
				if ds.bridge != nil {
					if doc := ds.bridge.Doc(); doc != nil {
						base = doc.EncodeAll()
					}
				} else if ds.doc != nil {
					base = ds.doc.EncodeAll()
				}
				if len(base) > 0 {
					if err := ds.spill.Append(base); err != nil {
						return nil, err
					}
				}
			}
		}
		s.docs[dc.ID] = ds
	}
	// Chat history rides along with spill durability: when a spill directory
	// is configured, the bounded chat ring is persisted as JSONL next to the
	// spill logs and reloaded here, so a host restart does not erase the
	// room's conversation for late joiners and the browser page.
	if cfg.SpillDir != "" {
		key := cfg.SpillKey
		if key == "" {
			key = cfg.SessionID
		}
		hist, past, herr := openChatHistory(cfg.SpillDir, key)
		if herr != nil {
			return nil, herr
		}
		s.chatHist = hist
		for _, m := range past {
			s.chatLog.add(m)
		}
	}
	return s, nil
}

// SetIdentity sets the host identity used for pairing and /relay-info.
func (s *Server) SetIdentity(id *identity.Identity) { s.inf = id }

// Start binds the listener and begins serving. It returns once listening.
func (s *Server) Start() error {
	if s.inf == nil {
		return fmt.Errorf("relay identity is not configured")
	}
	addr := net.JoinHostPort(s.cfg.Bind, fmt.Sprintf("%d", s.cfg.Port))
	ln, err := listenTCP(addr, s.cfg.Bind, s.cfg.Port, s.cfg.PortFallback)
	if err != nil {
		return fmt.Errorf("cannot listen on %s: %w; the port may be reserved by Hyper-V/WSL or another process — pass --port <n>", addr, err)
	}
	s.listener = ln
	actualPort := ln.Addr().(*net.TCPAddr).Port
	s.port = actualPort
	host := s.cfg.Bind
	if host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	s.host = host
	scheme := "http"
	if s.cfg.TLS {
		tlsMat, err := SelfSigned(s.urls, s.inf.PrivateKey())
		if err != nil {
			_ = ln.Close()
			return err
		}
		s.tlsInfo = tlsMat
		scheme = "https"
		ln = tlsNewListener(ln, tlsMat)
	}
	var urls []string
	for _, ip := range s.urls {
		if ip == "0.0.0.0" {
			continue
		}
		urls = append(urls, fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(ip, fmt.Sprintf("%d", actualPort))))
	}
	if len(urls) == 0 {
		urls = []string{fmt.Sprintf("%s://%s", scheme, net.JoinHostPort(host, fmt.Sprintf("%d", actualPort)))}
	}
	s.urls = urls
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/relay-info", s.handleInfo)
	mux.HandleFunc("/pair", s.handlePair)
	mux.HandleFunc("/join", s.handleJoin)
	mux.HandleFunc("/control/", s.handleControlDisabled)
	mux.HandleFunc("/sync", s.handleSync)
	mux.HandleFunc("/download", s.handleDownload)
	mux.HandleFunc("/preview", s.handlePreview)
	mux.HandleFunc("/chat", s.handleChat)
	mux.HandleFunc("/chat/messages", s.handleChatMessages)
	mux.HandleFunc("/members", s.handleMembers)
	mux.HandleFunc("/qr.png", s.handleQR)
	mux.HandleFunc("/favicon.svg", s.handleFavicon)
	mux.HandleFunc("/j/", s.handleJoinPage)
	mux.HandleFunc("/", s.handleIndex)
	s.http = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = s.http.Serve(ln)
	}()
	s.startDiscovery()
	s.mu.Lock()
	s.ttlTimer = time.AfterFunc(s.cfg.TTL, func() { _ = s.Stop() })
	s.mu.Unlock()
	go func() {
		select {
		case <-s.done:
			s.mu.Lock()
			if s.ttlTimer != nil {
				s.ttlTimer.Stop()
			}
			s.mu.Unlock()
		}
	}()
	return nil
}

// URL is the primary join URL.
func (s *Server) URL() string {
	if len(s.urls) == 0 {
		return ""
	}
	return s.urls[0]
}

// URLs are all reachable relay URLs.
func (s *Server) URLs() []string { return append([]string(nil), s.urls...) }

// TLS returns generated TLS material (nil when plaintext).
func (s *Server) TLS() *TLSMaterial { return s.tlsInfo }

// Done closes when the server stops.
func (s *Server) Done() <-chan struct{} { return s.done }

// SessionID returns the session id.
func (s *Server) SessionID() string { return s.cfg.SessionID }

// ShortID returns the human-friendly join code.
func (s *Server) ShortID() string { return s.cfg.ShortID }

// Port returns the bound TCP port.
func (s *Server) Port() int { return s.port }

// ExpiresAt returns the auto-stop deadline.
func (s *Server) ExpiresAt() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.expires
}

// PinRequired reports whether the room needs a PIN.
func (s *Server) PinRequired() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Pin != ""
}

// pin returns the current room PIN under the lock.
func (s *Server) pin() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cfg.Pin
}

// SetPin replaces the room PIN. It returns an error for a malformed value.
func (s *Server) SetPin(pin string) error {
	if pin != "" {
		if len(pin) < 4 || len(pin) > 6 {
			return fmt.Errorf("a PIN must be 4-6 digits")
		}
		for _, r := range pin {
			if r < '0' || r > '9' {
				return fmt.Errorf("a PIN must be 4-6 digits")
			}
		}
	}
	s.mu.Lock()
	s.cfg.Pin = pin
	s.mu.Unlock()
	s.broadcastAll(controlFrame("host", "the room PIN was changed by the host"), nil)
	return nil
}

// ExtendTTL pushes the auto-stop deadline out by d and resets the timer that
// enforces it. The extension is measured from the later of now and the current
// deadline, so it can only ever move the deadline forward, and the result is
// capped at 8 hours from now.
func (s *Server) ExtendTTL(d time.Duration) (time.Time, error) {
	if d <= 0 {
		return s.ExpiresAt(), fmt.Errorf("extension must be positive")
	}
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	from := s.expires
	if from.Before(now) {
		from = now
	}
	next := from.Add(d)
	if cap := now.Add(8 * time.Hour); next.After(cap) {
		return s.expires, fmt.Errorf("a session cannot outlive 8 hours from now")
	}
	s.expires = next
	if s.ttlTimer != nil {
		// A nil or already-fired timer cannot postpone anything, so only reset
		// while the relay is still running.
		if !s.closed.Load() {
			s.ttlTimer.Reset(time.Until(next))
		}
	}
	return next, nil
}

// Rename changes the room name shown to peers and on the join page.
func (s *Server) Rename(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("a room name cannot be empty")
	}
	name = truncateRunes(name, 64)
	s.mu.Lock()
	s.cfg.SessionName = name
	s.mu.Unlock()
	s.broadcastAll(controlFrame("host", "the room was renamed to "+name), nil)
	return nil
}

// controlFrame frames a host system message for the session socket.
func controlFrame(from, body string) []byte {
	frame, _ := protocol.EncodeJSON(protocol.MsgChat, protocol.ChatMessage{
		From: from, Kind: "system", Body: body, TS: time.Now().UTC().Format(time.RFC3339),
	})
	return frame
}

// DocText returns one document's canonical text and whether it exists.
func (s *Server) DocText(docID string) (string, bool) {
	d, ok := s.docs[docID]
	if !ok {
		return "", false
	}
	return d.text(), true
}

// DocDownload returns a document's bytes in its original on-disk encoding and
// a suggested filename. For an unbound document (relay with no --file) the
// canonical UTF-8 text is returned.
func (s *Server) DocDownload(docID string) (data []byte, name, contentType string, ok bool) {
	d, exists := s.docs[docID]
	if !exists {
		return nil, "", "", false
	}
	text := d.text()
	name = d.name
	if name == "" {
		name = d.id
	}
	if d.bridge != nil && d.bridge.Path() != "" {
		name = filepath.Base(d.bridge.Path())
		if raw, err := os.ReadFile(d.bridge.Path()); err == nil {
			data = raw
		}
	}
	if data == nil {
		data = syncfile.Encode(text, d.bridgeEncoding())
	}
	contentType = "application/octet-stream"
	if utf8.Valid(data) {
		contentType = "text/plain; charset=utf-8"
	}
	return data, name, contentType, true
}

// d.bridgeEncoding returns the encoding to use for a synthesized download; an
// unbound doc is plain UTF-8.
func (d *docState) bridgeEncoding() syncfile.Encoding {
	if d.bridge == nil {
		return syncfile.Encoding{}
	}
	return d.bridge.Encoding()
}

// Info returns the public relay description.
func (s *Server) Info() Info {
	s.mu.Lock()
	defer s.mu.Unlock()
	inf := Info{
		Version:      buildinfo.Version,
		Protocol:     buildinfo.Protocol,
		Contract:     ContractVersion,
		Mode:         s.cfg.Mode,
		Authority:    "cloud",
		SessionID:    s.cfg.SessionID,
		Session:      s.cfg.SessionName,
		ShortID:      s.cfg.ShortID,
		Peers:        len(s.peers),
		MaxPeers:     s.cfg.MaxPeers,
		PinRequired:  s.cfg.Pin != "",
		TLS:          s.cfg.TLS,
		StartedAt:    s.started.UTC().Format(time.RFC3339),
		ExpiresAt:    s.expires.UTC().Format(time.RFC3339),
		URLs:         append([]string(nil), s.urls...),
		SealRequired: !s.cfg.AllowPlaintext,
	}
	stats := s.stats.view()
	inf.Stats = &stats
	if len(s.urls) > 0 {
		inf.JoinURL = strings.TrimSuffix(s.urls[0], "/") + "/"
	}
	if s.cfg.ShortID != "" {
		inf.ShortURL = buildinfo.PublicBase + "/j/" + s.cfg.ShortID
	}
	if s.cfg.Mode == ModeOffline {
		inf.Authority = "host"
	}
	if s.inf != nil {
		inf.PublicKey = s.inf.PublicKeyBase64()
		inf.Fingerprint = s.inf.Fingerprint()
	}
	inf.Docs = make([]DocInfo, 0, len(s.docs))
	// Iterate in configuration order so the first listed document is always
	// the primary one (map iteration order is randomized).
	ordered := make([]*docState, 0, len(s.docs))
	seen := make(map[string]bool, len(s.docs))
	for _, dc := range s.cfg.Docs {
		if d, ok := s.docs[dc.ID]; ok && !seen[dc.ID] {
			ordered = append(ordered, d)
			seen[dc.ID] = true
		}
	}
	for _, d := range s.docs {
		if !seen[d.id] {
			ordered = append(ordered, d)
		}
	}
	for _, d := range ordered {
		d.mu.Lock()
		peers := len(d.peers)
		d.mu.Unlock()
		di := DocInfo{ID: d.id, Name: d.name, Language: d.language, Peers: peers}
		text := d.text()
		di.Bytes = int64(len(text))
		di.Lines = int64(strings.Count(text, "\n"))
		if di.Lines == 0 && text != "" {
			di.Lines = 1
		}
		di.SHA256 = syncfile.Fingerprint(text)
		di.Encoding = "utf-8"
		if d.bridge != nil {
			enc := d.bridge.Encoding()
			if enc.UTF16 != "" {
				di.Encoding = "utf-16" + enc.UTF16
			}
		}
		inf.Docs = append(inf.Docs, di)
	}
	return inf
}

// DocIDs returns the served document IDs.
func (s *Server) DocIDs() []string {
	out := make([]string, 0, len(s.docs))
	for id := range s.docs {
		out = append(out, id)
	}
	return out
}

// PrimaryDoc returns the first document id in configuration order. Map
// iteration order is randomized in Go, so scanning the map would make the
// "primary" document change between calls on multi-document relays.
func (s *Server) PrimaryDoc() string {
	if len(s.cfg.Docs) > 0 {
		return s.cfg.Docs[0].ID
	}
	for id := range s.docs {
		return id
	}
	return ""
}

// Chat broadcasts a chat message to every connected peer.
func (s *Server) Chat(msg protocol.ChatMessage) {
	if msg.ID == "" {
		msg.ID = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	if msg.From == "" {
		msg.From = s.cfg.HostName
	}
	if msg.TS == "" {
		msg.TS = time.Now().UTC().Format(time.RFC3339)
	}
	frame, err := protocol.EncodeJSON(protocol.MsgChat, msg)
	if err != nil {
		return
	}
	s.recordChat(msg)
	s.broadcastAll(frame, nil)
}

// RunOutput broadcasts one execution-output frame to every peer.
func (s *Server) RunOutput(out protocol.RunOutput) {
	frame, err := protocol.EncodeJSON(protocol.MsgRun, out)
	if err != nil {
		return
	}
	s.broadcastAll(frame, nil)
}

// BroadcastLocal sends a host-originated update to all peers of a doc.
func (s *Server) BroadcastLocal(docID string, update []byte, except *peer) {
	d, ok := s.docs[docID]
	if !ok {
		return
	}
	if d.spill != nil {
		_ = d.spill.Append(update)
	}
	d.broadcast(protocol.EncodeSync(protocol.SyncUpdate, update), except)
}

// BroadcastToDoc is the public form used by file-binding callbacks.
func (s *Server) BroadcastToDoc(docID string, update []byte) {
	s.BroadcastLocal(docID, update, nil)
}

// Members returns participants for a document or all documents.
func (s *Server) Members(docID string) []protocol.Peer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]protocol.Peer, 0, len(s.peers)+1)
	out = append(out, protocol.Peer{ID: "host", Name: s.cfg.HostName, Kind: "host", Role: RoleEditor, JoinedAt: s.started.UTC().Format(time.RFC3339)})
	seen := map[string]bool{"host": true}
	for p := range s.peers {
		if docID != "" && p.docID != docID {
			continue
		}
		if seen[p.id] {
			continue
		}
		seen[p.id] = true
		name, role, typing, editing := p.profile()
		if role == "" {
			role = s.cfg.DefaultRole
		}
		joinedAt, lastSeen := p.presenceTimes()
		peer := protocol.Peer{ID: p.id, Name: name, Kind: "cli", Role: role, Typing: typing, Editing: editing}
		if !joinedAt.IsZero() {
			peer.JoinedAt = joinedAt.UTC().Format(time.RFC3339)
		}
		if !lastSeen.IsZero() {
			peer.LastSeen = lastSeen.UTC().Format(time.RFC3339)
		}
		out = append(out, peer)
	}
	return out
}

// SetRole changes a connected peer's role.
func (s *Server) SetRole(peerID, role string) error {
	switch role {
	case RoleViewer, RoleCommenter, RoleEditor:
	default:
		return fmt.Errorf("invalid role %q", role)
	}
	s.mu.Lock()
	var target *peer
	for p := range s.peers {
		if p.id == peerID {
			target = p
			break
		}
	}
	s.mu.Unlock()
	if target == nil {
		return fmt.Errorf("peer %q is not connected", peerID)
	}
	target.setRole(role)
	frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlPermission, Role: role})
	target.writeNow(frame)
	return nil
}

// Kick disconnects a peer.
func (s *Server) Kick(peerID string) error {
	s.mu.Lock()
	var target *peer
	for p := range s.peers {
		if p.id == peerID {
			target = p
			break
		}
	}
	s.mu.Unlock()
	if target == nil {
		return fmt.Errorf("peer %q is not connected", peerID)
	}
	frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlKicked, Message: "removed by the host"})
	target.writeNow(frame)
	target.closeWith(websocket.StatusPolicyViolation, "kicked")
	return nil
}

// listenTCP binds the requested port, optionally falling back to a nearby one.
// Windows reserves ranges for Hyper-V/WSL and returns "access denied" for a
// bind inside them, which looks like a firewall problem to users; scanning a
// small window makes the default setup work without flags.
func listenTCP(addr, host string, port int, fallback bool) (net.Listener, error) {
	ln, err := net.Listen("tcp", addr)
	if err == nil || !fallback {
		return ln, err
	}
	for candidate := port + 1; candidate <= port+200 && candidate <= 65535; candidate++ {
		if candidate == 5353 {
			continue // leave the mDNS port alone even on TCP
		}
		next := net.JoinHostPort(host, strconv.Itoa(candidate))
		if ln, e := net.Listen("tcp", next); e == nil {
			return ln, nil
		}
	}
	return nil, err
}

// Stop shuts the relay down, closing peers and the listener.
func (s *Server) Stop() error {
	var err error
	s.stopOnce.Do(func() {
		s.closed.Store(true)
		close(s.done)
		if s.advertiser != nil {
			_ = s.advertiser.Close()
		}
		if s.index != nil {
			_ = s.index.Remove(s.cfg.ShortID)
		}
		s.mu.Lock()
		peers := make([]*peer, 0, len(s.peers))
		for p := range s.peers {
			peers = append(peers, p)
		}
		s.mu.Unlock()
		for _, p := range peers {
			frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlLease, Reason: "session ended"})
			p.writeNow(frame)
			p.closeWith(websocket.StatusGoingAway, "session ended")
		}
		if s.http != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = s.http.Shutdown(ctx)
			cancel()
		}
	})
	return err
}

// NewPairToken creates a one-time pairing token for a peer.
func (s *Server) NewPairToken() (string, time.Time) {
	secret := fsutil.Token(32)
	s.mu.Lock()
	s.pairs[secret] = &pairToken{Expires: time.Now().Add(10 * time.Minute)}
	s.mu.Unlock()
	return secret, time.Now().Add(10 * time.Minute)
}

// ------- HTTP handlers -------

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	// Liveness only: the unauthenticated probe leaks no session identifier.
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) allowRead(w http.ResponseWriter, r *http.Request) bool {
	now := time.Now()
	if (s.globalLimiter != nil && !s.globalLimiter.Allow("global", now)) || !s.readLimiter.Allow(remoteIP(r), now) {
		writeError(w, http.StatusTooManyRequests, "too many requests")
		return false
	}
	return true
}

func (s *Server) handleInfo(w http.ResponseWriter, r *http.Request) {
	if !s.allowRead(w, r) {
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	info := s.Info()
	if !s.requestAuthorized(r) {
		// Unauthenticated callers get connection metadata only. Document
		// names, sizes, digests, and presence are content-derived metadata
		// that a passive LAN observer must not collect for free.
		info.Docs = nil
		info.Peers = 0
		info.DocsHidden = true
		info.Stats = nil
	}
	_ = json.NewEncoder(w).Encode(info)
}

func (s *Server) handleJoin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	if s.cfg.Mode == ModeOnline {
		writeError(w, http.StatusUnauthorized, "online relay requires a server-signed lease or a paired device token; PIN-only joining is disabled")
		return
	}
	var req struct {
		Pin       string `json:"pin"`
		Name      string `json:"name"`
		PublicKey string `json:"publicKey"`
		Browser   bool   `json:"browser"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	ip := remoteIP(r)
	if ok, wait := s.limiter.Allowed(ip, time.Now()); !ok {
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many PIN attempts; try again in %s", wait.Round(time.Second)))
		return
	}
	currPin := s.pin()
	if s.cfg.Mode == ModeOffline && currPin == "" {
		// Fail closed: a room without a PIN must not mint device tokens
		// for anonymous joiners.
		writeError(w, http.StatusUnauthorized, "offline relay has no PIN set; join with the room PIN to obtain a device token")
		return
	}
	if currPin != "" && !pinEqual(req.Pin, currPin) {
		s.limiter.Fail(ip, time.Now())
		writeError(w, http.StatusUnauthorized, "incorrect PIN")
		return
	}
	s.limiter.Success(ip)
	token := s.issueDevice(req.Name, req.PublicKey, s.cfg.DefaultRole, time.Until(s.ExpiresAt()))
	if req.Browser {
		s.mu.Lock()
		if dev := s.devices[token]; dev != nil {
			dev.hasPin = true
			dev.pinBound = currPin
		}
		s.mu.Unlock()
		http.SetCookie(w, &http.Cookie{
			Name:     "codypaste_room",
			Value:    token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
			Secure:   s.cfg.TLS,
		})
	}
	info := s.Info()
	writeJSON(w, http.StatusOK, map[string]any{
		"token":       token,
		"role":        s.cfg.DefaultRole,
		"sessionId":   s.cfg.SessionID,
		"docs":        info.Docs,
		"hostPublic":  info.PublicKey,
		"fingerprint": info.Fingerprint,
		"urls":        info.URLs,
		"expiresAt":   info.ExpiresAt,
	})
}

func (s *Server) handlePair(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	var req struct {
		Token     string `json:"token"`
		Pin       string `json:"pin"`
		PublicKey string `json:"publicKey"`
		Name      string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	publicKey := req.PublicKey
	if publicKey == "" {
		writeError(w, http.StatusBadRequest, "publicKey is required")
		return
	}
	if _, err := identity.FingerprintOf(publicKey); err != nil {
		writeError(w, http.StatusBadRequest, "publicKey is not a valid Ed25519 key")
		return
	}
	ip := remoteIP(r)
	authorized := false
	if req.Token != "" {
		s.mu.Lock()
		pt, ok := s.pairs[req.Token]
		if ok && !pt.Used && time.Now().Before(pt.Expires) {
			pt.Used = true
			authorized = true
		}
		s.mu.Unlock()
	}
	currPin := s.pin()
	if !authorized && req.Pin != "" && currPin != "" && s.cfg.Mode == ModeOffline {
		if ok, wait := s.limiter.Allowed(ip, time.Now()); !ok {
			writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many PIN attempts; try again in %s", wait.Round(time.Second)))
			return
		}
		if pinEqual(req.Pin, currPin) {
			authorized = true
			s.limiter.Success(ip)
		} else {
			s.limiter.Fail(ip, time.Now())
		}
	}
	if !authorized {
		writeError(w, http.StatusUnauthorized, "pairing token is invalid, used, or expired")
		return
	}
	token := s.issueDevice(req.Name, publicKey, s.cfg.DefaultRole, 30*24*time.Hour)
	info := s.Info()
	writeJSON(w, http.StatusOK, map[string]any{
		"deviceToken": token,
		"role":        s.cfg.DefaultRole,
		"sessionId":   s.cfg.SessionID,
		"docs":        info.Docs,
		"hostPublic":  info.PublicKey,
		"fingerprint": info.Fingerprint,
		"urls":        info.URLs,
		"expiresAt":   info.ExpiresAt,
	})
}

func (s *Server) issueDevice(name, publicKey, role string, ttl time.Duration) string {
	if name == "" {
		name = "paired-device"
	}
	token := fsutil.Token(40)
	s.mu.Lock()
	s.devices[token] = &deviceToken{Name: name, PublicKey: publicKey, Role: role, Expires: time.Now().Add(ttl), Created: time.Now()}
	s.mu.Unlock()
	return token
}

// Devices lists paired devices without exposing their tokens.
func (s *Server) Devices() []DeviceView {
	s.mu.Lock()
	defer s.mu.Unlock()
	connected := map[string]bool{}
	for p := range s.peers {
		if p.authToken != "" {
			connected[p.authToken] = true
		}
	}
	now := time.Now()
	out := make([]DeviceView, 0, len(s.devices))
	for token, dev := range s.devices {
		if now.After(dev.Expires) && !connected[token] {
			delete(s.devices, token)
			continue
		}
		out = append(out, DeviceView{
			Name: dev.Name, Role: dev.Role,
			Created:   dev.Created.UTC().Format(time.RFC3339),
			Expires:   dev.Expires.UTC().Format(time.RFC3339),
			Revoked:   dev.Revoked,
			Connected: connected[token],
		})
	}
	return out
}

// RevokeDevice revokes every token issued under name and disconnects peers
// that authenticated with them. It reports whether a device was found.
func (s *Server) RevokeDevice(name string) (bool, error) {
	if strings.TrimSpace(name) == "" {
		return false, fmt.Errorf("a device name is required")
	}
	s.mu.Lock()
	var tokens []string
	for token, dev := range s.devices {
		if dev.Name == name && !dev.Revoked {
			dev.Revoked = true
			tokens = append(tokens, token)
		}
	}
	var targets []*peer
	for p := range s.peers {
		for _, token := range tokens {
			if p.authToken == token {
				targets = append(targets, p)
				break
			}
		}
	}
	s.mu.Unlock()
	if len(tokens) == 0 {
		return false, nil
	}
	for _, p := range targets {
		frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlLease, Reason: "device was revoked by the host"})
		p.writeNow(frame)
		p.closeWith(websocket.StatusPolicyViolation, "device revoked")
	}
	return true, nil
}

// handleControlDisabled keeps the relay's LAN surface free of control routes:
// process control lives only on the loopback control endpoint.
func (s *Server) handleControlDisabled(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "control is available only on the loopback control port")
}

// ------- WebSocket -------

type peer struct {
	conn       *websocket.Conn
	wmu        sync.Mutex
	mu         sync.RWMutex
	doc        *docState
	docID      string
	id         string
	name       string
	role       string
	remote     string
	authToken  string
	ch         *seal.Channel
	send       chan []byte
	done       chan struct{}
	queued     atomic.Int64
	closed     atomic.Bool
	typing     bool
	editing    int
	clientID   uint32
	awareness  uint32
	leaseExp   time.Time
	leaseTimer *time.Timer
	readOnly   bool
	joinedAt   time.Time
	lastSeen   time.Time
	// syncTokens/syncLast implement the per-peer sync frame rate limit. They
	// are touched only by this peer's read goroutine, so they need no lock.
	syncTokens float64
	syncLast   time.Time
}

// touch records inbound activity for presence reporting.
func (p *peer) touch() {
	p.mu.Lock()
	p.lastSeen = time.Now()
	p.mu.Unlock()
}

// presenceTimes returns the join and last-activity instants under the lock.
func (p *peer) presenceTimes() (joinedAt, lastSeen time.Time) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.joinedAt, p.lastSeen
}

// allowSync consumes one sync-frame token, refilling at syncRefillPerSec up
// to syncBurst. It bounds the CPU a single peer can make the relay spend on
// state-vector replies and update application.
func (p *peer) allowSync(now time.Time) bool {
	if p.syncLast.IsZero() {
		p.syncLast = now
		p.syncTokens = syncBurst
	}
	p.syncTokens += now.Sub(p.syncLast).Seconds() * syncRefillPerSec
	if p.syncTokens > syncBurst {
		p.syncTokens = syncBurst
	}
	p.syncLast = now
	if p.syncTokens < 1 {
		return false
	}
	p.syncTokens--
	return true
}

const (
	syncBurst        = 300
	syncRefillPerSec = 150
	syncRateLimitMsg = "sync rate limit exceeded; slow down"
)

// profile returns the mutable presence fields under the peer lock.
func (p *peer) profile() (name, role string, typing bool, editing int) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.name, p.role, p.typing, p.editing
}

// writable reports whether document updates are accepted and the current role.
func (p *peer) writable() (bool, string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return !p.readOnly, p.role
}

func (p *peer) applyPresence(name string, typing bool, editing int, clientID, clock uint32) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if name != "" {
		p.name = truncateRunes(name, 64)
	}
	p.typing = typing
	p.editing = editing
	if clientID != 0 {
		p.clientID = clientID
	}
	if clock > p.awareness {
		p.awareness = clock
	}
}

func (p *peer) awarenessState() (clientID, clock uint32, name string) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.clientID, p.awareness, p.name
}

func (p *peer) enqueue(frame []byte) bool {
	if p.closed.Load() {
		return false
	}
	select {
	case <-p.done:
		return false
	default:
	}
	// Charge the frame before handing it to the writer: charging after the
	// channel send let concurrent broadcasters each pass the limit check
	// before any of them was counted.
	n := p.queued.Add(int64(len(frame)))
	if n > 4*1024*1024 {
		p.queued.Add(-int64(len(frame)))
		p.closeWith(websocket.StatusPolicyViolation, "outbound buffer exceeded")
		return false
	}
	select {
	case p.send <- frame:
		return true
	case <-p.done:
		p.queued.Add(-int64(len(frame)))
		return false
	default:
		p.queued.Add(-int64(len(frame)))
		p.closeWith(websocket.StatusPolicyViolation, "outbound buffer exceeded")
		return false
	}
}

func (p *peer) setRole(role string) {
	p.mu.Lock()
	p.role = role
	p.readOnly = role != RoleEditor
	p.mu.Unlock()
}

func (p *peer) closeWith(code websocket.StatusCode, reason string) {
	if p.closed.Swap(true) {
		return
	}
	if p.leaseTimer != nil {
		p.leaseTimer.Stop()
	}
	// Closing done (not send) is what stops the writer: a concurrent enqueue
	// can never send on a closed channel.
	close(p.done)
	_ = p.conn.Close(code, reason)
}

func (p *peer) sendLoop(ctx context.Context) {
	for {
		select {
		case <-p.done:
			return
		case frame := <-p.send:
			rawLen := len(frame)
			writeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			p.wmu.Lock()
			if p.ch != nil {
				sealed, serr := p.ch.Seal(frame)
				if serr != nil {
					p.wmu.Unlock()
					cancel()
					p.closeWith(websocket.StatusPolicyViolation, "seal failed")
					return
				}
				frame = protocol.WrapMessage(protocol.MsgSeal, sealed)
			}
			err := p.conn.Write(writeCtx, websocket.MessageBinary, frame)
			p.wmu.Unlock()
			cancel()
			if err != nil {
				p.closeWith(websocket.StatusGoingAway, "write failed")
				return
			}
			p.queued.Add(-int64(rawLen))
		}
	}
}

// writeNow sends a control frame before a close, so lifecycle notices (kick,
// session ended, lease expired) are not dropped by the close racing the send
// queue. It serializes with sendLoop through wmu, and seals inside wmu so
// sequence numbers never arrive out of order.
func (p *peer) writeNow(frame []byte) {
	if p.closed.Load() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	p.wmu.Lock()
	defer p.wmu.Unlock()
	if p.ch != nil {
		sealed, err := p.ch.Seal(frame)
		if err != nil {
			return
		}
		frame = protocol.WrapMessage(protocol.MsgSeal, sealed)
	}
	_ = p.conn.Write(ctx, websocket.MessageBinary, frame)
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	docID := r.URL.Query().Get("doc")
	if docID == "" {
		docID = s.PrimaryDoc()
	}
	d, ok := s.docs[docID]
	if !ok {
		writeError(w, http.StatusNotFound, "unknown document")
		return
	}
	if s.closed.Load() {
		writeError(w, http.StatusServiceUnavailable, "relay is stopping")
		return
	}
	role, leaseExp, authToken, err := s.authorize(r, docID)
	if err != nil {
		code := http.StatusUnauthorized
		if errors.Is(err, errSessionFull) {
			code = http.StatusServiceUnavailable
		}
		writeError(w, code, err.Error())
		return
	}

	// Origin verification stays on (the library default): browser sockets from
	// any origin other than the relay itself are refused, which removes the
	// cross-site WebSocket handshake. CLI clients send no Origin header and are
	// unaffected.
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return
	}
	conn.SetReadLimit(protocol.MaxFrame + 1024)

	// The app-layer AEAD channel is announced before any sync traffic and is
	// mandatory unless plaintext frames were explicitly allowed.
	var ch *seal.Channel
	if err := s.sendAnnounce(conn); err != nil {
		conn.Close(websocket.StatusProtocolError, "announce write failed")
		return
	}
	if !s.cfg.AllowPlaintext {
		deviceKey := ""
		if authToken != "" {
			s.mu.Lock()
			dev := s.devices[authToken]
			s.mu.Unlock()
			if dev != nil {
				deviceKey = dev.PublicKey
			}
		}
		var hsErr error
		ch, hsErr = s.sealHandshake(conn, deviceKey)
		if hsErr != nil {
			frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{
				Type:    "seal_required",
				Message: "this relay requires sealed sync frames; upgrade the CLI (" + hsErr.Error() + ")",
			})
			writeCtx, wcancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = conn.Write(writeCtx, websocket.MessageBinary, frame)
			wcancel()
			conn.Close(websocket.StatusPolicyViolation, "seal handshake failed")
			return
		}
	}

	joinedAt := time.Now()
	p := &peer{
		conn:      conn,
		doc:       d,
		docID:     docID,
		id:        sanitizeID(header(r, "X-Codypaste-Peer-Id")),
		name:      decodeName(header(r, "X-Codypaste-Name")),
		role:      role,
		remote:    remoteIP(r),
		authToken: authToken,
		ch:        ch,
		send:      make(chan []byte, 256),
		done:      make(chan struct{}),
		joinedAt:  joinedAt,
		lastSeen:  joinedAt,
	}
	if p.id == "" {
		p.id = fsutil.Token(8)
	}
	if p.name == "" {
		p.name = "peer-" + p.id
	}
	p.readOnly = role != RoleEditor
	if leaseExp.After(time.Now()) {
		p.leaseExp = leaseExp
	}

	d.mu.Lock()
	if len(d.peers) >= s.cfg.MaxPeers {
		d.mu.Unlock()
		conn.Close(websocket.StatusTryAgainLater, "session is full")
		return
	}
	d.peers[p] = struct{}{}
	d.mu.Unlock()
	s.mu.Lock()
	s.peers[p] = struct{}{}
	s.mu.Unlock()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	go p.sendLoop(ctx)
	defer s.removePeer(p)

	// Send our state vector first; the client answers with its own step 1.
	p.enqueue(protocol.EncodeSync(protocol.SyncStep1, d.stateVector()))
	joinedName, joinedRole, _, _ := p.profile()
	s.notifyDoc(p, protocol.Control{Type: "peer_joined", Message: fmt.Sprintf("%s joined (%s)", joinedName, joinedRole)})

	if !p.leaseExp.IsZero() {
		p.leaseTimer = time.AfterFunc(time.Until(p.leaseExp), func() {
			frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlLease, Reason: "lease expired"})
			p.writeNow(frame)
			p.closeWith(websocket.StatusPolicyViolation, "lease expired")
		})
	}

	for {
		msgType, data, err := conn.Read(ctx)
		if err != nil {
			return
		}
		s.stats.framesIn.Add(1)
		p.touch()
		if msgType != websocket.MessageBinary {
			p.closeWith(websocket.StatusUnsupportedData, "binary frames only")
			return
		}
		if len(data) > protocol.MaxFrame {
			p.closeWith(websocket.StatusMessageTooBig, "frame exceeds 512 KB")
			return
		}
		mt, payload, err := protocol.DecodeMessage(data)
		if err != nil {
			p.closeWith(websocket.StatusProtocolError, "malformed frame")
			return
		}
		if p.ch != nil {
			// Everything after the handshake must arrive sealed.
			if mt != protocol.MsgSeal {
				p.closeWith(websocket.StatusPolicyViolation, "unsealed frame after handshake")
				return
			}
			inner, openErr := p.ch.Open(payload)
			if openErr != nil {
				p.closeWith(websocket.StatusProtocolError, "sealed frame refused: "+openErr.Error())
				return
			}
			mt, payload, err = protocol.DecodeMessage(inner)
			if err != nil {
				p.closeWith(websocket.StatusProtocolError, "malformed frame")
				return
			}
		}
		switch mt {
		case protocol.MsgSync:
			if !p.allowSync(time.Now()) {
				s.stats.rateLimited.Add(1)
				frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: "error", Message: syncRateLimitMsg})
				p.enqueue(frame)
				p.closeWith(websocket.StatusPolicyViolation, syncRateLimitMsg)
				return
			}
			s.stats.syncFramesIn.Add(1)
			sub, body, err := protocol.DecodeSync(payload)
			if err != nil {
				p.closeWith(websocket.StatusProtocolError, "malformed sync frame")
				return
			}
			switch sub {
			case protocol.SyncStep1:
				s.stats.step1Served.Add(1)
				p.enqueue(protocol.EncodeSync(protocol.SyncStep1, d.stateVector()))
				update, err := d.encodeSince(body)
				if err != nil {
					p.closeWith(websocket.StatusProtocolError, "invalid state vector")
					return
				}
				p.enqueue(protocol.EncodeSync(protocol.SyncStep2, update))
			case protocol.SyncStep2, protocol.SyncUpdate:
				if canWrite, role := p.writable(); !canWrite {
					frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlReadOnly, Role: role})
					p.enqueue(frame)
					continue
				}
				if err := d.applyPeer(body); err != nil {
					frame, _ := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: "error", Message: err.Error()})
					p.enqueue(frame)
					continue
				}
				d.broadcast(protocol.EncodeSync(protocol.SyncUpdate, body), p)
			}
		case protocol.MsgAwareness:
			entries, err := protocol.DecodeAwareness(payload)
			if err == nil {
				for _, e := range entries {
					editing := 0
					var pres protocol.Presence
					if json.Unmarshal(e.State, &pres) == nil {
						if pres.Cursor != nil {
							editing = lineAt(d.text(), pres.Cursor.Head)
						}
						p.applyPresence(pres.User.Name, pres.Typing, editing, e.ClientID, e.Clock)
					} else if e.ClientID != 0 {
						p.applyPresence("", false, 0, e.ClientID, e.Clock)
					}
				}
			}
			d.broadcast(protocol.WrapAwareness(payload), p)
		case protocol.MsgPing:
			p.enqueue(protocol.EncodeSimple(protocol.MsgPong))
		case protocol.MsgRTT:
			var rtt protocol.RTT
			if protocol.DecodeJSON(payload, &rtt) == nil {
				rtt.T2 = time.Now().UnixNano()
				frame, _ := protocol.EncodeJSON(protocol.MsgRTT, rtt)
				p.enqueue(frame)
			}
		case protocol.MsgChat:
			// Relay chat to every other peer with the sender identity stamped
			// by the relay: a peer-supplied From or Kind (for example a forged
			// host "system" message) is never trusted.
			var cm protocol.ChatMessage
			if protocol.DecodeJSON(payload, &cm) != nil {
				continue
			}
			peerName, _, _, _ := p.profile()
			if cm.ID == "" {
				cm.ID = fmt.Sprintf("%d", time.Now().UnixNano())
			}
			cm.From = peerName
			cm.Kind = "chat"
			cm.Body = truncateRunes(cm.Body, 2000)
			if cm.TS == "" {
				cm.TS = time.Now().UTC().Format(time.RFC3339)
			}
			s.recordChat(cm)
			frame, err := protocol.EncodeJSON(protocol.MsgChat, cm)
			if err != nil {
				continue
			}
			d.broadcast(frame, p)
		case protocol.MsgRun:
			// Run output is relayed only in sanitized form: a known stream
			// name and bounded data, re-encoded by the relay.
			var ro protocol.RunOutput
			if protocol.DecodeJSON(payload, &ro) != nil {
				continue
			}
			if ro.Stream != "stdout" && ro.Stream != "stderr" {
				continue
			}
			ro.Data = truncateRunes(ro.Data, 256*1024)
			frame, err := protocol.EncodeJSON(protocol.MsgRun, ro)
			if err != nil {
				continue
			}
			d.broadcast(frame, p)
		case protocol.MsgPong:
			// no-op
		default:
			p.closeWith(websocket.StatusUnsupportedData, "unknown message type")
			return
		}
	}
}

var errSessionFull = errors.New("session is full")

// sealAnnounce tells a new peer which transport this relay speaks before any
// sync traffic: required (default) demands the AEAD handshake; legacy keeps
// the plaintext protocol for hosts that opted out explicitly.
func (s *Server) sealAnnounce() seal.Hello {
	kind := "required"
	if s.cfg.AllowPlaintext {
		kind = "legacy"
	}
	return seal.Hello{
		Kind:  kind,
		V:     1,
		EDPub: s.inf.PublicKeyBase64(),
	}
}

func (s *Server) sendAnnounce(conn *websocket.Conn) error {
	announceFrame, err := protocol.EncodeJSON(protocol.MsgSeal, s.sealAnnounce())
	if err != nil {
		return err
	}
	writeCtx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = conn.Write(writeCtx, websocket.MessageBinary, announceFrame)
	wcancel()
	return err
}

// sealHandshake runs the server side of the app-layer AEAD handshake: read the
// client hello, verify it (optionally against the paired device key), sign the
// accept, and derive the shared channel. The transport announce must already
// have been sent.
func (s *Server) sealHandshake(conn *websocket.Conn, deviceKey string) (*seal.Channel, error) {
	readCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	mt, data, err := conn.Read(readCtx)
	cancel()
	if err != nil {
		return nil, fmt.Errorf("no seal hello arrived: %w", err)
	}
	if mt != websocket.MessageBinary {
		return nil, fmt.Errorf("binary frames only")
	}
	frameType, payload, err := protocol.DecodeMessage(data)
	if err != nil || frameType != protocol.MsgSeal {
		return nil, fmt.Errorf("expected a seal hello frame")
	}
	var hello seal.Hello
	if err := protocol.DecodeJSON(payload, &hello); err != nil {
		return nil, fmt.Errorf("seal hello is invalid: %w", err)
	}
	// A fresh ephemeral X25519 key per connection: compromise of the host
	// identity seed no longer decrypts recorded sessions.
	hostX, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	accept, ch, err := seal.HostAccept(hostX, s.inf.PrivateKey(), hello, deviceKey)
	if err != nil {
		return nil, err
	}
	acceptFrame, err := protocol.EncodeJSON(protocol.MsgSeal, accept)
	if err != nil {
		return nil, err
	}
	writeCtx, wcancel := context.WithTimeout(context.Background(), 10*time.Second)
	err = conn.Write(writeCtx, websocket.MessageBinary, acceptFrame)
	wcancel()
	if err != nil {
		return nil, fmt.Errorf("seal accept write failed: %w", err)
	}
	return ch, nil
}

// authorize authenticates a WebSocket upgrade. It returns the effective role,
// the lease expiry when one applies, and the device token (empty for leases
// and PINs) so revocation can find the peer later.
func (s *Server) authorize(r *http.Request, docID string) (string, time.Time, string, error) {
	auth := header(r, "Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimPrefix(auth, "Bearer ")
		s.mu.Lock()
		dev, ok := s.devices[token]
		s.mu.Unlock()
		if ok && !dev.Revoked && time.Now().Before(dev.Expires) {
			return dev.Role, time.Time{}, token, nil
		}
		// A presented credential that is invalid, expired, or revoked is never
		// silently downgraded to the default role.
		return "", time.Time{}, "", fmt.Errorf("device token is invalid, expired, or revoked")
	}
	if lease := header(r, "X-Codypaste-Lease"); lease != "" {
		if s.cfg.Leases == nil {
			return "", time.Time{}, "", fmt.Errorf("lease presented but this relay has no verification keys")
		}
		claims, err := s.cfg.Leases.Verify(lease, docID, time.Now())
		if err != nil {
			return "", time.Time{}, "", err
		}
		pin := header(r, "X-Codypaste-Pin")
		if !PINMatches(pin, claims.PIN) {
			return "", time.Time{}, "", fmt.Errorf("incorrect PIN")
		}
		return claims.Role, mustParse(claims.EXP), "", nil
	}
	if s.cfg.Mode == ModeOnline {
		// FR-DEV-10: online sessions authorize with a server-signed lease or a
		// host-issued paired-device token, never a room PIN alone.
		return "", time.Time{}, "", fmt.Errorf("online relay requires a server-signed lease or a paired device token")
	}
	currPin := s.pin()
	if currPin == "" {
		// Fail closed: an offline room without a PIN must not hand out
		// default-role access to anonymous WebSocket upgrades.
		return "", time.Time{}, "", fmt.Errorf("offline room has no PIN; join with the room PIN")
	}
	pin := header(r, "X-Codypaste-Pin")
	if pin == "" {
		return "", time.Time{}, "", fmt.Errorf("PIN required")
	}
	ip := remoteIP(r)
	if ok, wait := s.limiter.Allowed(ip, time.Now()); !ok {
		return "", time.Time{}, "", fmt.Errorf("too many PIN attempts; try again in %s", wait.Round(time.Second))
	}
	if !pinEqual(pin, currPin) {
		s.limiter.Fail(ip, time.Now())
		return "", time.Time{}, "", fmt.Errorf("incorrect PIN")
	}
	s.limiter.Success(ip)
	return s.cfg.DefaultRole, time.Time{}, "", nil
}

// validCookieToken validates the HttpOnly SameSite=Strict browser unlock cookie.
func (s *Server) validCookieToken(r *http.Request) bool {
	ck, err := r.Cookie("codypaste_room")
	if err != nil || ck.Value == "" {
		return false
	}
	currPin := s.pin()
	s.mu.Lock()
	dev, ok := s.devices[ck.Value]
	s.mu.Unlock()
	if !ok || dev.Revoked || !time.Now().Before(dev.Expires) {
		return false
	}
	if dev.hasPin && dev.pinBound != currPin {
		return false
	}
	return true
}

// requestAuthorized reports, consuming a lockout slot on PIN attempts, whether
// the request carries a live credential: a paired device token, a valid lease,
// a browser unlock cookie, or (offline rooms only) the correct room PIN.
func (s *Server) requestAuthorized(r *http.Request) bool {
	auth := header(r, "Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimPrefix(auth, "Bearer ")
		s.mu.Lock()
		dev, ok := s.devices[token]
		s.mu.Unlock()
		return ok && !dev.Revoked && time.Now().Before(dev.Expires)
	}
	if lease := header(r, "X-Codypaste-Lease"); lease != "" && s.cfg.Leases != nil {
		if _, err := s.cfg.Leases.Verify(lease, "", time.Now()); err == nil {
			return true
		}
	}
	if s.validCookieToken(r) {
		return true
	}
	if s.cfg.Mode == ModeOffline {
		if currPin := s.pin(); currPin != "" {
			pin := firstNonEmptyStr(r.URL.Query().Get("pin"), header(r, "X-Codypaste-Pin"))
			if pin != "" {
				// The PIN oracle must count against the lockout like
				// every other PIN check.
				ip := remoteIP(r)
				if ok, _ := s.limiter.Allowed(ip, time.Now()); !ok {
					return false
				}
				if !pinEqual(pin, currPin) {
					s.limiter.Fail(ip, time.Now())
					return false
				}
				s.limiter.Success(ip)
				return true
			}
		}
	}
	return false
}

// authorizeRoute enforces the data-route policy for /download, /preview,
// /chat, /chat/messages, and /members: a device token or lease anywhere, the
// room PIN only in offline mode, and never anonymous access. Invalid attempts
// count against the lockout.
func (s *Server) authorizeRoute(w http.ResponseWriter, r *http.Request, docID string) bool {
	return s.authorizeRoutePIN(w, r, docID, "")
}

func (s *Server) authorizeRoutePIN(w http.ResponseWriter, r *http.Request, docID, extraPin string) bool {
	auth := header(r, "Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		token := strings.TrimPrefix(auth, "Bearer ")
		s.mu.Lock()
		dev, ok := s.devices[token]
		s.mu.Unlock()
		if ok && !dev.Revoked && time.Now().Before(dev.Expires) {
			return true
		}
		s.limiter.Fail(remoteIP(r), time.Now())
		writeError(w, http.StatusUnauthorized, "device token is invalid, expired, or revoked")
		return false
	}
	if s.validCookieToken(r) {
		return true
	}
	if lease := header(r, "X-Codypaste-Lease"); lease != "" {
		if s.cfg.Leases == nil {
			s.limiter.Fail(remoteIP(r), time.Now())
			writeError(w, http.StatusUnauthorized, "lease presented but this relay has no verification keys")
			return false
		}
		claims, err := s.cfg.Leases.Verify(lease, docID, time.Now())
		if err != nil {
			s.limiter.Fail(remoteIP(r), time.Now())
			writeError(w, http.StatusUnauthorized, err.Error())
			return false
		}
		if !PINMatches(firstNonEmptyStr(header(r, "X-Codypaste-Pin"), r.URL.Query().Get("pin")), claims.PIN) {
			s.limiter.Fail(remoteIP(r), time.Now())
			writeError(w, http.StatusUnauthorized, "incorrect PIN")
			return false
		}
		return true
	}
	if s.cfg.Mode == ModeOnline {
		writeError(w, http.StatusUnauthorized, "online relay requires a server-signed lease or a paired device token")
		return false
	}
	if s.pin() == "" {
		// Fail closed: a room without a PIN still refuses anonymous data
		// access. Repeated probing counts against the lockout.
		s.limiter.Fail(remoteIP(r), time.Now())
		writeError(w, http.StatusUnauthorized, "this session requires a paired device; join with the room PIN to fetch data")
		return false
	}
	pin := firstNonEmptyStr(r.URL.Query().Get("pin"), header(r, "X-Codypaste-Pin"), extraPin)
	return s.pinOK(w, r, pin)
}

func (s *Server) removePeer(p *peer) {
	p.closeWith(websocket.StatusNormalClosure, "")
	p.doc.mu.Lock()
	delete(p.doc.peers, p)
	p.doc.mu.Unlock()
	s.mu.Lock()
	delete(s.peers, p)
	s.mu.Unlock()
	clientID, clock, name := p.awarenessState()
	if clientID != 0 {
		state := []byte("null")
		entry := protocol.AwarenessEntry{ClientID: clientID, Clock: clock + 1, State: state}
		p.doc.broadcast(protocol.WrapAwareness(protocol.EncodeAwareness([]protocol.AwarenessEntry{entry})), nil)
	}
	s.notifyDoc(p, protocol.Control{Type: "peer_left", Message: fmt.Sprintf("%s left", name)})
}

func (s *Server) notifyDoc(from *peer, ctrl protocol.Control) {
	frame, err := protocol.EncodeJSON(protocol.MsgControl, ctrl)
	if err != nil {
		return
	}
	from.doc.broadcast(frame, from)
}

func (d *docState) broadcast(frame []byte, except *peer) {
	d.mu.Lock()
	peers := make([]*peer, 0, len(d.peers))
	for p := range d.peers {
		if p != except {
			peers = append(peers, p)
		}
	}
	d.mu.Unlock()
	for _, p := range peers {
		p.enqueue(frame)
	}
}

func (s *Server) broadcastAll(frame []byte, except *peer) {
	s.mu.Lock()
	peers := make([]*peer, 0, len(s.peers))
	for p := range s.peers {
		if p != except {
			peers = append(peers, p)
		}
	}
	s.mu.Unlock()
	for _, p := range peers {
		p.enqueue(frame)
	}
}

func header(r *http.Request, name string) string {
	return strings.TrimSpace(r.Header.Get(name))
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// lineAt converts a UTF-16 cursor offset into a 1-based line number.
func lineAt(text string, units int) int {
	if units <= 0 {
		return 0
	}
	used, line := 0, 1
	for _, r := range text {
		if used >= units {
			return line
		}
		width := 1
		if r > 0xFFFF {
			width = 2
		}
		if used+width > units {
			return line
		}
		used += width
		if r == '\n' {
			line++
		}
	}
	return line
}

func sanitizeID(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	out := b.String()
	if len(out) > 32 {
		out = out[:32]
	}
	return out
}

func decodeName(s string) string {
	if s == "" {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(s)
		if err != nil {
			return ""
		}
	}
	out := strings.TrimSpace(string(raw))
	return truncateRunes(out, 64)
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	// RFC 9457 problem+json, with the legacy "error"/"code" fields kept
	// for existing CLI/webui consumers of this endpoint.
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(code),
		"status": code,
		"detail": msg,
		"error":  msg,
		"code":   code,
	})
}

func mustParse(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}

// tlsNewListener wraps a listener (kept in this file so lease.go stays free of
// server plumbing).
func tlsNewListener(ln net.Listener, mat *TLSMaterial) net.Listener {
	return tlsListener(ln, mat)
}

func tlsListener(ln net.Listener, mat *TLSMaterial) net.Listener {
	return tls.NewListener(ln, &tls.Config{
		Certificates: []tls.Certificate{mat.Certificate},
		MinVersion:   tls.VersionTLS12,
	})
}

// Package session runs a live, file-bound session: the relay (when hosting),
// the client connection, the watcher, the control endpoint, and the terminal
// status line.
package session

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/appopen"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/control"
	"github.com/thesubh213/codypaste/cli/internal/diff"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/firewall"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/qr"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// Mode describes where the session's authority lives.
type Mode string

const (
	Cloud   Mode = "cloud"
	LAN     Mode = "lan"
	Offline Mode = "offline"
	Device  Mode = "device"
)

// Config assembles a run.
type Config struct {
	Out       *output.Output
	Store     *store.Store
	Ident     *identity.Identity
	ConfigDir string

	Mode      Mode
	SessionID string
	ShortID   string
	File      string
	FileID    string
	Language  string
	Role      string
	Name      string
	// Join starts the document empty and resolves the local file against the
	// session's content instead of seeding the session from the file.
	Join bool
	// JoinPIN mints a fresh device token over HTTP on every connect. Hosts
	// keep their device registry in memory, so a stored token dies with them.
	JoinPIN string
	// Fingerprint pins the remote relay's identity key for TLS trust.
	Fingerprint string
	// HostEDPub is the remote relay's Ed25519 identity key as published by
	// /relay-info; the seal accept must be signed by exactly this key.
	HostEDPub string
	// AllowPlaintextFrames hosts legacy unsealed sync frames (--allow-plaintext).
	AllowPlaintextFrames bool
	// RemoteOffline labels a client whose peer holds host authority.
	RemoteOffline bool

	// Hosting
	Serve       bool
	Listen      string
	Port        int
	Pin         string
	MaxPeers    int
	TLS         bool
	AllowPublic bool
	TTL         time.Duration
	LeaseHours  int
	SpillDir    string
	Leases      *relay.LeaseVerifier
	// Discover advertises the session over mDNS and the local index.
	Discover bool
	// Firewall selects automatic firewall handling: auto|on|off.
	Firewall string
	// PortFallback lets a host move to the next free port when the requested
	// one is reserved or busy.
	PortFallback bool

	// Remote
	TargetURL  string
	DocID      string
	ShareURL   string
	Token      string
	Lease      string
	ShareToken string
	Cookie     string
	Password   string

	// File handling
	ReadOnly        bool
	NoWrite         bool
	Debounce        time.Duration
	ApplyWindow     time.Duration
	MaxBytes        int64
	LineEndings     string
	Encoding        string
	Conflict        string
	CreateIfMissing bool
	Once            bool
	IdleTimeout     time.Duration
	TakeLocal       bool
	TakeRemote      bool
	Timeout         time.Duration

	// Output
	Open       bool
	QR         bool
	PrintToken bool
	// Preview prints the first N lines of the bound file in the host banner.
	Preview int
	JSON    bool
	Verbose bool
}

// Runtime is a running session.
type Runtime struct {
	cfg     Config
	localID string

	bridge *syncfile.Bridge
	relay  *relay.Server
	conn   *client.Session
	ctrl   *control.Server

	ctx         context.Context
	cancel      context.CancelFunc
	done        chan struct{}
	errOnce     sync.Once
	err         error
	resolveOnce sync.Once

	bytesUp   atomic.Int64
	bytesDown atomic.Int64
	lastSync  atomic.Int64
	activity  atomic.Int64
	state     atomic.Value
	display   *displaySink

	startedAt  time.Time
	pin        string
	shortURL   string
	started    atomic.Bool
	recovering bool
	roleMu     sync.RWMutex
}

// roleName reads the negotiated role, which can change mid-session when the
// owner updates permissions.
func (r *Runtime) roleName() string {
	r.roleMu.RLock()
	defer r.roleMu.RUnlock()
	return r.cfg.Role
}

func (r *Runtime) setRoleName(role string) {
	if role == "" {
		return
	}
	r.roleMu.Lock()
	r.cfg.Role = role
	r.roleMu.Unlock()
}

// Result is the summary returned to the command.
type Result struct {
	SessionID   string `json:"sessionId"`
	ShortID     string `json:"shortId,omitempty"`
	ShortURL    string `json:"shortUrl,omitempty"`
	File        string `json:"file,omitempty"`
	Language    string `json:"language,omitempty"`
	Mode        string `json:"mode"`
	Role        string `json:"role"`
	URL         string `json:"url,omitempty"`
	Pin         string `json:"pin,omitempty"`
	TLS         bool   `json:"tls,omitempty"`
	Fingerprint string `json:"fingerprint,omitempty"`
	DurationSec int64  `json:"durationSec"`
	BytesUp     int64  `json:"bytesUp"`
	BytesDown   int64  `json:"bytesDown"`
	Peers       int    `json:"peers"`
	State       string `json:"state"`
}

// New prepares a runtime (no side effects yet).
func New(cfg Config) (*Runtime, error) {
	if cfg.SessionID == "" {
		cfg.SessionID = store.NewID()
	}
	// Only hosts own a code. A cloud/device client displays the host's code
	// when it learns one; it must not invent a meaningless local code.
	if cfg.ShortID == "" && cfg.Serve {
		cfg.ShortID = shortid.NewCode()
	}
	if cfg.Role == "" {
		cfg.Role = relay.RoleEditor
	}
	if cfg.Name == "" {
		cfg.Name = defaultName()
	}
	if cfg.MaxPeers <= 0 {
		cfg.MaxPeers = 25
	}
	if cfg.TTL <= 0 {
		cfg.TTL = 8 * time.Hour
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &Runtime{
		cfg:       cfg,
		localID:   fsutil.Token(12),
		ctx:       ctx,
		cancel:    cancel,
		done:      make(chan struct{}),
		startedAt: time.Now(),
		pin:       cfg.Pin,
	}
	r.state.Store("starting")
	return r, nil
}

func defaultName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "codypaste-cli"
	}
	if i := strings.IndexByte(host, '.'); i > 0 {
		host = host[:i]
	}
	return host
}

// SessionID returns the session id.
func (r *Runtime) SessionID() string { return r.cfg.SessionID }

// SetPin sets the room PIN (offline mode auto-generates one).
func (r *Runtime) SetPin(pin string) { r.pin = pin }

// Run blocks until the session ends.
func (r *Runtime) Run() error {
	sigCtx, stopSignals := signal.NotifyContext(r.ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	r.ctx = sigCtx

	if r.cfg.File != "" {
		if err := r.prepareFile(); err != nil {
			return err
		}
	}

	// Hosting comes first: it creates the URL a joiner needs.
	if r.cfg.Serve {
		if err := r.startRelay(); err != nil {
			return err
		}
	}

	if r.cfg.TargetURL != "" && r.cfg.Mode != Offline {
		if err := r.startClient(); err != nil {
			return err
		}
		if r.cfg.Once {
			r.conn.WaitSynced(r.ctx, 20*time.Second)
		}
		// A permanent transport failure can finish the session while the
		// client is being set up; do not start the control endpoint then.
		if r.ctx.Err() != nil {
			return r.err
		}
	}

	if err := r.startControl(); err != nil {
		r.cancel()
		r.stopAll()
		return err
	}
	// The relay can auto-stop (TTL) or be stopped by another goroutine. Watch
	// it only after all components are set so finish sees a complete session.
	if r.relay != nil {
		relayDone := r.relay.Done()
		go func() {
			select {
			case <-relayDone:
				r.finish(nil)
			case <-r.ctx.Done():
			}
		}()
	}
	// Persist metadata immediately so `status`, `history`, `ls`, and `export`
	// can see a running session before it exits.
	r.saveMeta()
	r.saveContent()

	r.printBanner()
	r.started.Store(true)
	if r.display != nil {
		r.display.Enable()
		r.state.Store("DISPLAY")
	}
	if r.bridge == nil && r.display == nil {
		r.state.Store("CLEAN")
	}
	r.startStatusLine()
	if r.conn != nil && r.cfg.Join && r.bridge != nil && !r.cfg.Once {
		go func() {
			if r.conn.WaitSynced(r.ctx, 20*time.Second) {
				r.resolveJoin()
			}
		}()
	}
	r.startWatchLoop()

	if r.cfg.Once {
		if r.conn != nil && r.cfg.Join && r.bridge != nil {
			if r.conn.WaitSynced(r.ctx, 20*time.Second) {
				r.resolveJoin()
			}
		}
		if r.cfg.Serve && r.conn == nil {
			// Host: "first successful sync" means the first peer completed its
			// handshake. Wait up to a minute, then summarize and exit.
			deadline := time.NewTimer(time.Minute)
			tick := time.NewTicker(100 * time.Millisecond)
		waitPeer:
			for {
				select {
				case <-deadline.C:
					break waitPeer
				case <-r.ctx.Done():
					break waitPeer
				case <-tick.C:
					if len(r.members()) > 1 {
						break waitPeer
					}
				}
			}
			deadline.Stop()
			tick.Stop()
		}
		time.Sleep(300 * time.Millisecond)
		r.finish(nil)
		return r.err
	}

	select {
	case <-r.done:
	case <-r.ctx.Done():
		if r.cfg.Out != nil {
			r.cfg.Out.Verbosef("stopping")
		}
		r.finish(nil)
	}
	if err := r.err; err != nil && r.cfg.Out != nil {
		return err
	}
	return nil
}

// Stop ends the session cleanly.
func (r *Runtime) Stop() {
	r.cancel()
}

func (r *Runtime) finish(err error) {
	r.errOnce.Do(func() {
		r.err = err
		r.stopAll()
		r.cancel()
		r.persist()
		if out := r.cfg.Out; out != nil {
			out.ClearStatus()
			if r.started.Load() {
				out.Info(i18n.T("banner.ended"), out.Dim("○"), r.cfg.SessionID, humanDuration(time.Since(r.startedAt)),
					fmtBytes(r.bytesUp.Load()), fmtBytes(r.bytesDown.Load()))
			}
		}
		close(r.done)
	})
}

func (r *Runtime) stopAll() {
	if r.ctrl != nil {
		_ = r.ctrl.Close()
	}
	if r.conn != nil {
		r.conn.Stop()
	}
	if r.relay != nil {
		_ = r.relay.Stop()
	}
	if r.bridge != nil {
		r.bridge.Close()
	}
}

func (r *Runtime) persist() {
	if r.cfg.Store == nil {
		return
	}
	_ = r.cfg.Store.UnregisterActive(r.localID)
	if r.bridge == nil {
		return
	}
	r.saveContent()
	r.saveMeta()
}

// saveMeta writes session metadata without removing the active registration.
// Device-mode clients do not own the canonical record; the host does.
func (r *Runtime) saveMeta() {
	if r.cfg.Store == nil {
		return
	}
	if r.cfg.Mode == Device || r.cfg.File == "" {
		return
	}
	sess := store.Session{
		ID:       r.cfg.SessionID,
		ShortID:  r.cfg.ShortID,
		File:     r.cfg.File,
		FileID:   r.cfg.FileID,
		Language: r.cfg.Language,
		Mode:     string(r.cfg.Mode),
		Role:     r.roleName(),
	}
	if prev, err := r.cfg.Store.LoadSession(r.cfg.SessionID); err == nil {
		sess.CreatedAt = prev.CreatedAt
		sess.ShareURL = prev.ShareURL
		sess.Published = prev.Published
		if sess.FileID == "" {
			sess.FileID = prev.FileID
		}
	}
	if r.relay != nil {
		sess.ShareURL = r.relay.URL()
	} else if r.cfg.ShareURL != "" {
		sess.ShareURL = r.cfg.ShareURL
	}
	if r.cfg.TargetURL != "" {
		sess.RelayURL = r.cfg.TargetURL
	}
	_ = r.cfg.Store.SaveSession(sess)
}

// saveContent snapshots the in-memory text to the local store.
func (r *Runtime) saveContent() {
	if r.cfg.Store == nil || r.bridge == nil {
		return
	}
	if r.cfg.Mode == Device {
		return
	}
	_ = r.cfg.Store.SaveContent(r.cfg.SessionID, r.bridge.Doc().Text())
}

func (r *Runtime) prepareFile() error {
	opts := syncfile.Options{
		Path:        r.cfg.File,
		ReadOnly:    r.cfg.ReadOnly,
		NoWrite:     r.cfg.NoWrite,
		Debounce:    r.cfg.Debounce,
		ApplyWindow: r.cfg.ApplyWindow,
		MaxBytes:    r.cfg.MaxBytes,
		LineEndings: r.cfg.LineEndings,
		Encoding:    r.cfg.Encoding,
		OnLocalUpdate: func(update []byte) {
			r.activity.Store(time.Now().Unix())
			if r.relay != nil {
				r.relay.BroadcastToDoc(r.primaryDoc(), update)
			}
			if r.conn != nil {
				if err := r.conn.SendLocalUpdate(update); err == nil {
					r.bytesUp.Add(int64(len(update)))
				}
			}
		},
		OnRemoteApplied: func(text string) {
			r.lastSync.Store(time.Now().Unix())
			r.activity.Store(time.Now().Unix())
			r.bytesDown.Add(int64(len(text)))
			r.saveContent()
		},
		OnWrite: func(n int) {
			r.lastSync.Store(time.Now().Unix())
			r.activity.Store(time.Now().Unix())
			r.saveContent()
		},
		OnWarning: func(msg string) {
			if r.cfg.Out != nil {
				r.cfg.Out.Warn("%s", msg)
			}
		},
		Verbosef: func(format string, args ...any) {
			if r.cfg.Out != nil {
				r.cfg.Out.Verbosef(format, args...)
			}
		},
	}
	if r.cfg.CreateIfMissing && !fileExists(r.cfg.File) {
		if err := os.MkdirAll(filepath.Dir(r.cfg.File), 0o755); err != nil {
			return exitcode.Refusedf("cannot create %s: %v", r.cfg.File, err)
		}
		if err := os.WriteFile(r.cfg.File, nil, 0o644); err != nil {
			return exitcode.Refusedf("cannot create %s: %v", r.cfg.File, err)
		}
	}
	b := syncfile.New(opts)
	var err error
	recovering := false
	docID := firstNonEmpty(r.cfg.DocID, "d1")
	if r.cfg.Serve && r.cfg.SpillDir != "" {
		recovering = relay.HasSpill(r.cfg.SpillDir, r.spillKey(docID))
	}
	r.recovering = recovering
	switch {
	case recovering:
		// Rebuild the exact CRDT history from the spill log (which starts
		// with a full-state snapshot) before serving it again.
		err = b.OpenRecovered()
	case r.cfg.Join && !r.cfg.Serve:
		// Join: remote content decides; the local file is resolved explicitly.
		err = b.OpenEmpty()
	default:
		err = b.Open()
	}
	if err != nil {
		return wrapFileError(err, r.cfg.File)
	}
	r.bridge = b
	return nil
}

func wrapFileError(err error, path string) error {
	if _, ok := exitcode.As(err); ok {
		return err
	}
	if os.IsNotExist(err) {
		return exitcode.NotFoundf("%s does not exist (pass --create-if-missing to create it, or join in display mode without --file)", path)
	}
	if os.IsPermission(err) {
		return exitcode.Refusedf("permission denied reading %s", path)
	}
	return exitcode.Refusedf("%v", err)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func (r *Runtime) primaryDoc() string {
	if r.relay != nil {
		return r.relay.PrimaryDoc()
	}
	return ""
}

func (r *Runtime) startRelay() error {
	mode := relay.ModeOnline
	if r.cfg.Mode == Offline {
		mode = relay.ModeOffline
	}
	if mode == relay.ModeOnline && r.cfg.Leases == nil {
		// Without cloud lease keys there is no way to verify a server-signed
		// lease. Refuse to pretend: run with host authority and say so.
		if r.cfg.Out != nil {
			r.cfg.Out.Warn("no cloud lease authority configured (%s); running with host authority", relay.LeaseKeysEnv)
		}
		mode = relay.ModeOffline
		r.cfg.Mode = Offline
	}
	docID := firstNonEmpty(r.cfg.DocID, "d1")
	var docs []relay.DocConfig
	if r.bridge != nil {
		docs = []relay.DocConfig{{ID: docID, Name: filepath.Base(r.cfg.File), Language: r.cfg.Language, Bridge: r.bridge}}
	} else {
		docs = []relay.DocConfig{{ID: docID, Name: "session", Language: r.cfg.Language, Initial: ""}}
	}
	pin := r.pin
	if mode == relay.ModeOffline && pin == "" {
		pin = randomPin()
	}
	r.pin = pin
	if r.cfg.Mode == LAN && r.cfg.TTL > 4*time.Hour {
		limit := time.Duration(r.cfg.LeaseHours) * time.Hour
		if limit <= 0 {
			limit = 4 * time.Hour
		}
		if r.cfg.TTL > limit {
			// Plan clamp, announced and never silent.
			r.cfg.TTL = limit
			if r.cfg.Out != nil {
				r.cfg.Out.Info("lease clamped to %dh on %s", int(limit.Hours()), "the current plan")
			}
		}
	}
	srv, err := relay.New(relay.Config{
		Mode:           mode,
		SessionID:      r.cfg.SessionID,
		SessionName:    r.cfg.Name,
		HostName:       r.cfg.Name,
		Docs:           docs,
		Bind:           r.cfg.Listen,
		Port:           r.cfg.Port,
		Pin:            pin,
		MaxPeers:       r.cfg.MaxPeers,
		DefaultRole:    r.roleName(),
		TLS:            r.cfg.TLS,
		SpillDir:       r.cfg.SpillDir,
		SpillKey:       r.spillKey(docID),
		Recover:        r.recovering,
		TTL:            r.cfg.TTL,
		Leases:         r.cfg.Leases,
		AllowPublic:    r.cfg.AllowPublic,
		ShortID:        r.cfg.ShortID,
		Discover:       r.cfg.Discover,
		DiscoveryDir:   r.cfg.ConfigDir,
		PortFallback:   r.cfg.PortFallback,
		AllowPlaintext: r.cfg.AllowPlaintextFrames,
	})
	if err != nil {
		return exitcode.Refusedf("%v", err)
	}
	srv.SetIdentity(r.cfg.Ident)
	if err := srv.Start(); err != nil {
		return exitcode.Networkf("%v", err)
	}
	r.relay = srv
	if r.cfg.ShortID == "" {
		r.cfg.ShortID = srv.ShortID()
	}
	if srv.Port() != r.cfg.Port && r.cfg.Out != nil {
		r.cfg.Out.Warn("port %d is unavailable (reserved or in use); serving on %d instead", r.cfg.Port, srv.Port())
	}
	if r.cfg.Serve {
		mode, _ := firewall.ParseMode(r.cfg.Firewall)
		if mode == firewall.On {
			// "on" is a promise: if the rule cannot be ensured, do not serve
			// a port peers cannot reach.
			if err := r.allowFirewall(srv.Port()); err != nil {
				_ = srv.Stop()
				r.relay = nil
				return err
			}
		} else {
			// Auto probes can be slow (netsh/ufw); never delay the banner.
			go func() { _ = r.allowFirewall(srv.Port()) }()
		}
	}
	if r.bridge != nil {
		// Bridge -> relay is wired by OnLocalUpdate; relay -> bridge by the
		// client callback below. When serving with no client, the bridge is the
		// only writer besides peers, and peers write through ApplyRemote already.
	}
	return nil
}

func randomPin() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "0000"
	}
	n := (int(b[0])<<8 | int(b[1])) % 10000
	return fmt.Sprintf("%04d", n)
}

// allowFirewall applies the --firewall policy to the relay port and, when the
// session is discoverable, to mDNS. In auto mode failures are advisory; in on
// mode they are returned so the caller can refuse to serve an unreachable port.
func (r *Runtime) allowFirewall(port int) error {
	mode, err := firewall.ParseMode(r.cfg.Firewall)
	if err != nil {
		mode = firewall.Auto
	}
	if out := r.cfg.Out; out != nil {
		if mode == firewall.Off {
			out.Verbosef("%s", i18n.T("firewall.skipped"))
		}
	}
	if mode == firewall.Off {
		return nil
	}
	tcpRes, tcpErr := firewall.EnsureTCP(port, mode)
	r.reportFirewall(tcpRes, tcpErr)
	if tcpErr != nil && mode == firewall.On {
		return exitcode.Refusedf("firewall: %v", tcpErr)
	}
	if r.cfg.Discover {
		udpRes, udpErr := firewall.EnsureUDP(firewall.MDNSPort, mode)
		r.reportFirewall(udpRes, udpErr)
		if udpErr != nil && mode == firewall.On {
			return exitcode.Refusedf("firewall: %v", udpErr)
		}
	}
	return nil
}

func (r *Runtime) reportFirewall(res firewall.Result, err error) {
	out := r.cfg.Out
	if out == nil {
		return
	}
	switch {
	case err != nil:
		out.Warn("%v", err)
	case res.Action == "allowed":
		if res.Proto == firewall.TCP {
			out.Info("%s", i18n.T("firewall.added", res.Port))
		} else {
			out.Verbosef("firewall: allowed inbound UDP %d for discovery", res.Port)
		}
	case res.Action == "present":
		out.Verbosef("%s", i18n.T("firewall.present", res.Proto, res.Port))
	case res.Action == "manual":
		out.Info("%s", i18n.T("firewall.needsRoot", res.Proto, res.Port))
		if res.Command != "" {
			out.Info("    %s", res.Command)
		}
	case res.Action == "unsupported":
		out.Verbosef("firewall: %s", res.Detail)
	}
}

// spillKey names the outage log by the bound file so a restart of the same
// binding recovers even though it gets a fresh session id. A relay without a
// file falls back to the session/doc pair.
func (r *Runtime) spillKey(docID string) string {
	if r.cfg.File != "" {
		abs, err := filepath.Abs(r.cfg.File)
		if err != nil {
			abs = r.cfg.File
		}
		sum := sha256.Sum256([]byte(abs))
		return "file-" + hex.EncodeToString(sum[:8])
	}
	return r.cfg.SessionID + "-" + docID
}

func (r *Runtime) startClient() error {
	target := client.Target{
		URL:         r.cfg.TargetURL,
		DocID:       firstNonEmpty(r.cfg.DocID, "d1"),
		Token:       r.cfg.Token,
		Lease:       r.cfg.Lease,
		ShareToken:  r.cfg.ShareToken,
		PIN:         r.pin,
		Name:        r.cfg.Name,
		Cookie:      r.cfg.Cookie,
		Password:    r.cfg.Password,
		Fingerprint: r.cfg.Fingerprint,
		Identity:    r.cfg.Ident,
		HostEDPub:   r.cfg.HostEDPub,
	}
	if r.relay != nil {
		target.URL = "http://" + strings.TrimPrefix(strings.TrimPrefix(r.relay.URL(), "http://"), "https://")
		if strings.HasPrefix(r.relay.URL(), "https://") {
			target.URL = r.relay.URL()
		}
	}
	if r.cfg.JoinPIN != "" || (r.cfg.Mode == Device && target.Token == "") {
		// A PIN is exchanged for a device token over HTTP before the socket
		// opens; the token is what the relay authorizes frames with.
		rc, err := client.NewRelayClient(target.URL, r.cfg.WaitTimeout())
		if err != nil {
			return exitcode.Usagef("%v", err)
		}
		joinCtx, cancel := context.WithTimeout(r.ctx, r.cfg.WaitTimeout())
		res, jerr := rc.Join(joinCtx, r.cfg.JoinPIN, r.cfg.Name, r.cfg.Ident)
		cancel()
		if jerr == nil {
			target.Token = res.Token
			if res.Role != "" {
				r.setRoleName(res.Role)
			}
			if res.SessionID != "" {
				r.cfg.SessionID = res.SessionID
			}
			if len(res.Docs) > 0 {
				ids := make([]string, 0, len(res.Docs))
				served := false
				for _, d := range res.Docs {
					if d.ID == "" {
						continue
					}
					ids = append(ids, d.ID)
					if d.ID == target.DocID {
						served = true
					}
				}
				switch {
				case served:
					// Keep the requested document.
				case (target.DocID == "" || target.DocID == "d1") && len(ids) > 0:
					// No explicit document: use the relay's primary one.
					target.DocID = ids[0]
				case target.DocID == "" || target.DocID == "d1":
					// The relay listed no usable documents; keep the default.
				default:
					return exitcode.NotFoundf("document %q is not served by this relay (available: %s)",
						target.DocID, strings.Join(ids, ", "))
				}
			}
		} else if target.Lease == "" {
			return exitcode.Pairingf("could not join %s: %v", target.URL, jerr)
		}
	}
	conn := client.New(target)
	conn.SetRole(r.roleName())
	if r.bridge != nil {
		conn.SetSink(bridgeSink{b: r.bridge})
		conn.OnRemoteUpdate = func(update []byte) {
			if err := r.bridge.ApplyRemote(update); err != nil {
				if r.cfg.Out != nil {
					r.cfg.Out.Warn("%s", err)
				}
			}
			r.bytesDown.Add(int64(len(update)))
		}
	} else {
		// Display-only: keep a replica and print edits, never touch disk.
		display := &displaySink{doc: document.New(""), out: r.cfg.Out}
		r.display = display
		conn.SetSink(display)
		conn.OnRemoteUpdate = func(update []byte) {
			if err := display.Apply(update); err != nil {
				if r.cfg.Out != nil {
					r.cfg.Out.Warn("%s", err)
				}
			}
			r.bytesDown.Add(int64(len(update)))
		}
	}
	conn.OnControl = r.handleControl
	conn.OnChat = func(msg protocol.ChatMessage) {
		if r.cfg.Out == nil {
			return
		}
		if msg.Kind == "run" {
			r.cfg.Out.Human("%s", msg.Body)
			return
		}
		r.cfg.Out.Event("chat", map[string]any{"from": msg.From, "body": msg.Body, "at": msg.TS})
		r.cfg.Out.Info("%s %s", r.cfg.Out.Cyan(msg.From), msg.Body)
	}
	conn.OnPeerChange = func(peers []client.PeerInfo) {
		if r.cfg.Out != nil && r.cfg.Verbose {
			names := make([]string, 0, len(peers))
			for _, p := range peers {
				names = append(names, p.Name)
			}
			sort.Strings(names)
			r.cfg.Out.Verbosef("peers: %s", strings.Join(names, ", "))
		}
	}
	r.conn = conn
	presence := protocol.Presence{
		User: protocol.PresenceUser{ID: r.localID, Name: r.cfg.Name, Kind: "cli"},
		File: filepath.Base(r.cfg.File),
		Mode: string(r.cfg.Mode),
	}
	go func() {
		ticker := time.NewTicker(15 * time.Second)
		defer ticker.Stop()
		send := func() {
			if conn.Connected() {
				_ = conn.SendPresence(presence)
			}
		}
		send()
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-ticker.C:
				send()
			}
		}
	}()
	go func() {
		if err := conn.Run(r.ctx); err != nil {
			r.finish(classifyClientError(err))
		}
	}()
	go func() {
		for sc := range conn.StatusChan() {
			if conn.Closed() {
				return
			}
			if r.cfg.Out == nil {
				continue
			}
			if sc.Connected {
				r.cfg.Out.Verbosef("connected")
				_ = conn.SendPresence(presence)
			} else if sc.Err != nil {
				r.cfg.Out.Info("~ reconnecting (attempt %d): %s", sc.Attempt, sc.Err)
			}
		}
	}()
	return nil
}

func (r *Runtime) resolveJoin() {
	if r.bridge == nil || r.conn == nil {
		return
	}
	r.resolveOnce.Do(r.doResolveJoin)
}

func (r *Runtime) doResolveJoin() {
	if !r.conn.WaitSynced(r.ctx, 20*time.Second) {
		r.cfg.Out.Warn("session did not send its initial state within 20s")
		return
	}
	remote := r.bridge.Doc().Text()
	policy := r.cfg.Conflict
	if r.cfg.TakeLocal {
		policy = "local"
	}
	if r.cfg.TakeRemote {
		policy = "remote"
	}
	ask := func(local, remoteText string) (string, error) {
		return r.promptConflict(local, remoteText)
	}
	if err := r.bridge.ResolveJoin(remote, policy, ask); err != nil {
		if r.cfg.Out != nil {
			r.cfg.Out.Warn("%s", err)
		}
		// A conflict that cannot be resolved must stop the process with exit 5
		// rather than leaving a silently unsynced file.
		r.finish(err)
		return
	}
	if policy == "local" {
		_ = r.conn.SendLocalUpdate(r.bridge.Doc().EncodeAll())
	}
}

func (r *Runtime) promptConflict(local, remote string) (string, error) {
	if r.cfg.Out == nil || !output.IsTerminal(os.Stdin) {
		return "", exitcode.Refusedf("local file and session differ; pass --take-local or --take-remote (no TTY to ask)")
	}
	out := r.cfg.Out
	for _, line := range conflictPreview(local, remote, out) {
		out.Human("%s", line)
	}
	out.Human("")
	out.Human("  [l] keep local file (published to the session)")
	out.Human("  [r] take the session (overwrites the local file)")
	out.Human("  [q] abort")
	fmt.Fprint(os.Stderr, "choose l/r/q: ")
	var line string
	if _, err := fmt.Fscanln(os.Stdin, &line); err != nil {
		return "", exitcode.Refusedf("no answer; aborted")
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "l", "local":
		return "local", nil
	case "r", "remote":
		return "remote", nil
	default:
		return "", exitcode.Refusedf("aborted at conflict")
	}
}

// conflictPreview is the human-readable part of the conflict prompt: the size
// summary followed by the unified diff. It is a pure function of the two texts
// so the preview can be exercised without a TTY.
func conflictPreview(local, remote string, style diff.Colorizer) []string {
	out := []string{
		style.Dim("!") + " local file and session content differ",
		fmt.Sprintf("  local:  %d bytes", len(local)),
		fmt.Sprintf("  remote: %d bytes", len(remote)),
	}
	res := diff.Compute(local, remote, diff.Options{})
	out = append(out, fmt.Sprintf("  %d lines changed · +%d −%d", len(res.Hunks), res.Added, res.Removed), "")
	if rendered := diff.Render(res, style); rendered != "" {
		out = append(out, strings.Split(strings.TrimSuffix(rendered, "\n"), "\n")...)
	}
	return out
}

func (r *Runtime) handleControl(c protocol.Control) {
	if r.cfg.Out == nil {
		return
	}
	switch c.Type {
	case protocol.ControlPermission:
		r.setRoleName(c.Role)
		r.cfg.Out.Warn("you are now %s", firstNonEmpty(c.Role, "restricted"))
	case protocol.ControlReadOnly:
		r.cfg.Out.Warn("remote updates are read-only: %s", firstNonEmpty(c.Reason, "no role for writes"))
	case protocol.ControlRateLimit:
		r.cfg.Out.Warn("rate limited for %s; retry in %dms", firstNonEmpty(c.Scope, "updates"), c.RetryAfterMS)
	case protocol.ControlReload:
		r.cfg.Out.Warn("snapshot restored by a collaborator; reloading")
		if r.bridge != nil && r.cfg.Store != nil {
			if text, err := r.cfg.Store.LoadContent(r.cfg.SessionID); err == nil && text != "" {
				_ = r.bridge.SetBaselineForce(text, !r.cfg.ReadOnly && !r.cfg.NoWrite)
			}
		}
	case protocol.ControlLease:
		reason := strings.ToLower(firstNonEmpty(c.Reason, "session ending"))
		r.cfg.Out.Warn("lease expiring: %s", reason)
		if strings.Contains(reason, "ended") {
			r.finish(nil)
		} else if strings.Contains(reason, "expired") {
			r.finish(exitcode.Leasef("lease expired; ask the host for a new session"))
		}
	case protocol.ControlKicked:
		r.cfg.Out.Warn("removed from the session: %s", firstNonEmpty(c.Message, "kicked by the host"))
		r.finish(exitcode.Refusedf("removed from the session"))
	}
}

// classifyClientError maps permanent transport failures to the documented
// exit codes so scripts can distinguish a paywall from a bad PIN or a lease.
func classifyClientError(err error) error {
	p, ok := client.AsPermanent(err)
	if !ok {
		return exitcode.Networkf("%v", err)
	}
	msg := strings.ToLower(p.Reason)
	switch {
	case strings.Contains(msg, "lease"):
		return exitcode.Leasef("%s", p.Reason)
	case strings.Contains(msg, "pin"), strings.Contains(msg, "pair"), strings.Contains(msg, "token"):
		return exitcode.Pairingf("%s", p.Reason)
	case p.Status == 401, p.Status == 403:
		return exitcode.Authf("%s", p.Reason)
	case p.Status == 404:
		return exitcode.NotFoundf("%s", p.Reason)
	case p.Status == 409:
		return exitcode.Refusedf("%s", p.Reason)
	case p.Status == 426:
		return exitcode.Incompatiblef("%s", p.Reason)
	}
	return exitcode.Networkf("%s", p.Reason)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func roleLabel(readOnly, noWrite bool) string {
	switch {
	case noWrite:
		return "--no-write"
	case readOnly:
		return "--read-only"
	}
	return "editable"
}

// WaitTimeout is the per-operation network timeout used for joins.
func (c Config) WaitTimeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 15 * time.Second
}

func (r *Runtime) startControl() error {
	h := control.Handler{
		Status:  r.status,
		Members: r.members,
		Stop:    func() { r.finish(nil) },
		Text: func() string {
			if r.bridge != nil {
				return r.bridge.Doc().Text()
			}
			if r.display != nil {
				return r.display.Text()
			}
			return ""
		},
		Restore: func(text string) error {
			if r.bridge == nil {
				return exitcode.Refusedf("this process has no bound file to restore into")
			}
			if r.cfg.ReadOnly || r.cfg.NoWrite {
				return exitcode.Refusedf("this binding is %s; restore is disabled", roleLabel(r.cfg.ReadOnly, r.cfg.NoWrite))
			}
			return r.bridge.SetBaselineForce(text, true)
		},
	}
	if r.conn != nil {
		h.Chat = func(body string) error {
			return r.conn.SendChat(protocol.ChatMessage{Body: body, From: r.cfg.Name, Kind: "chat"})
		}
		h.Run = func(out protocol.RunOutput) error {
			return r.conn.SendRunOutput(out)
		}
	}
	if r.relay != nil {
		h.Chat = func(body string) error {
			r.relay.Chat(protocol.ChatMessage{Body: body, From: r.cfg.Name, Kind: "chat"})
			return nil
		}
		h.SetRole = r.relay.SetRole
		h.Kick = r.relay.Kick
		h.RotatePIN = func(pin string) error {
			if err := r.relay.SetPin(pin); err != nil {
				return err
			}
			r.pin = pin
			return nil
		}
		h.ExtendTTL = r.relay.ExtendTTL
		h.Rename = r.relay.Rename
		h.Devices = func() []control.Device {
			views := r.relay.Devices()
			out := make([]control.Device, 0, len(views))
			for _, v := range views {
				out = append(out, control.Device{
					Name: v.Name, Role: v.Role, Created: v.Created,
					Expires: v.Expires, Revoked: v.Revoked, Connected: v.Connected,
				})
			}
			return out
		}
		h.RevokeDevice = func(name string) error {
			ok, err := r.relay.RevokeDevice(name)
			if err != nil {
				return err
			}
			if !ok {
				return fmt.Errorf("device %q is not paired", name)
			}
			return nil
		}
		if h.Run == nil {
			h.Run = func(out protocol.RunOutput) error {
				r.relay.RunOutput(out)
				return nil
			}
		}
	}
	if h.Run == nil {
		h.Run = func(out protocol.RunOutput) error { return nil }
	}
	if h.Chat == nil {
		h.Chat = func(string) error { return fmt.Errorf("chat needs a connected session") }
	}
	srv, err := control.Start(h)
	if err != nil {
		return exitcode.Networkf("cannot start the control endpoint: %v", err)
	}
	r.ctrl = srv
	if r.cfg.Store != nil {
		_ = r.cfg.Store.RegisterActive(store.Active{
			ID:           r.localID,
			ShortID:      r.cfg.ShortID,
			PID:          os.Getpid(),
			ControlURL:   srv.URL(),
			ControlToken: srv.Token(),
			SessionID:    r.cfg.SessionID,
			File:         r.cfg.File,
			Language:     r.cfg.Language,
			Mode:         string(r.cfg.Mode),
			Role:         r.roleName(),
		})
	}
	return nil
}

func (r *Runtime) status() control.Status {
	st := control.Status{
		SessionID: r.cfg.SessionID,
		Session:   r.cfg.Name,
		ShortID:   r.cfg.ShortID,
		File:      r.cfg.File,
		Language:  r.cfg.Language,
		Mode:      string(r.cfg.Mode),
		Role:      r.roleName(),
		StartedAt: r.startedAt.UTC().Format(time.RFC3339),
		UptimeSec: int64(time.Since(r.startedAt).Seconds()),
		TLS:       r.cfg.TLS,
	}
	if r.cfg.ShortID != "" {
		st.ShortURL = buildinfo.PublicBase + "/j/" + r.cfg.ShortID
	}
	if r.cfg.Serve {
		st.Pin = r.pin
	}
	if v, ok := r.state.Load().(string); ok {
		st.State = v
	}
	if r.bridge != nil {
		st.State = string(r.bridge.State())
		stats := r.bridge.Stats()
		st.SHA256 = stats.SHA256
		st.Encoding = stats.Encoding
	} else if r.display != nil {
		st.State = "DISPLAY"
	}
	if r.conn != nil {
		st.Role = firstNonEmpty(r.conn.Role(), st.Role)
		p50, p99 := r.conn.RTTStats()
		st.RTTp50Ms = p50.Milliseconds()
		st.RTTp99Ms = p99.Milliseconds()
	}
	if r.relay != nil {
		info := r.relay.Info()
		st.URL = r.relay.URL()
		st.ExpiresAt = info.ExpiresAt
		st.Fingerprint = info.Fingerprint
		st.Peers = r.members()
	}
	st.UpdatedBytes = r.bytesUp.Load() + r.bytesDown.Load()
	return st
}

func (r *Runtime) members() []protocol.Peer {
	if r.relay != nil {
		return r.relay.Members("")
	}
	if r.conn != nil {
		peers := r.conn.Peers()
		out := make([]protocol.Peer, 0, len(peers)+1)
		out = append(out, protocol.Peer{ID: "host", Name: "host", Kind: "host", Role: relay.RoleEditor})
		for _, p := range peers {
			out = append(out, protocol.Peer{ID: p.ID, Name: p.Name, Kind: "cli", Role: relay.RoleViewer, Typing: p.Typing})
		}
		return out
	}
	return nil
}

func (r *Runtime) printBanner() {
	out := r.cfg.Out
	if out == nil {
		return
	}
	fields := map[string]any{
		"sessionId": r.cfg.SessionID,
		"shortId":   r.cfg.ShortID,
		"mode":      string(r.cfg.Mode),
		"role":      r.roleName(),
	}
	if r.cfg.ShortID != "" {
		fields["shortUrl"] = buildinfo.PublicBase + "/j/" + r.cfg.ShortID
	}
	if r.cfg.File != "" {
		fields["file"] = r.cfg.File
	}
	if r.cfg.Language != "" {
		fields["language"] = r.cfg.Language
	}
	var url string
	if r.relay != nil {
		url = r.relay.URL()
		fields["url"] = url
		fields["tls"] = r.cfg.TLS
		if info := r.relay.Info(); info.Fingerprint != "" {
			fields["fingerprint"] = info.Fingerprint
		}
	} else if r.cfg.ShareURL != "" {
		url = r.cfg.ShareURL
		fields["url"] = url
		fields["shareUrl"] = url
	}
	if r.pin != "" && r.cfg.Serve {
		fields["pin"] = r.pin
	}
	if r.cfg.Serve && r.pin != "" && !r.cfg.TLS {
		fields["plaintext"] = true
	}
	if r.cfg.Mode == Offline {
		fields["authority"] = "host"
	}
	// The self-signed CA is written before the event so --json consumers can
	// trust the relay too (the PEM path is reported, never a token).
	var caPath string
	if r.cfg.TLS && r.relay != nil && r.cfg.ConfigDir != "" {
		if mat := r.relay.TLS(); mat != nil {
			caPath = filepath.Join(r.cfg.ConfigDir, "relay-ca.pem")
			if err := os.WriteFile(caPath, mat.PEM, 0o600); err == nil {
				fields["caPath"] = caPath
			}
		}
	}
	out.Event("session", fields)

	// QR and --open are actions, not text: they work in every output mode.
	// The QR itself is only painted in text mode so NDJSON stays parseable.
	if r.cfg.QR && url != "" {
		if !r.cfg.JSON {
			_ = qr.Print(os.Stdout, url)
		}
		out.Event("qr", map[string]any{"url": url})
	}
	if r.cfg.Open && url != "" {
		if err := appopen.URL(url); err != nil {
			out.Warn("could not open a browser: %v", err)
		}
	}

	if r.cfg.JSON {
		return
	}
	out.Human("")
	out.Human("  %s %s  %s", out.Green("●"), out.Bold("CodyPaste"), out.Dim(i18n.T("banner.session", r.cfg.SessionID)))
	kv := func(label, value string) {
		out.Info("  %s  %s", out.Dim(fmt.Sprintf("%-9s", label)), value)
	}
	label := func(key string) string { return i18n.T("banner." + key) }
	if r.cfg.File != "" {
		editor := os.Getenv("EDITOR")
		if editor == "" {
			editor = "your editor"
		}
		kv(label("file"), fmt.Sprintf("%s %s", r.cfg.File, out.Dim("· "+firstNonEmpty(r.cfg.Language, "text"))))
		kv(label("editor"), out.Dim(editor))
	}
	kv(label("mode"), string(r.cfg.Mode))
	kv(label("role"), r.roleName())
	if url != "" {
		kv(label("link"), out.Cyan(url))
	}
	if r.cfg.ShortID != "" {
		kv(label("code"), out.Bold(shortid.Format(r.cfg.ShortID)))
	}
	if r.pin != "" && r.cfg.Serve {
		kv(label("pin"), out.Bold(r.pin))
	}
	if r.cfg.Serve && r.pin != "" && !r.cfg.TLS {
		out.Warn("  %s", out.Yellow("plaintext transport: the PIN and file content can be read on this network; run with TLS (on by default) or pair devices instead"))
	}
	if r.cfg.Serve && r.cfg.ShortID != "" {
		joinCmd := "codypaste join " + shortid.Format(r.cfg.ShortID)
		if r.pin != "" {
			joinCmd += " --pin " + r.pin
		}
		if r.cfg.File != "" {
			joinCmd += " --file " + filepath.Base(r.cfg.File)
		}
		kv(label("join"), out.Cyan(joinCmd))
	}
	if r.cfg.Mode == Offline {
		kv("authority", out.Yellow(i18n.T("banner.authority.offline")))
	} else if r.cfg.RemoteOffline {
		kv("authority", out.Yellow(i18n.T("banner.authority.host")))
	}
	if r.cfg.TLS && r.relay != nil {
		if mat := r.relay.TLS(); mat != nil {
			kv(label("tls"), out.Dim(mat.Fingerprint))
			if caPath != "" {
				kv(label("ca"), caPath+" (install it, or point CODYPASTE_RELAY_CA at it)")
			}
		}
	}
	if r.cfg.PrintToken && r.relay != nil {
		token, expires := r.relay.NewPairToken()
		pairToken := strings.TrimSuffix(url, "/") + "#" + token
		out.Info("  %s  %s %s", out.Dim(fmt.Sprintf("%-9s", label("token"))), out.Bold(pairToken), out.Dim("(expires "+expires.UTC().Format(time.RFC3339)+")"))
		out.Info("  %s  %s", out.Dim(fmt.Sprintf("%-9s", label("peer"))), out.Dim("codypaste device pair --token \""+pairToken+"\""))
	}
	if r.cfg.Preview > 0 {
		if text := r.currentText(); text != "" {
			out.Human("")
			out.Human("  %s", out.Dim(fmt.Sprintf("first %d lines", r.cfg.Preview)))
			for _, line := range previewHead(text, r.cfg.Preview) {
				out.Human("  %s", line)
			}
		}
	}
	out.Human("")
}

// currentText returns the document text for the banner preview.
func (r *Runtime) currentText() string {
	if r.bridge != nil {
		if doc := r.bridge.Doc(); doc != nil {
			return doc.Text()
		}
	}
	if r.display != nil {
		return r.display.Text()
	}
	return ""
}

// previewHead returns at most n lines, marking truncation with an ellipsis.
func previewHead(text string, n int) []string {
	if n <= 0 {
		return nil
	}
	lines := strings.Split(text, "\n")
	truncated := len(lines) > n
	if truncated {
		lines = lines[:n]
	}
	if len(lines) > 0 && lines[len(lines)-1] == "" && !truncated {
		lines = lines[:len(lines)-1]
	}
	if truncated {
		lines = append(lines, "…")
	}
	return lines
}

// startStatusLine enables the redrawn footer on an interactive terminal.
func (r *Runtime) startStatusLine() {
	out := r.cfg.Out
	if out == nil || !out.EnableStatus() {
		return
	}
	out.SetStatus(r.statusLineText())
	go func() {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-ticker.C:
				out.SetStatus(r.statusLineText())
			}
		}
	}()
}

// statusLineText is the one-line live summary. It is only ever rendered on a
// TTY, never in --json or --quiet mode, and contains no file content.
func (r *Runtime) statusLineText() string {
	out := r.cfg.Out
	if out == nil {
		return ""
	}
	peers := len(r.members()) - 1
	if peers < 0 {
		peers = 0
	}
	peerLabel := "peers"
	if peers == 1 {
		peerLabel = "peer"
	}
	mode := string(r.cfg.Mode)
	role := r.roleName()
	clock := r.startedAt.Format("15:04:05")

	var glyph, label string
	switch {
	case r.bridge != nil:
		switch r.bridge.State() {
		case syncfile.Applying:
			glyph, label = out.Cyan("↻"), "applying"
		case syncfile.Dirty:
			glyph, label = out.Yellow("↑"), "changes held"
		case syncfile.Offline:
			glyph, label = out.Yellow("~"), "offline"
		default:
			glyph, label = out.Green("✓"), "synced"
		}
		if ts := r.lastSync.Load(); ts > 0 {
			clock = time.Unix(ts, 0).Format("15:04:05")
		}
	case r.display != nil:
		glyph, label = out.Cyan("◉"), "streaming"
	default:
		glyph, label = out.Green("●"), "hosting"
	}
	base := fmt.Sprintf("%s %s", glyph, label)
	type segment struct {
		text string
		sep  string
		keep int
	}
	segs := []segment{
		{out.Dim(clock), " ", 15},
		{fmt.Sprintf("↑%s ↓%s", fmtBytes(r.bytesUp.Load()), fmtBytes(r.bytesDown.Load())), out.Dim(" · "), 15},
		{fmt.Sprintf("%d %s", peers, peerLabel), out.Dim(" · "), 100},
		{mode, out.Dim(" · "), 100},
	}
	if role != "" {
		segs = append(segs, segment{role, out.Dim(" · "), 30})
	}
	if r.cfg.ShortID != "" {
		segs = append(segs, segment{"code " + shortid.Format(r.cfg.ShortID), out.Dim(" · "), 45})
	}
	if r.pin != "" && r.cfg.Serve {
		segs = append(segs, segment{"pin " + r.pin, out.Dim(" · "), 40})
	}
	if r.cfg.ReadOnly || r.cfg.NoWrite {
		segs = append(segs, segment{"read-only", out.Dim(" · "), 25})
	}
	line := func() string {
		var b strings.Builder
		b.WriteString(base)
		for _, s := range segs {
			b.WriteString(s.sep)
			b.WriteString(s.text)
		}
		return "  " + b.String() + "  "
	}
	// Fit the footer to the terminal. Low-value fields drop first; the state,
	// peer count, and mode are the last things to go, and only then truncate.
	if width := out.Width(); width > 1 {
		max := width - 1
		for output.VisibleLen(line()) > max && len(segs) > 0 {
			idx, lowest := -1, int(^uint(0)>>1)
			for i, s := range segs {
				if s.keep <= lowest {
					lowest, idx = s.keep, i
				}
			}
			if idx < 0 || lowest >= 100 {
				break
			}
			segs = append(segs[:idx], segs[idx+1:]...)
		}
		if output.VisibleLen(line()) > max {
			return output.TruncateVisible(line(), max)
		}
	}
	return line()
}

func fmtBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fkB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	}
}

func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
}

func (r *Runtime) startWatchLoop() {
	if r.bridge != nil {
		go func() { _ = r.bridge.Run(r.ctx) }()
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		lastState := ""
		for {
			select {
			case <-r.ctx.Done():
				return
			case <-ticker.C:
				if r.bridge == nil {
					continue
				}
				st := string(r.bridge.State())
				if st == lastState {
					continue
				}
				lastState = st
				if r.cfg.Out != nil && r.cfg.Verbose {
					r.cfg.Out.Verbosef("sync state %s", st)
				}
			}
		}
	}()
	if r.cfg.IdleTimeout > 0 {
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			last := time.Now()
			for {
				select {
				case <-r.ctx.Done():
					return
				case <-ticker.C:
					if len(r.members()) > 1 {
						last = time.Now()
						continue
					}
					seen := time.Unix(r.activity.Load(), 0)
					if seen.After(last) {
						last = seen
					}
					if time.Since(last) < r.cfg.IdleTimeout {
						continue
					}
					if r.cfg.Out != nil {
						r.cfg.Out.Info("idle for %s; stopping", r.cfg.IdleTimeout)
					}
					r.finish(nil)
					return
				}
			}
		}()
	}
}

// Result summarizes the session.
func (r *Runtime) Result() Result {
	res := Result{
		SessionID:   r.cfg.SessionID,
		ShortID:     r.cfg.ShortID,
		File:        r.cfg.File,
		Language:    r.cfg.Language,
		Mode:        string(r.cfg.Mode),
		Role:        r.roleName(),
		Pin:         r.pin,
		TLS:         r.cfg.TLS,
		DurationSec: int64(time.Since(r.startedAt).Seconds()),
		BytesUp:     r.bytesUp.Load(),
		BytesDown:   r.bytesDown.Load(),
	}
	if r.cfg.ShortID != "" {
		res.ShortURL = buildinfo.PublicBase + "/j/" + r.cfg.ShortID
	}
	if r.relay != nil {
		res.URL = r.relay.URL()
		res.Fingerprint = r.relay.Info().Fingerprint
		res.Peers = len(r.relay.Members("")) - 1
	}
	if r.conn != nil {
		res.Peers = len(r.conn.Peers())
	}
	if r.bridge != nil {
		res.State = string(r.bridge.State())
	}
	return res
}

// bridgeSink adapts a bridge to the client's DocumentSink.
type bridgeSink struct{ b *syncfile.Bridge }

func (s bridgeSink) StateVector() []byte                   { return s.b.Doc().StateVector() }
func (s bridgeSink) EncodeAll() []byte                     { return s.b.Doc().EncodeAll() }
func (s bridgeSink) EncodeSince(sv []byte) ([]byte, error) { return s.b.Doc().EncodeSince(sv) }
func (s bridgeSink) Apply(update []byte) error             { return s.b.ApplyRemote(update) }
func (s bridgeSink) Text() string                          { return s.b.Doc().Text() }

// displaySink is the display-only replica used by `join` without --file.
// Edits arriving before the banner prints are buffered so the terminal shows
// the session header first.
type displaySink struct {
	mu      sync.Mutex
	doc     *document.Document
	out     *output.Output
	enabled bool
	pending bool
}

// Enable starts emitting diffs and flushes anything buffered.
func (d *displaySink) Enable() {
	d.mu.Lock()
	d.enabled = true
	pending := d.pending
	d.pending = false
	text := d.doc.Text()
	d.mu.Unlock()
	if pending && d.out != nil && text != "" {
		d.printDiff("", text)
	}
}

func (d *displaySink) StateVector() []byte {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.doc.StateVector()
}
func (d *displaySink) EncodeAll() []byte { d.mu.Lock(); defer d.mu.Unlock(); return d.doc.EncodeAll() }
func (d *displaySink) EncodeSince(sv []byte) ([]byte, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.doc.EncodeSince(sv)
}
func (d *displaySink) Text() string { d.mu.Lock(); defer d.mu.Unlock(); return d.doc.Text() }

func (d *displaySink) Apply(update []byte) error {
	d.mu.Lock()
	before := d.doc.Text()
	if err := d.doc.Apply(update); err != nil {
		d.mu.Unlock()
		return err
	}
	after := d.doc.Text()
	if !d.enabled {
		d.pending = true
		d.mu.Unlock()
		return nil
	}
	d.mu.Unlock()
	d.printDiff(before, after)
	return nil
}

func (d *displaySink) printDiff(before, after string) {
	if d.out == nil || before == after {
		return
	}
	res := diff.Compute(before, after, diff.Options{Context: 1})
	lines := 0
	for _, h := range res.Hunks {
		if h.Type == diff.Context {
			continue
		}
		for _, line := range h.Lines {
			if lines >= 20 {
				d.out.Human("  %s", d.out.Dim("… more changes"))
				return
			}
			text := strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
			if h.Type == diff.Insert {
				d.out.Human("%s", d.out.Green("+ "+text))
			} else {
				d.out.Human("%s", d.out.Red("- "+text))
			}
			lines++
		}
	}
}

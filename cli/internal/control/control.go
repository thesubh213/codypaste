// Package control runs the loopback-only control endpoint that `status`,
// `chat`, `members`, `role`, and `kick` use to reach a running process.
package control

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// Handler is implemented by a running session process.
type Handler struct {
	Status  func() Status
	Chat    func(body string) error
	Members func() []protocol.Peer
	SetRole func(peer, role string) error
	Kick    func(peer string) error
	Stop    func()
	Text    func() string
	Restore func(text string) error
	Run     func(out protocol.RunOutput) error
	// Host controls, available when this process owns the relay.
	RotatePIN func(pin string) error
	ExtendTTL func(d time.Duration) (time.Time, error)
	Rename    func(name string) error
	// Paired-device management for the hosting process.
	Devices      func() []Device
	RevokeDevice func(name string) error
}

// Device is the safe host-side description of one paired device.
type Device struct {
	Name      string `json:"name"`
	Role      string `json:"role,omitempty"`
	Created   string `json:"created,omitempty"`
	Expires   string `json:"expires,omitempty"`
	Revoked   bool   `json:"revoked,omitempty"`
	Connected bool   `json:"connected,omitempty"`
}

// Status is the /status payload.
type Status struct {
	SessionID    string          `json:"sessionId"`
	Session      string          `json:"session"`
	ShortID      string          `json:"shortId,omitempty"`
	File         string          `json:"file,omitempty"`
	Language     string          `json:"language,omitempty"`
	Mode         string          `json:"mode"`
	Role         string          `json:"role"`
	State        string          `json:"state"`
	Peers        []protocol.Peer `json:"peers"`
	URL          string          `json:"url,omitempty"`
	ShortURL     string          `json:"shortUrl,omitempty"`
	Pin          string          `json:"pin,omitempty"`
	TLS          bool            `json:"tls"`
	Fingerprint  string          `json:"fingerprint,omitempty"`
	StartedAt    string          `json:"startedAt"`
	ExpiresAt    string          `json:"expiresAt,omitempty"`
	UptimeSec    int64           `json:"uptimeSec"`
	UpdatedBytes int64           `json:"updatedBytes,omitempty"`
	Pid          int             `json:"pid"`
	Version      string          `json:"version"`
	Protocol     int             `json:"protocol"`
	RTTp50Ms     int64           `json:"rttP50Ms,omitempty"`
	RTTp99Ms     int64           `json:"rttP99Ms,omitempty"`
	// SHA256 fingerprints the canonical synced text so a peer can verify both
	// ends hold the same file without transferring its body.
	SHA256   string `json:"sha256,omitempty"`
	Encoding string `json:"encoding,omitempty"`
}

// Server is a running control endpoint.
type Server struct {
	token string
	ln    net.Listener
	srv   *http.Server
	url   string
}

// Start binds a loopback control endpoint.
func Start(h Handler) (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	token := fsutil.Token(32)
	s := &Server{token: token, ln: ln, url: "http://" + ln.Addr().String()}
	mux := http.NewServeMux()
	auth := func(r *http.Request) bool {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		return subtle.ConstantTimeCompare([]byte(got), []byte(token)) == 1
	}
	writeJSON := func(w http.ResponseWriter, code int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(v)
	}
	fail := func(w http.ResponseWriter, code int, msg string) {
		writeJSON(w, code, map[string]any{"error": msg})
	}

	mux.HandleFunc("/status", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if h.Status == nil {
			fail(w, http.StatusNotImplemented, "status unavailable")
			return
		}
		st := h.Status()
		st.Version = buildinfo.Version
		st.Protocol = buildinfo.Protocol
		st.Pid = pid()
		if st.Peers == nil && h.Members != nil {
			st.Peers = h.Members()
		}
		writeJSON(w, http.StatusOK, st)
	})
	mux.HandleFunc("/chat", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Body string `json:"body"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if strings.TrimSpace(body.Body) == "" {
			fail(w, http.StatusBadRequest, "message body is empty")
			return
		}
		if h.Chat == nil {
			fail(w, http.StatusNotImplemented, "chat unavailable")
			return
		}
		if err := h.Chat(body.Body); err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/members", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if h.Members == nil {
			fail(w, http.StatusNotImplemented, "members unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"peers": h.Members()})
	})
	mux.HandleFunc("/role", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Peer string `json:"peer"`
			Role string `json:"role"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.SetRole == nil {
			fail(w, http.StatusNotImplemented, "role changes unavailable")
			return
		}
		if err := h.SetRole(body.Peer, body.Role); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/kick", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Peer string `json:"peer"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.Kick == nil {
			fail(w, http.StatusNotImplemented, "kick unavailable")
			return
		}
		if err := h.Kick(body.Peer); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/stop", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if h.Stop == nil {
			fail(w, http.StatusNotImplemented, "stop unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		go func() {
			time.Sleep(50 * time.Millisecond)
			h.Stop()
		}()
	})
	mux.HandleFunc("/text", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if h.Text == nil {
			fail(w, http.StatusNotImplemented, "text unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"text": h.Text()})
	})
	mux.HandleFunc("/restore", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.Restore == nil {
			fail(w, http.StatusNotImplemented, "restore unavailable")
			return
		}
		if err := h.Restore(body.Text); err != nil {
			fail(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/run", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var out protocol.RunOutput
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&out); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.Run == nil {
			fail(w, http.StatusNotImplemented, "run streaming unavailable")
			return
		}
		if err := h.Run(out); err != nil {
			fail(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/devices", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if h.Devices == nil {
			fail(w, http.StatusNotImplemented, "device listing unavailable")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"devices": h.Devices()})
	})
	mux.HandleFunc("/device/revoke", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.RevokeDevice == nil {
			fail(w, http.StatusNotImplemented, "device revocation unavailable")
			return
		}
		if err := h.RevokeDevice(body.Name); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/host/pin", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Pin string `json:"pin"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.RotatePIN == nil {
			fail(w, http.StatusNotImplemented, "PIN rotation unavailable")
			return
		}
		if err := h.RotatePIN(body.Pin); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})
	mux.HandleFunc("/host/ttl", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			DurationSec int64 `json:"durationSec"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.ExtendTTL == nil {
			fail(w, http.StatusNotImplemented, "TTL extension unavailable")
			return
		}
		next, err := h.ExtendTTL(time.Duration(body.DurationSec) * time.Second)
		if err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"expiresAt": next.UTC().Format(time.RFC3339)})
	})
	mux.HandleFunc("/host/name", func(w http.ResponseWriter, r *http.Request) {
		if !auth(r) {
			fail(w, http.StatusUnauthorized, "missing control token")
			return
		}
		if r.Method != http.MethodPost {
			fail(w, http.StatusMethodNotAllowed, "POST required")
			return
		}
		var body struct {
			Name string `json:"name"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4*1024)).Decode(&body); err != nil {
			fail(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if h.Rename == nil {
			fail(w, http.StatusNotImplemented, "renaming unavailable")
			return
		}
		if err := h.Rename(body.Name); err != nil {
			fail(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	s.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = s.srv.Serve(ln) }()
	return s, nil
}

// URL is the control base URL.
func (s *Server) URL() string { return s.url }

// Token is the control bearer token.
func (s *Server) Token() string { return s.token }

// Close stops the endpoint.
func (s *Server) Close() error {
	if s.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return s.srv.Shutdown(ctx)
}

func pid() int { return os.Getpid() }

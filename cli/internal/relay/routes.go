package relay

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// handleDownload serves one document in its original on-disk encoding to an
// authorized caller: a paired device token, a valid lease, or — in offline
// rooms — the room PIN. Anonymous downloads are refused even when no PIN is
// set, so a passive LAN observer can never pull file contents.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	docID := firstNonEmptyStr(r.URL.Query().Get("doc"), s.PrimaryDoc())
	if !s.authorizeRoute(w, r, docID) {
		return
	}
	data, name, contentType, ok := s.DocDownload(docID)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown document")
		return
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", sanitizeFilename(name)))
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

// pinOK validates one presented PIN against the limiter.
func (s *Server) pinOK(w http.ResponseWriter, r *http.Request, pin string) bool {
	ip := remoteIP(r)
	if ok, wait := s.limiter.Allowed(ip, time.Now()); !ok {
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many PIN attempts; try again in %s", wait.Round(time.Second)))
		return false
	}
	if !pinEqual(pin, s.pin()) {
		s.limiter.Fail(ip, time.Now())
		writeError(w, http.StatusUnauthorized, "incorrect PIN")
		return false
	}
	s.limiter.Success(ip)
	return true
}

// handlePreview returns the first N lines of one document as JSON. It is
// gated on the same terms as /download so a phone can peek without saving.
func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	docID := firstNonEmptyStr(r.URL.Query().Get("doc"), s.PrimaryDoc())
	if !s.authorizeRoute(w, r, docID) {
		return
	}
	text, ok := s.DocText(docID)
	if !ok {
		writeError(w, http.StatusNotFound, "unknown document")
		return
	}
	lines := 20
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			lines = n
		}
	}
	page, truncated := previewLines(text, lines)
	writeJSON(w, http.StatusOK, map[string]any{
		"doc":       docID,
		"lines":     lines,
		"truncated": truncated,
		"text":      page,
	})
}

// previewLines returns the first n lines of text and whether more remain.
func previewLines(text string, n int) (string, bool) {
	if n <= 0 {
		n = 20
	}
	var b strings.Builder
	start := 0
	count := 0
	truncated := false
	for i := 0; i < len(text); i++ {
		if text[i] != '\n' {
			continue
		}
		count++
		if count == n {
			b.WriteString(text[start : i+1])
			start = i + 1
			truncated = start < len(text)
			return b.String(), truncated
		}
	}
	if start < len(text) {
		b.WriteString(text[start:])
	}
	return b.String(), false
}

// handleMembers returns the live participant list for the join page. Peer
// names, roles, and typing state are presence metadata: they require the same
// authorization as the data routes.
func (s *Server) handleMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	docID := r.URL.Query().Get("doc")
	if !s.authorizeRoute(w, r, docID) {
		return
	}
	peers := s.Members(docID)
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers, "count": len(peers)})
}

// handleChat lets the browser join page send a chat message into the session
// using the same chat protocol the CLI uses. Reading the capability probe is
// public; posting requires the same authorization as the data routes, with the
// PIN accepted from the body, header, or query.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if !s.allowRead(w, r) {
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":     s.cfg.Mode == ModeOffline || s.pin() == "",
			"pinRequired": s.pin() != "",
		})
		return
	case http.MethodPost:
		if !s.allowRead(w, r) {
			return
		}
	default:
		writeError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	var body struct {
		Pin    string `json:"pin"`
		Name   string `json:"name"`
		Body   string `json:"body"`
		Kind   string `json:"kind"`
		Client string `json:"client"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024)).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	// The page sends the PIN in the body when it has one; a header or query
	// PIN also works. authorizeRoutePIN accepts all three forms.
	if !s.authorizeRoutePIN(w, r, "", body.Pin) {
		return
	}
	if strings.TrimSpace(body.Body) == "" {
		writeError(w, http.StatusBadRequest, "message body is empty")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" || strings.EqualFold(name, "host") {
		// The host is the only sender that may speak as "host" (system
		// messages); browser posters get a neutral name instead.
		name = "browser"
	}
	name = truncateRunes(name, 64)
	// Browser chat is always ordinary chat: a caller-supplied kind such as
	// "system" would forge host announcements.
	kind := "chat"
	s.Chat(protocol.ChatMessage{
		ID:   fmt.Sprintf("%d", time.Now().UnixNano()),
		From: name,
		Kind: kind,
		Body: truncateRunes(body.Body, 2000),
		TS:   time.Now().UTC().Format(time.RFC3339),
	})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// truncateRunes bounds a message without splitting a UTF-8 rune.
func truncateRunes(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	count := 0
	for i := range s {
		count++
		if count > max {
			return s[:i]
		}
	}
	return s
}

// sanitizeFilename strips path separators and control characters from a
// download name, keeping dots so a hidden file's name stays recognizable.
func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "codypaste.txt"
	}
	if u, err := url.PathUnescape(name); err == nil {
		name = u
	}
	var b strings.Builder
	for _, r := range name {
		switch {
		case r == '/' || r == '\\' || r == ':' || r == 0:
			b.WriteRune('-')
		case r < 0x20 || r == 0x7f:
			// drop control characters
		default:
			b.WriteRune(r)
		}
	}
	out := strings.Trim(b.String(), " ")
	if out == "" {
		return "codypaste.txt"
	}
	return truncateRunes(out, 120)
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// writeText is a small helper for text responses with a content type.
func writeText(w http.ResponseWriter, code int, contentType, body string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = io.WriteString(w, body)
}

// chatRing is a bounded in-memory history of chat messages so the browser page
// can poll for what it missed. When spill durability is configured the ring
// is backed by chatHistoryFile on disk; otherwise it is process-local only.
type chatRing struct {
	mu   sync.Mutex
	msgs []protocol.ChatMessage
}

const chatRingSize = 200

func newChatRing() *chatRing { return &chatRing{msgs: make([]protocol.ChatMessage, 0, chatRingSize)} }

func (c *chatRing) add(msg protocol.ChatMessage) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.msgs = append(c.msgs, msg)
	if len(c.msgs) > chatRingSize {
		c.msgs = c.msgs[len(c.msgs)-chatRingSize:]
	}
}

// since returns messages after the given id (or the most recent limit).
func (c *chatRing) since(id string, limit int) []protocol.ChatMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	if limit <= 0 || limit > chatRingSize {
		limit = 50
	}
	start := 0
	if id != "" {
		for i, m := range c.msgs {
			if m.ID == id {
				start = i + 1
				break
			}
		}
	}
	out := append([]protocol.ChatMessage(nil), c.msgs[start:]...)
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return out
}

// recordChat keeps a message for the browser join page and, when spill
// durability is configured, appends it to the on-disk chat history. The
// in-memory ring stays authoritative while the process runs; a persistence
// failure is counted in Stats rather than failing the message delivery.
func (s *Server) recordChat(msg protocol.ChatMessage) {
	s.stats.chatMessages.Add(1)
	if s.chatLog != nil {
		s.chatLog.add(msg)
	}
	if s.chatHist != nil {
		if err := s.chatHist.append(msg); err != nil {
			s.stats.chatPersistErrors.Add(1)
		}
	}
}

// chatHistoryFile is the durable form of the chat ring: one JSON message per
// line in the spill directory. The file is capped by rewriting only the most
// recent lines once it grows past chatHistRotateAt.
type chatHistoryFile struct {
	mu    sync.Mutex
	path  string
	lines int
}

const (
	chatHistRotateAt = 400
	chatHistKeep     = 200
)

func openChatHistory(dir, key string) (*chatHistoryFile, []protocol.ChatMessage, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	h := &chatHistoryFile{path: filepath.Join(dir, "chat-"+key+".jsonl")}
	f, err := os.Open(h.path)
	if err != nil {
		if os.IsNotExist(err) {
			return h, nil, nil
		}
		return nil, nil, err
	}
	defer f.Close()
	var msgs []protocol.ChatMessage
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		h.lines++
		var m protocol.ChatMessage
		if json.Unmarshal([]byte(line), &m) == nil {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) > chatRingSize {
		msgs = msgs[len(msgs)-chatRingSize:]
	}
	return h, msgs, nil
}

func (h *chatHistoryFile) append(msg protocol.ChatMessage) error {
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	f, err := os.OpenFile(h.path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(raw, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	h.lines++
	if h.lines > chatHistRotateAt {
		return h.rotateLocked()
	}
	return nil
}

func (h *chatHistoryFile) rotateLocked() error {
	raw, err := os.ReadFile(h.path)
	if err != nil {
		return err
	}
	lines := strings.Split(strings.TrimRight(string(raw), "\n"), "\n")
	if len(lines) > chatHistKeep {
		lines = lines[len(lines)-chatHistKeep:]
	}
	h.lines = len(lines)
	return fsutil.WriteFileAtomic(h.path, []byte(strings.Join(lines, "\n")+"\n"), 0o600)
}

// handleChatMessages returns recent chat for the browser join page.
func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeError(w, http.StatusMethodNotAllowed, "GET required")
		return
	}
	if !s.allowRead(w, r) {
		return
	}
	if !s.authorizeRoute(w, r, r.URL.Query().Get("doc")) {
		return
	}
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= chatRingSize {
			limit = n
		}
	}
	msgs := []protocol.ChatMessage{}
	if s.chatLog != nil {
		msgs = s.chatLog.since(r.URL.Query().Get("since"), limit)
	}
	writeJSON(w, http.StatusOK, map[string]any{"messages": msgs})
}

package relay

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// handleDownload serves one document in its original on-disk encoding. When the
// room is PIN-protected the PIN must be presented (form value, header, or
// query); the same rate limiter that guards /join and /sync applies.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	docID := firstNonEmptyStr(r.URL.Query().Get("doc"), s.PrimaryDoc())
	if !s.checkDownloadAuth(w, r) {
		return
	}
	data, name, contentType, ok := s.DocDownload(docID)
	if !ok {
		http.Error(w, "unknown document", http.StatusNotFound)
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

// checkDownloadAuth enforces the room PIN with the shared limiter. It writes an
// error response and returns false when the request is not authorized.
func (s *Server) checkDownloadAuth(w http.ResponseWriter, r *http.Request) bool {
	if s.cfg.Pin == "" {
		return true
	}
	pin := strings.TrimSpace(r.URL.Query().Get("pin"))
	if pin == "" {
		pin = strings.TrimSpace(r.Header.Get("X-Codypaste-Pin"))
	}
	return s.pinOK(w, r, pin)
}

// pinOK validates one presented PIN against the limiter.
func (s *Server) pinOK(w http.ResponseWriter, r *http.Request, pin string) bool {
	ip := remoteIP(r)
	if ok, wait := s.limiter.Allowed(ip, time.Now()); !ok {
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("too many PIN attempts; try again in %s", wait.Round(time.Second)))
		return false
	}
	if pin != s.cfg.Pin {
		s.limiter.Fail(ip, time.Now())
		writeError(w, http.StatusUnauthorized, "incorrect PIN")
		return false
	}
	s.limiter.Success(ip)
	return true
}

// handlePreview returns the first N lines of one document as JSON. It is
// PIN-gated on the same terms as /download so a phone can peek without saving.
func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	docID := firstNonEmptyStr(r.URL.Query().Get("doc"), s.PrimaryDoc())
	if !s.checkDownloadAuth(w, r) {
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

// handleMembers returns the live participant list for the join page.
func (s *Server) handleMembers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	docID := r.URL.Query().Get("doc")
	peers := s.Members(docID)
	writeJSON(w, http.StatusOK, map[string]any{"peers": peers, "count": len(peers)})
}

// handleChat lets the browser join page send a chat message into the session
// using the same chat protocol the CLI uses. The only shared secret is the room
// PIN, and the rate limiter applies.
func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		writeJSON(w, http.StatusOK, map[string]any{
			"enabled":     s.cfg.Mode == ModeOffline || s.cfg.Pin == "",
			"pinRequired": s.cfg.Pin != "",
		})
		return
	case http.MethodPost:
	default:
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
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
	// PIN also works. Validate after decoding so all three forms are equal.
	presented := body.Pin
	if presented == "" {
		presented = strings.TrimSpace(r.URL.Query().Get("pin"))
	}
	if presented == "" {
		presented = strings.TrimSpace(r.Header.Get("X-Codypaste-Pin"))
	}
	if !s.pinOK(w, r, presented) {
		return
	}
	if strings.TrimSpace(body.Body) == "" {
		writeError(w, http.StatusBadRequest, "message body is empty")
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		name = "browser"
	}
	if len(name) > 64 {
		name = name[:64]
	}
	kind := body.Kind
	if kind == "" {
		kind = "chat"
	}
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
	if len(out) > 120 {
		out = out[:120]
	}
	return out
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
// can poll for what it missed. It is process-local and never persisted.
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

// recordChat keeps a message for the browser join page.
func (s *Server) recordChat(msg protocol.ChatMessage) {
	if s.chatLog != nil {
		s.chatLog.add(msg)
	}
}

// handleChatMessages returns recent chat for the browser join page.
func (s *Server) handleChatMessages(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	if !s.checkDownloadAuth(w, r) {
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

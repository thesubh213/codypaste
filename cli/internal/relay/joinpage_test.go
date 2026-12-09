package relay

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// startMultiRelay hosts one unbound doc and one bridge-backed doc so the page
// and the endpoints see a real multi-file room.
func startMultiRelay(t *testing.T, pin string) (*Server, string) {
	t.Helper()
	id := testIdentity(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "lesson.py")
	if err := os.WriteFile(path, []byte("print('one')\nprint('two')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := syncfile.New(syncfile.Options{Path: path, MaxBytes: 1 << 20})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	srv, err := New(Config{
		Mode:        ModeOffline,
		SessionID:   "MULTIRELAY1",
		SessionName: "Workshop Room",
		HostName:    "test-host",
		Docs: []DocConfig{
			{ID: "d1", Name: "notes.txt", Language: "text", Initial: "alpha\nbeta\n"},
			{ID: "d2", Name: "lesson.py", Language: "python", Bridge: b},
		},
		Bind:     "127.0.0.1",
		Port:     0,
		Pin:      pin,
		MaxPeers: 4,
		TTL:      30 * time.Second,
		ShortID:  "AB2-CD3",
		Discover: false,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	return srv, path
}

func httpGet(t *testing.T, url string) (int, http.Header, string) {
	t.Helper()
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp.StatusCode, resp.Header, string(body)
}

func TestInfoCarriesDocMetadata(t *testing.T) {
	srv, _ := startMultiRelay(t, "")
	info := srv.Info()
	if len(info.Docs) != 2 {
		t.Fatalf("docs = %+v", info.Docs)
	}
	byID := map[string]DocInfo{}
	for _, d := range info.Docs {
		byID[d.ID] = d
	}
	if got := byID["d1"]; got.Bytes != int64(len("alpha\nbeta\n")) || got.Lines != 2 || len(got.SHA256) != 64 {
		t.Fatalf("d1 = %+v", got)
	}
	if got := byID["d1"]; got.SHA256 != syncfile.Fingerprint("alpha\nbeta\n") {
		t.Fatal("fingerprint does not match the canonical text")
	}
	if got := byID["d2"]; got.Name != "lesson.py" || got.Language != "python" {
		t.Fatalf("d2 = %+v", got)
	}
	if got := byID["d2"]; got.Bytes != int64(len("print('one')\nprint('two')\n")) {
		t.Fatalf("d2 bytes = %d", got.Bytes)
	}
}

func TestDownloadServesOriginalBytesAndRequiresPIN(t *testing.T) {
	srv, path := startMultiRelay(t, "4821")
	want, _ := os.ReadFile(path)

	code, _, _ := httpGet(t, srv.URL()+"/download?doc=d2")
	if code != http.StatusUnauthorized {
		t.Fatalf("download without pin = %d", code)
	}
	code, _, _ = httpGet(t, srv.URL()+"/download?doc=d2&pin=0000")
	if code != http.StatusUnauthorized {
		t.Fatalf("download with a wrong pin = %d", code)
	}
	code, h, body := httpGet(t, srv.URL()+"/download?doc=d2&pin=4821")
	if code != http.StatusOK {
		t.Fatalf("download = %d", code)
	}
	if body != string(want) {
		t.Fatal("download did not serve the original bytes")
	}
	if disp := h.Get("Content-Disposition"); !strings.Contains(disp, "lesson.py") {
		t.Fatalf("Content-Disposition = %q", disp)
	}
	if ct := h.Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Fatalf("Content-Type = %q", ct)
	}

	// An unbound doc downloads its canonical UTF-8 text.
	code, _, body = httpGet(t, srv.URL()+"/download?doc=d1&pin=4821")
	if code != http.StatusOK || body != "alpha\nbeta\n" {
		t.Fatalf("unbound download = %d %q", code, body)
	}

	// An unknown doc is a clean 404 after the PIN check.
	if code, _, _ := httpGet(t, srv.URL()+"/download?doc=ghost&pin=4821"); code != http.StatusNotFound {
		t.Fatalf("unknown doc = %d", code)
	}
}

func TestPreviewTruncatesAndIsGated(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")
	if code, _, _ := httpGet(t, srv.URL()+"/preview?doc=d2"); code != http.StatusUnauthorized {
		t.Fatalf("preview without pin = %d", code)
	}
	code, _, body := httpGet(t, srv.URL()+"/preview?doc=d2&pin=4821&lines=1")
	if code != http.StatusOK {
		t.Fatalf("preview = %d", code)
	}
	var payload struct {
		Text      string `json:"text"`
		Truncated bool   `json:"truncated"`
		Lines     int    `json:"lines"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Lines != 1 || payload.Text != "print('one')\n" || !payload.Truncated {
		t.Fatalf("preview = %+v", payload)
	}

	// A line count larger than the file is not truncated.
	_, _, body = httpGet(t, srv.URL()+"/preview?doc=d1&pin=4821&lines=50")
	_ = json.Unmarshal([]byte(body), &payload)
	if payload.Truncated || !strings.Contains(payload.Text, "beta") {
		t.Fatalf("full preview = %+v", payload)
	}
}

// An unauthenticated page view shows connection metadata and the PIN form but
// never document names, digests, presence, or chat history.
func TestJoinPageHidesFilesWithoutCredentials(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")
	code, _, body := httpGet(t, srv.URL()+"/?lang=en")
	if code != http.StatusOK {
		t.Fatalf("join page = %d", code)
	}
	for _, want := range []string{
		"Files in this room", "Files are hidden until this room is unlocked.",
		"Who is here stays hidden", "Chat unlocks with the room PIN",
		"Print room card", shortid.Format("AB2-CD3"), "Workshop Room",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("join page missing %q", want)
		}
	}
	for _, leak := range []string{"notes.txt", "lesson.py", "alpha", "beta", "sha256", "/download?doc=d1"} {
		if strings.Contains(body, leak) {
			t.Fatalf("locked join page leaks %q", leak)
		}
	}
	if strings.Contains(body, ">4821<") || strings.Contains(body, `value="4821"`) || strings.Contains(body, "--pin 4821") {
		t.Fatal("join page embeds the room PIN")
	}
}

// Presenting the correct PIN as a query parameter authorizes the page view and
// renders the full room — and still never embeds the PIN itself.
func TestJoinPageUnlocksWithPIN(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")
	code, _, body := httpGet(t, srv.URL()+"/?lang=en&pin=4821")
	if code != http.StatusOK {
		t.Fatalf("join page = %d", code)
	}
	for _, want := range []string{
		"notes.txt", "lesson.py", "python", "Who is here", "Room chat",
		"Print room card", "Download", "Preview", "sha256",
		shortid.Format("AB2-CD3"), "Workshop Room",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("join page missing %q", want)
		}
	}
	if strings.Contains(body, ">4821<") || strings.Contains(body, `value="4821"`) || strings.Contains(body, "--pin 4821") {
		t.Fatal("unlocked join page embeds the room PIN")
	}
	// Every file gets its own command and download link.
	if !strings.Contains(body, `/download?doc=d1`) || !strings.Contains(body, `/download?doc=d2`) {
		t.Fatal("per-file download links are missing")
	}
	// html/template escapes the angle brackets in <PIN>; the browser decodes
	// them, so assert the escaped form the page actually carries.
	if !strings.Contains(body, `--pin &lt;PIN&gt; --file lesson.py --session d2`) {
		t.Fatal("per-file join command is missing")
	}
}

func TestChatRoundTripThroughHTTP(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")
	client := &http.Client{Timeout: 5 * time.Second}

	post := func(body, pin string) int {
		req, _ := http.NewRequest(http.MethodPost, srv.URL()+"/chat", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if pin != "" {
			req.Header.Set("X-Codypaste-Pin", pin)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if code := post(`{"body":"no pin"}`, ""); code != http.StatusUnauthorized {
		t.Fatalf("chat without pin = %d", code)
	}
	if code := post(`{"body":"hello","name":"phone","pin":"4821"}`, ""); code != http.StatusOK {
		t.Fatalf("chat with a body pin = %d", code)
	}
	if code := post(`{"body":"header pin","name":"cli"}`, "4821"); code != http.StatusOK {
		t.Fatalf("chat with a header pin = %d", code)
	}
	if code := post(`{"body":"","pin":"4821"}`, ""); code != http.StatusBadRequest {
		t.Fatalf("empty chat = %d", code)
	}

	code, _, body := httpGet(t, srv.URL()+"/chat/messages?pin=4821")
	if code != http.StatusOK {
		t.Fatalf("messages = %d", code)
	}
	var payload struct {
		Messages []struct {
			From string `json:"from"`
			Body string `json:"body"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload.Messages) != 2 {
		t.Fatalf("messages = %+v", payload.Messages)
	}
	if payload.Messages[0].From != "phone" || payload.Messages[0].Body != "hello" {
		t.Fatalf("first message = %+v", payload.Messages[0])
	}
}

func TestHostControlsRotateExtendRename(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")

	if err := srv.SetPin("9911"); err != nil {
		t.Fatal(err)
	}
	if !srv.Info().PinRequired {
		t.Fatal("the new PIN should be required")
	}
	// The old PIN no longer authorizes.
	if code, _, _ := httpGet(t, srv.URL()+"/download?doc=d1&pin=4821"); code != http.StatusUnauthorized {
		t.Fatalf("old pin still works = %d", code)
	}
	if code, _, _ := httpGet(t, srv.URL()+"/download?doc=d1&pin=9911"); code != http.StatusOK {
		t.Fatalf("new pin does not work = %d", code)
	}
	if err := srv.SetPin("12"); err == nil {
		t.Fatal("a short PIN must be refused")
	}
	if err := srv.SetPin("abcd"); err == nil {
		t.Fatal("a non-numeric PIN must be refused")
	}

	before := srv.ExpiresAt()
	next, err := srv.ExtendTTL(10 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !next.After(before) {
		t.Fatalf("expiry did not move: %v -> %v", before, next)
	}
	if _, err := srv.ExtendTTL(24 * time.Hour); err == nil {
		t.Fatal("an extension past the 8h cap must fail")
	}

	if err := srv.Rename("New Room"); err != nil {
		t.Fatal(err)
	}
	if srv.Info().Session != "New Room" {
		t.Fatalf("session = %q", srv.Info().Session)
	}
	if err := srv.Rename("   "); err == nil {
		t.Fatal("an empty room name must be refused")
	}
}

func TestExtendTTLOnlyMovesForward(t *testing.T) {
	srv, _ := startMultiRelay(t, "")
	before := srv.ExpiresAt()

	// A short extension must never shorten a long deadline.
	next, err := srv.ExtendTTL(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !next.After(before) {
		t.Fatalf("extend shortened the deadline: %v -> %v", before, next)
	}
	if got := srv.ExpiresAt(); !got.Equal(next) {
		t.Fatalf("ExpiresAt = %v, want %v", got, next)
	}

	// Extending again stacks on top of the new deadline.
	again, err := srv.ExtendTTL(5 * time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if !again.After(next) {
		t.Fatalf("second extend did not stack: %v -> %v", next, again)
	}

	// Non-positive durations are refused and leave the deadline alone.
	if _, err := srv.ExtendTTL(0); err == nil {
		t.Fatal("a zero extension must be refused")
	}
	if _, err := srv.ExtendTTL(-time.Minute); err == nil {
		t.Fatal("a negative extension must be refused")
	}
	if got := srv.ExpiresAt(); !got.Equal(again) {
		t.Fatalf("a refused extension moved the deadline: %v", got)
	}
}

// Extending the deadline must also postpone the timer that enforces it; the
// session must still be serving when the original TTL would have elapsed.
func TestExtendTTLKeepsSessionServing(t *testing.T) {
	srv, err := New(Config{
		Mode:      ModeOffline,
		SessionID: "EXTENDTTL01",
		Docs:      []DocConfig{{ID: "d1"}},
		Bind:      "127.0.0.1",
		TTL:       300 * time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(testIdentity(t))
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	if _, err := srv.ExtendTTL(5 * time.Second); err != nil {
		t.Fatal(err)
	}
	// Well past the original 300ms deadline but inside the extension.
	time.Sleep(900 * time.Millisecond)
	select {
	case <-srv.Done():
		t.Fatal("the session stopped at the original TTL despite an accepted extension")
	default:
	}
	if info := srv.Info(); info.ExpiresAt == "" {
		t.Fatal("expiry is missing from relay-info")
	}
}

func TestMembersEndpoint(t *testing.T) {
	// Presence requires authorization: without a credential the endpoint
	// refuses, even in a room with no PIN.
	srv, _ := startMultiRelay(t, "4821")
	if code, _, _ := httpGet(t, srv.URL()+"/members"); code != http.StatusUnauthorized {
		t.Fatalf("members without a credential = %d", code)
	}
	code, _, body := httpGet(t, srv.URL()+"/members?pin=4821")
	if code != http.StatusOK {
		t.Fatalf("members = %d", code)
	}
	var payload struct {
		Count int `json:"count"`
		Peers []struct {
			ID   string `json:"id"`
			Kind string `json:"kind"`
		} `json:"peers"`
	}
	if err := json.Unmarshal([]byte(body), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Count != 1 || payload.Peers[0].ID != "host" || payload.Peers[0].Kind != "host" {
		t.Fatalf("members = %+v", payload)
	}
}

func TestPreviewLinesHelper(t *testing.T) {
	page, truncated := previewLines("a\nb\nc\n", 2)
	if page != "a\nb\n" || !truncated {
		t.Fatalf("preview = %q %v", page, truncated)
	}
	page, truncated = previewLines("a\nb", 10)
	if page != "a\nb" || truncated {
		t.Fatalf("preview = %q %v", page, truncated)
	}
	page, truncated = previewLines("", 10)
	if page != "" || truncated {
		t.Fatalf("preview = %q %v", page, truncated)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"../etc/passwd": "..-etc-passwd",
		"a b.txt":       "a b.txt",
		"":              "codypaste.txt",
		"x/y\\z":        "x-y-z",
	}
	for in, want := range cases {
		if got := sanitizeFilename(in); got != want {
			t.Fatalf("sanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDocDownloadUnboundUsesCanonicalText(t *testing.T) {
	srv, _ := startMultiRelay(t, "")
	data, name, contentType, ok := srv.DocDownload("d1")
	if !ok || name != "notes.txt" || string(data) != "alpha\nbeta\n" {
		t.Fatalf("download = %q %q %v", data, name, ok)
	}
	if !strings.HasPrefix(contentType, "text/plain") {
		t.Fatalf("content type = %q", contentType)
	}
}

func TestControlFrameIsASystemChat(t *testing.T) {
	frame := controlFrame("host", "the room was renamed")
	mt, payload, err := protocol.DecodeMessage(frame)
	if err != nil {
		t.Fatal(err)
	}
	if mt != protocol.MsgChat {
		t.Fatalf("message type = %d", mt)
	}
	var msg protocol.ChatMessage
	if err := protocol.DecodeJSON(payload, &msg); err != nil {
		t.Fatal(err)
	}
	if msg.Kind != "system" || msg.Body == "" {
		t.Fatalf("control frame = %+v", msg)
	}
}

func TestJoinPageBrowserCookieUnlocksWithoutURLPIN(t *testing.T) {
	srv, _ := startMultiRelay(t, "4821")
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Post(srv.URL()+"/join", "application/json", strings.NewReader(`{"pin":"4821","name":"browser","browser":true}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("browser /join = %d", resp.StatusCode)
	}
	var roomCookie *http.Cookie
	for _, ck := range resp.Cookies() {
		if ck.Name == "codypaste_room" {
			roomCookie = ck
		}
	}
	if roomCookie == nil || !roomCookie.HttpOnly || roomCookie.SameSite != http.SameSiteStrictMode {
		t.Fatalf("cookie = %+v, want HttpOnly SameSite=Strict codypaste_room", roomCookie)
	}

	// Reload without ?pin= in URL must render the unlocked view when cookie is present.
	req, _ := http.NewRequest(http.MethodGet, srv.URL()+"/?lang=en", nil)
	req.AddCookie(roomCookie)
	pageResp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(pageResp.Body)
	pageResp.Body.Close()
	body := string(raw)
	if !strings.Contains(body, `data-unlocked="1"`) || !strings.Contains(body, "notes.txt") {
		t.Fatalf("cookie-authenticated page did not unlock")
	}

	// Rotating the room PIN invalidates the old PIN-bound browser cookie.
	if err := srv.SetPin("9911"); err != nil {
		t.Fatal(err)
	}
	req2, _ := http.NewRequest(http.MethodGet, srv.URL()+"/?lang=en", nil)
	req2.AddCookie(roomCookie)
	pageResp2, err := client.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	raw2, _ := io.ReadAll(pageResp2.Body)
	pageResp2.Body.Close()
	if strings.Contains(string(raw2), `data-unlocked="1"`) || strings.Contains(string(raw2), "notes.txt") {
		t.Fatalf("stale cookie stayed unlocked after PIN rotation")
	}
}

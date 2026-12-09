package client

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

func TestSyncURL(t *testing.T) {
	cases := []struct {
		target Target
		want   string
		err    bool
	}{
		{Target{URL: "http://127.0.0.1:7331", DocID: "d1"}, "ws://127.0.0.1:7331/sync?doc=d1", false},
		{Target{URL: "https://relay.example", DocID: "a b"}, "wss://relay.example/sync?doc=a+b", false},
		{Target{URL: "ws://host:1", DocID: "d1"}, "ws://host:1/sync?doc=d1", false},
		{Target{URL: "ftp://host", DocID: "d1"}, "", true},
		{Target{URL: "http://", DocID: "d1"}, "", true},
	}
	for _, c := range cases {
		got, err := syncURL(c.target)
		if c.err {
			if err == nil {
				t.Fatalf("%+v: expected an error", c.target)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Fatalf("%+v -> %q err=%v, want %q", c.target, got, err, c.want)
		}
	}
}

func TestNameEncodingRoundTrip(t *testing.T) {
	for _, name := range []string{"", "a", "ab", "abc", "héllo", "a longer peer name"} {
		encoded := encodeName(name)
		if name == "" {
			if encoded != "" {
				t.Fatalf("empty name encoded as %q", encoded)
			}
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(encoded)
		if err != nil || string(raw) != name {
			t.Fatalf("%q -> %q -> %q err=%v", name, encoded, raw, err)
		}
	}
}

func TestClientID(t *testing.T) {
	a := newClientIDString()
	b := newClientIDString()
	if len(a) != 8 || a == b {
		t.Fatalf("client ids = %q / %q", a, b)
	}
}

func TestRTTStats(t *testing.T) {
	s := New(Target{URL: "ws://x"})
	if p50, p99 := s.RTTStats(); p50 != 0 || p99 != 0 {
		t.Fatalf("empty stats = %s/%s", p50, p99)
	}
	s.rtts = []time.Duration{50 * time.Millisecond, 10 * time.Millisecond, 30 * time.Millisecond}
	p50, p99 := s.RTTStats()
	if p50 != 30*time.Millisecond || p99 != 50*time.Millisecond {
		t.Fatalf("p50=%s p99=%s", p50, p99)
	}
}

func TestResolveRelayTarget(t *testing.T) {
	if got, err := ResolveRelayTarget("192.168.1.42:7331"); err != nil || got != "http://192.168.1.42:7331" {
		t.Fatalf("got %q err=%v", got, err)
	}
	if got, err := ResolveRelayTarget("https://relay"); err != nil || got != "https://relay" {
		t.Fatalf("got %q err=%v", got, err)
	}
	if _, err := ResolveRelayTarget("  "); err == nil {
		t.Fatal("empty target accepted")
	}
}

func TestAsPermanent(t *testing.T) {
	if _, ok := AsPermanent(nil); ok {
		t.Fatal("nil is not permanent")
	}
	p := &PermanentError{Status: 404, Reason: "gone"}
	got, ok := AsPermanent(p)
	if !ok || got.Status != 404 || got.Error() != "gone" {
		t.Fatalf("got %+v ok=%v", got, ok)
	}
}

func TestRelayInfoPairAndJoin(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	mux := http.NewServeMux()
	mux.HandleFunc("/relay-info", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(RelayInfo{
			Version: "test", Protocol: 1, Contract: 1, Mode: "offline", Authority: "host",
			SessionID: "S1", Docs: []DocInfo{{ID: "d1", Name: "f", Language: "text"}},
			Peers: 1, MaxPeers: 25, PinRequired: true,
		})
	})
	mux.HandleFunc("/pair", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["token"] != "tok" || body["publicKey"] == "" {
			http.Error(w, `{"error":"bad pair"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(PairResult{DeviceToken: "dev-token", SessionID: "S1", Role: "editor"})
	})
	mux.HandleFunc("/join", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["pin"] != "4821" {
			http.Error(w, `{"error":"incorrect PIN"}`, http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(PairResult{Token: "pin-token", SessionID: "S1", Role: "editor"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	rc, err := NewRelayClient(srv.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	info, err := rc.Info(ctx)
	if err != nil || info.SessionID != "S1" || len(info.Docs) != 1 {
		t.Fatalf("info = %+v err=%v", info, err)
	}
	id, err := identity.LoadOrCreate(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	pair, err := rc.Pair(ctx, "tok", "", "peer", id)
	if err != nil || pair.DeviceToken != "dev-token" {
		t.Fatalf("pair = %+v err=%v", pair, err)
	}
	if _, err := rc.Pair(ctx, "wrong", "", "peer", id); err == nil {
		t.Fatal("bad token paired")
	}
	join, err := rc.Join(ctx, "4821", "peer", id)
	if err != nil || join.Token != "pin-token" {
		t.Fatalf("join = %+v err=%v", join, err)
	}
	if _, err := rc.Join(ctx, "0000", "peer", id); err == nil || !strings.Contains(err.Error(), "incorrect PIN") {
		t.Fatalf("wrong pin error = %v", err)
	}
}

func TestWebSocketHTTPClientWithoutCA(t *testing.T) {
	t.Setenv(RelayCAEnv, "")
	if hc := WebSocketHTTPClient(); hc != nil {
		t.Fatal("no CA should leave the default client")
	}
	t.Setenv(RelayCAEnv, "does-not-exist")
	if hc := WebSocketHTTPClient(); hc != nil {
		t.Fatal("a missing CA file must not install a client")
	}
}

func TestHandleChatFrame(t *testing.T) {
	s := New(Target{URL: "ws://x"})
	var got protocol.ChatMessage
	s.OnChat = func(m protocol.ChatMessage) { got = m }
	frame, err := protocol.EncodeJSON(protocol.MsgChat, protocol.ChatMessage{From: "a", Body: "hi"})
	if err != nil {
		t.Fatal(err)
	}
	s.handleFrame(frame)
	if got.Body != "hi" || got.From != "a" {
		t.Fatalf("chat = %+v", got)
	}
	// Malformed frames are ignored, never panic.
	s.handleFrame(nil)
	s.handleFrame([]byte{0xff, 0xff})
}

func TestHandleSyncFramesAndAwareness(t *testing.T) {
	s := New(Target{URL: "ws://x"})
	doc := document.New("hello\n")
	s.SetSink(doc)

	var remote []byte
	s.OnRemoteUpdate = func(u []byte) { remote = append([]byte(nil), u...) }
	peer := document.New("")
	if err := peer.Apply(doc.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	update, err := peer.ApplyDiff("hello\n", "bye\n")
	if err != nil {
		t.Fatal(err)
	}
	s.handleFrame(protocol.EncodeSync(protocol.SyncStep2, update))
	if len(remote) == 0 || !s.Synced() {
		t.Fatalf("remote=%d synced=%v", len(remote), s.Synced())
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !s.WaitSynced(ctx, time.Second) {
		t.Fatal("WaitSynced did not observe the first sync")
	}
	// Sync step 1 with no live socket must not panic.
	s.handleFrame(protocol.EncodeSync(protocol.SyncStep1, nil))

	var peers []PeerInfo
	s.OnPeerChange = func(p []PeerInfo) { peers = p }
	presence, _ := json.Marshal(protocol.Presence{
		User:   protocol.PresenceUser{Name: "Ayesha", Kind: "browser"},
		Typing: true,
	})
	s.handleFrame(protocol.WrapAwareness(protocol.EncodeAwareness([]protocol.AwarenessEntry{
		{ClientID: 7, Clock: 1, State: presence},
	})))
	if len(peers) != 1 || peers[0].Name != "Ayesha" || !peers[0].Typing {
		t.Fatalf("peers = %+v", peers)
	}
	s.handleFrame(protocol.WrapAwareness(protocol.EncodeAwareness([]protocol.AwarenessEntry{
		{ClientID: 7, Clock: 2, State: json.RawMessage("null")},
	})))
	if len(s.Peers()) != 0 {
		t.Fatalf("peer removal failed: %+v", s.Peers())
	}
}

func TestHandleControlChatAndRTT(t *testing.T) {
	s := New(Target{URL: "ws://x"})
	var role string
	s.OnControl = func(c protocol.Control) {
		if c.Role != "" {
			role = c.Role
		}
	}
	frame, err := protocol.EncodeJSON(protocol.MsgControl, protocol.Control{Type: protocol.ControlPermission, Role: "viewer"})
	if err != nil {
		t.Fatal(err)
	}
	s.handleFrame(frame)
	if s.Role() != "viewer" || role != "viewer" {
		t.Fatalf("role = %q callback=%q", s.Role(), role)
	}
	var chat protocol.ChatMessage
	s.OnChat = func(m protocol.ChatMessage) { chat = m }
	cf, _ := protocol.EncodeJSON(protocol.MsgChat, protocol.ChatMessage{From: "a", Body: "hi"})
	s.handleFrame(cf)
	if chat.Body != "hi" {
		t.Fatalf("chat = %+v", chat)
	}
	runFrame, _ := protocol.EncodeJSON(protocol.MsgRun, protocol.RunOutput{Stream: "stdout", Data: "program output"})
	s.handleFrame(runFrame)
	if chat.Kind != "run" || chat.Body != "program output" {
		t.Fatalf("run frame = %+v", chat)
	}
	rtt := protocol.RTT{Seq: 1, T1: time.Now().Add(-5 * time.Millisecond).UnixNano(), T2: time.Now().UnixNano()}
	rf, _ := protocol.EncodeJSON(protocol.MsgRTT, rtt)
	s.handleFrame(rf)
	if p50, _ := s.RTTStats(); p50 <= 0 {
		t.Fatalf("rtt stats = %s", p50)
	}
	s.handleFrame(protocol.EncodeSimple(protocol.MsgPing))
	s.handleFrame([]byte{0xff, 0xff})
	if s.LastError() != nil {
		t.Fatalf("unexpected last error: %v", s.LastError())
	}
}

func TestSessionLifecycle(t *testing.T) {
	s := New(Target{URL: "ws://127.0.0.1:1"})
	if s.Connected() || s.Synced() || s.Closed() {
		t.Fatal("a fresh session is already connected")
	}
	if s.Role() != "" || s.LastError() != nil || len(s.Peers()) != 0 {
		t.Fatal("fresh session state is not empty")
	}
	s.Stop()
	if !s.Closed() {
		t.Fatal("Stop did not mark the session closed")
	}
	if err := s.SendLocalUpdate([]byte("x")); err == nil {
		t.Fatal("sending on a closed session should fail")
	}
	if err := s.SendChat(protocol.ChatMessage{Body: "x"}); err == nil {
		t.Fatal("chat on a closed session should fail")
	}
	if err := s.SendPresence(protocol.Presence{User: protocol.PresenceUser{Name: "x"}}); err == nil {
		t.Fatal("presence on a closed session should fail")
	}
	if s.clientID == 0 {
		t.Fatal("awareness client id must be non-zero")
	}
}

func TestRandomBytes(t *testing.T) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatal(err)
	}
	if randFloat() < 0 || randFloat() >= 1 {
		t.Fatal("randFloat out of range")
	}
}

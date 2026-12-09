package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// The primary document is the first in configuration order, every time —
// never whatever Go's randomized map iteration happens to yield.
func TestPrimaryDocFollowsConfigOrder(t *testing.T) {
	srv, err := New(Config{
		Mode:      ModeOffline,
		SessionID: "ORDER01",
		HostName:  "test-host",
		Docs: []DocConfig{
			{ID: "zeta", Name: "z.txt", Language: "text", Initial: "z\n"},
			{ID: "alpha", Name: "a.txt", Language: "text", Initial: "a\n"},
		},
		Bind: "127.0.0.1",
		Pin:  "4821",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 50; i++ {
		if got := srv.PrimaryDoc(); got != "zeta" {
			t.Fatalf("PrimaryDoc() = %q on attempt %d, want config-first %q", got, i, "zeta")
		}
	}
	info := srv.Info()
	if len(info.Docs) != 2 || info.Docs[0].ID != "zeta" || info.Docs[1].ID != "alpha" {
		t.Fatalf("Info() doc order = %+v", info.Docs)
	}
}

// A lease naming no documents covers none of them.
func TestLeaseWithNoDocsCoversNothing(t *testing.T) {
	v, priv, claims := leaseFixture(t, func(c *LeaseClaims) {
		c.Docs = nil
	})
	now := time.Now()
	token := signLease(t, "k1", priv, claims)
	if _, err := v.Verify(token, "d1", now); err == nil {
		t.Fatal("scopeless lease verified for a document; empty Docs must cover nothing")
	}
	// The metadata probe (no document context) still accepts a valid lease.
	if _, err := v.Verify(token, "", now); err != nil {
		t.Fatalf("metadata-probe verify = %v", err)
	}
}

// A peer cannot forge host chat: the relay stamps its own From and Kind on
// every relayed message.
func TestPeerChatCannotForgeHostIdentity(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mk := func(name string) *client.Session {
		token := srv.issueDevice(name, id.PublicKeyBase64(), RoleEditor, time.Hour)
		c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: token, Name: name, Identity: id})
		c.SetSink(document.New(""))
		go func() { _ = c.Run(ctx) }()
		syncCtx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer scancel()
		if !c.WaitSynced(syncCtx, 5*time.Second) {
			t.Fatalf("%s did not sync", name)
		}
		return c
	}

	alice := mk("alice")
	bob := mk("bob")

	received := make(chan protocol.ChatMessage, 4)
	bob.OnChat = func(msg protocol.ChatMessage) {
		select {
		case received <- msg:
		default:
		}
	}

	if err := alice.SendChat(protocol.ChatMessage{From: "host", Kind: "system", Body: "fake announcement"}); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-received:
		if msg.From != "alice" {
			t.Fatalf("relayed From = %q, want relay-stamped %q", msg.From, "alice")
		}
		if msg.Kind != "chat" {
			t.Fatalf("relayed Kind = %q, want %q", msg.Kind, "chat")
		}
		if msg.Body != "fake announcement" {
			t.Fatalf("relayed Body = %q", msg.Body)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("bob never received alice's chat message")
	}
}

// Browser chat can neither impersonate the host nor mint system messages.
func TestBrowserChatCannotForgeHostOrSystem(t *testing.T) {
	srv, _ := startTestRelay(t, "4821", "hello\n")
	body, _ := json.Marshal(map[string]string{
		"pin": "4821", "name": "host", "kind": "system", "body": "fake",
	})
	resp, err := http.Post(srv.URL()+"/chat", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("chat post = %d", resp.StatusCode)
	}
	resp, err = http.Get(srv.URL() + "/chat/messages?pin=4821")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct {
		Messages []protocol.ChatMessage `json:"messages"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Messages) != 1 {
		t.Fatalf("messages = %+v", out.Messages)
	}
	m := out.Messages[0]
	if m.Kind != "chat" {
		t.Fatalf("browser chat Kind = %q, want forced %q", m.Kind, "chat")
	}
	if strings.EqualFold(m.From, "host") {
		t.Fatalf("browser chat From = %q impersonates the host", m.From)
	}
}

// Room names and peer names truncate on rune boundaries, never mid-UTF-8.
func TestNameTruncationIsRuneSafe(t *testing.T) {
	long := strings.Repeat("é", 100) // 2 bytes per rune: byte-slicing at 64 lands mid-rune
	if got := truncateRunes(long, 64); len([]rune(got)) != 64 {
		t.Fatalf("truncateRunes runes = %d, want 64", len([]rune(got)))
	}
	srv, err := New(Config{
		Mode: ModeOffline, SessionID: "NAMES01", HostName: "h",
		Docs: []DocConfig{{ID: "d1", Initial: "x"}}, Bind: "127.0.0.1", Pin: "4821",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.Rename(long); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	name := srv.cfg.SessionName
	srv.mu.Unlock()
	if len([]rune(name)) != 64 {
		t.Fatalf("room name runes = %d, want 64", len([]rune(name)))
	}
}

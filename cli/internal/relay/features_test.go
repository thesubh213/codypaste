package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

// The per-peer sync token bucket drains under a flood and refills over time.
func TestSyncRateLimitBucket(t *testing.T) {
	p := &peer{}
	now := time.Now()
	for i := 0; i < int(syncBurst); i++ {
		if !p.allowSync(now) {
			t.Fatalf("frame %d denied inside the burst", i)
		}
	}
	if p.allowSync(now) {
		t.Fatal("frame beyond the burst was allowed")
	}
	// One second of refill restores syncRefillPerSec tokens.
	for i := 0; i < int(syncRefillPerSec); i++ {
		if !p.allowSync(now.Add(time.Second)) {
			t.Fatalf("refilled frame %d denied", i)
		}
	}
}

// A flooding peer is cut off and counted, while the relay stays usable.
func TestSyncFlooderIsRateLimited(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token := srv.issueDevice("flood", id.PublicKeyBase64(), RoleEditor, time.Hour)
	replica := document.New("")
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: token, Name: "flood", Identity: id})
	c.SetSink(replica)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	syncCtx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	if !c.WaitSynced(syncCtx, 5*time.Second) {
		scancel()
		t.Fatal("flooder did not sync")
	}
	scancel()

	deadline := time.Now().Add(10 * time.Second)
	current := replica.Text()
	for i := 0; srv.stats.rateLimited.Load() == 0 && time.Now().Before(deadline); i++ {
		next := current + fmt.Sprintf("line %d\n", i)
		update, err := replica.ApplyDiff(current, next)
		if err != nil {
			t.Fatal(err)
		}
		current = next
		_ = c.SendLocalUpdate(update)
		time.Sleep(2 * time.Millisecond)
	}
	if srv.stats.rateLimited.Load() == 0 {
		t.Fatal("flooding peer was never rate limited")
	}
}

// Chat recorded under spill durability survives a relay restart.
func TestChatHistoryPersistsAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := func() Config {
		return Config{
			Mode: ModeOffline, SessionID: "CHATRESTART1", HostName: "host",
			Docs:     []DocConfig{{ID: "d1", Name: "f.txt", Language: "text", Initial: "hi\n"}},
			Bind:     "127.0.0.1",
			Pin:      "4821",
			SpillDir: dir,
		}
	}
	first, err := New(cfg())
	if err != nil {
		t.Fatal(err)
	}
	first.Chat(protocol.ChatMessage{From: "host", Kind: "system", Body: "before restart"})
	if _, err := os.Stat(filepath.Join(dir, "chat-CHATRESTART1.jsonl")); err != nil {
		t.Fatalf("chat history file missing: %v", err)
	}

	second, err := New(cfg())
	if err != nil {
		t.Fatal(err)
	}
	msgs := second.chatLog.since("", 50)
	found := false
	for _, m := range msgs {
		if m.Body == "before restart" {
			found = true
		}
	}
	if !found {
		t.Fatalf("history after restart = %+v", msgs)
	}
}

// Without spill durability, chat stays process-local as before.
func TestChatHistoryAbsentWithoutSpill(t *testing.T) {
	srv, err := New(Config{
		Mode: ModeOffline, SessionID: "CHATVOLATILE1", HostName: "host",
		Docs: []DocConfig{{ID: "d1", Initial: "hi\n"}}, Bind: "127.0.0.1", Pin: "4821",
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.chatHist != nil {
		t.Fatal("chat history file opened without a spill directory")
	}
	srv.Chat(protocol.ChatMessage{From: "host", Body: "volatile"})
	if got := srv.chatLog.since("", 50); len(got) != 1 {
		t.Fatalf("in-memory chat = %+v", got)
	}
}

// Members carries join and last-seen instants for connected peers.
func TestMembersIncludePresenceTimes(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token := srv.issueDevice("present", id.PublicKeyBase64(), RoleEditor, time.Hour)
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: token, Name: "present", Identity: id})
	c.SetSink(document.New(""))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	syncCtx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	if !c.WaitSynced(syncCtx, 5*time.Second) {
		t.Fatal("peer did not sync")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, m := range srv.Members("d1") {
			if m.ID == "host" {
				if m.JoinedAt == "" {
					t.Fatalf("host JoinedAt empty: %+v", m)
				}
				continue
			}
			if m.JoinedAt != "" && m.LastSeen != "" {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("members never carried presence times: %+v", srv.Members("d1"))
}

// /relay-info hides stats from anonymous callers and shows them (with live
// counters) to authorized ones.
func TestRelayInfoStatsVisibility(t *testing.T) {
	srv, _ := startTestRelay(t, "4821", "hello\n")
	get := func(path string) string {
		resp, err := http.Get(srv.URL() + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		return string(raw)
	}
	if strings.Contains(get("/relay-info"), `"stats"`) {
		t.Fatal("anonymous /relay-info leaked stats")
	}
	authed := get("/relay-info?pin=4821")
	if !strings.Contains(authed, `"stats"`) {
		t.Fatalf("authorized /relay-info missing stats: %s", authed)
	}
	var info Info
	if err := json.Unmarshal([]byte(authed), &info); err != nil {
		t.Fatal(err)
	}
	if info.Stats == nil {
		t.Fatal("stats view is nil for authorized caller")
	}
}

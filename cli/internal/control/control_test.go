package control

import (
	"context"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

func TestControlEndpointAuthAndOperations(t *testing.T) {
	var chat, restored string
	stopped := make(chan struct{}, 1)
	handler := Handler{
		Status: func() Status {
			return Status{SessionID: "S1", Mode: "offline", Role: "editor", State: "CLEAN"}
		},
		Chat:    func(body string) error { chat = body; return nil },
		Members: func() []protocol.Peer { return []protocol.Peer{{ID: "host", Name: "host"}} },
		Stop:    func() { stopped <- struct{}{} },
		Text:    func() string { return "content\n" },
		Restore: func(text string) error { restored = text; return nil },
		Run:     func(out protocol.RunOutput) error { return nil },
	}
	srv, err := Start(handler)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	if srv.URL() == "" || srv.Token() == "" {
		t.Fatal("missing control endpoint details")
	}

	// The token is mandatory.
	wrong := client.NewControlClient(srv.URL(), "wrong")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := wrong.Status(ctx); err == nil {
		t.Fatal("a wrong token must be rejected")
	}

	cc := client.NewControlClient(srv.URL(), srv.Token())
	status, err := cc.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if status.SessionID != "S1" || status.Pid == 0 || status.Version == "" {
		t.Fatalf("status = %+v", status)
	}
	if err := cc.Chat(ctx, "hi"); err != nil || chat != "hi" {
		t.Fatalf("chat = %q err=%v", chat, err)
	}
	if err := cc.Chat(ctx, "   "); err == nil {
		t.Fatal("empty chat must be rejected")
	}
	peers, err := cc.Members(ctx)
	if err != nil || len(peers) != 1 {
		t.Fatalf("members = %+v err=%v", peers, err)
	}
	text, err := cc.Text(ctx)
	if err != nil || text != "content\n" {
		t.Fatalf("text = %q err=%v", text, err)
	}
	if err := cc.Restore(ctx, "new\n"); err != nil || restored != "new\n" {
		t.Fatalf("restore = %q err=%v", restored, err)
	}
	if err := cc.RunOutput(ctx, protocol.RunOutput{Stream: "stdout", Data: "x"}); err != nil {
		t.Fatal(err)
	}
	if err := cc.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	case <-time.After(3 * time.Second):
		t.Fatal("stop handler was not called")
	}
}

func TestControlMissingHandlers(t *testing.T) {
	srv, err := Start(Handler{
		Status: func() Status { return Status{SessionID: "S2"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	cc := client.NewControlClient(srv.URL(), srv.Token())
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := cc.Chat(ctx, "x"); err == nil {
		t.Fatal("chat without a handler must fail")
	}
	if _, err := cc.Members(ctx); err == nil {
		t.Fatal("members without a handler must fail")
	}
	if _, err := cc.Text(ctx); err == nil {
		t.Fatal("text without a handler must fail")
	}
	if err := cc.SetRole(ctx, "p", "viewer"); err == nil {
		t.Fatal("role without a handler must fail")
	}
	if err := cc.Kick(ctx, "p"); err == nil {
		t.Fatal("kick without a handler must fail")
	}
	if err := cc.Stop(ctx); err == nil {
		t.Fatal("stop without a handler must fail")
	}
	if err := cc.Restore(ctx, "x"); err == nil {
		t.Fatal("restore without a handler must fail")
	}
	if err := cc.RunOutput(ctx, protocol.RunOutput{}); err == nil {
		t.Fatal("run without a handler must fail")
	}
}

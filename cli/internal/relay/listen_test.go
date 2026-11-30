package relay

import (
	"net"
	"strconv"
	"testing"
	"time"
)

func TestListenTCPFallsBackWhenPortIsBusy(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	port := busy.Addr().(*net.TCPAddr).Port

	ln, err := listenTCP(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "127.0.0.1", port, true)
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	defer ln.Close()
	got := ln.Addr().(*net.TCPAddr).Port
	if got == port {
		t.Fatalf("bound the busy port %d instead of falling back", port)
	}
	if got <= port || got > port+200 {
		t.Fatalf("fallback port %d is outside the expected window around %d", got, port)
	}

	if _, err := listenTCP(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), "127.0.0.1", port, false); err == nil {
		t.Fatal("expected an error when fallback is disabled")
	}
}

func TestServerShortIDIsNormalized(t *testing.T) {
	srv, err := New(Config{
		Mode: ModeOffline, SessionID: "SHORTINF001", SessionName: "n", HostName: "h",
		Docs:    []DocConfig{{ID: "d1", Name: "x.txt", Initial: ""}},
		Bind:    "127.0.0.1",
		ShortID: "ab1-2cd",
		TTL:     time.Minute,
	})
	if err != nil {
		t.Fatalf("New with short id: %v", err)
	}
	if got := srv.ShortID(); got != "AB12CD" {
		t.Fatalf("ShortID = %q, want AB12CD", got)
	}
	if got := srv.Info().ShortID; got != "AB12CD" {
		t.Fatalf("Info().ShortID = %q", got)
	}
	if _, err := New(Config{
		Mode: ModeOffline, SessionID: "SHORTINF002", HostName: "h",
		Docs: []DocConfig{{ID: "d1", Initial: ""}}, Bind: "127.0.0.1",
		ShortID: "not valid!", TTL: time.Minute,
	}); err == nil {
		t.Fatal("expected an error for an invalid short id")
	}
}

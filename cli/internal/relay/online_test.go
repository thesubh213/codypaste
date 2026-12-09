package relay

import (
	"net/http/httptest"
	"testing"
	"time"
)

// Online relays must reject PIN-only joins and PIN-only WebSocket auth: only a
// server-signed lease or a host-issued paired-device token may connect.
func TestOnlineRelayRejectsPINOnly(t *testing.T) {
	id := testIdentity(t)
	srv, err := New(Config{
		Mode:      ModeOnline,
		SessionID: "ONLINETEST01",
		HostName:  "host",
		Docs:      []DocConfig{{ID: "d1", Name: "s.txt"}},
		Bind:      "127.0.0.1",
		Pin:       "4821",
		MaxPeers:  4,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	// /join is offline-only.
	if token := srv.issueDevice("x", id.PublicKeyBase64(), RoleEditor, time.Hour); token == "" {
		t.Fatal("device token issuance failed")
	}
	req := httptest.NewRequest("GET", "http://relay/sync?doc=d1", nil)
	req.RemoteAddr = "192.168.1.9:4444"
	req.Header.Set("X-Codypaste-Pin", "4821")
	if _, _, _, err := srv.authorize(req, "d1"); err == nil {
		t.Fatal("online relay accepted PIN-only authentication")
	}

	// A paired device token is accepted.
	req.Header.Del("X-Codypaste-Pin")
	srv.mu.Lock()
	var token string
	for k := range srv.devices {
		token = k
		break
	}
	srv.mu.Unlock()
	req.Header.Set("Authorization", "Bearer "+token)
	role, _, gotToken, err := srv.authorize(req, "d1")
	if err != nil {
		t.Fatalf("paired device token rejected: %v", err)
	}
	if role != RoleEditor {
		t.Fatalf("role = %q", role)
	}
	if gotToken != token {
		t.Fatal("authorize did not report the device token")
	}
}

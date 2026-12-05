package relay

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
)

func startEdgeRelay(t *testing.T, mode Mode, maxPeers int, leases *LeaseVerifier, pin string) (*Server, *identity.Identity) {
	t.Helper()
	id := testIdentity(t)
	srv, err := New(Config{
		Mode:      mode,
		SessionID: "EDGETEST001",
		HostName:  "host",
		Docs:      []DocConfig{{ID: "d1", Name: "edge.txt", Language: "text", Initial: "x"}},
		Bind:      "127.0.0.1",
		Port:      0,
		Pin:       pin,
		MaxPeers:  maxPeers,
		TTL:       time.Minute,
		Leases:    leases,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })
	return srv, id
}

func dialWS(t *testing.T, srv *Server, token string, peerID string) *websocket.Conn {
	t.Helper()
	u := "ws" + strings.TrimPrefix(srv.URL(), "http") + "/sync?doc=d1"
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set("X-Codypaste-Peer-Id", peerID)
	h.Set("X-Codypaste-Name", "peer")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatalf("dial: %v (resp %+v)", err, resp)
	}
	return conn
}

func waitClose(t *testing.T, conn *websocket.Conn, want websocket.StatusCode) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		if _, _, err := conn.Read(ctx); err != nil {
			if got := websocket.CloseStatus(err); got != want {
				t.Fatalf("close status = %v (%v), want %v", got, err, want)
			}
			return
		}
	}
}

func TestViewerWritesAreRejected(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token := srv.issueDevice("viewer", id.PublicKeyBase64(), RoleViewer, time.Hour)
	replica := document.New("")
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: token, Name: "viewer"})
	c.SetSink(replica)
	controls := make(chan protocol.Control, 8)
	c.OnControl = func(ct protocol.Control) {
		select {
		case controls <- ct:
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	wait, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if !c.WaitSynced(wait, 5*time.Second) {
		waitCancel()
		t.Fatal("viewer did not sync")
	}
	waitCancel()

	update, err := replica.ApplyDiff("x", "sneaky\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SendLocalUpdate(update); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if srv.docs["d1"].text() != "x" {
			t.Fatalf("viewer write reached the relay: %q", srv.docs["d1"].text())
		}
		select {
		case ct := <-controls:
			if ct.Type == protocol.ControlReadOnly {
				return
			}
		default:
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("viewer was never told its write was read-only")
}

func TestMaxPeersClosesExtraPeer(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 1, nil, "")
	first := dialWS(t, srv, srv.issueDevice("one", id.PublicKeyBase64(), RoleEditor, time.Hour), "peerone")
	defer first.Close(websocket.StatusNormalClosure, "")
	time.Sleep(50 * time.Millisecond)
	second := dialWS(t, srv, srv.issueDevice("two", id.PublicKeyBase64(), RoleEditor, time.Hour), "peertwo")
	defer second.Close(websocket.StatusNormalClosure, "")
	waitClose(t, second, websocket.StatusTryAgainLater)
}

func TestMalformedAndOversizedFramesClose(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	bad := dialWS(t, srv, srv.issueDevice("bad", id.PublicKeyBase64(), RoleEditor, time.Hour), "peerbad")
	defer bad.Close(websocket.StatusNormalClosure, "")
	if err := bad.Write(ctx, websocket.MessageBinary, []byte{0x80}); err != nil {
		t.Fatal(err)
	}
	waitClose(t, bad, websocket.StatusProtocolError)

	big := dialWS(t, srv, srv.issueDevice("big", id.PublicKeyBase64(), RoleEditor, time.Hour), "peerbig")
	defer big.Close(websocket.StatusNormalClosure, "")
	payload := make([]byte, protocol.MaxFrame+1)
	if err := big.Write(ctx, websocket.MessageBinary, payload); err != nil {
		t.Fatal(err)
	}
	waitClose(t, big, websocket.StatusMessageTooBig)
}

func TestKickDeliversControlAndCloses(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token := srv.issueDevice("kick-me", id.PublicKeyBase64(), RoleEditor, time.Hour)
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: token, Name: "kick-me"})
	c.SetSink(document.New(""))
	controls := make(chan protocol.Control, 8)
	c.OnControl = func(ct protocol.Control) {
		select {
		case controls <- ct:
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	wait, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if !c.WaitSynced(wait, 5*time.Second) {
		waitCancel()
		t.Fatal("peer did not sync")
	}
	waitCancel()

	peerID := ""
	for _, p := range srv.Members("") {
		if p.ID != "host" {
			peerID = p.ID
		}
	}
	if peerID == "" {
		t.Fatal("no connected peer")
	}
	if err := srv.Kick(peerID); err != nil {
		t.Fatal(err)
	}
	select {
	case ct := <-controls:
		if ct.Type != protocol.ControlKicked {
			t.Fatalf("control = %+v", ct)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("kicked peer received no control frame")
	}
}

func TestLeaseExpiryNotifiesAndCloses(t *testing.T) {
	verifier, priv, claims := leaseFixture(t, func(c *LeaseClaims) {
		c.EXP = time.Now().Add(2 * time.Second).Format(time.RFC3339)
		c.PIN = HashPIN("4821")
	})
	lease := signLease(t, "k1", priv, claims)
	srv, _ := startEdgeRelay(t, ModeOnline, 4, verifier, "4821")

	c := client.New(client.Target{
		URL: srv.URL(), DocID: "d1", Lease: lease, PIN: "4821", Name: "lease-peer",
	})
	c.SetSink(document.New(""))
	controls := make(chan protocol.Control, 8)
	c.OnControl = func(ct protocol.Control) {
		select {
		case controls <- ct:
		default:
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	wait, waitCancel := context.WithTimeout(context.Background(), 5*time.Second)
	if !c.WaitSynced(wait, 5*time.Second) {
		waitCancel()
		t.Fatal("lease peer did not sync")
	}
	waitCancel()

	select {
	case ct := <-controls:
		if ct.Type != protocol.ControlLease || !strings.Contains(strings.ToLower(ct.Reason), "expired") {
			t.Fatalf("control = %+v", ct)
		}
	case <-time.After(6 * time.Second):
		t.Fatal("lease expiry was not delivered")
	}
}

func TestExpiredDeviceTokenRejected(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token := srv.issueDevice("expired", id.PublicKeyBase64(), RoleEditor, -time.Hour)
	req, err := http.NewRequest(http.MethodGet, srv.URL()+"/sync?doc=d1", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expired device token -> %d", resp.StatusCode)
	}
}

func TestExpiredPairTokenRejected(t *testing.T) {
	srv, id := startEdgeRelay(t, ModeOffline, 4, nil, "")
	token, _ := srv.NewPairToken()
	srv.mu.Lock()
	srv.pairs[token].Expires = time.Now().Add(-time.Minute)
	srv.mu.Unlock()
	code, _ := postJSON(t, srv.URL()+"/pair", map[string]string{
		"token": token, "publicKey": id.PublicKeyBase64(), "name": "late",
	})
	if code != http.StatusUnauthorized {
		t.Fatalf("expired pair token -> %d", code)
	}
}

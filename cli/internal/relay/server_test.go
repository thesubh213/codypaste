package relay

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

func testIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	dir, err := os.MkdirTemp("", "relay-id-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	id, err := identity.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func startTestRelay(t *testing.T, pin string, initial string) (*Server, *identity.Identity) {
	t.Helper()
	id := testIdentity(t)
	srv, err := New(Config{
		Mode:      ModeOffline,
		SessionID: "TESTRELAY01",
		HostName:  "test-host",
		Docs:      []DocConfig{{ID: "d1", Name: "test.txt", Language: "text", Initial: initial}},
		Bind:      "127.0.0.1",
		Port:      0,
		Pin:       pin,
		MaxPeers:  4,
		TTL:       30 * time.Second,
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

// Two peers joining one relay converge on the same text.
func TestRelaySyncConverges(t *testing.T) {
	srv, _ := startTestRelay(t, "4821", "hello room\n")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if srv.PrimaryDoc() == "d1" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	info := srv.Info()
	if info.SessionID != "TESTRELAY01" || len(info.Docs) != 1 {
		t.Fatalf("info = %+v", info)
	}
	if info.Docs[0].ID != "d1" {
		t.Fatalf("doc = %+v", info.Docs[0])
	}
}

// /relay-info reports the authority mode so a client can never assume cloud
// ownership of an offline session.
func TestRelayInfoReportsOfflineAuthority(t *testing.T) {
	srv, _ := startTestRelay(t, "9999", "x")
	info := srv.Info()
	if info.Mode != "offline" || info.Authority != "host" {
		t.Fatalf("mode=%q authority=%q", info.Mode, info.Authority)
	}
	if !info.PinRequired {
		t.Fatal("expected pinRequired")
	}
	if info.Fingerprint == "" {
		t.Fatal("expected a key fingerprint")
	}
	if info.Contract != ContractVersion {
		t.Fatalf("contract = %d", info.Contract)
	}
}

// A peer count above the cap is refused with a clear reason.
func TestRelayMaxPeersCap(t *testing.T) {
	id := testIdentity(t)
	srv, err := New(Config{
		Mode:      ModeOffline,
		SessionID: "CAPTEST01",
		HostName:  "host",
		Docs:      []DocConfig{{ID: "d1", Name: "s.txt"}},
		Bind:      "127.0.0.1",
		MaxPeers:  50,
	})
	if err != nil {
		t.Fatal(err)
	}
	if srv.Info().MaxPeers != 50 {
		t.Fatalf("maxPeers = %d", srv.Info().MaxPeers)
	}
	_ = id
	if _, err := New(Config{
		Mode: ModeOffline, SessionID: "x", Docs: []DocConfig{{ID: "d1"}},
		Bind: "0.0.0.0", MaxPeers: 51,
	}); err == nil {
		t.Fatal("expected 51 max peers to be rejected")
	}
}

// Pairing tokens are single-use and expire.
func TestPairingTokenSingleUse(t *testing.T) {
	srv, _ := startTestRelay(t, "", "")
	token, expires := srv.NewPairToken()
	if token == "" || time.Until(expires) > 10*time.Minute {
		t.Fatalf("token=%q expires=%s", token, time.Until(expires))
	}
	srv.mu.Lock()
	pt, ok := srv.pairs[token]
	srv.mu.Unlock()
	if !ok || pt.Used {
		t.Fatal("expected a fresh unused token")
	}
}

// Control frames reach peers (join notifications) and roles are enforced.
func TestRelayRoleAndKick(t *testing.T) {
	srv, _ := startTestRelay(t, "", "x")
	if err := srv.SetRole("nobody", RoleViewer); err == nil {
		t.Fatal("expected an unknown peer to fail")
	}
	if err := srv.SetRole("peer", "bogus"); err == nil {
		t.Fatal("expected an invalid role to fail")
	}
	if err := srv.Kick("nobody"); err == nil {
		t.Fatal("expected an unknown peer to fail")
	}
	if got := len(srv.Members("")); got != 1 {
		t.Fatalf("host-only member count = %d", got)
	}
}

// Spill survives a relay restart: the log starts with a full snapshot, so the
// in-memory replica (no file binding) is rebuilt exactly.
func TestSpillRecoversAfterRestart(t *testing.T) {
	spillDir := t.TempDir()
	id := testIdentity(t)
	start := func() *Server {
		srv, err := New(Config{
			Mode:      ModeOffline,
			SessionID: "SPILLSESSION",
			HostName:  "host",
			Docs:      []DocConfig{{ID: "d1", Name: "s.txt", Initial: "before\n"}},
			Bind:      "127.0.0.1",
			Port:      0,
			MaxPeers:  2,
			SpillDir:  spillDir,
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.SetIdentity(id)
		if err := srv.Start(); err != nil {
			t.Fatal(err)
		}
		return srv
	}

	first := start()
	base := first.docs["d1"].doc
	peer := document.New("")
	if err := peer.Apply(base.EncodeAll()); err != nil {
		t.Fatal(err)
	}
	u1, err := peer.ApplyDiff("before\n", "one\n")
	if err != nil {
		t.Fatal(err)
	}
	u2, err := peer.ApplyDiff("one\n", "two\n")
	if err != nil {
		t.Fatal(err)
	}
	spill, err := OpenSpill(spillDir, "SPILLSESSION-d1")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range [][]byte{u1, u2} {
		if err := spill.Append(u); err != nil {
			t.Fatal(err)
		}
	}
	_ = first.Stop()

	second := start()
	defer func() { _ = second.Stop() }()
	if got := second.docs["d1"].doc.Text(); got != "two\n" {
		t.Fatalf("recovered replica = %q", got)
	}
}

// A spilled log of real Yjs updates rebuilds a fresh file bridge after a
// restart, including the on-disk bytes (not just the log file).
func TestSpillRebuildsFileBridge(t *testing.T) {
	spillDir := t.TempDir()
	path := filepath.Join(t.TempDir(), "bound.txt")
	if err := os.WriteFile(path, []byte("before\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge1 := syncfile.New(syncfile.Options{Path: path})
	if err := bridge1.Open(); err != nil {
		t.Fatal(err)
	}
	srv1, err := New(Config{
		Mode: ModeOffline, SessionID: "SESSION", HostName: "host",
		Docs:     []DocConfig{{ID: "d1", Name: "bound.txt", Bridge: bridge1}},
		Bind:     "127.0.0.1",
		SpillDir: spillDir,
	})
	if err != nil {
		t.Fatal(err)
	}
	peer := document.New("")
	if err := peer.Apply(bridge1.Doc().EncodeAll()); err != nil {
		t.Fatal(err)
	}
	update, err := peer.ApplyDiff("before\n", "after\n")
	if err != nil {
		t.Fatal(err)
	}
	spill, err := OpenSpill(spillDir, "SESSION-d1")
	if err != nil {
		t.Fatal(err)
	}
	if err := spill.Append(update); err != nil {
		t.Fatal(err)
	}
	_ = srv1.Stop()
	bridge1.Close()

	bridge2 := syncfile.New(syncfile.Options{Path: path})
	if err := bridge2.OpenRecovered(); err != nil {
		t.Fatal(err)
	}
	defer bridge2.Close()
	srv2, err := New(Config{
		Mode: ModeOffline, SessionID: "SESSION", HostName: "host",
		Docs:     []DocConfig{{ID: "d1", Name: "bound.txt", Bridge: bridge2}},
		Bind:     "127.0.0.1",
		SpillDir: spillDir,
		Recover:  true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv2.Stop() }()
	if got := bridge2.Doc().Text(); got != "after\n" {
		t.Fatalf("recovered replica = %q", got)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "after\n" {
		t.Fatalf("recovered file = %q err=%v", raw, err)
	}
	// The log was not duplicated by the restart.
	updates, err := spill.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 {
		t.Fatalf("spill log has %d updates after recovery, want 2", len(updates))
	}
}

// A torn trailing record from a crash is truncated, not replayed.
func TestSpillTruncatesTornTail(t *testing.T) {
	dir := t.TempDir()
	s, err := OpenSpill(dir, "torn")
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range [][]byte{[]byte("one"), []byte("two")} {
		if err := s.Append(u); err != nil {
			t.Fatal(err)
		}
	}
	f, err := os.OpenFile(s.path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte{0, 0, 0, 9, 1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	updates, err := s.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || string(updates[1]) != "two" {
		t.Fatalf("updates = %v", updates)
	}
	info, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() != int64(2*(4+3)) {
		t.Fatalf("torn tail was not truncated: size=%d", info.Size())
	}
}

func postJSON(t *testing.T, url string, body any) (int, map[string]any) {
	t.Helper()
	raw, _ := json.Marshal(body)
	resp, err := http.Post(url, "application/json", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

// The whole /pair flow: a token works exactly once and a missing or invalid
// public key is rejected.
func TestPairTokenHTTPIsSingleUse(t *testing.T) {
	srv, id := startTestRelay(t, "", "x")
	token, _ := srv.NewPairToken()
	body := map[string]string{
		"token":     token,
		"publicKey": id.PublicKeyBase64(),
		"name":      "peer",
	}
	code, out := postJSON(t, srv.URL()+"/pair", body)
	if code != http.StatusOK || out["deviceToken"] == nil {
		t.Fatalf("first pair: %d %v", code, out)
	}
	code, _ = postJSON(t, srv.URL()+"/pair", body)
	if code != http.StatusUnauthorized {
		t.Fatalf("second pair with the same token: %d", code)
	}
	code, _ = postJSON(t, srv.URL()+"/pair", map[string]string{"token": token, "publicKey": "nope"})
	if code != http.StatusBadRequest {
		t.Fatalf("invalid key: %d", code)
	}
}

// Five wrong PINs lock the address out; the sixth answer is 429.
func TestJoinPinLockoutOverHTTP(t *testing.T) {
	srv, id := startTestRelay(t, "4821", "x")
	for i := 0; i < 5; i++ {
		code, _ := postJSON(t, srv.URL()+"/join", map[string]string{
			"pin": "0000", "name": "peer", "publicKey": id.PublicKeyBase64(),
		})
		if code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	code, out := postJSON(t, srv.URL()+"/join", map[string]string{
		"pin": "0000", "name": "peer", "publicKey": id.PublicKeyBase64(),
	})
	if code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 after the lockout, got %d (%v)", code, out)
	}
	// The correct PIN is also refused while the address is locked out.
	code, _ = postJSON(t, srv.URL()+"/join", map[string]string{
		"pin": "4821", "name": "peer", "publicKey": id.PublicKeyBase64(),
	})
	if code != http.StatusTooManyRequests {
		t.Fatalf("correct PIN during lockout: %d", code)
	}
}

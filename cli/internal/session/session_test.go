package session

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/firewall"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// TestFirewallOnRefusesUnreachablePort proves that --firewall on is a promise:
// when the rule cannot be ensured, startRelay returns an error and stops the
// listener instead of serving a port peers cannot reach.
func TestFirewallOnRefusesUnreachablePort(t *testing.T) {
	if processElevated() {
		t.Skip("elevated: the test would add a real firewall rule")
	}
	rt, err := New(Config{
		Out:       output.New(output.Options{Out: io.Discard, Err: io.Discard}),
		Ident:     testIdentity(t),
		ConfigDir: t.TempDir(),
		Mode:      Offline,
		SessionID: "FIREWALLON1",
		Name:      "firewall-on-test",
		Serve:     true,
		Listen:    "127.0.0.1",
		Port:      0,
		Pin:       "4821",
		Firewall:  "on",
		Discover:  false,
		TTL:       time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = rt.startRelay()
	if err == nil {
		rt.stopAll()
		t.Skip("a matching firewall rule is already present")
	}
	if !strings.Contains(err.Error(), "firewall") {
		t.Fatalf("startRelay() = %v, want a firewall error", err)
	}
	if rt.relay != nil {
		t.Fatal("relay is still set after the firewall refusal")
	}
}

func TestFirewallGuidanceMentionsProtocol(t *testing.T) {
	var buf bytes.Buffer
	rt := &Runtime{cfg: Config{Out: output.New(output.Options{Out: &buf, Err: &buf})}}
	rt.reportFirewall(firewall.Result{
		Port: 5353, Proto: firewall.UDP, Action: "manual",
		Command: "netsh advfirewall firewall add rule protocol=UDP localport=5353",
	}, nil)
	got := buf.String()
	if !strings.Contains(got, "UDP 5353") {
		t.Fatalf("UDP guidance does not name UDP: %q", got)
	}
	if strings.Contains(got, "TCP 5353") {
		t.Fatalf("UDP guidance incorrectly says TCP: %q", got)
	}
}

func testIdentity(t *testing.T) *identity.Identity {
	t.Helper()
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir, err := os.MkdirTemp("", "sess-id-*")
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

func startRelay(t *testing.T, bridge *syncfile.Bridge, pin string) (*relay.Server, *identity.Identity) {
	t.Helper()
	id := testIdentity(t)
	docs := []relay.DocConfig{{ID: "d1", Name: "f.txt", Language: "text", Bridge: bridge}}
	if bridge == nil {
		docs = []relay.DocConfig{{ID: "d1", Name: "f.txt", Language: "text", Initial: ""}}
	}
	srv, err := relay.New(relay.Config{
		Mode:      relay.ModeOffline,
		SessionID: "E2ESESSION1",
		HostName:  "host",
		Docs:      docs,
		Bind:      "127.0.0.1",
		Pin:       pin,
		MaxPeers:  10,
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

// dialPeer joins the relay and returns a connected client session plus its
// document replica.
func dialPeer(t *testing.T, srv *relay.Server, id *identity.Identity, name, pin string) (*client.Session, *document.Document) {
	t.Helper()
	rc, err := client.NewRelayClient(srv.URL(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	res, err := rc.Join(ctx, pin, name, id)
	cancel()
	if err != nil {
		t.Fatalf("%s join: %v", name, err)
	}
	replica := document.New("")
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: res.Token, Name: name, Identity: id})
	c.SetSink(replica)
	runCtx, runCancel := context.WithCancel(context.Background())
	t.Cleanup(runCancel)
	go func() { _ = c.Run(runCtx) }()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	ok := c.WaitSynced(waitCtx, 10*time.Second)
	waitCancel()
	if !ok {
		t.Fatalf("%s did not finish the sync handshake", name)
	}
	return c, replica
}

// Two CLI peers plus a file bridge converge byte-identically.
func TestTwoPeersConverge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shared.txt")
	if err := os.WriteFile(path, []byte("line one\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	hostBridge := syncfile.New(syncfile.Options{Path: path})
	if err := hostBridge.Open(); err != nil {
		t.Fatal(err)
	}
	defer hostBridge.Close()

	srv, id := startRelay(t, hostBridge, "4821")

	alice, aliceDoc := dialPeer(t, srv, id, "alice", "4821")
	bob, bobDoc := dialPeer(t, srv, id, "bob", "4821")

	// Alice edits and broadcasts to the relay.
	update, err := aliceDoc.ApplyDiff("line one\n", "line one\nline two\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := alice.SendLocalUpdate(update); err != nil {
		t.Fatal(err)
	}

	// The relay merges into its replica, then forwards to Bob.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if bobDoc.Text() == "line one\nline two\n" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if got := bobDoc.Text(); got != "line one\nline two\n" {
		t.Fatalf("bob text = %q", got)
	}
	if got := hostBridge.Doc().Text(); got != "line one\nline two\n" {
		t.Fatalf("relay text = %q", got)
	}
	time.Sleep(50 * time.Millisecond)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "line one\nline two\n" {
		t.Fatalf("bound file = %q", raw)
	}
	alice.Stop()
	bob.Stop()
}

// A session's status endpoint reports the bound file and mode.
func TestRuntimeStatus(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "status.txt")
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge := syncfile.New(syncfile.Options{Path: path})
	if err := bridge.Open(); err != nil {
		t.Fatal(err)
	}
	srv, _ := startRelay(t, bridge, "1111")
	info := srv.Info()
	if !strings.Contains(info.Authority, "host") {
		t.Fatalf("authority = %q", info.Authority)
	}
}

// Three CLI peers converge byte-identically through one relay.
func TestThreePeersConverge(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "three.txt")
	if err := os.WriteFile(path, []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bridge := syncfile.New(syncfile.Options{Path: path})
	if err := bridge.Open(); err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	watchCtx, stopWatch := context.WithCancel(context.Background())
	defer stopWatch()
	go func() { _ = bridge.Run(watchCtx) }()
	srv, id := startRelay(t, bridge, "9999")
	alice, aliceDoc := dialPeer(t, srv, id, "alice", "9999")
	bob, bobDoc := dialPeer(t, srv, id, "bob", "9999")
	carol, carolDoc := dialPeer(t, srv, id, "carol", "9999")
	defer alice.Stop()
	defer bob.Stop()
	defer carol.Stop()

	waitText := func(name string, doc *document.Document, want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		for time.Now().Before(deadline) {
			if doc.Text() == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("%s text = %q, want %q", name, doc.Text(), want)
	}
	waitFile := func(want string) {
		t.Helper()
		deadline := time.Now().Add(8 * time.Second)
		var last string
		for time.Now().Before(deadline) {
			raw, err := os.ReadFile(path)
			if err == nil {
				last = string(raw)
				if last == want {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("bound file = %q, want %q", last, want)
	}

	apply := func(sender *client.Session, doc *document.Document, from, to string) {
		t.Helper()
		update, err := doc.ApplyDiff(from, to)
		if err != nil {
			t.Fatal(err)
		}
		if err := sender.SendLocalUpdate(update); err != nil {
			t.Fatal(err)
		}
	}

	apply(alice, aliceDoc, "base\n", "alice\n")
	waitFile("alice\n")
	waitText("bob", bobDoc, "alice\n")
	waitText("carol", carolDoc, "alice\n")

	apply(bob, bobDoc, "alice\n", "alice+bob\n")
	waitFile("alice+bob\n")
	waitText("alice", aliceDoc, "alice+bob\n")
	waitText("carol", carolDoc, "alice+bob\n")

	apply(carol, carolDoc, "alice+bob\n", "alice+bob+carol\n")
	waitFile("alice+bob+carol\n")
	waitText("alice", aliceDoc, "alice+bob+carol\n")
	waitText("bob", bobDoc, "alice+bob+carol\n")
	waitText("host", bridge.Doc(), "alice+bob+carol\n")
}

// Ending the relay must deliver the "session ended" control frame before the
// socket closes, so peers exit instead of reconnecting forever.
func TestSessionEndNotifiesPeer(t *testing.T) {
	srv, id := startRelay(t, nil, "1234")
	rc, err := client.NewRelayClient(srv.URL(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	res, err := rc.Join(ctx, "1234", "notify-peer", id)
	cancel()
	if err != nil {
		t.Fatal(err)
	}
	replica := document.New("")
	c := client.New(client.Target{URL: srv.URL(), DocID: "d1", Token: res.Token, Name: "notify-peer", Identity: id})
	c.SetSink(replica)
	controls := make(chan protocol.Control, 8)
	c.OnControl = func(ct protocol.Control) {
		select {
		case controls <- ct:
		default:
		}
	}
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	go func() { _ = c.Run(runCtx) }()
	wait, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer waitCancel()
	if !c.WaitSynced(wait, 10*time.Second) {
		t.Fatal("peer did not sync")
	}
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case ct := <-controls:
		if ct.Type != protocol.ControlLease || !strings.Contains(strings.ToLower(ct.Reason), "ended") {
			t.Fatalf("control = %+v", ct)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("peer was not told the session ended")
	}
}

// The CLI presence beacon is visible to the relay and therefore to browser
// participants.
func TestPresenceReachesRelay(t *testing.T) {
	srv, id := startRelay(t, nil, "1234")
	c, _ := dialPeer(t, srv, id, "header-name", "1234")
	defer c.Stop()
	if err := c.SendPresence(protocol.Presence{
		User:   protocol.PresenceUser{ID: "cli-1", Name: "Presence Name", Kind: "cli"},
		Cursor: &protocol.PresenceCursor{Anchor: 4, Head: 4},
	}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, p := range srv.Members("") {
			if p.Name == "Presence Name" {
				if p.Editing != 1 {
					t.Fatalf("editing line = %d, want 1", p.Editing)
				}
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("presence never appeared; members = %+v", srv.Members(""))
}

// A client that edits while the relay is down reconnects and merges its
// offline state into the restarted relay (no duplication, no loss).
func TestReconnectMergesOfflineEdits(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	id := testIdentity(t)
	start := func(bridge *syncfile.Bridge) *relay.Server {
		srv, err := relay.New(relay.Config{
			Mode:      relay.ModeOffline,
			SessionID: "RECONNECT01",
			HostName:  "host",
			Docs:      []relay.DocConfig{{ID: "d1", Name: "offline.txt", Language: "text", Bridge: bridge}},
			Bind:      "127.0.0.1",
			Port:      port,
			Pin:       "1234",
			MaxPeers:  4,
			TTL:       30 * time.Second,
		})
		if err != nil {
			t.Fatal(err)
		}
		srv.SetIdentity(id)
		deadline := time.Now().Add(5 * time.Second)
		for {
			err = srv.Start()
			if err == nil {
				return srv
			}
			if time.Now().After(deadline) {
				t.Fatalf("relay restart: %v", err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}

	srv1 := start(nil)
	url := srv1.URL()
	replica := document.New("")
	c := client.New(client.Target{URL: url, DocID: "d1", Name: "offline-peer", Identity: id, PIN: "1234"})
	c.SetSink(replica)
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	go func() { _ = c.Run(runCtx) }()
	wait, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	if !c.WaitSynced(wait, 10*time.Second) {
		waitCancel()
		t.Fatal("client never synced")
	}
	waitCancel()
	_ = srv1.Stop()
	deadline := time.Now().Add(10 * time.Second)
	for c.Connected() && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := replica.ApplyDiff("", "offline edit\n"); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "offline.txt")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	bridge := syncfile.New(syncfile.Options{Path: path})
	if err := bridge.Open(); err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	srv2 := start(bridge)
	defer func() { _ = srv2.Stop() }()

	deadline = time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil && string(raw) == "offline edit\n" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	raw, _ := os.ReadFile(path)
	t.Fatalf("offline edit did not merge: %q (relay doc %q)", raw, bridge.Doc().Text())
}

// healthz answers for doctor --net.
func TestHealthEndpoint(t *testing.T) {
	srv, _ := startRelay(t, nil, "")
	resp, err := http.Get(srv.URL() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
}

// An idle host with no peers stops itself after --idle-timeout.
func TestIdleTimeoutStopsHost(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "idle.txt")
	if err := os.WriteFile(path, []byte("idle\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	out := output.New(output.Options{Out: io.Discard, Err: io.Discard})
	rt, err := New(Config{
		Out:         out,
		ConfigDir:   cfgDir,
		Mode:        Offline,
		SessionID:   "IDLETEST001",
		File:        path,
		Language:    "text",
		Role:        relay.RoleEditor,
		Serve:       true,
		Listen:      "127.0.0.1",
		Port:        0,
		Pin:         "1234",
		MaxPeers:    4,
		IdleTimeout: 300 * time.Millisecond,
		Debounce:    20 * time.Millisecond,
		MaxBytes:    1 << 20,
		LineEndings: "auto",
		Conflict:    "ask",
		Ident:       testIdentity(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- rt.Run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("idle host returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("idle host did not stop")
	}
}

func TestHandleControlFrames(t *testing.T) {
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{Out: out, SessionID: "CTRL1", Mode: Offline, Role: relay.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	rt.handleControl(protocol.Control{Type: protocol.ControlPermission, Role: relay.RoleViewer})
	if rt.cfg.Role != relay.RoleViewer {
		t.Fatalf("role = %q", rt.cfg.Role)
	}
	rt.handleControl(protocol.Control{Type: protocol.ControlReadOnly, Reason: "viewer"})
	rt.handleControl(protocol.Control{Type: protocol.ControlRateLimit, Scope: "updates", RetryAfterMS: 500})
	rt.handleControl(protocol.Control{Type: protocol.ControlReload})
	if !strings.Contains(buf.String(), "now viewer") || !strings.Contains(buf.String(), "read-only") {
		t.Fatalf("control output = %q", buf.String())
	}

	kicked, err := New(Config{Out: out, SessionID: "CTRL2", Mode: Offline, Role: relay.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	kicked.handleControl(protocol.Control{Type: protocol.ControlKicked, Message: "bye"})
	select {
	case <-kicked.done:
	default:
		t.Fatal("kicked session did not finish")
	}
	if err := kicked.err; exitcode.CodeOf(err) != exitcode.Refused {
		t.Fatalf("kicked error = %v", err)
	}
}

func TestHandleLeaseExpired(t *testing.T) {
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{Out: out, SessionID: "LEASE1", Mode: Offline, Role: relay.RoleEditor})
	if err != nil {
		t.Fatal(err)
	}
	rt.handleControl(protocol.Control{Type: protocol.ControlLease, Reason: "lease expired"})
	select {
	case <-rt.done:
	default:
		t.Fatal("expired lease did not stop the session")
	}
	if code := exitcode.CodeOf(rt.err); code != exitcode.Lease {
		t.Fatalf("lease exit code = %d (%v)", code, rt.err)
	}
}

func TestClassifyClientError(t *testing.T) {
	cases := []struct {
		err  error
		code int
	}{
		{&client.PermanentError{Status: 401, Reason: "lease expired"}, exitcode.Lease},
		{&client.PermanentError{Status: 401, Reason: "incorrect PIN"}, exitcode.Pairing},
		{&client.PermanentError{Status: 401, Reason: "unauthorized"}, exitcode.Auth},
		{&client.PermanentError{Status: 404, Reason: "missing"}, exitcode.NotFound},
		{&client.PermanentError{Status: 409, Reason: "conflict"}, exitcode.Refused},
		{&client.PermanentError{Status: 426, Reason: "upgrade"}, exitcode.Incompatible},
		{&client.PermanentError{Status: 500, Reason: "boom"}, exitcode.Network},
		{context.DeadlineExceeded, exitcode.Network},
	}
	for _, c := range cases {
		if got := exitcode.CodeOf(classifyClientError(c.err)); got != c.code {
			t.Fatalf("%v -> %d, want %d", c.err, got, c.code)
		}
	}
}

func TestSpillKey(t *testing.T) {
	rt, err := New(Config{SessionID: "SPILL1", Mode: Offline, File: "C:\\a\\one.txt"})
	if err != nil {
		t.Fatal(err)
	}
	one := rt.spillKey("d1")
	again := rt.spillKey("d1")
	if one == "" || one != again || !strings.HasPrefix(one, "file-") {
		t.Fatalf("spill key = %q / %q", one, again)
	}
	other, err := New(Config{SessionID: "SPILL1", Mode: Offline, File: "C:\\a\\two.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if other.spillKey("d1") == one {
		t.Fatal("different files share a spill key")
	}
	noFile, err := New(Config{SessionID: "SPILL1", Mode: Offline})
	if err != nil {
		t.Fatal(err)
	}
	if got := noFile.spillKey("d1"); got != "SPILL1-d1" {
		t.Fatalf("fileless spill key = %q", got)
	}
}

func TestBannerJSONAndStatusLine(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "banner.txt")
	if err := os.WriteFile(file, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	out := output.New(output.Options{JSON: true, Out: &buf, Err: io.Discard})
	rt, err := New(Config{
		Out: out, SessionID: "BANNER1", Mode: Offline, File: file, Language: "text",
		Role: relay.RoleEditor, ConfigDir: dir, JSON: true, Ident: testIdentity(t),
		MaxBytes: 1 << 20, Debounce: 20 * time.Millisecond, LineEndings: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.prepareFile(); err != nil {
		t.Fatal(err)
	}
	defer rt.bridge.Close()
	rt.printBanner()
	if !strings.Contains(buf.String(), `"event":"session"`) || !strings.Contains(buf.String(), `"authority":"host"`) {
		t.Fatalf("banner = %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"sessionId":"BANNER1"`) {
		t.Fatalf("banner lacks the session id: %s", buf.String())
	}

	// The footer text is built even without a TTY; it is only rendered on one.
	line := rt.statusLineText()
	for _, want := range []string{"synced", "0 peers", "offline", "editor"} {
		if !strings.Contains(line, want) {
			t.Fatalf("status line %q lacks %q", line, want)
		}
	}
	rt.display = &displaySink{doc: document.New("x"), out: out}
	rt.bridge = nil
	if line := rt.statusLineText(); !strings.Contains(line, "streaming") {
		t.Fatalf("display status = %q", line)
	}
	rt.display = nil
	if line := rt.statusLineText(); !strings.Contains(line, "hosting") {
		t.Fatalf("hosting status = %q", line)
	}
}

func TestWrapFileErrorAndRoleLabel(t *testing.T) {
	if code := exitcode.CodeOf(wrapFileError(os.ErrNotExist, "/x")); code != exitcode.NotFound {
		t.Fatalf("missing file code = %d", code)
	}
	coded := exitcode.Constraintf("too big")
	if wrapFileError(coded, "/x") != coded {
		t.Fatal("coded error was rewrapped")
	}
	if code := exitcode.CodeOf(wrapFileError(context.Canceled, "/x")); code != exitcode.Refused {
		t.Fatalf("generic file error code = %d", code)
	}
	if roleLabel(true, false) != "--read-only" || roleLabel(false, true) != "--no-write" || roleLabel(false, false) != "editable" {
		t.Fatal("roleLabel mapping")
	}
}

func TestStatusLineWidthBudget(t *testing.T) {
	out := output.New(output.Options{Out: &bytes.Buffer{}, Err: io.Discard})
	rt, err := New(Config{
		Out: out, SessionID: "WIDTH1", Mode: Offline, Role: relay.RoleEditor,
		Serve: true, Pin: "4821", ReadOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		columns string
		max     int
		want    []string
		absent  []string
	}{
		{"120", 119, []string{"hosting", "0 peers", "offline", "editor", "pin 4821", "read-only", "↑"}, nil},
		{"60", 59, []string{"hosting", "0 peers", "offline"}, nil},
		{"40", 39, []string{"hosting", "0 peers", "offline"}, []string{"pin 4821"}},
		{"24", 23, []string{"hosting", "…"}, nil},
	}
	for _, c := range cases {
		t.Setenv("COLUMNS", c.columns)
		line := rt.statusLineText()
		if got := output.VisibleLen(line); got > c.max {
			t.Fatalf("COLUMNS=%s: visible length %d > %d (%q)", c.columns, got, c.max, line)
		}
		for _, want := range c.want {
			if !strings.Contains(line, want) {
				t.Fatalf("COLUMNS=%s: %q lacks %q", c.columns, line, want)
			}
		}
		for _, absent := range c.absent {
			if strings.Contains(line, absent) {
				t.Fatalf("COLUMNS=%s: %q should not contain %q", c.columns, line, absent)
			}
		}
	}
}

func TestRandomPinAndMembers(t *testing.T) {
	pin := randomPin()
	if len(pin) != 4 || !strings.ContainsAny(pin, "0123456789") {
		t.Fatalf("pin = %q", pin)
	}
	for _, r := range pin {
		if r < '0' || r > '9' {
			t.Fatalf("pin = %q", pin)
		}
	}
	rt, err := New(Config{SessionID: "MEMBERS1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := rt.members(); got != nil {
		t.Fatalf("members = %+v", got)
	}
}

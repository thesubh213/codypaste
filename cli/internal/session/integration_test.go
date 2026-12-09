package session

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

func waitUntil(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// TestServeRuntimeLifecycle exercises Run end to end in-process: relay,
// control endpoint, file bridge, a joined peer, text/restore/members/chat,
// stop, persistence, and Result.
func TestServeRuntimeLifecycle(t *testing.T) {
	dir := t.TempDir()
	cfgDir := t.TempDir()
	st := store.New(cfgDir)
	path := filepath.Join(dir, "live.txt")
	if err := os.WriteFile(path, []byte("start\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := output.New(output.Options{Out: io.Discard, Err: io.Discard})
	rt, err := New(Config{
		Out: out, Store: st, Ident: testIdentity(t), ConfigDir: cfgDir,
		Mode: Offline, SessionID: "LIVE00000001", File: path, Language: "text",
		Role: relay.RoleEditor, Serve: true, Listen: "127.0.0.1", Port: 0,
		Pin: "4821", MaxPeers: 4, TTL: 30 * time.Second,
		Debounce: 20 * time.Millisecond, ApplyWindow: 20 * time.Millisecond,
		MaxBytes: 1 << 20, LineEndings: "auto", Conflict: "ask",
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- rt.Run() }()

	var active store.Active
	waitUntil(t, 5*time.Second, "the control endpoint", func() bool {
		acts, _ := st.ListActive()
		if len(acts) == 1 && acts[0].ControlURL != "" {
			active = acts[0]
			return true
		}
		return false
	})
	cc := client.NewControlClient(active.ControlURL, active.ControlToken)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	status, err := cc.Status(ctx)
	if err != nil {
		t.Fatalf("control status: %v", err)
	}
	if status.SessionID != "LIVE00000001" || status.Mode != "offline" || status.URL == "" || status.Pin != "4821" {
		t.Fatalf("status = %+v", status)
	}

	rc, err := client.NewRelayClient(status.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	peerIdent := testIdentity(t)
	joined, err := rc.Join(ctx, "4821", "peer", peerIdent)
	if err != nil {
		t.Fatalf("peer join: %v", err)
	}
	replica := document.New("")
	peer := client.New(client.Target{URL: status.URL, DocID: "d1", Token: joined.Token, Name: "peer", Identity: peerIdent})
	peer.SetSink(replica)
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	go func() { _ = peer.Run(runCtx) }()
	if !peer.WaitSynced(ctx, 10*time.Second) {
		t.Fatal("peer did not sync")
	}
	waitUntil(t, 5*time.Second, "the file to be seeded", func() bool {
		raw, _ := os.ReadFile(path)
		return string(raw) == "start\n"
	})
	update, err := replica.ApplyDiff("start\n", "start\npeer edit\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.SendLocalUpdate(update); err != nil {
		t.Fatal(err)
	}
	waitUntil(t, 5*time.Second, "the peer edit to reach the file", func() bool {
		raw, _ := os.ReadFile(path)
		return string(raw) == "start\npeer edit\n"
	})
	text, err := cc.Text(ctx)
	if err != nil || text != "start\npeer edit\n" {
		t.Fatalf("control text = %q err=%v", text, err)
	}
	if err := cc.Restore(ctx, "restored\n"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	waitUntil(t, 5*time.Second, "restore to be written", func() bool {
		raw, _ := os.ReadFile(path)
		return string(raw) == "restored\n"
	})
	peers, err := cc.Members(ctx)
	if err != nil || len(peers) < 2 {
		t.Fatalf("members = %+v err=%v", peers, err)
	}
	if err := cc.Chat(ctx, "hello room"); err != nil {
		t.Fatalf("chat: %v", err)
	}
	if err := cc.Stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after stop")
	}
	res := rt.Result()
	if res.SessionID != "LIVE00000001" || res.Mode != "offline" || res.BytesDown == 0 {
		t.Fatalf("result = %+v", res)
	}
	if stored, err := st.LoadSession("LIVE00000001"); err != nil || stored.File != path {
		t.Fatalf("stored session = %+v err=%v", stored, err)
	}
}

func TestDisplaySinkDiffs(t *testing.T) {
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	sink := &displaySink{doc: document.New(""), out: out}
	peer := document.New("")
	first, err := peer.ApplyDiff("", "hello\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Apply(first); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Fatalf("diff printed before Enable: %q", buf.String())
	}
	sink.Enable()
	if !strings.Contains(buf.String(), "+ hello") {
		t.Fatalf("initial flush missing: %q", buf.String())
	}
	buf.Reset()
	second, err := peer.ApplyDiff("hello\n", "hello\nworld\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Apply(second); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "+ world") {
		t.Fatalf("live diff missing: %q", buf.String())
	}
	if sink.Text() != "hello\nworld\n" {
		t.Fatalf("text = %q", sink.Text())
	}
	if len(sink.StateVector()) == 0 || len(sink.EncodeAll()) == 0 {
		t.Fatal("empty replica encoding")
	}
	if _, err := sink.EncodeSince(nil); err != nil {
		t.Fatal(err)
	}
}

func TestBridgeSink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sink.txt")
	if err := os.WriteFile(path, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b := syncfile.New(syncfile.Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	sink := bridgeSink{b: b}
	if sink.Text() != "a\n" {
		t.Fatalf("Text = %q", sink.Text())
	}
	peer := document.New("")
	if err := peer.Apply(b.Doc().EncodeAll()); err != nil {
		t.Fatal(err)
	}
	update, err := peer.ApplyDiff("a\n", "b\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := sink.Apply(update); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "b\n" {
		t.Fatalf("file = %q err=%v", raw, err)
	}
	if len(sink.StateVector()) == 0 || len(sink.EncodeAll()) == 0 {
		t.Fatal("empty encoding")
	}
	if _, err := sink.EncodeSince(nil); err != nil {
		t.Fatal(err)
	}
}

func TestPromptConflictNonTTY(t *testing.T) {
	var buf bytes.Buffer
	rt, err := New(Config{Out: output.New(output.Options{Out: &buf, Err: &buf}), SessionID: "PROMPT1", Mode: Offline})
	if err != nil {
		t.Fatal(err)
	}
	devnull, err := os.CreateTemp(t.TempDir(), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = devnull
	_, perr := rt.promptConflict("local", "remote")
	os.Stdin = old
	devnull.Close()
	if exitcode.CodeOf(perr) != exitcode.Refused || !strings.Contains(perr.Error(), "no TTY") {
		t.Fatalf("prompt error = %v", perr)
	}
}

func TestBannerTLSQRAndToken(t *testing.T) {
	dir := t.TempDir()
	cfgDir := t.TempDir()
	path := filepath.Join(dir, "banner.txt")
	if err := os.WriteFile(path, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{
		Out: out, Ident: testIdentity(t), ConfigDir: cfgDir,
		Mode: Offline, SessionID: "BANNERTLS01", File: path, Language: "text",
		Role: relay.RoleEditor, Serve: true, Listen: "127.0.0.1", Port: 0,
		Pin: "4321", MaxPeers: 4, TTL: 30 * time.Second, TLS: true,
		PrintToken: true, QR: true, MaxBytes: 1 << 20, LineEndings: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.prepareFile(); err != nil {
		t.Fatal(err)
	}
	if err := rt.startRelay(); err != nil {
		t.Fatal(err)
	}
	qrFile, err := os.CreateTemp(t.TempDir(), "qr-*")
	if err != nil {
		t.Fatal(err)
	}
	oldStdout := os.Stdout
	os.Stdout = qrFile
	rt.printBanner()
	os.Stdout = oldStdout
	_ = qrFile.Close()
	rt.stopAll()

	text := buf.String()
	for _, want := range []string{"token    ", "pin        4321", "OFFLINE", "ca        "} {
		if !strings.Contains(text, want) {
			t.Fatalf("banner lacks %q:\n%s", want, text)
		}
	}
	caPath := filepath.Join(cfgDir, "relay-ca.pem")
	if info, err := os.Stat(caPath); err != nil || info.Size() == 0 {
		t.Fatalf("CA file = %v", err)
	}
	if info, err := os.Stat(qrFile.Name()); err != nil || info.Size() == 0 {
		t.Fatalf("QR output = %v", err)
	}
}

func TestStatusAndFooterForDisplayOnly(t *testing.T) {
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{Out: out, Mode: Device, SessionID: "DISPLAYONLY1"})
	if err != nil {
		t.Fatal(err)
	}
	rt.display = &displaySink{doc: document.New("x"), out: out}
	st := rt.status()
	if st.State != "DISPLAY" {
		t.Fatalf("state = %q", st.State)
	}
	if line := rt.statusLineText(); !strings.Contains(line, "streaming") {
		t.Fatalf("footer = %q", line)
	}
	res := rt.Result()
	if res.SessionID != "DISPLAYONLY1" || res.Mode != "device" {
		t.Fatalf("result = %+v", res)
	}
}

func TestRuntimeJoinConflictPolicies(t *testing.T) {
	cases := []struct {
		name, policy, wantLocal, wantHost string
	}{
		{"remote", "remote", "remote\n", "remote\n"},
		{"local", "local", "local\n", "local\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hostPath := filepath.Join(t.TempDir(), "host.txt")
			if err := os.WriteFile(hostPath, []byte("remote\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			hostBridge := syncfile.New(syncfile.Options{Path: hostPath})
			if err := hostBridge.Open(); err != nil {
				t.Fatal(err)
			}
			defer hostBridge.Close()
			srv, _ := startRelay(t, hostBridge, "1234")
			localPath := filepath.Join(t.TempDir(), "local.txt")
			if err := os.WriteFile(localPath, []byte("local\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			rt, err := New(Config{
				Out:   output.New(output.Options{Out: io.Discard, Err: io.Discard}),
				Store: store.New(t.TempDir()), Ident: testIdentity(t), ConfigDir: t.TempDir(),
				Mode: Device, SessionID: "JOINPOLICY" + strings.ToUpper(tc.name), File: localPath,
				Language: "text", Role: relay.RoleEditor, TargetURL: srv.URL(), DocID: "d1",
				Join: true, Conflict: tc.policy, Once: true, JoinPIN: "1234",
				MaxBytes: 1 << 20,
				Debounce: 20 * time.Millisecond, ApplyWindow: 20 * time.Millisecond, LineEndings: "auto",
			})
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- rt.Run() }()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Run returned %v", err)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("join runtime did not finish")
			}
			raw, err := os.ReadFile(localPath)
			if err != nil || string(raw) != tc.wantLocal {
				t.Fatalf("local file = %q err=%v, want %q", raw, err, tc.wantLocal)
			}
			if tc.policy == "local" {
				waitUntil(t, 5*time.Second, "the local choice to reach the host", func() bool {
					raw, _ := os.ReadFile(hostPath)
					return string(raw) == tc.wantHost
				})
			}
		})
	}
}

func TestRuntimeJoinDisplayOnly(t *testing.T) {
	id := testIdentity(t)
	srv, err := relay.New(relay.Config{
		Mode: relay.ModeOffline, SessionID: "DISPLAYSRV01", HostName: "host",
		Docs:     []relay.DocConfig{{ID: "d1", Name: "d.txt", Language: "text", Initial: "display\n"}},
		Bind:     "127.0.0.1",
		Pin:      "1234",
		MaxPeers: 4,
		TTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{
		Out: out, Store: store.New(t.TempDir()), Ident: id, ConfigDir: t.TempDir(),
		Mode: Device, SessionID: "DISPLAYJOIN1", Language: "text", Role: relay.RoleEditor,
		TargetURL: srv.URL(), DocID: "d1", Join: true, Once: true, JoinPIN: "1234",
		MaxBytes: 1 << 20, LineEndings: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- rt.Run() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("display join did not finish")
	}
	if !strings.Contains(buf.String(), "+ display") {
		t.Fatalf("display output = %q", buf.String())
	}
	if res := rt.Result(); res.Mode != "device" {
		t.Fatalf("result = %+v", res)
	}
}

func TestStatusLineOnTTY(t *testing.T) {
	out := output.New(output.Options{Out: io.Discard, Err: io.Discard})
	out.TTY = true
	out.NoColor = false
	rt, err := New(Config{Out: out, SessionID: "TTYLINE00001", Mode: Offline})
	if err != nil {
		t.Fatal(err)
	}
	rt.startStatusLine()
	time.Sleep(50 * time.Millisecond)
	rt.cancel()
	out.ClearStatus()
}

func TestCreateIfMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "new.txt")
	rt, err := New(Config{
		Out:  output.New(output.Options{Out: io.Discard, Err: io.Discard}),
		Mode: Offline, SessionID: "CREATE00001", File: path, Language: "text",
		CreateIfMissing: true, MaxBytes: 1 << 20, LineEndings: "auto",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.prepareFile(); err != nil {
		t.Fatal(err)
	}
	defer rt.bridge.Close()
	if info, err := os.Stat(path); err != nil || info.Size() != 0 {
		t.Fatalf("created file = %+v err=%v", info, err)
	}
}

func TestLANLeaseClampAndDowngrade(t *testing.T) {
	// Online LAN mode clamps the TTL to the plan's lease hours.
	var buf bytes.Buffer
	out := output.New(output.Options{Out: &buf, Err: &buf})
	rt, err := New(Config{
		Out: out, Ident: testIdentity(t), ConfigDir: t.TempDir(), Mode: LAN,
		SessionID: "LEASEHOURS01", File: "", Language: "text", Role: relay.RoleEditor,
		Serve: true, Listen: "127.0.0.1", Port: 0, Pin: "4821", MaxPeers: 4,
		TTL: 5 * time.Hour, LeaseHours: 4, Leases: &relay.LeaseVerifier{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.startRelay(); err != nil {
		t.Fatal(err)
	}
	rt.stopAll()
	if rt.cfg.TTL != 4*time.Hour {
		t.Fatalf("TTL = %s, want 4h", rt.cfg.TTL)
	}

	// Without verification keys, LAN mode falls back to host authority.
	rt2, err := New(Config{
		Out:   output.New(output.Options{Out: io.Discard, Err: io.Discard}),
		Ident: testIdentity(t), ConfigDir: t.TempDir(), Mode: LAN,
		SessionID: "LEASEFALLBK1", Language: "text", Role: relay.RoleEditor,
		Serve: true, Listen: "127.0.0.1", Port: 0, Pin: "4822", MaxPeers: 4,
		TTL: 30 * time.Second, LeaseHours: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt2.startRelay(); err != nil {
		t.Fatal(err)
	}
	if rt2.cfg.Mode != Offline {
		t.Fatalf("mode = %q, want offline", rt2.cfg.Mode)
	}
	if info := rt2.relay.Info(); info.Authority != "host" {
		t.Fatalf("authority = %q", info.Authority)
	}
	rt2.stopAll()
}

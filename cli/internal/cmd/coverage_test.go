package cmd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/control"
	"github.com/thesubh213/codypaste/cli/internal/discovery"
	"github.com/thesubh213/codypaste/cli/internal/document"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
	"github.com/thesubh213/codypaste/cli/internal/update"
)

func TestWatchHostInProcess(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	t.Setenv("CODYPASTE_SERVE_LISTEN", "127.0.0.1")
	t.Setenv("CODYPASTE_SERVE_PORT", strconv.Itoa(freePort(t)))
	dir := tempDir(t)
	root := filepath.Join(dir, "watch-root")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	aPath := filepath.Join(root, "a.txt")
	bPath := filepath.Join(root, "b.txt")
	if err := os.WriteFile(aPath, []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	g.Out = output.New(output.Options{JSON: true, Out: io.Discard, Err: io.Discard})
	g.JSON = true
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- runWatchHost(ctx, g, []string{aPath, bPath}, root) }()

	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	var active store.Active
	waitFor(t, 5*time.Second, "watch control endpoint", func() bool {
		acts, _ := st.ListActive()
		if len(acts) == 1 && acts[0].ControlURL != "" {
			active = acts[0]
			return true
		}
		return false
	})
	cc := client.NewControlClient(active.ControlURL, active.ControlToken)
	status, err := cc.Status(context.Background())
	if err != nil || status.URL == "" || status.Pin == "" {
		t.Fatalf("watch status = %+v err=%v", status, err)
	}
	rc, err := client.NewRelayClient(status.URL, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The room PIN authorizes full relay-info metadata.
	rc.Pin = status.Pin
	info, err := rc.Info(context.Background())
	if err != nil || len(info.Docs) != 2 {
		t.Fatalf("watch relay info = %+v err=%v", info, err)
	}
	docID := ""
	for _, d := range info.Docs {
		if d.Name == "a.txt" {
			docID = d.ID
		}
	}
	if docID == "" {
		t.Fatalf("no a.txt doc in %+v", info.Docs)
	}
	id, err := identity.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	joined, err := rc.Join(context.Background(), status.Pin, "watch-peer", id)
	if err != nil {
		t.Fatalf("watch peer join: %v", err)
	}
	replica := document.New("")
	peer := client.New(client.Target{URL: status.URL, DocID: docID, Token: joined.Token, Name: "watch-peer", Identity: id})
	peer.SetSink(replica)
	runCtx, runCancel := context.WithCancel(context.Background())
	defer runCancel()
	go func() { _ = peer.Run(runCtx) }()
	waitCtx, waitCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer waitCancel()
	if !peer.WaitSynced(waitCtx, 10*time.Second) {
		t.Fatal("watch peer did not sync")
	}
	waitFor(t, 5*time.Second, "watch peer initial content", func() bool {
		return replica.Text() == "a\n"
	})
	if err := os.WriteFile(aPath, []byte("a\nhost\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "host edit to reach the watch peer", func() bool {
		return replica.Text() == "a\nhost\n"
	})
	update, err := replica.ApplyDiff("a\nhost\n", "a\nhost\npeer\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := peer.SendLocalUpdate(update); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 5*time.Second, "watch peer edit to reach the bound file", func() bool {
		raw, _ := os.ReadFile(aPath)
		return string(raw) == "a\nhost\npeer\n"
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("watch host returned %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("watch host did not stop")
	}
}

func TestServeAndRelayCommandsTTL(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	file := filepath.Join(dir, "serve.txt")
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	g.Timeout = 10 * time.Second
	g.Out = output.New(output.Options{Out: io.Discard, Err: io.Discard})
	serve := newServeCmd(g)
	serve.SilenceUsage = true
	serve.SilenceErrors = true
	serve.SetArgs([]string{file, "--offline", "--pin", "4821", "--listen", "127.0.0.1",
		"--port", strconv.Itoa(freePort(t)), "--ttl", "1s"})
	done := make(chan error, 1)
	go func() { done <- serve.Execute() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not auto-stop")
	}

	g2 := globalsAt(dir)
	g2.Timeout = 10 * time.Second
	g2.Out = output.New(output.Options{Out: io.Discard, Err: io.Discard})
	relayCmd := newRelayCmd(g2)
	relayCmd.SilenceUsage = true
	relayCmd.SilenceErrors = true
	relayCmd.SetArgs([]string{"--offline", "--pin", "4822", "--listen", "127.0.0.1",
		"--port", strconv.Itoa(freePort(t)), "--ttl", "1s"})
	go func() { done <- relayCmd.Execute() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("relay: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("relay did not auto-stop")
	}
}

func TestConnectAndJoinCommandsAgainstRelay(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	hostPath := filepath.Join(dir, "host.txt")
	if err := os.WriteFile(hostPath, []byte("remote\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	hostBridge := syncfile.New(syncfile.Options{Path: hostPath})
	if err := hostBridge.Open(); err != nil {
		t.Fatal(err)
	}
	defer hostBridge.Close()
	relayID, err := identity.LoadOrCreate(tempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := relay.New(relay.Config{
		Mode: relay.ModeOffline, SessionID: "CONNECTCMD01", HostName: "host",
		Docs:     []relay.DocConfig{{ID: "d1", Name: "host.txt", Language: "text", Bridge: hostBridge}},
		Bind:     "127.0.0.1",
		Pin:      "4821",
		MaxPeers: 4,
		TTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(relayID)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	local := filepath.Join(dir, "local.txt")
	if err := os.WriteFile(local, []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	g.Timeout = 10 * time.Second
	g.Out = output.New(output.Options{JSON: true, Out: io.Discard, Err: io.Discard})
	g.JSON = true
	connect := newConnectCmd(g)
	connect.SilenceUsage = true
	connect.SilenceErrors = true
	connect.SetArgs([]string{"--join", srv.URL(), "--pin", "4821", "--file", local,
		"--once", "--take-remote"})
	if err := connect.Execute(); err != nil {
		t.Fatalf("connect join: %v", err)
	}
	raw, err := os.ReadFile(local)
	if err != nil || string(raw) != "remote\n" {
		t.Fatalf("connect join file = %q err=%v", raw, err)
	}

	g2 := globalsAt(dir)
	g2.Timeout = 10 * time.Second
	g2.Out = output.New(output.Options{JSON: true, Out: io.Discard, Err: io.Discard})
	g2.JSON = true
	join := newJoinCmd(g2)
	join.SilenceUsage = true
	join.SilenceErrors = true
	join.SetArgs([]string{srv.URL(), "--pin", "4821", "--once"})
	if err := join.Execute(); err != nil {
		t.Fatalf("join display: %v", err)
	}
}

// TestShortCodeJoinAndDiscover exercises the whole ease-of-access path: a
// host's code is written to the local index, `discover` lists it, and `join`
// resolves the grouped code without ever printing an IP.
func TestShortCodeJoinAndDiscover(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	t.Setenv("CODYPASTE_NO_UPDATE", "1")
	t.Setenv("CODYPASTE_LANG", "en")
	relayID, err := identity.LoadOrCreate(tempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := relay.New(relay.Config{
		Mode: relay.ModeOffline, SessionID: "SHORTCMD001", HostName: "short-host", ShortID: "T3STC0",
		Docs:     []relay.DocConfig{{ID: "d1", Name: "s.txt", Language: "text", Initial: "remote\n"}},
		Bind:     "127.0.0.1",
		Pin:      "4821",
		MaxPeers: 4,
		TTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(relayID)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	dir := tempDir(t)
	ix := discovery.NewIndex(dir)
	if err := ix.Put(discovery.Record{
		ShortID: "T3STC0", SessionID: "SHORTCMD001", Name: "short-host",
		URL: srv.URL(), Mode: "offline", File: "s.txt", PinRequired: true,
		ExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}

	g := globalsAt(dir)
	out, err := captureRoot(t, g, "discover", "--no-mdns", "--json")
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if !strings.Contains(out, `"shortId":"T3STC0"`) || !strings.Contains(out, `"count":1`) {
		t.Fatalf("discover output = %q", out)
	}

	g = globalsAt(dir)
	g.Timeout = 10 * time.Second
	g.Out = output.New(output.Options{JSON: true, Out: io.Discard, Err: io.Discard})
	g.JSON = true
	join := newJoinCmd(g)
	join.SilenceUsage = true
	join.SilenceErrors = true
	join.SetArgs([]string{"T3S-TC0", "--pin", "4821", "--once"})
	if err := join.Execute(); err != nil {
		t.Fatalf("join by short code: %v", err)
	}
}

func TestDevicePairingCommandFlow(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	relayID, err := identity.LoadOrCreate(tempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	srv, err := relay.New(relay.Config{
		Mode: relay.ModeOffline, SessionID: "DEVICECMD001", HostName: "host",
		Docs:     []relay.DocConfig{{ID: "d1", Name: "d.txt", Language: "text", Initial: "x"}},
		Bind:     "127.0.0.1",
		Pin:      "4821",
		MaxPeers: 4,
		TTL:      30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(relayID)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = srv.Stop() }()

	dir := tempDir(t)
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "device", "add", "host", "--host", srv.URL(), "--code", "4821", "--save", "--json")
	if err != nil || !strings.Contains(out, `"event":"device_added"`) {
		t.Fatalf("device add: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "device", "list", "--json")
	if err != nil || !strings.Contains(out, `"name":"host"`) {
		t.Fatalf("device list: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "device", "ping", "host", "--json")
	if err != nil || !strings.Contains(out, `"event":"device_ping"`) {
		t.Fatalf("device ping: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	if _, err := captureRoot(t, g, "device", "rename", "host", "host2", "--json"); err != nil {
		t.Fatalf("device rename: %v", err)
	}
	g = globalsAt(dir)
	if _, err := captureRoot(t, g, "device", "remove", "host2", "--json"); err != nil {
		t.Fatalf("device remove: %v", err)
	}

	token, _ := srv.NewPairToken()
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "device", "pair", "--token", srv.URL()+"#"+token, "--name", "paired", "--json")
	if err != nil || !strings.Contains(out, `"event":"device_paired"`) {
		t.Fatalf("device pair: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "device", "list", "--json")
	if err != nil || !strings.Contains(out, `"name":"paired"`) {
		t.Fatalf("device list after pair: %q err=%v", out, err)
	}
}

func TestStatusWatchRender(t *testing.T) {
	var buf strings.Builder
	out := output.New(output.Options{Out: &buf, Err: io.Discard})
	out.TTY = true
	out.NoColor = false
	g := globalsAt(tempDir(t))
	g.Out = out
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := runStatusWatch(ctx, g, false); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"\x1b[?25l", "\x1b[H", "plan free", "\x1b[?25h"} {
		if !strings.Contains(buf.String(), want) {
			t.Fatalf("watch output lacks %q: %q", want, buf.String())
		}
	}

	var jsonBuf strings.Builder
	outJSON := output.New(output.Options{JSON: true, Out: &jsonBuf, Err: io.Discard})
	g2 := globalsAt(tempDir(t))
	g2.Out = outJSON
	g2.JSON = true
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	if err := runStatusWatch(ctx2, g2, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(jsonBuf.String(), `"event":"status"`) {
		t.Fatalf("JSON watch = %q", jsonBuf.String())
	}

	var plain strings.Builder
	outPlain := output.New(output.Options{Out: &plain, Err: io.Discard})
	outPlain.TTY = true
	outPlain.NoColor = true
	g3 := globalsAt(tempDir(t))
	g3.Out = outPlain
	ctx3, cancel3 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel3()
	if err := runStatusWatch(ctx3, g3, false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plain.String(), "plan free") || strings.Contains(plain.String(), "\x1b[?25l") {
		t.Fatalf("no-ANSI watch = %q", plain.String())
	}
}

func TestExecuteExitCodes(t *testing.T) {
	t.Setenv("CODYPASTE_CONFIG", filepath.Join(tempDir(t), "config.toml"))
	f, err := os.CreateTemp(tempDir(t), "stdout-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	oldArgs, oldStdout := os.Args, os.Stdout
	defer func() { os.Args, os.Stdout = oldArgs, oldStdout }()
	os.Stdout = f
	cases := []struct {
		args []string
		want int
	}{
		{[]string{"codypaste", "version"}, 0},
		{[]string{"codypaste", "frobnicate"}, 2},
		{[]string{"codypaste", "join"}, 2},
		{[]string{"codypaste", "version", "--bogus"}, 2},
	}
	for _, c := range cases {
		os.Args = c.args
		if got := Execute(); got != c.want {
			t.Fatalf("%v -> %d, want %d", c.args, got, c.want)
		}
	}
}

func TestMaybeCheckUpdate(t *testing.T) {
	feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "9.9.9"})
	}))
	defer feed.Close()
	t.Setenv(update.BaseEnv, feed.URL)
	t.Setenv(update.NoUpdateEnv, "")

	var buf strings.Builder
	out := output.New(output.Options{Out: &buf, Err: &buf})
	out.TTY = true
	out.NoColor = false
	dir := tempDir(t)
	g := globalsAt(dir)
	g.Out = out
	maybeCheckUpdate(g, "status")
	if !strings.Contains(buf.String(), "a newer codypaste is available: 9.9.9") {
		t.Fatalf("update notice = %q", buf.String())
	}
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.File.Update.LastVersion != "9.9.9" || cfg.File.Update.LastCheck == "" {
		t.Fatalf("update state = %+v", cfg.File.Update)
	}
	// A second call within the day is throttled.
	buf.Reset()
	maybeCheckUpdate(g, "status")
	if buf.Len() != 0 {
		t.Fatalf("update check was not throttled: %q", buf.String())
	}
	// Skip switches: --no-update-check, JSON, and long-lived commands.
	for _, setup := range []func(*Globals){
		func(g *Globals) { g.noUpdate = true },
		func(g *Globals) { g.JSON = true },
	} {
		var skip strings.Builder
		g2 := globalsAt(tempDir(t))
		g2.Out = output.New(output.Options{Out: &skip, Err: io.Discard})
		g2.Out.TTY = true
		g2.Out.NoColor = false
		setup(g2)
		maybeCheckUpdate(g2, "status")
		if skip.Len() != 0 {
			t.Fatalf("skipped update check still wrote: %q", skip.String())
		}
	}
	var skip strings.Builder
	g3 := globalsAt(tempDir(t))
	g3.Out = output.New(output.Options{Out: &skip, Err: io.Discard})
	g3.Out.TTY = true
	g3.Out.NoColor = false
	maybeCheckUpdate(g3, "serve")
	if skip.Len() != 0 {
		t.Fatalf("serve update check still wrote: %q", skip.String())
	}
}

func TestCheckServeLimit(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	g := globalsAt(tempDir(t))
	g.Out = output.New(output.Options{Out: io.Discard, Err: io.Discard})
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	ctrl, err := control.Start(control.Handler{
		Status: func() control.Status { return control.Status{SessionID: "HOST1", Mode: "offline"} },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	if err := st.RegisterActive(store.Active{
		ID: "A1", SessionID: "HOST1", ControlURL: ctrl.URL(), ControlToken: ctrl.Token(),
		Mode: "offline",
	}); err != nil {
		t.Fatal(err)
	}
	if err := checkServeLimit(g); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected exit 9, got %v", err)
	}
	_ = st.UnregisterActive("A1")
	if err := checkServeLimit(g); err != nil {
		t.Fatalf("empty active set should allow serving: %v", err)
	}
}

func TestCommandHelpers(t *testing.T) {
	if hostname() == "" || versionString() == "" {
		t.Fatal("hostname/version helpers returned empty")
	}
	if syncLabel("DIRTY") != "DIRTY (held)" || syncLabel("display") != "STREAMING" || syncLabel("weird") != "WEIRD" {
		t.Fatal("syncLabel mapping")
	}
	extensions := map[string]string{
		"a.tsx": "typescript", "a.mjs": "javascript", "a.c": "c", "a.hpp": "cpp",
		"a.cs": "csharp", "a.swift": "swift", "a.kt": "kotlin", "a.scala": "scala",
		"a.sh": "shell", "a.sql": "sql", "a.html": "html", "a.cc": "cpp",
		"a.css": "css", "a.scss": "scss", "a.json": "json", "a.yml": "yaml",
		"a.toml": "toml", "a.xml": "xml", "a.md": "markdown", "a.unknown": "text",
	}
	for path, want := range extensions {
		if got := detectLanguage(path); got != want {
			t.Fatalf("detectLanguage(%s) = %s", path, got)
		}
	}
	for alias, want := range map[string]string{
		"ts": "typescript", "js": "javascript", "py": "python", "golang": "go",
		"rs": "rust", "c++": "cpp", "sh": "shell", "bash": "shell", "zsh": "shell",
		"md": "markdown", "yml": "yaml", "TS": "typescript", "pwsh": "powershell",
		"ps1": "powershell", "bat": "batch", "docker": "dockerfile",
		"make": "makefile", "c#": "csharp", "tex": "latex", "asm": "assembly",
	} {
		if got, err := normalizeLanguage(alias); err != nil || got != want {
			t.Fatalf("normalizeLanguage(%s) = %q err=%v", alias, got, err)
		}
	}
	if _, err := normalizeLanguage("cobol"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("unsupported language: %v", err)
	}
	if p := expandPath("relative.txt"); !filepath.IsAbs(p) {
		t.Fatalf("expandPath relative = %q", p)
	}
	if p := expandPath("~/file.txt"); strings.HasPrefix(p, "~") {
		t.Fatalf("expandPath tilde = %q", p)
	}
	g := &Globals{configPath: filepath.Join(tempDir(t), "config.toml")}
	if dir, err := configDirPath(g); err != nil || dir != filepath.Dir(g.configPath) {
		t.Fatalf("configDirPath = %q err=%v", dir, err)
	}
	t.Setenv("CODYPASTE_TELEMETRY", "sentinel")
	applyTelemetry(&Globals{telemetry: "off"})
	if os.Getenv("CODYPASTE_TELEMETRY") != "off" {
		t.Fatal("telemetry off not applied")
	}
	applyTelemetry(&Globals{telemetry: "on"})
	if os.Getenv("CODYPASTE_TELEMETRY") != "on" {
		t.Fatal("telemetry on not applied")
	}
	os.Setenv("CODYPASTE_TELEMETRY", "sentinel")
	applyTelemetry(&Globals{})
	if os.Getenv("CODYPASTE_TELEMETRY") != "sentinel" {
		t.Fatal("empty telemetry flag should not change the env")
	}

	f, err := os.CreateTemp(tempDir(t), "line-*")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString("hello\r\nworld"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	var lineBuf []byte
	if line, err := readLine(f, &lineBuf); err != nil || line != "hello" {
		t.Fatalf("readLine 1 = %q err=%v", line, err)
	}
	if line, err := readLine(f, &lineBuf); err != nil || line != "world" {
		t.Fatalf("readLine 2 = %q err=%v", line, err)
	}
	if outputIsTerminal(f) || isTerminalFile(f) {
		t.Fatal("a regular file is not a terminal")
	}

	for _, lang := range []string{"go", "python", "javascript", "text", "typescript", "shell", "ruby", "php", "java"} {
		_, _, _ = interpreterFor(lang, "file")
	}
	for _, lang := range []string{"rust", "c", "cpp", "cobol"} {
		if _, _, err := interpreterFor(lang, "file"); exitcode.CodeOf(err) != exitcode.Constraint {
			t.Fatalf("%s should be a constraint error, got %v", lang, err)
		}
	}
}

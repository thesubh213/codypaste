package cmd

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/entitlements"
)

// buildCLI compiles the real binary once for the end-to-end test.
func buildCLI(t *testing.T) string {
	t.Helper()
	name := "codypaste-test"
	if os.PathSeparator == '\\' {
		name += ".exe"
	}
	bin := filepath.Join(tempDir(t), name)
	cmd := exec.Command("go", "build", "-trimpath", "-o", bin, ".")
	cmd.Dir = filepath.Join("..", "..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build failed: %v\n%s", err, out)
	}
	return bin
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// cliResult is one finished child command.
type cliResult struct {
	stdout, stderr string
	code           int
}

func runCLI(t *testing.T, bin string, env []string, dir string, timeout time.Duration, args ...string) cliResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	res := cliResult{stdout: stdout.String(), stderr: stderr.String()}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			res.code = ee.ExitCode()
		} else if ctx.Err() != nil {
			t.Fatalf("%v timed out: %s", args, res.stderr)
		} else {
			t.Fatalf("%v could not run: %v", args, err)
		}
	}
	return res
}

// waitFor polls a condition for up to timeout.
func waitFor(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func readFileString(t *testing.T, path string) string {
	t.Helper()
	var lastErr error
	for i := 0; i < 60; i++ {
		raw, err := os.ReadFile(path)
		if err == nil {
			return string(raw)
		}
		lastErr = err
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("read %s: %v", path, lastErr)
	return ""
}

// TestOfflineEndToEnd drives the real binary through the full offline topology:
// serve, pair, one-shot and live sync in both directions, history, restore,
// gating, local execution, diagnostics, and clean shutdown.
func TestOfflineEndToEnd(t *testing.T) {
	if testing.Short() {
		t.Skip("end-to-end test builds and runs the binary")
	}
	bin := buildCLI(t)
	dir := tempDir(t)
	cfgPath := filepath.Join(dir, "config.toml")
	env := append(os.Environ(),
		"CODYPASTE_CONFIG="+cfgPath,
		"CODYPASTE_NO_UPDATE=1",
		"CODYPASTE_NO_KEYCHAIN=1",
		"CODYPASTE_TELEMETRY=off",
		"NO_COLOR=1",
	)
	hostFile := filepath.Join(dir, "host.txt")
	peerFile := filepath.Join(dir, "peer.txt")
	conflictFile := filepath.Join(dir, "conflict.txt")
	localWinFile := filepath.Join(dir, "local-win.txt")
	for path, content := range map[string]string{
		hostFile:     "alpha\nbeta\n",
		peerFile:     "peer only\n",
		conflictFile: "keep me\n",
		localWinFile: "local wins\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-flight refusals that need no running session.
	big := filepath.Join(dir, "big.txt")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), 2*1024*1024+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runCLI(t, bin, env, dir, 20*time.Second, "connect", big, "--offline"); res.code != 7 {
		t.Fatalf("2MB boundary: code=%d stderr=%s", res.code, res.stderr)
	}
	binaryFile := filepath.Join(dir, "binary.dat")
	if err := os.WriteFile(binaryFile, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runCLI(t, bin, env, dir, 20*time.Second, "serve", binaryFile, "--offline"); res.code != 7 {
		t.Fatalf("binary file: code=%d stderr=%s", res.code, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 20*time.Second, "serve", hostFile, "--offline", "--pin", "12"); res.code != 2 {
		t.Fatalf("short pin: code=%d stderr=%s", res.code, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 20*time.Second, "serve", hostFile, "--offline", "--ttl", "9h"); res.code != 2 {
		t.Fatalf("ttl cap: code=%d stderr=%s", res.code, res.stderr)
	}
	publicPort := freePort(t)
	if res := runCLI(t, bin, env, dir, 20*time.Second, "serve", hostFile, "--offline", "--listen", "0.0.0.0", "--port", strconv.Itoa(publicPort)); res.code != 5 {
		t.Fatalf("public bind: code=%d stderr=%s", res.code, res.stderr)
	}
	for _, args := range [][]string{
		{"frobnicate"},
		{"version", "--bogus"},
		{"join"},
	} {
		if res := runCLI(t, bin, env, dir, 20*time.Second, args...); res.code != 2 {
			t.Fatalf("%v: code=%d stderr=%s", args, res.code, res.stderr)
		}
	}

	// Start the offline relay host.
	port := freePort(t)
	serve := exec.Command(bin, "serve", hostFile, "--offline", "--pin", "4821", "--listen", "127.0.0.1", "--port", strconv.Itoa(port), "--json")
	serve.Env = env
	serve.Dir = dir
	stdout, err := serve.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := serve.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := serve.Start(); err != nil {
		t.Fatal(err)
	}
	var serveExit error
	serveDone := make(chan struct{})
	go func() {
		serveExit = serve.Wait()
		close(serveDone)
	}()
	defer func() {
		if serve.Process != nil {
			_ = serve.Process.Kill()
		}
		select {
		case <-serveDone:
		case <-time.After(3 * time.Second):
		}
	}()

	var logMu sync.Mutex
	var logs bytes.Buffer
	events := make(chan map[string]any, 64)
	go drainLines(stdout, &logMu, &logs, events)
	go drainLines(stderr, &logMu, &logs, nil)

	var session map[string]any
	select {
	case session = <-events:
		if session["event"] != "session" {
			t.Fatalf("first event = %v (logs %s)", session, logs.String())
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("relay never announced its session; logs=%s", logs.String())
	}
	url, _ := session["url"].(string)
	sessionID, _ := session["sessionId"].(string)
	if url == "" || sessionID == "" || session["pin"] != "4821" {
		t.Fatalf("session event = %v", session)
	}

	// Status sees the running session.
	status := runCLI(t, bin, env, dir, 30*time.Second, "status", "--json")
	if status.code != 0 || !strings.Contains(status.stdout, sessionID) {
		t.Fatalf("status: code=%d out=%s err=%s", status.code, status.stdout, status.stderr)
	}

	// Pair, then join through the paired device and take the remote content.
	pair := runCLI(t, bin, env, dir, 30*time.Second, "device", "add", "host", "--host", url, "--code", "4821", "--save", "--json")
	if pair.code != 0 || !strings.Contains(pair.stdout, `"event":"device_added"`) {
		t.Fatalf("device add: code=%d out=%s err=%s", pair.code, pair.stdout, pair.stderr)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", peerFile, "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("connect once: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, peerFile); got != "alpha\nbeta\n" {
		t.Fatalf("peer content = %q", got)
	}

	// A join conflict without a TTY must exit 5 and leave local bytes intact.
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", conflictFile, "--once", "--json"); res.code != 5 {
		t.Fatalf("conflict: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, conflictFile); got != "keep me\n" {
		t.Fatalf("conflict overwrote the file: %q", got)
	}

	// Local wins publishes the local file to the host.
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", localWinFile, "--once", "--take-local", "--json"); res.code != 0 {
		t.Fatalf("take-local: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	waitFor(t, 10*time.Second, "host to receive the local-wins content", func() bool {
		return readFileString(t, hostFile) == "local wins\n"
	})

	// Read-only and no-write bindings never overwrite the local file, and
	// --watch=false is an alias for --once.
	roFile := filepath.Join(dir, "readonly-peer.txt")
	nwFile := filepath.Join(dir, "nowrite-peer.txt")
	wfFile := filepath.Join(dir, "watchflag-peer.txt")
	for path, content := range map[string]string{
		roFile: "keep ro\n", nwFile: "keep nw\n", wfFile: "watch flag\n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", roFile,
		"--read-only", "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("read-only: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, roFile); got != "keep ro\n" {
		t.Fatalf("read-only binding wrote the file: %q", got)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", nwFile,
		"--no-write", "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("no-write: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, nwFile); got != "keep nw\n" {
		t.Fatalf("no-write binding wrote the file: %q", got)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", wfFile,
		"--take-remote", "--watch=false", "--json"); res.code != 0 {
		t.Fatalf("--watch=false: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, wfFile); got != "local wins\n" {
		t.Fatalf("--watch=false binding content = %q", got)
	}

	// --format json is the same stream as --json, and hold never writes.
	formatFile := filepath.Join(dir, "format-peer.txt")
	holdFile := filepath.Join(dir, "hold-peer.txt")
	if err := os.WriteFile(formatFile, []byte("stale format\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(holdFile, []byte("hold me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	formatRes := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", formatFile,
		"--once", "--take-remote", "--format", "json")
	if formatRes.code != 0 || !strings.Contains(formatRes.stdout, `"event":"session"`) || !strings.Contains(formatRes.stdout, `"event":"done"`) {
		t.Fatalf("--format json: code=%d out=%s err=%s", formatRes.code, formatRes.stdout, formatRes.stderr)
	}
	if got := readFileString(t, formatFile); got != "local wins\n" {
		t.Fatalf("format peer content = %q", got)
	}
	holdRes := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "host", "--file", holdFile,
		"--once", "--conflict", "hold", "--json")
	if holdRes.code != 5 {
		t.Fatalf("hold conflict: code=%d out=%s err=%s", holdRes.code, holdRes.stdout, holdRes.stderr)
	}
	if got := readFileString(t, holdFile); got != "hold me\n" {
		t.Fatalf("hold conflict wrote the file: %q", got)
	}

	// Live peer: host edits flow down, peer edits flow back.
	peer := exec.Command(bin, "connect", "--device", "host", "--file", peerFile, "--take-remote", "--json")
	peer.Env = env
	peer.Dir = dir
	var peerLog lockedBuffer
	peer.Stdout = &peerLog
	peer.Stderr = &peerLog
	if err := peer.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if peer.Process != nil {
			_ = peer.Process.Kill()
		}
		_ = peer.Wait()
	}()
	waitFor(t, 15*time.Second, "peer to receive host content", func() bool {
		return readFileString(t, peerFile) == "local wins\n"
	})
	if err := os.WriteFile(hostFile, []byte("local wins\nhost edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "host edit to reach the peer", func() bool {
		return readFileString(t, peerFile) == "local wins\nhost edit\n"
	})
	if err := os.WriteFile(peerFile, []byte("local wins\nhost edit\npeer edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "peer edit to reach the host", func() bool {
		return readFileString(t, hostFile) == "local wins\nhost edit\npeer edit\n"
	})

	// Collaboration + history commands.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "chat", "hello room", "--json"); res.code != 0 || !strings.Contains(res.stdout, `"sent":true`) {
		t.Fatalf("chat: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "members", "--json"); res.code != 0 || !strings.Contains(res.stdout, `"peers"`) {
		t.Fatalf("members: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	snap := runCLI(t, bin, env, dir, 30*time.Second, "snapshot", "e2e", "--json")
	if snap.code != 0 || !strings.Contains(snap.stdout, `"event":"snapshot"`) {
		t.Fatalf("snapshot: code=%d out=%s err=%s", snap.code, snap.stdout, snap.stderr)
	}
	var snapPayload map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(snap.stdout)), &snapPayload); err != nil {
		t.Fatalf("snapshot JSON: %v", err)
	}
	snapID, _ := snapPayload["id"].(string)
	if snapID == "" {
		t.Fatalf("no snapshot id in %s", snap.stdout)
	}
	history := runCLI(t, bin, env, dir, 30*time.Second, "history", "--json")
	if history.code != 0 || !strings.Contains(history.stdout, "e2e") {
		t.Fatalf("history: code=%d out=%s err=%s", history.code, history.stdout, history.stderr)
	}

	// Premium gating: free diff fails closed, a signed lease unlocks Pro.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "diff", "--json"); res.code != 9 || !strings.Contains(res.stdout, `"premium":true`) {
		t.Fatalf("free diff: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	env = append(env, writePlanForDir(t, dir)...)
	if res := runCLI(t, bin, env, dir, 30*time.Second, "diff", "--json"); res.code != 0 || !strings.Contains(res.stdout, `"event":"diff"`) {
		t.Fatalf("pro diff: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}

	// Export is never gated; restore writes through the live session.
	exportPath := filepath.Join(dir, "export.json")
	if res := runCLI(t, bin, env, dir, 30*time.Second, "export", exportPath, "--json"); res.code != 0 {
		t.Fatalf("export: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if info, err := os.Stat(exportPath); err != nil || info.Size() == 0 {
		t.Fatalf("export file missing: %v", err)
	}
	if err := os.WriteFile(hostFile, []byte("diverged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "divergence to reach the peer", func() bool {
		return readFileString(t, peerFile) == "diverged\n"
	})
	if res := runCLI(t, bin, env, dir, 30*time.Second, "restore", snapID, "--yes", "--json"); res.code != 0 {
		t.Fatalf("restore: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	waitFor(t, 10*time.Second, "restore to reach the peer", func() bool {
		return readFileString(t, peerFile) == "local wins\nhost edit\npeer edit\n"
	})

	// Local execution streams NDJSON when --json is set.
	goFile := filepath.Join(dir, "hello.go")
	if err := os.WriteFile(goFile, []byte("package main\n\nimport \"fmt\"\n\nfunc main() { fmt.Println(\"e2e run\") }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runCLI(t, bin, env, dir, 120*time.Second, "run", goFile, "--json"); res.code != 0 || !strings.Contains(res.stdout, "e2e run") {
		t.Fatalf("run: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	waitFor(t, 10*time.Second, "run output to reach the LAN peer", func() bool {
		return strings.Contains(peerLog.String(), "e2e run")
	})

	// Diagnostics and anonymous publish.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "doctor", "--json", "--fs", hostFile); res.code != 0 || !strings.Contains(res.stdout, `"ok":true`) {
		t.Fatalf("doctor: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "publish"); res.code != 3 {
		t.Fatalf("publish anonymous: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}

	// Display-only join of the same relay.
	if res := runCLI(t, bin, env, dir, 40*time.Second, "join", url, "--pin", "4821", "--once", "--json"); res.code != 0 {
		t.Fatalf("join display: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}

	// Leave stops the host cleanly. The relay's "session ended" control frame
	// then makes the live peer exit on its own, which status must reflect.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "leave", "--json"); res.code != 0 {
		t.Fatalf("leave host: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	select {
	case <-serveDone:
		if serveExit != nil {
			if ee, ok := serveExit.(*exec.ExitError); !ok || ee.ExitCode() != 0 {
				t.Fatalf("host exited with %v", serveExit)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("host did not exit after leave")
	}
	waitFor(t, 15*time.Second, "peer to exit after the session ended", func() bool {
		res := runCLI(t, bin, env, dir, 30*time.Second, "status", "--json")
		return res.code == 0 && strings.Contains(res.stdout, `"running":[]`)
	})

	runWatchScenario(t, bin, env, dir)
	runRelayTTLScenario(t, bin, env, dir)
	runSpillScenario(t, bin, env, dir)
	runTLSHostScenario(t, bin, env, dir)
	runPairTokenScenario(t, bin, env, dir)
}

// runSpillScenario kills a host and proves the file-keyed spill log lets a
// fresh serve process recover and keep serving the same content.
func runSpillScenario(t *testing.T, bin string, env []string, dir string) {
	t.Helper()
	file := filepath.Join(dir, "spill.txt")
	spillDir := filepath.Join(dir, "spill")
	if err := os.WriteFile(file, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	host := startChildHost(t, bin, env, dir, "serve", file, "--offline", "--pin", "6789",
		"--spill", spillDir, "--listen", "127.0.0.1", "--port", strconv.Itoa(port), "--json")
	host.waitEvent(t, "session", 20*time.Second)

	spillSize := func() int64 {
		matches, _ := filepath.Glob(filepath.Join(spillDir, "*.yjs"))
		if len(matches) == 0 {
			return 0
		}
		info, err := os.Stat(matches[0])
		if err != nil {
			return 0
		}
		return info.Size()
	}
	baseSize := spillSize()
	if baseSize == 0 {
		t.Fatal("the spill log was not seeded with a base snapshot")
	}
	if err := os.WriteFile(file, []byte("v1\nsurvives crash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 10*time.Second, "the edit to reach the spill log", func() bool {
		return spillSize() > baseSize
	})

	// kill -9, not a graceful leave.
	if err := host.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = host.waitExit(t, 10*time.Second)

	// Restart the same binding with the same spill directory.
	port2 := freePort(t)
	host2 := startChildHost(t, bin, env, dir, "serve", file, "--offline",
		"--spill", spillDir, "--listen", "127.0.0.1", "--port", strconv.Itoa(port2), "--json")
	ev := host2.waitEvent(t, "session", 20*time.Second)
	url, _ := ev["url"].(string)
	pin, _ := ev["pin"].(string)
	if url == "" || pin == "" {
		t.Fatalf("recovered session event = %v", ev)
	}
	if got := readFileString(t, file); got != "v1\nsurvives crash\n" {
		t.Fatalf("recovery changed the file: %q", got)
	}
	// A new peer still converges on the recovered content.
	peerFile := filepath.Join(dir, "spill-peer.txt")
	if err := os.WriteFile(peerFile, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "device", "add", "spillhost", "--host", url, "--code", pin, "--save", "--json"); res.code != 0 {
		t.Fatalf("spill device add: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "spillhost", "--file", peerFile, "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("spill connect: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, peerFile); got != "v1\nsurvives crash\n" {
		t.Fatalf("spill peer content = %q", got)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "leave", "--json"); res.code != 0 {
		t.Fatalf("spill leave: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if err := host2.waitExit(t, 10*time.Second); err != nil {
		t.Fatalf("spill host exit: %v", err)
	}
}

// runWatchScenario binds a recursive multi-file glob (Pro) and stops it.
func runWatchScenario(t *testing.T, bin string, env []string, dir string) {
	t.Helper()
	root := filepath.Join(dir, "watched")
	for _, rel := range []string{"a.txt", "sub/b.txt", "sub/deep/c.txt", "sub/skip.md"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(rel+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	port := freePort(t)
	watchEnv := append(append([]string(nil), env...),
		"CODYPASTE_SERVE_PORT="+strconv.Itoa(port),
		"CODYPASTE_SERVE_LISTEN=127.0.0.1",
	)
	host := startChildHost(t, bin, watchEnv, dir, "watch", "**/*.txt", "--root", root, "--max-files", "10", "--json")
	ev := host.waitEvent(t, "watch", 20*time.Second)
	if files, ok := ev["files"].(float64); !ok || int(files) != 3 {
		t.Fatalf("watch event = %v", ev)
	}
	url, _ := ev["url"].(string)
	pin, _ := ev["pin"].(string)
	docs, _ := ev["docs"].([]any)
	if url == "" || pin == "" || len(docs) != 3 {
		t.Fatalf("watch event lacks url/pin/docs: %v", ev)
	}
	docID := ""
	for _, d := range docs {
		m, _ := d.(map[string]any)
		if name, _ := m["name"].(string); name == "a.txt" {
			docID, _ = m["id"].(string)
		}
	}
	if docID == "" {
		t.Fatalf("watch docs did not include a.txt: %v", docs)
	}

	// A peer binds one document out of the multi-file session and syncs both
	// ways through the watch host's per-file bridges.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "device", "add", "watchhost", "--host", url, "--code", pin, "--save", "--json"); res.code != 0 {
		t.Fatalf("watch device add: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	peerPath := filepath.Join(dir, "watch-peer.txt")
	if err := os.WriteFile(peerPath, []byte("stale\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "watchhost", "--session", docID,
		"--file", peerPath, "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("watch one-shot: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, peerPath); got != "a.txt\n" {
		t.Fatalf("watch peer content = %q", got)
	}
	peer := startChildHost(t, bin, env, dir, "connect", "--device", "watchhost", "--session", docID,
		"--file", peerPath, "--take-remote", "--json")
	peer.waitEvent(t, "session", 15*time.Second)
	waitFor(t, 15*time.Second, "watch host to see the peer", func() bool {
		res := runCLI(t, bin, watchEnv, dir, 30*time.Second, "status", "--json")
		if res.code != 0 {
			return false
		}
		var payload struct {
			Running []struct {
				Peers []json.RawMessage `json:"peers"`
			} `json:"running"`
		}
		if json.Unmarshal([]byte(res.stdout), &payload) != nil {
			return false
		}
		for _, running := range payload.Running {
			if len(running.Peers) >= 2 {
				return true
			}
		}
		return false
	})
	aPath := filepath.Join(root, "a.txt")
	if err := os.WriteFile(aPath, []byte("a.txt\nhost edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "watch host edit to reach the peer", func() bool {
		return readFileString(t, peerPath) == "a.txt\nhost edit\n"
	})
	if err := os.WriteFile(peerPath, []byte("a.txt\nhost edit\npeer edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	waitFor(t, 15*time.Second, "watch peer edit to reach the host file", func() bool {
		return readFileString(t, aPath) == "a.txt\nhost edit\npeer edit\n"
	})

	if res := runCLI(t, bin, watchEnv, dir, 30*time.Second, "leave", "--json"); res.code != 0 {
		t.Fatalf("watch leave: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if err := host.waitExit(t, 10*time.Second); err != nil {
		t.Fatalf("watch exit: %v", err)
	}
	if err := peer.waitExit(t, 10*time.Second); err != nil {
		t.Fatalf("watch peer exit: %v", err)
	}
}

// runRelayTTLScenario starts a relay with no file binding and lets its TTL
// stop it automatically.
func runRelayTTLScenario(t *testing.T, bin string, env []string, dir string) {
	t.Helper()
	port := freePort(t)
	relayEnv := append(append([]string(nil), env...),
		"CODYPASTE_SERVE_PORT="+strconv.Itoa(port),
		"CODYPASTE_SERVE_LISTEN=127.0.0.1",
	)
	host := startChildHost(t, bin, relayEnv, dir, "relay", "--offline", "--ttl", "2s", "--json")
	ev := host.waitEvent(t, "session", 20*time.Second)
	if ev["url"] == nil || ev["pin"] == nil {
		t.Fatalf("relay session event = %v", ev)
	}
	if err := host.waitExit(t, 15*time.Second); err != nil {
		t.Fatalf("relay TTL exit: %v", err)
	}
}

// childHost is a long-running CLI process whose output is retained for
// assertions.
type childHost struct {
	cmd   *exec.Cmd
	done  chan struct{}
	exit  error
	mu    sync.Mutex
	lines []string
}

// lockedBuffer is a goroutine-safe output sink.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func startChildHost(t *testing.T, bin string, env []string, dir string, args ...string) *childHost {
	t.Helper()
	c := &childHost{cmd: exec.Command(bin, args...), done: make(chan struct{})}
	c.cmd.Env = env
	c.cmd.Dir = dir
	stdout, err := c.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := c.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	read := func(r io.Reader) {
		scanner := bufio.NewScanner(r)
		for scanner.Scan() {
			c.mu.Lock()
			c.lines = append(c.lines, scanner.Text())
			c.mu.Unlock()
		}
	}
	go read(stdout)
	go read(stderr)
	go func() {
		c.exit = c.cmd.Wait()
		close(c.done)
	}()
	t.Cleanup(func() {
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		select {
		case <-c.done:
		case <-time.After(3 * time.Second):
		}
	})
	return c
}

func (c *childHost) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.lines...)
}

func (c *childHost) waitLine(t *testing.T, substr string, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, line := range c.snapshot() {
			if strings.Contains(line, substr) {
				return line
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no line containing %q; logs:\n%s", substr, strings.Join(c.snapshot(), "\n"))
	return ""
}

func (c *childHost) waitEvent(t *testing.T, name string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, line := range c.snapshot() {
			var ev map[string]any
			if json.Unmarshal([]byte(line), &ev) == nil && ev["event"] == name {
				return ev
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("no %q event; logs:\n%s", name, strings.Join(c.snapshot(), "\n"))
	return nil
}

func (c *childHost) waitExit(t *testing.T, timeout time.Duration) error {
	t.Helper()
	select {
	case <-c.done:
		return c.exit
	case <-time.After(timeout):
		t.Fatalf("process did not exit; logs:\n%s", strings.Join(c.snapshot(), "\n"))
		return nil
	}
}

// runTLSHostScenario proves the self-signed CA is written (even in --json
// mode) and that a peer can pair and sync over https with that trust anchor.
func runTLSHostScenario(t *testing.T, bin string, env []string, dir string) {
	t.Helper()
	hostFile := filepath.Join(dir, "tls-host.txt")
	peerFile := filepath.Join(dir, "tls-peer.txt")
	if err := os.WriteFile(hostFile, []byte("tls shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(peerFile, []byte("replace me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	host := startChildHost(t, bin, env, dir, "serve", hostFile, "--offline", "--pin", "4321",
		"--tls", "--listen", "127.0.0.1", "--port", strconv.Itoa(port), "--json")
	session := host.waitEvent(t, "session", 20*time.Second)
	url, _ := session["url"].(string)
	caPath, _ := session["caPath"].(string)
	if !strings.HasPrefix(url, "https://") || session["tls"] != true {
		t.Fatalf("tls session event = %v", session)
	}
	if caPath == "" {
		t.Fatalf("no caPath in %v", session)
	}
	if info, err := os.Stat(caPath); err != nil || info.Size() == 0 {
		t.Fatalf("CA file missing: %v", err)
	}

	tlsEnv := append(append([]string(nil), env...), "CODYPASTE_RELAY_CA="+caPath)
	if res := runCLI(t, bin, tlsEnv, dir, 30*time.Second, "device", "add", "tlsdev", "--host", url, "--code", "4321", "--save", "--json"); res.code != 0 {
		t.Fatalf("tls device add: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, tlsEnv, dir, 40*time.Second, "connect", "--device", "tlsdev", "--file", peerFile, "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("tls connect: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, peerFile); got != "tls shared\n" {
		t.Fatalf("tls peer content = %q", got)
	}
	// Without the CA file the fingerprint rule still verifies the relay: the
	// certificate must carry the pinned device key, so a CLI peer needs no
	// trust-anchor file at all.
	if res := runCLI(t, bin, env, dir, 30*time.Second, "device", "ping", "tlsdev", "--json"); res.code != 0 {
		t.Fatalf("fingerprint-trusted TLS relay: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, tlsEnv, dir, 30*time.Second, "leave", "--json"); res.code != 0 {
		t.Fatalf("tls leave: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if err := host.waitExit(t, 10*time.Second); err != nil {
		t.Fatalf("tls host exit: %v", err)
	}
}

// runPairTokenScenario exercises --print-token and device pair, including
// single-use enforcement.
func runPairTokenScenario(t *testing.T, bin string, env []string, dir string) {
	t.Helper()
	hostFile := filepath.Join(dir, "token-host.txt")
	peerFile := filepath.Join(dir, "token-peer.txt")
	if err := os.WriteFile(hostFile, []byte("token shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(peerFile, []byte("replace me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	port := freePort(t)
	host := startChildHost(t, bin, env, dir, "serve", hostFile, "--offline", "--pin", "5555",
		"--print-token", "--listen", "127.0.0.1", "--port", strconv.Itoa(port))
	line := host.waitLine(t, "token    ", 20*time.Second)
	fields := strings.Fields(line)
	if len(fields) < 2 || !strings.Contains(fields[1], "#") {
		t.Fatalf("cannot parse the pairing token from %q", line)
	}
	token := fields[1]
	if res := runCLI(t, bin, env, dir, 30*time.Second, "device", "pair", "--token", token, "--name", "tokened", "--json"); res.code != 0 {
		t.Fatalf("device pair: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "device", "pair", "--token", token, "--name", "again", "--json"); res.code != 10 {
		t.Fatalf("reused token: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if res := runCLI(t, bin, env, dir, 40*time.Second, "connect", "--device", "tokened", "--file", peerFile, "--once", "--take-remote", "--json"); res.code != 0 {
		t.Fatalf("token connect: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if got := readFileString(t, peerFile); got != "token shared\n" {
		t.Fatalf("token peer content = %q", got)
	}
	if res := runCLI(t, bin, env, dir, 30*time.Second, "leave", "--json"); res.code != 0 {
		t.Fatalf("token leave: code=%d out=%s err=%s", res.code, res.stdout, res.stderr)
	}
	if err := host.waitExit(t, 10*time.Second); err != nil {
		t.Fatalf("token host exit: %v", err)
	}
}

// drainLines scans NDJSON events (and stderr) without blocking the child.
func drainLines(r io.Reader, mu *sync.Mutex, logs *bytes.Buffer, ch chan<- map[string]any) {
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		line := scanner.Text()
		mu.Lock()
		logs.WriteString(line + "\n")
		mu.Unlock()
		if ch == nil {
			continue
		}
		var ev map[string]any
		if json.Unmarshal([]byte(line), &ev) == nil {
			select {
			case ch <- ev:
			default:
			}
		}
	}
	if ch != nil {
		close(ch)
	}
}

// writeLeaseForDir signs and stores a Pro plan lease bound to this device and
// returns the env entries the CLI needs to trust the fixture's key. It mirrors
// what the hosted API does: sign with a key whose public half is pinned by the
// client (via CODYPASTE_PLAN_VERIFY_KEYS here). The lease unlocks Pro features
// offline; a hand-edited entitlements cache unlocks nothing. The key env is
// also set in this process so in-process commands trust the fixture too.
func writeLeaseForDir(t *testing.T, dir string, mutate func(*entitlements.PlanLease)) []string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	const kid = "test-k1"
	lease, err := entitlements.ProLeaseTemplate(dir, time.Now(), 8*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&lease)
	}
	token, err := entitlements.SignPlanLease(priv, kid, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := entitlements.SavePlanLease(dir, token); err != nil {
		t.Fatal(err)
	}
	entry := fmt.Sprintf("CODYPASTE_PLAN_VERIFY_KEYS={%q:%q}", kid, base64.StdEncoding.EncodeToString(pub))
	t.Setenv("CODYPASTE_PLAN_VERIFY_KEYS", entry[len("CODYPASTE_PLAN_VERIFY_KEYS="):])
	return []string{entry}
}

// writePlanForDir is the legacy name kept for readability at call sites; it
// now writes a signed lease instead of a hand-editable cache.
func writePlanForDir(t *testing.T, dir string) []string {
	return writeLeaseForDir(t, dir, nil)
}

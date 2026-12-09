package cmd

import (
	"archive/zip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/store"
)

func writeGoProgram(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunExitCodeEnvStdinNoShare(t *testing.T) {
	dir := tempDir(t)
	// `go run` itself reports a non-zero child as exit 1, so use a shell
	// script to prove the CLI propagates the interpreter's real exit code.
	exitScript := filepath.Join(dir, "exit3.cmd")
	scriptBody := "@exit /b 3\r\n"
	if runtime.GOOS != "windows" {
		exitScript = filepath.Join(dir, "exit3.sh")
		scriptBody = "#!/bin/sh\nexit 3\n"
	}
	if err := os.WriteFile(exitScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(tempDir(t))
	out, err := captureRoot(t, g, "run", exitScript, "--language", "shell", "--json")
	if exitcode.CodeOf(err) != 3 || !strings.Contains(out, `"exitCode":3`) {
		t.Fatalf("exit code propagation: code=%d out=%s err=%v", exitcode.CodeOf(err), out, err)
	}

	envSrc := writeGoProgram(t, dir, "env.go", "package main\nimport (\"fmt\";\"os\")\nfunc main(){ fmt.Println(os.Getenv(\"CP_EDGE\")) }\n")
	g2 := globalsAt(tempDir(t))
	out, err = captureRoot(t, g2, "run", envSrc, "--env", "CP_EDGE=hello-edge", "--no-share", "--json")
	if err != nil || !strings.Contains(out, "hello-edge") {
		t.Fatalf("env forwarding: %q err=%v", out, err)
	}

	stdinSrc := writeGoProgram(t, dir, "stdin.go", "package main\nimport (\"fmt\";\"io\";\"os\")\nfunc main(){ b,_:=io.ReadAll(os.Stdin); fmt.Print(string(b)) }\n")
	stdinFile, err := os.CreateTemp(tempDir(t), "stdin-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stdinFile.WriteString("stdin-hello\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := stdinFile.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	oldStdin := os.Stdin
	os.Stdin = stdinFile
	g3 := globalsAt(tempDir(t))
	out, err = captureRoot(t, g3, "run", stdinSrc, "--stdin", "--json")
	os.Stdin = oldStdin
	stdinFile.Close()
	if err != nil || !strings.Contains(out, "stdin-hello") {
		t.Fatalf("stdin forwarding: %q err=%v", out, err)
	}
}

func TestRunTimeoutAndUnsupportedLanguage(t *testing.T) {
	dir := tempDir(t)
	slow := writeGoProgram(t, dir, "slow.go", "package main\nimport \"time\"\nfunc main(){ time.Sleep(1500*time.Millisecond) }\n")
	g := globalsAt(tempDir(t))
	start := time.Now()
	out, err := captureRoot(t, g, "run", slow, "--timeout", "250ms", "--json")
	if exitcode.CodeOf(err) != exitcode.Generic || err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("timeout: code=%d out=%s err=%v", exitcode.CodeOf(err), out, err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatalf("timeout took too long: %s", time.Since(start))
	}

	rust := writeGoProgram(t, dir, "main.rs", "fn main() {}\n")
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "run", rust, "--language", "rust", "--json"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("compiled language should exit 7, got %v", err)
	}
}

func TestImportExportEdges(t *testing.T) {
	dir := tempDir(t)
	writePlanForDir(t, dir)
	g := globalsAt(dir)

	badJSON := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badJSON, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRoot(t, g, "import", badJSON, "--json"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("bad JSON import: %v", err)
	}

	dummyZip := filepath.Join(dir, "dummy.zip")
	f, err := os.Create(dummyZip)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("readme.txt")
	_, _ = w.Write([]byte("not an export"))
	_ = zw.Close()
	_ = f.Close()
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "import", dummyZip, "--json"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("dummy zip import: %v", err)
	}

	empty := globalsAt(tempDir(t))
	if _, err := captureRoot(t, empty, "export", filepath.Join(tempDir(t), "nothing.json"), "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("empty export should exit 6, got %v", err)
	}
}

func TestDevicePing(t *testing.T) {
	srv := fakeRelayInfo(t, buildinfo.ContractVersion, "ed25519:abc")
	defer srv.Close()
	g, _ := deviceGlobals(t, srv.URL, "")
	out, err := captureRoot(t, g, "device", "ping", "dev", "--json")
	if err != nil {
		t.Fatalf("ping: %v (%s)", err, out)
	}
	for _, want := range []string{`"event":"device_ping"`, `"rttMs"`, `"version":"test"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("ping output lacks %q: %s", want, out)
		}
	}
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "device", "ping", "ghost", "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("unknown device ping: %v", err)
	}
}

func TestDoctorBinaryAndClockSkew(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	bin := filepath.Join(dir, "binary.dat")
	if err := os.WriteFile(bin, []byte("a\x00b"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "doctor", "--json", "--fs", bin)
	if exitcode.CodeOf(err) != exitcode.Generic || !strings.Contains(out, `"name":"encoding"`) || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("binary doctor: code=%d out=%s err=%v", exitcode.CodeOf(err), out, err)
	}

	skewed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Date", time.Now().Add(-10*time.Minute).UTC().Format(http.TimeFormat))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer skewed.Close()
	g2 := globalsAt(tempDir(t))
	g2.API = skewed.URL
	g2.Insecure = true
	out, err = captureRoot(t, g2, "doctor", "--json", "--net")
	if exitcode.CodeOf(err) != exitcode.Generic || !strings.Contains(out, `"name":"clock"`) || !strings.Contains(out, `"ok":false`) {
		t.Fatalf("clock skew doctor: code=%d out=%s err=%v", exitcode.CodeOf(err), out, err)
	}
}

func TestCompletionOutput(t *testing.T) {
	g := globalsAt(tempDir(t))
	out, err := captureRoot(t, g, "completion", "bash")
	if err != nil {
		t.Fatalf("completion: %v", err)
	}
	if len(out) < 100 || !strings.Contains(out, "codypaste") {
		t.Fatalf("unexpected completion output (%d bytes)", len(out))
	}
}

func TestStatusAllShowsStoredSessions(t *testing.T) {
	dir := tempDir(t)
	st := store.New(dir)
	if err := st.SaveSession(store.Session{ID: "STOREDALL1", File: "x.txt", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "status", "--all")
	if err != nil {
		t.Fatalf("status --all: %v", err)
	}
	if !strings.Contains(out, "STOREDALL1") || !strings.Contains(out, "stored sessions") {
		t.Fatalf("status --all output = %s", out)
	}
}

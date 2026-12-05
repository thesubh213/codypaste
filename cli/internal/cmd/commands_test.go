package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/store"
)

func globalsAt(dir string) *Globals {
	return &Globals{configPath: filepath.Join(dir, "config.toml")}
}

// captureRoot runs the command tree with stdout redirected into a pipe. The
// reader runs concurrently so commands that emit more than a pipe buffer
// (completion scripts, large status JSON) cannot deadlock the test.
func captureRoot(t *testing.T, g *Globals, args ...string) (string, error) {
	t.Helper()
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()
	root := NewRoot(g)
	root.SetArgs(args)
	execErr := root.Execute()
	_ = w.Close()
	<-done
	_ = r.Close()
	os.Stdout = old
	return buf.String(), execErr
}

func writePlan(t *testing.T, g *Globals, features map[string]bool) {
	t.Helper()
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{
		"plan":      "pro",
		"source":    "cache",
		"fetchedAt": time.Now().UTC().Format(time.RFC3339),
		"limits": map[string]any{
			"projects": 100, "files_per_project": 500, "bind_files": 50,
			"concurrent_editors": 50, "history_days": 30, "snapshots": 100,
			"concurrent_serves": 4, "lease_hours": 8, "peers_per_serve": 50,
			"sandbox": "container",
		},
		"features": features,
	}
	raw, _ := json.MarshalIndent(payload, "", "  ")
	if err := os.WriteFile(filepath.Join(cfg.Dir(), "entitlements.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestConfigSetGetUnsetAPI(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "config", "set", "api", "https://example.test"); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(dir)
	out, err := captureRoot(t, g2, "config", "get", "api")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "https://example.test" {
		t.Fatalf("get api = %q", out)
	}
	g3 := globalsAt(dir)
	if _, err := captureRoot(t, g3, "config", "unset", "api"); err != nil {
		t.Fatal(err)
	}
	g4 := globalsAt(dir)
	out, err = captureRoot(t, g4, "config", "get", "api")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "api.codypaste.link") {
		t.Fatalf("default api not restored: %q", out)
	}
	g5 := globalsAt(dir)
	if _, err := captureRoot(t, g5, "config", "set", "sync.conflict", "nonsense"); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("expected a usage error, got %v", err)
	}
	g6 := globalsAt(dir)
	out, err = captureRoot(t, g6, "config", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"event":"config"`) || !strings.Contains(out, `"settings"`) {
		t.Fatalf("config list = %s", out)
	}
}

func TestStatusAndHistoryEmpty(t *testing.T) {
	g := globalsAt(t.TempDir())
	out, err := captureRoot(t, g, "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"event":"status"`) || !strings.Contains(out, `"running":[]`) {
		t.Fatalf("status = %s", out)
	}
	g2 := globalsAt(t.TempDir())
	out, err = captureRoot(t, g2, "history", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"snapshots":[]`) || !strings.Contains(out, `"retentionDays":7`) {
		t.Fatalf("history = %s", out)
	}
}

func TestSnapshotHistoryDiffExportImport(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	bound := filepath.Join(dir, "bound.txt")
	if err := os.WriteFile(bound, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSAAAA", File: bound, Language: "text", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSAAAA", "one\n"); err != nil {
		t.Fatal(err)
	}

	out, err := captureRoot(t, g, "snapshot", "first", "--session", "SESSAAAA", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"event":"snapshot"`) || !strings.Contains(out, `"name":"first"`) {
		t.Fatalf("snapshot = %s", out)
	}
	if snaps, serr := st.ListSnapshots("SESSAAAA"); serr != nil || len(snaps) != 1 {
		entries, _ := os.ReadDir(st.SnapshotDir("SESSAAAA"))
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("snapshot not stored: snaps=%+v err=%v dir=%s entries=%v", snaps, serr, st.SnapshotDir("SESSAAAA"), names)
	}

	g2 := globalsAt(dir)
	cfg2, _ := g2.Config()
	st2, _ := g2.Store()
	if snaps, serr := st2.ListSnapshots("SESSAAAA"); len(snaps) != 1 {
		t.Fatalf("fresh store sees %+v err=%v dir=%s", snaps, serr, cfg2.Dir())
	}
	out, err = captureRoot(t, g2, "history", "--session", "SESSAAAA", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"name":"first"`) {
		t.Fatalf("history = %s", out)
	}

	// diff is Pro; without a plan it must fail with exit 9 and no output file.
	g3 := globalsAt(dir)
	if _, err := captureRoot(t, g3, "diff", "--session", "SESSAAAA", "--json"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected exit 9, got %v", err)
	}
	writePlan(t, g3, map[string]bool{"diff": true, "restore": true, "import": true})
	if err := st.SaveContent("SESSAAAA", "one\nchanged\n"); err != nil {
		t.Fatal(err)
	}
	g4 := globalsAt(dir)
	out, err = captureRoot(t, g4, "diff", "--session", "SESSAAAA", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"event":"diff"`) || !strings.Contains(out, `"added":1`) {
		t.Fatalf("diff = %s", out)
	}

	exportPath := filepath.Join(dir, "backup.json")
	g5 := globalsAt(dir)
	if _, err := captureRoot(t, g5, "export", exportPath, "--session", "SESSAAAA", "--json"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(exportPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "one\\nchanged") {
		t.Fatalf("export content missing: %s", raw)
	}

	// Import is Pro too; the plan written above enables it.
	importDir := t.TempDir()
	g6 := globalsAt(importDir)
	writePlan(t, g6, map[string]bool{"import": true, "diff": true, "restore": true})
	out, err = captureRoot(t, g6, "import", exportPath, "--format", "json", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"event":"imported"`) {
		t.Fatalf("import = %s", out)
	}
	imported, err := g6.Store()
	if err != nil {
		t.Fatal(err)
	}
	content, err := imported.LoadContent("SESSAAAA")
	if err != nil || content != "one\nchanged\n" {
		t.Fatalf("imported content = %q err=%v", content, err)
	}
}

func TestRestoreWithoutTargetFails(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSB", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSB", "body\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRoot(t, g, "snapshot", "snap", "--session", "SESSB", "--json"); err != nil {
		t.Fatal(err)
	}
	snaps, err := st.ListSnapshots("SESSB")
	if err != nil || len(snaps) != 1 {
		t.Fatalf("snapshots = %+v err=%v", snaps, err)
	}
	g2 := globalsAt(dir)
	writePlan(t, g2, map[string]bool{"restore": true, "diff": true})
	g2 = globalsAt(dir)
	if _, err := captureRoot(t, g2, "restore", snaps[0].ID, "--yes", "--session", "SESSB"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("expected exit 6, got %v", err)
	}
}

func TestPublishNeedsLogin(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSOFFLINE", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "publish", "--session", "SESSOFFLINE"); exitcode.CodeOf(err) != exitcode.Auth {
		t.Fatalf("expected exit 3, got %v", err)
	}
}

func TestSessionCommandsWithoutSession(t *testing.T) {
	for _, args := range [][]string{
		{"chat", "hello"},
		{"members"},
		{"leave"},
		{"kick", "peer"},
		{"role", "peer", "viewer"},
	} {
		g := globalsAt(t.TempDir())
		if _, err := captureRoot(t, g, args...); exitcode.CodeOf(err) != exitcode.NotFound {
			t.Fatalf("%v: expected exit 6, got %v", args, err)
		}
	}
}

func TestRunLocalJSON(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte(`package main

import (
	"fmt"
	"os"
)

func main() {
	fmt.Println("out-line")
	fmt.Fprintln(os.Stderr, "err-line")
}
`), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(t.TempDir())
	out, err := captureRoot(t, g, "run", src, "--json")
	if err != nil {
		t.Fatalf("run: %v (output %s)", err, out)
	}
	for _, want := range []string{`"event":"run_output"`, "out-line", "err-line", `"event":"run"`, `"exitCode":0`} {
		if !strings.Contains(out, want) {
			t.Fatalf("run output missing %q:\n%s", want, out)
		}
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "run", filepath.Join(dir, "absent.go"), "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("missing file: %v", err)
	}
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte("package main\nfunc main(){}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "run", src, "--env", "BAD", "--json"); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("bad env: %v", err)
	}
}

func TestSandboxNeedsCloudFile(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSCLOUD", File: src, Mode: "cloud"}); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "run", src, "--sandbox", "--json"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("expected exit 7, got %v", err)
	}
}

func TestSandboxStreamsChunks(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["fileId"] != "FILE1" {
			t.Errorf("fileId = %v", body["fileId"])
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"runId": "RUN9", "tier": "wasm", "language": "go", "status": "queued"})
	})
	mux.HandleFunc("/v1/runs/RUN9", func(w http.ResponseWriter, r *http.Request) {
		code := 0
		_ = json.NewEncoder(w).Encode(map[string]any{"runId": "RUN9", "status": "succeeded", "exitCode": code})
	})
	mux.HandleFunc("/v1/runs/RUN9/chunks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"seq": 0, "stream": "stdout", "data": "hello sandbox\n"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	st := store.New(dir)
	if err := st.SaveSession(store.Session{ID: "SESSCLOUD", File: src, FileID: "FILE1", Mode: "cloud"}); err != nil {
		t.Fatal(err)
	}
	// Drive the global --api / --insecure-localhost flags, not embedded state.
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "--api", srv.URL, "--insecure-localhost",
		"run", src, "--sandbox", "--session", "SESSCLOUD", "--json")
	if err != nil {
		t.Fatalf("sandbox run: %v (output %s)", err, out)
	}
	for _, want := range []string{`"event":"run_started"`, `"event":"run_output"`, "hello sandbox", `"runId":"RUN9"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("sandbox output missing %q:\n%s", want, out)
		}
	}
}

func TestDoctorJSON(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := t.TempDir()
	g := globalsAt(dir)
	file := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(file, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := captureRoot(t, g, "doctor", "--json", "--fs", file)
	if err != nil {
		t.Fatalf("doctor: %v (output %s)", err, out)
	}
	if !strings.Contains(out, `"event":"doctor"`) || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("doctor = %s", out)
	}
}

func TestHelpForEveryCommand(t *testing.T) {
	g := globalsAt(t.TempDir())
	root := NewRoot(g)
	seen := 0
	for _, c := range root.Commands() {
		seen++
		if c.Short == "" {
			t.Errorf("%s has no Short description", c.Name())
		}
		out, err := captureRoot(t, globalsAt(t.TempDir()), c.Name(), "--help")
		if err != nil {
			t.Fatalf("%s --help: %v", c.Name(), err)
		}
		if !strings.Contains(out, "Usage:") {
			t.Fatalf("%s --help has no usage:\n%s", c.Name(), out)
		}
	}
	if seen < 25 {
		t.Fatalf("only %d top-level commands wired", seen)
	}
}

func TestUsageErrorDetection(t *testing.T) {
	for _, msg := range []string{
		"unknown command \"x\" for \"codypaste\"",
		"unknown flag: --nope",
		"unknown shorthand flag: 'Z' in -Z",
		"requires exactly 1 arg(s), only received 0",
		"accepts 0 arg(s), received 1",
		"flag needs an argument: --api",
	} {
		if !isUsageError(msg) {
			t.Fatalf("%q should be a usage error", msg)
		}
	}
	if isUsageError("connection refused") {
		t.Fatal("a runtime error is not a usage error")
	}
}

func TestSamePath(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.txt")
	b := filepath.Join(dir, ".", "a.txt")
	if !samePath(a, b) {
		t.Fatal("equivalent paths should match")
	}
	if samePath(a, filepath.Join(dir, "other.txt")) {
		t.Fatal("different paths must not match")
	}
	if runtime.GOOS == "windows" && !samePath(a, strings.ToUpper(a)) {
		t.Fatal("Windows paths should compare case-insensitively")
	}
}

func TestRelTime(t *testing.T) {
	now := time.Now()
	if got := relTime(now.Add(-30*time.Second).Format(time.RFC3339), now); got != "now" {
		t.Fatalf("30s ago = %q", got)
	}
	if got := relTime(now.Add(-2*time.Hour).Format(time.RFC3339), now); got != "2h ago" {
		t.Fatalf("2h ago = %q", got)
	}
	if got := relTime(now.Add(3*time.Hour).Format(time.RFC3339), now); got != "in 3h" {
		t.Fatalf("in 3h = %q", got)
	}
	if got := relTime("not-a-time", now); got != "not-a-time" {
		t.Fatalf("raw = %q", got)
	}
}

func TestFormattingHelpers(t *testing.T) {
	cases := map[int64]string{0: "0B", 1023: "1023B", 1024: "1.0kB", 1024 * 1024: "1.0MB"}
	for n, want := range cases {
		if got := humanBytes(n); got != want {
			t.Fatalf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}

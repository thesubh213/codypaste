package cmd

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/store"
)

func testGlobals(t *testing.T) *Globals {
	t.Helper()
	dir := t.TempDir()
	g := &Globals{configPath: filepath.Join(dir, "config.toml")}
	g.configPath = expandPath(g.configPath)
	return g
}

func TestClassifyJoinTarget(t *testing.T) {
	cases := []struct {
		raw    string
		local  bool
		base   string
		secret string
		docID  string
	}{
		{"https://codypaste.link/p/7FQ2K9XW3MBT", false, "", "", ""},
		{"7FQ2K9XW3MBT", false, "", "", ""},
		{"http://192.168.1.42:7331/", true, "http://192.168.1.42:7331", "", ""},
		{"http://evilcodypaste.link:7331/", true, "http://evilcodypaste.link:7331", "", ""},
		{"http://127.0.0.1:7331/#lease=abc", true, "http://127.0.0.1:7331", "abc", ""},
		{"http://10.0.0.5:7331/?doc=d1&token=xyz", true, "http://10.0.0.5:7331", "xyz", "d1"},
		{"https://example.com/room", false, "", "", ""},
	}
	for _, c := range cases {
		local, base, secret, doc := classifyJoinTarget(c.raw)
		if local != c.local || base != c.base || secret != c.secret || doc != c.docID {
			t.Fatalf("%q -> local=%v base=%q secret=%q doc=%q", c.raw, local, base, secret, doc)
		}
	}
}

func TestParsePairToken(t *testing.T) {
	base, secret, err := parsePairToken("http://192.168.1.42:7331#7FQ2K9XW")
	if err != nil || base != "http://192.168.1.42:7331" || secret != "7FQ2K9XW" {
		t.Fatalf("base=%q secret=%q err=%v", base, secret, err)
	}
	base, _, err = parsePairToken("192.168.1.42:7331#abc")
	if err != nil || base != "http://192.168.1.42:7331" {
		t.Fatalf("schemeless token: base=%q err=%v", base, err)
	}
	if _, _, err := parsePairToken("no-hash"); err == nil {
		t.Fatal("expected a token without a secret to fail")
	}
}

func TestBindFlagsValidation(t *testing.T) {
	valid := &bindFlags{pin: "4821", lineEndings: "auto", encoding: "utf-8", format: "json"}
	if err := valid.validate(nil); err != nil {
		t.Fatalf("valid flags rejected: %v", err)
	}
	for _, enc := range []string{"auto", "utf-8", "utf16", "utf-16le", "UTF-16BE"} {
		if err := (&bindFlags{lineEndings: "auto", encoding: enc}).validate(nil); err != nil {
			t.Fatalf("encoding %q rejected: %v", enc, err)
		}
	}
	cases := []*bindFlags{
		{pin: "12"},                    // too short
		{pin: "12a4"},                  // not digits
		{offline: true, lan: true},     // mixed trust domains
		{offline: true, device: "dev"}, // offline cannot join a device
		{takeLocal: true, takeRemote: true},
		{takeLocal: true, conflict: "ask"},
		{readOnly: true, noWrite: true},
		{lineEndings: "mixed"},
		{encoding: "latin1"},
		{maxPeers: 51},
		{port: 70000},
		{role: "owner"},
		{format: "yaml"},
	}
	for i, c := range cases {
		if err := c.validate(nil); err == nil {
			t.Fatalf("case %d should have failed: %+v", i, c)
		}
	}
}

func TestBindConfigCarriesFileEncoding(t *testing.T) {
	g := testGlobals(t)
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	f := &bindFlags{file: "notes.txt", encoding: "utf-16le", lineEndings: "crlf"}
	sc := bindConfig(g, f, cfg, "notes.txt", "text", "offline", "S1")
	if sc.Encoding != "utf-16le" {
		t.Fatalf("session encoding = %q", sc.Encoding)
	}
	if sc.LineEndings != "crlf" {
		t.Fatalf("session line endings = %q", sc.LineEndings)
	}
	if sc.MaxBytes != cfg.File.Sync.MaxFileBytes {
		t.Fatalf("session max bytes = %d", sc.MaxBytes)
	}
}

func TestInterpreterSelection(t *testing.T) {
	if _, args, err := interpreterFor("go", "main.go"); err != nil || len(args) == 0 {
		t.Fatalf("go: %v", err)
	}
	if _, _, err := interpreterFor("brainfuck", "x.bf"); err == nil {
		t.Fatal("expected an unknown language to fail")
	}
	if _, _, err := interpreterFor("python", "x.py"); err != nil {
		t.Skip("python is not installed in this environment")
	}
}

func TestResolveSessionIDClearsStaleActive(t *testing.T) {
	g := testGlobals(t)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	// A registry entry pointing at a dead control endpoint must be cleaned up
	// and must not make a stored session ambiguous.
	if err := st.RegisterActive(store.Active{
		ID: "DEADSESSION", PID: 999999, ControlURL: "http://127.0.0.1:1",
		ControlToken: "x", SessionID: "DEADSESSION", Mode: "offline",
		StartedAt: time.Now().UTC().Format(time.RFC3339),
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "STORED0001", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	sid, err := resolveSessionID(g, "")
	if err != nil {
		t.Fatal(err)
	}
	if sid != "STORED0001" {
		t.Fatalf("resolved %q, want the stored session", sid)
	}
	actives, err := st.ListActive()
	if err != nil {
		t.Fatal(err)
	}
	if len(actives) != 0 {
		t.Fatalf("stale registration survived: %+v", actives)
	}
}

func TestLanguageDetection(t *testing.T) {
	cases := map[string]string{
		"a.ts": "typescript", "a.tsx": "typescript", "a.py": "python",
		"a.go": "go", "a.rs": "rust", "a.md": "markdown", "noext": "text",
		"a.ps1": "powershell", "a.bat": "batch", "a.ini": "ini", "a.csv": "csv",
		"a.proto": "protobuf", "a.vue": "vue", "a.zig": "zig", "a.tex": "latex",
		"Dockerfile": "dockerfile", "Makefile": "makefile", "CMakeLists.txt": "cmake",
		"a.mts": "typescript", "a.lua": "lua", "a.fish": "shell", "a.hcl": "hcl",
	}
	for path, want := range cases {
		if got := detectLanguage(path); got != want {
			t.Fatalf("%s -> %q, want %q", path, got, want)
		}
	}
	if _, err := normalizeLanguage("ts"); err != nil {
		t.Fatal(err)
	}
	if _, err := normalizeLanguage("cobol"); err == nil {
		t.Fatal("expected an unsupported language to fail")
	}
}

func TestConfigDefaultsAndExitCodes(t *testing.T) {
	g := testGlobals(t)
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API != config.DefaultAPI {
		t.Fatalf("api = %q", cfg.API)
	}
	if code := exitcode.CodeOf(exitcode.Premiumf("x")); code != exitcode.Premium {
		t.Fatalf("code = %d", code)
	}
}

func TestWatchRequiresPro(t *testing.T) {
	g := testGlobals(t)
	cmd := newWatchCmd(g)
	cmd.SetArgs([]string{"*.go"})
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	err := cmd.Execute()
	if exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected exit 9, got %d (%v)", exitcode.CodeOf(err), err)
	}
}

func TestVersionCommandJSON(t *testing.T) {
	g := testGlobals(t)
	old := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	defer func() { os.Stdout = old }()
	root := NewRoot(g)
	root.SetArgs([]string{"--json", "version"})
	execErr := root.Execute()
	_ = w.Close()
	raw, _ := io.ReadAll(r)
	os.Stdout = old
	if execErr != nil {
		t.Fatal(execErr)
	}
	if !strings.Contains(string(raw), `"event":"version"`) || !strings.Contains(string(raw), `"schema":1`) {
		t.Fatalf("unexpected JSON: %s", raw)
	}
}

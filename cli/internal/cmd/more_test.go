package cmd

import (
	"archive/zip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/store"
)

func TestGlobFilesRecursive(t *testing.T) {
	root := tempDir(t)
	for _, rel := range []string{"a.txt", "sub/b.txt", "sub/deep/c.log", "other/d.txt", "sub/skip.md"} {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(rel), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	matches, err := globFiles(root, "**/*.txt", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 3 {
		t.Fatalf("recursive matches = %v", matches)
	}
	flat, err := globFiles(root, "*.txt", nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(flat) != 1 || filepath.Base(flat[0]) != "a.txt" {
		t.Fatalf("flat matches = %v", flat)
	}
	ignored, err := globFiles(root, "**/*.txt", []string{"other/"}, 100)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ignored {
		if strings.Contains(filepath.ToSlash(m), "other/") {
			t.Fatalf("ignore was not applied: %v", ignored)
		}
	}
	if len(ignored) != 2 {
		t.Fatalf("ignored matches = %v", ignored)
	}
	limited, err := globFiles(root, "**/*", nil, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) <= 2 {
		t.Fatalf("the walk should stop after exceeding the limit, got %v", limited)
	}
}

func fakeRelayInfo(t *testing.T, contract int, fingerprint string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"version": "test", "protocol": 1, "contractVersion": contract,
			"mode": "offline", "authority": "host", "sessionId": "REMOTE1",
			"keyFingerprint": fingerprint,
			"docs":           []map[string]any{{"id": "d1"}},
		})
	}))
}

func deviceGlobals(t *testing.T, host string, pinned string) (*Globals, string) {
	t.Helper()
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	g := globalsAt(dir)
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.UpsertDevice("dev", config.Device{Host: host, PinnedKey: pinned})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "bound.txt")
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return g, file
}

func TestDeviceContractMismatch(t *testing.T) {
	srv := fakeRelayInfo(t, 999, "")
	defer srv.Close()
	g, file := deviceGlobals(t, srv.URL, "")
	if _, err := captureRoot(t, g, "connect", "--device", "dev", "--file", file, "--once", "--json"); exitcode.CodeOf(err) != exitcode.Incompatible {
		t.Fatalf("expected exit 8, got %v", err)
	}
	// device add and device pair refuse to even attempt a mismatched contract.
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "device", "add", "dev", "--host", srv.URL, "--code", "4821", "--json"); exitcode.CodeOf(err) != exitcode.Incompatible {
		t.Fatalf("device add expected exit 8, got %v", err)
	}
	pairURL := srv.URL + "#secret-token"
	g3 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g3, "device", "pair", "--token", pairURL, "--json"); exitcode.CodeOf(err) != exitcode.Incompatible {
		t.Fatalf("device pair expected exit 8, got %v", err)
	}
}

func TestDeviceKeyMismatch(t *testing.T) {
	srv := fakeRelayInfo(t, buildinfo.ContractVersion, "ed25519:presented")
	defer srv.Close()
	g, file := deviceGlobals(t, srv.URL, "ed25519:pinned")
	if _, err := captureRoot(t, g, "connect", "--device", "dev", "--file", file, "--once", "--json"); exitcode.CodeOf(err) != exitcode.Pairing {
		t.Fatalf("expected exit 10, got %v", err)
	}
}

func TestDeviceRemoveUnknown(t *testing.T) {
	g := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g, "device", "remove", "ghost", "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("expected exit 6, got %v", err)
	}
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "device", "rename", "ghost", "other", "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("expected exit 6, got %v", err)
	}
}

func TestSnapshotLimitAndHistoryLimit(t *testing.T) {
	dir := tempDir(t)
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSLIMIT", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSLIMIT", "body\n"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		name := "s" + string(rune('0'+i))
		if _, err := captureRoot(t, g, "snapshot", name, "--session", "SESSLIMIT", "--json"); err != nil {
			t.Fatalf("snapshot %d: %v", i, err)
		}
	}
	if _, err := captureRoot(t, g, "snapshot", "six", "--session", "SESSLIMIT", "--json"); exitcode.CodeOf(err) != exitcode.Premium {
		t.Fatalf("expected the sixth snapshot to exit 9, got %v", err)
	}
	g2 := globalsAt(dir)
	out, err := captureRoot(t, g2, "history", "--session", "SESSLIMIT", "--limit", "2", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Snapshots []store.Snapshot `json:"snapshots"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &payload); err != nil {
		t.Fatalf("history JSON: %v (%s)", err, out)
	}
	if len(payload.Snapshots) != 2 {
		t.Fatalf("hlimit not applied: %s", out)
	}
}

func TestWhoamiAnonymousAndUpdateDisabled(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	g := globalsAt(tempDir(t))
	out, err := captureRoot(t, g, "auth", "whoami", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"anonymous":true`) {
		t.Fatalf("whoami = %s", out)
	}
	t.Setenv("CODYPASTE_NO_UPDATE", "1")
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "update", "--check"); exitcode.CodeOf(err) != exitcode.Refused {
		t.Fatalf("expected update to be refused with exit 5, got %v", err)
	}
}

func TestLsJSONEmpty(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	g := globalsAt(tempDir(t))
	out, err := captureRoot(t, g, "ls", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"sessions":[]`) || !strings.Contains(out, `"workspaces":[]`) {
		t.Fatalf("ls = %s", out)
	}
}

func TestVersionHumanAndJSON(t *testing.T) {
	g := globalsAt(tempDir(t))
	out, err := captureRoot(t, g, "version")
	if err != nil || !strings.Contains(out, "codypaste") || !strings.Contains(out, "protocol") {
		t.Fatalf("version human: %q err=%v", out, err)
	}
	g2 := globalsAt(tempDir(t))
	out, err = captureRoot(t, g2, "version", "--json")
	if err != nil || !strings.Contains(out, `"event":"version"`) {
		t.Fatalf("version json: %q err=%v", out, err)
	}
}

func TestDoctorNetWithFakeAPI(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	g := globalsAt(tempDir(t))
	g.API = srv.URL
	g.Insecure = true
	out, err := captureRoot(t, g, "doctor", "--json", "--net")
	if err != nil {
		t.Fatalf("doctor --net: %v (%s)", err, out)
	}
	if !strings.Contains(out, `"name":"api"`) || !strings.Contains(out, `"ok":true`) {
		t.Fatalf("doctor net = %s", out)
	}
}

func TestConfigEditCreatesFile(t *testing.T) {
	dir := tempDir(t)
	g := globalsAt(dir)
	t.Setenv("VISUAL", "")
	if runtime.GOOS == "windows" {
		t.Setenv("EDITOR", "cmd /c echo")
	} else {
		t.Setenv("EDITOR", "true")
	}
	if _, err := captureRoot(t, g, "config", "edit"); err != nil {
		t.Fatalf("config edit: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "config.toml")); err != nil {
		t.Fatalf("config edit did not create the file: %v", err)
	}
}

func TestHelpAllSubcommands(t *testing.T) {
	root := NewRoot(globalsAt(tempDir(t)))
	for _, parent := range root.Commands() {
		for _, child := range parent.Commands() {
			if child.Short == "" {
				t.Errorf("%s %s has no Short", parent.Name(), child.Name())
			}
			out, err := captureRoot(t, globalsAt(tempDir(t)), parent.Name(), child.Name(), "--help")
			if err != nil {
				t.Fatalf("%s %s --help: %v", parent.Name(), child.Name(), err)
			}
			if !strings.Contains(out, "Usage:") {
				t.Fatalf("%s %s --help has no usage:\n%s", parent.Name(), child.Name(), out)
			}
		}
	}
}

// TestCloudCommandsWithFakeAPI exercises the cloud path end to end against a
// local fake: whoami, create, ls, publish (with a workspace claim), logout.
func TestCloudCommandsWithFakeAPI(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	var sawAuth atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/me", func(w http.ResponseWriter, r *http.Request) {
		sawAuth.Store(r.Header.Get("Authorization") == "Bearer testtoken")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"userId": "U1", "email": "e2e@example.test", "name": "E2E", "plan": "Pro",
			"entitlements": map[string]any{"plan": "Pro", "limits": map[string]any{"history_days": 30}},
		})
	})
	mux.HandleFunc("/v1/workspaces", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "W1", "name": "Work", "role": "owner"}},
		})
	})
	mux.HandleFunc("/v1/pads", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"padId": "PAD1", "fileId": "FILE1", "shareUrl": "https://codypaste.link/p/PAD1",
			"role": "editor", "language": "python", "expiresAt": "2026-12-01T00:00:00Z",
		})
	})
	mux.HandleFunc("/v1/pads/PAD1/claim", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"workspaceId": "W1"})
	})
	mux.HandleFunc("/v1/workspaces/W1/invites", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"inviteUrl": "https://codypaste.link/join/INV1", "inviteId": "INV1",
		})
	})
	mux.HandleFunc("/v1/workspaces/S1/members", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": "M1", "name": "Member One", "email": "m1@example.test", "role": "editor"},
		})
	})
	mux.HandleFunc("/v1/workspaces/S1/chat", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "C1", "author": "U1", "body": "hi", "createdAt": "2026-11-29T00:00:00Z",
		})
	})
	mux.HandleFunc("/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	dir := tempDir(t)
	g := globalsAt(dir)
	g.API = srv.URL
	g.Insecure = true
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	creds := map[string]any{"default": map[string]any{
		"token": "testtoken", "userId": "U1", "email": "e2e@example.test",
	}}
	raw, _ := json.MarshalIndent(creds, "", "  ")
	if err := os.WriteFile(filepath.Join(cfg.Dir(), "credentials.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "OFF1", File: "x.py", Language: "python", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("OFF1", "print(1)\n"); err != nil {
		t.Fatal(err)
	}

	out, err := captureRoot(t, g, "auth", "whoami", "--json")
	if err != nil || !strings.Contains(out, `"userId":"U1"`) {
		t.Fatalf("whoami: %q err=%v", out, err)
	}
	if !sawAuth.Load() {
		t.Fatal("the API client did not send the stored bearer token")
	}
	out, err = captureRoot(t, g, "create", "script.py", "--json")
	if err != nil || !strings.Contains(out, `"sessionId":"PAD1"`) || !strings.Contains(out, `"event":"created"`) {
		t.Fatalf("create: %q err=%v", out, err)
	}
	out, err = captureRoot(t, g, "create", "script.py", "--qr", "--json")
	if err != nil {
		t.Fatalf("create with --qr: %v", err)
	}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		if !json.Valid([]byte(line)) {
			t.Fatalf("--qr corrupted NDJSON: %q", line)
		}
	}
	out, err = captureRoot(t, g, "ls", "--json")
	if err != nil || !strings.Contains(out, `"name":"Work"`) {
		t.Fatalf("ls: %q err=%v", out, err)
	}
	out, err = captureRoot(t, g, "invite", "--workspace", "W1", "--role", "editor", "--json")
	if err != nil || !strings.Contains(out, `"event":"invited"`) || !strings.Contains(out, "INV1") {
		t.Fatalf("invite: %q err=%v", out, err)
	}
	out, err = captureRoot(t, g, "members", "--session", "S1", "--json")
	if err != nil || !strings.Contains(out, `"event":"members"`) || !strings.Contains(out, `"id":"M1"`) {
		t.Fatalf("cloud members: %q err=%v", out, err)
	}
	out, err = captureRoot(t, g, "chat", "hi", "--session", "S1", "--json")
	if err != nil || !strings.Contains(out, `"sent":true`) {
		t.Fatalf("cloud chat: %q err=%v", out, err)
	}
	out, err = captureRoot(t, g, "publish", "--session", "OFF1", "--workspace", "W1", "--json")
	if err != nil || !strings.Contains(out, `"event":"published"`) || !strings.Contains(out, `"workspaceId":"W1"`) {
		t.Fatalf("publish: %q err=%v", out, err)
	}
	published, err := st.LoadContent("PAD1")
	if err != nil || published != "print(1)\n" {
		t.Fatalf("published content = %q err=%v", published, err)
	}
	out, err = captureRoot(t, g, "auth", "logout", "--json")
	if err != nil || !strings.Contains(out, `"event":"signed_out"`) {
		t.Fatalf("logout: %q err=%v", out, err)
	}
	if _, err := os.Stat(filepath.Join(cfg.Dir(), "credentials.json")); !os.IsNotExist(err) {
		t.Fatalf("logout left the credentials file: %v", err)
	}
}

func TestRestoreFromStoredFile(t *testing.T) {
	dir := tempDir(t)
	st := store.New(dir)
	bound := filepath.Join(dir, "stored-bound.txt")
	if err := os.WriteFile(bound, []byte("snapshot body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSSTORED", File: bound, Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSSTORED", "snapshot body\n"); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "snapshot", "before", "--session", "SESSSTORED", "--json"); err != nil {
		t.Fatal(err)
	}
	snaps, err := st.ListSnapshots("SESSSTORED")
	if err != nil || len(snaps) == 0 {
		t.Fatalf("snapshots = %+v err=%v", snaps, err)
	}
	if err := os.WriteFile(bound, []byte("changed body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSSTORED", "changed body\n"); err != nil {
		t.Fatal(err)
	}
	writePlanForDir(t, dir)
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "restore", snaps[0].ID, "--yes", "--session", "SESSSTORED", "--json"); err != nil {
		t.Fatal(err)
	}
	if got := readFileString(t, bound); got != "snapshot body\n" {
		t.Fatalf("restored file = %q", got)
	}
	if got, err := st.LoadContent("SESSSTORED"); err != nil || got != "snapshot body\n" {
		t.Fatalf("restored store content = %q err=%v", got, err)
	}
}

// An offline restore writes outside a live bridge; it must keep the bound
// file's encoding, byte order, BOM, and line endings instead of flattening it
// to canonical UTF-8/LF.
func TestRestorePreservesFileEncoding(t *testing.T) {
	dir := tempDir(t)
	st := store.New(dir)
	bound := filepath.Join(dir, "utf16-bound.txt")
	utf16le := func(text string) []byte {
		var out []byte
		for _, r := range text {
			out = append(out, byte(r), byte(r>>8))
		}
		return append([]byte{0xFF, 0xFE}, out...)
	}
	if err := os.WriteFile(bound, utf16le("snapshot body\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSUTF16", File: bound, Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSUTF16", "snapshot body\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSnapshot("SNAPUTFF", "SESSUTF16", "utf16 snap", "", "snapshot body\n"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bound, utf16le("changed body\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writePlanForDir(t, dir)
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "restore", "SNAPUTFF", "--yes", "--session", "SESSUTF16", "--json"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(bound)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != string(utf16le("snapshot body\r\n")) {
		t.Fatalf("restored bytes = %x, want UTF-16LE with BOM and CRLF", raw)
	}
}

func TestExportImportZipRoundTrip(t *testing.T) {
	sourceDir := tempDir(t)
	st := store.New(sourceDir)
	if err := st.SaveSession(store.Session{ID: "SESSZIP", File: "src/app.py", Language: "python", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSZIP", "print('zipped')\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSnapshot("SNAPZIP", "SESSZIP", "zip snap", "", "old\n"); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(tempDir(t), "backup.zip")
	g := globalsAt(sourceDir)
	if _, err := captureRoot(t, g, "export", archive, "--json"); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	for _, want := range []string{"manifest.json", "sessions/SESSZIP/content.txt", "sessions/SESSZIP/snapshots/SNAPZIP.txt"} {
		if !names[want] {
			t.Fatalf("zip is missing %s: %v", want, names)
		}
	}

	destDir := tempDir(t)
	writePlanForDir(t, destDir)
	g2 := globalsAt(destDir)
	if _, err := captureRoot(t, g2, "import", archive, "--json"); err != nil {
		t.Fatal(err)
	}
	dest := store.New(destDir)
	content, err := dest.LoadContent("SESSZIP")
	if err != nil || content != "print('zipped')\n" {
		t.Fatalf("imported content = %q err=%v", content, err)
	}
	if snaps, err := dest.ListSnapshots("SESSZIP"); err != nil || len(snaps) == 0 {
		t.Fatalf("imported snapshots = %+v err=%v", snaps, err)
	}
}

func TestExportNeverGated(t *testing.T) {
	dir := tempDir(t)
	st := store.New(dir)
	if err := st.SaveSession(store.Session{ID: "SESSEXP", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSEXP", "free export\n"); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(tempDir(t), "free.json")
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "export", out, "--json"); err != nil {
		t.Fatalf("free export must never be gated: %v", err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("export file: %v", err)
	}
}

func TestHistoryRetentionWindow(t *testing.T) {
	dir := tempDir(t)
	st := store.New(dir)
	if err := st.SaveSession(store.Session{ID: "SESSRET", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.SaveSnapshot("OLDONE", "SESSRET", "old", "", "old\n"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(st.SnapshotDir("SESSRET"), "OLDONE.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var snap store.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatal(err)
	}
	snap.CreatedAt = time.Now().Add(-10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	updated, _ := json.MarshalIndent(snap, "", "  ")
	if err := os.WriteFile(path, updated, 0o600); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "history", "--session", "SESSRET", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"snapshots":[]`) {
		t.Fatalf("an expired snapshot leaked into history: %s", out)
	}
}

func TestConfigFlagAndProfile(t *testing.T) {
	dir := tempDir(t)
	alt := filepath.Join(dir, "alt.toml")
	g := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g, "--config", alt, "config", "set", "serve.port", "7444"); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(tempDir(t))
	out, err := captureRoot(t, g2, "--config", alt, "config", "get", "serve.port")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "7444" {
		t.Fatalf("--config get = %q", out)
	}
	profileCfg := filepath.Join(dir, "profile.toml")
	if err := os.WriteFile(profileCfg, []byte("[profiles.work]\napi = \"https://profile.example\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	g3 := globalsAt(tempDir(t))
	out, err = captureRoot(t, g3, "--config", profileCfg, "--profile", "work", "config", "get", "api")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out) != "https://profile.example" {
		t.Fatalf("--profile get api = %q", out)
	}
}

func TestDoctorCorruptConfig(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), []byte("this is = = not toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "doctor", "--json")
	if exitcode.CodeOf(err) != exitcode.Generic {
		t.Fatalf("expected exit 1, got %v", err)
	}
	if !strings.Contains(out, `"ok":false`) || !strings.Contains(out, `"name":"config"`) {
		t.Fatalf("doctor corrupt config = %s", out)
	}
}

func TestPrintTokenRefusedWithJSON(t *testing.T) {
	dir := tempDir(t)
	file := filepath.Join(dir, "host.txt")
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "serve", file, "--offline", "--print-token", "--json"); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("expected exit 2, got %v", err)
	}
}

func TestInvalidFlagValuesRejected(t *testing.T) {
	dir := tempDir(t)
	file := filepath.Join(dir, "host.txt")
	if err := os.WriteFile(file, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		{"serve", file, "--offline", "--port", "0"},
		{"serve", file, "--offline", "--max-peers", "0"},
		{"connect", file, "--offline", "--format", "yaml"},
		{"--telemetry", "maybe", "version"},
		{"join", "https://codypaste.link/p/ABC", "--conflict", "yaml"},
		{"join", "https://codypaste.link/p/ABC", "--take-local", "--conflict", "ask"},
	}
	for _, args := range cases {
		g := globalsAt(tempDir(t))
		if _, err := captureRoot(t, g, args...); exitcode.CodeOf(err) != exitcode.Usage {
			t.Fatalf("%v: expected exit 2, got %v", args, err)
		}
	}
}

func TestWatchGlobLimits(t *testing.T) {
	dir := tempDir(t)
	writePlanForDir(t, dir)
	root := filepath.Join(dir, "files")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	g := globalsAt(dir)
	if _, err := captureRoot(t, g, "watch", "*.txt", "--root", root, "--max-files", "2", "--json"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("expected exit 7 for too many files, got %v", err)
	}
	g2 := globalsAt(dir)
	if _, err := captureRoot(t, g2, "watch", "*.nope", "--root", root, "--json"); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("expected exit 6 for no matches, got %v", err)
	}
}

func TestSandboxFailedStatus(t *testing.T) {
	dir := tempDir(t)
	src := filepath.Join(dir, "main.go")
	if err := os.WriteFile(src, []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"runId": "RUNF", "tier": "wasm", "status": "queued"})
	})
	mux.HandleFunc("/v1/runs/RUNF", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"runId": "RUNF", "status": "failed"})
	})
	mux.HandleFunc("/v1/runs/RUNF/chunks", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{{"seq": 0, "stream": "stderr", "data": "boom\n"}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	st := store.New(dir)
	if err := st.SaveSession(store.Session{ID: "SESSFAIL", File: src, FileID: "FILEF", Mode: "cloud"}); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	_, err := captureRoot(t, g, "--api", srv.URL, "--insecure-localhost",
		"run", src, "--sandbox", "--session", "SESSFAIL", "--json")
	if exitcode.CodeOf(err) != 1 {
		t.Fatalf("a failed run without an exit code must exit 1, got %v", err)
	}
}

func TestDeviceListOrderAndRenameSecrets(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	g := globalsAt(dir)
	cfg, err := g.Config()
	if err != nil {
		t.Fatal(err)
	}
	cfg.UpsertDevice("zeta", config.Device{Host: "host-z"})
	cfg.UpsertDevice("alpha", config.Device{Host: "host-a"})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	cs, err := g.Credentials()
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.SetSecret("device:alpha", "tok-a"); err != nil {
		t.Fatal(err)
	}
	if err := cs.SetSecret("devicepin:alpha", "1234"); err != nil {
		t.Fatal(err)
	}
	out, err := captureRoot(t, g, "device", "list", "--json")
	if err != nil {
		t.Fatal(err)
	}
	if a, z := strings.Index(out, "alpha"), strings.Index(out, "zeta"); a < 0 || z < 0 || a > z {
		t.Fatalf("device list is not sorted: %s", out)
	}
	if _, err := captureRoot(t, g, "device", "rename", "alpha", "beta", "--json"); err != nil {
		t.Fatal(err)
	}
	if v, _ := cs.GetSecret("device:beta"); v != "tok-a" {
		t.Fatalf("renamed device token = %q", v)
	}
	if v, _ := cs.GetSecret("device:alpha"); v != "" {
		t.Fatalf("old device token survived: %q", v)
	}
	if v, _ := cs.GetSecret("devicepin:beta"); v != "1234" {
		t.Fatalf("renamed device pin = %q", v)
	}
}

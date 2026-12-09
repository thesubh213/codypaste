package cmd

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/entitlements"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/session"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/update"
)

// TestCommandsAgainstLiveSession runs the control-plane commands against an
// in-process running session, covering the live branches of status, members,
// chat, history, diff, export, restore, role, kick, and leave.
func TestCommandsAgainstLiveSession(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	st := store.New(dir)
	ident, err := identity.LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "live.txt")
	if err := os.WriteFile(file, []byte("start\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := session.New(session.Config{
		Out:   output.New(output.Options{Out: io.Discard, Err: io.Discard}),
		Store: st, Ident: ident, ConfigDir: dir,
		Mode: session.Offline, SessionID: "LIVECMD00001", File: file, Language: "text",
		Role: relay.RoleEditor, Serve: true, Listen: "127.0.0.1", Port: 0, Pin: "4821",
		MaxPeers: 4, TTL: time.Minute, Debounce: 20 * time.Millisecond,
		ApplyWindow: 20 * time.Millisecond, MaxBytes: 1 << 20, LineEndings: "auto", Conflict: "ask",
	})
	if err != nil {
		t.Fatal(err)
	}
	runDone := make(chan struct{})
	var runErr error
	go func() {
		runErr = rt.Run()
		close(runDone)
	}()
	defer func() {
		rt.Stop()
		select {
		case <-runDone:
		case <-time.After(5 * time.Second):
		}
	}()

	var active store.Active
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		acts, _ := st.ListActive()
		if len(acts) == 1 && acts[0].ControlURL != "" {
			active = acts[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if active.SessionID == "" {
		t.Fatal("live session did not register a control endpoint")
	}

	g := globalsAt(dir)
	out, err := captureRoot(t, g, "status", "--json")
	if err != nil || !strings.Contains(out, "LIVECMD00001") {
		t.Fatalf("status: code=%v out=%s err=%v", exitcode.CodeOf(err), out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "members", "--json")
	if err != nil || !strings.Contains(out, "host") {
		t.Fatalf("members: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "chat", "hello live", "--json")
	if err != nil || !strings.Contains(out, `"sent":true`) {
		t.Fatalf("chat: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "snapshot", "live", "--json")
	if err != nil || !strings.Contains(out, `"event":"snapshot"`) {
		t.Fatalf("snapshot: %q err=%v", out, err)
	}
	var snap struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &snap); err != nil || snap.ID == "" {
		t.Fatalf("snapshot JSON = %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "history", "--json")
	if err != nil || !strings.Contains(out, `"name":"live"`) {
		t.Fatalf("history: %q err=%v", out, err)
	}

	// Make the live text diverge so diff/restore have real work to do.
	if err := os.WriteFile(file, []byte("changed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cc := client.NewControlClient(active.ControlURL, active.ControlToken)
	waitText := func(want string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			text, terr := cc.Text(ctx)
			cancel()
			if terr == nil && text == want {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("live session never reached %q", want)
	}
	waitText("changed\n")

	writePlanForDir(t, dir)
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "diff", "--json")
	if err != nil || !strings.Contains(out, `"event":"diff"`) {
		t.Fatalf("diff: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "export", filepath.Join(dir, "live-export.json"), "--json")
	if err != nil || !strings.Contains(out, `"event":"exported"`) {
		t.Fatalf("export: %q err=%v", out, err)
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "restore", snap.ID, "--yes", "--json")
	if err != nil || !strings.Contains(out, `"event":"restored"`) {
		t.Fatalf("restore: %q err=%v", out, err)
	}
	waitText("start\n")
	g = globalsAt(dir)
	if _, err := captureRoot(t, g, "kick", "ghost", "--json"); exitcode.CodeOf(err) != exitcode.Refused {
		t.Fatalf("kick unknown peer: %v", err)
	}
	g = globalsAt(dir)
	if _, err := captureRoot(t, g, "role", "ghost", "viewer", "--json"); exitcode.CodeOf(err) != exitcode.Refused {
		t.Fatalf("role unknown peer: %v", err)
	}
	g = globalsAt(dir)
	if _, err := captureRoot(t, g, "leave", "--json"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	select {
	case <-runDone:
		if runErr != nil {
			t.Fatalf("Run returned %v", runErr)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("session did not stop after leave")
	}
	g = globalsAt(dir)
	out, err = captureRoot(t, g, "status", "--json")
	if err != nil || !strings.Contains(out, `"running":[]`) {
		t.Fatalf("status after leave: %q err=%v", out, err)
	}
}

func TestOpenCommand(t *testing.T) {
	old := openURL
	t.Cleanup(func() { openURL = old })
	var opened []string
	openURL = func(u string) error {
		opened = append(opened, u)
		return nil
	}
	g := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g, "open", "ABC123"); err != nil {
		t.Fatal(err)
	}
	g2 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g2, "open", "https://example.test/x"); err != nil {
		t.Fatal(err)
	}
	if len(opened) != 2 || opened[0] != "https://codypaste.link/p/ABC123" || opened[1] != "https://example.test/x" {
		t.Fatalf("opened = %v", opened)
	}
	openURL = func(string) error { return errors.New("no browser") }
	g3 := globalsAt(tempDir(t))
	if _, err := captureRoot(t, g3, "open", "ABC123"); exitcode.CodeOf(err) != exitcode.Refused {
		t.Fatalf("opener failure: %v", err)
	}
}

func TestAuthLoginAndLogout(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/me", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"userId": "U9", "email": "login@example.test", "name": "Login", "plan": "Pro",
		})
	})
	mux.HandleFunc("/v1/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	old := openURL
	t.Cleanup(func() { openURL = old })
	openURL = func(loginURL string) error {
		u, err := url.Parse(loginURL)
		if err != nil {
			return err
		}
		q := u.Query()
		redirect, err := url.Parse(q.Get("redirect"))
		if err != nil {
			return err
		}
		rq := redirect.Query()
		rq.Set("state", q.Get("state"))
		rq.Set("code", "login-token")
		redirect.RawQuery = rq.Encode()
		go func() {
			resp, err := http.Get(redirect.String())
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}

	g := globalsAt(tempDir(t))
	g.API = srv.URL
	g.Insecure = true
	out, err := captureRoot(t, g, "auth", "login", "--json")
	if err != nil || !strings.Contains(out, `"signedIn":true`) || !strings.Contains(out, `"userId":"U9"`) {
		t.Fatalf("auth login: %q err=%v", out, err)
	}
	g2 := globalsAt(tempDir(t))
	g2.API = srv.URL
	g2.Insecure = true
	// The credentials now live next to the config; reuse the same directory.
	g2.configPath = g.configPath
	out, err = captureRoot(t, g2, "auth", "whoami", "--json")
	if err != nil || !strings.Contains(out, `"userId":"U9"`) {
		t.Fatalf("whoami: %q err=%v", out, err)
	}
	g3 := globalsAt(tempDir(t))
	g3.configPath = g.configPath
	g3.API = srv.URL
	g3.Insecure = true
	out, err = captureRoot(t, g3, "auth", "logout", "--json")
	if err != nil || !strings.Contains(out, `"event":"signed_out"`) {
		t.Fatalf("logout: %q err=%v", out, err)
	}
}

func TestAuthLoginAutoRefreshesLease(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kid := entitlements.DerivedKeyID(pub)
	t.Setenv(entitlements.PlanVerifyKeysEnv, fmt.Sprintf(`{%q:%q}`, kid, base64.StdEncoding.EncodeToString(pub)))

	dir := tempDir(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/me", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"userId": "U9", "email": "pro@example.test", "name": "Pro", "plan": "pro",
		})
	})
	mux.HandleFunc("/v1/leases", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			FP string `json:"fp"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		l, _ := entitlements.ProLeaseTemplate(dir, time.Now(), 8*time.Hour)
		l.FP = body.FP
		tok, _ := entitlements.SignPlanLease(priv, kid, l)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"lease":     tok,
			"plan":      "pro",
			"expiresAt": l.EXP,
		})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	old := openURL
	t.Cleanup(func() { openURL = old })
	openURL = func(loginURL string) error {
		u, _ := url.Parse(loginURL)
		q := u.Query()
		redirect, _ := url.Parse(q.Get("redirect"))
		rq := redirect.Query()
		rq.Set("state", q.Get("state"))
		rq.Set("code", "pro-token")
		redirect.RawQuery = rq.Encode()
		go func() {
			if resp, err := http.Get(redirect.String()); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}

	g := globalsAt(dir)
	g.API = srv.URL
	g.Insecure = true
	out, err := captureRoot(t, g, "auth", "login", "--json")
	if err != nil || !strings.Contains(out, `"leaseExpiresAt"`) {
		t.Fatalf("auth login did not auto-refresh lease: out=%q err=%v", out, err)
	}
	m := entitlements.NewManager(dir, 0)
	if e, lerr := m.LoadLease(); lerr != nil || e.Plan != "pro" || !e.Feature("diff") {
		t.Fatalf("stored lease after login = %+v err=%v", e, lerr)
	}
}

func TestUpdateCheckWithFakeFeed(t *testing.T) {
	t.Setenv(update.NoUpdateEnv, "")
	cases := []struct {
		version string
		want    string
	}{
		{"9.9.9", `"updateAvailable":true`},
		{"dev", `"updateAvailable":false`},
	}
	for _, tc := range cases {
		feed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/latest.json" {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"version": tc.version})
		}))
		t.Setenv(update.BaseEnv, feed.URL)
		g := globalsAt(tempDir(t))
		out, err := captureRoot(t, g, "update", "--check", "--json")
		feed.Close()
		if err != nil || !strings.Contains(out, tc.want) {
			t.Fatalf("update %s: code=%v out=%s err=%v", tc.version, exitcode.CodeOf(err), out, err)
		}
	}
}

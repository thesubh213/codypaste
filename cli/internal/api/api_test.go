package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/credentials"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func testClient(t *testing.T, base string) *Client {
	t.Helper()
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	c, err := New(base, "default", true, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SetStore(&credentials.Store{Dir: t.TempDir(), Profile: "default"}); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestTransportPolicy(t *testing.T) {
	if _, err := New("http://example.com", "", false, time.Second); err == nil {
		t.Fatal("plaintext non-loopback must be refused")
	}
	if _, err := New("http://127.0.0.1:9999", "", false, time.Second); err == nil {
		t.Fatal("plaintext loopback needs --insecure-localhost")
	}
	if _, err := New("http://127.0.0.1:9999", "", true, time.Second); err != nil {
		t.Fatalf("insecure loopback rejected: %v", err)
	}
	if _, err := New("https://api.example.com", "", false, time.Second); err != nil {
		t.Fatalf("https rejected: %v", err)
	}
	if _, err := New("ftp://example.com", "", false, time.Second); err == nil {
		t.Fatal("unsupported scheme must be refused")
	}
	if _, err := New("not a url", "", false, time.Second); err == nil {
		t.Fatal("invalid URL must be refused")
	}
}

func TestParseShareURL(t *testing.T) {
	cases := []struct {
		raw, pad, token string
		wantErr         bool
	}{
		{"https://codypaste.link/p/7FQ2K9XW3MBT", "7FQ2K9XW3MBT", "", false},
		{"https://codypaste.link/p/7FQ2K9XW3MBT#tok", "7FQ2K9XW3MBT", "tok", false},
		{"https://codypaste.link/p/7FQ2K9XW3MBT#lease=abc", "7FQ2K9XW3MBT", "abc", false},
		{"https://codypaste.link/p/7FQ2K9XW3MBT?token=q", "7FQ2K9XW3MBT", "q", false},
		{"codypaste.link/p/ABC", "ABC", "", false},
		{"ABC123", "ABC123", "", false},
		{"", "", "", true},
		{"https://codypaste.link/", "", "", true},
	}
	for _, c := range cases {
		pad, token, err := ParseShareURL(c.raw)
		if c.wantErr {
			if err == nil {
				t.Fatalf("%q: expected an error", c.raw)
			}
			continue
		}
		if err != nil || pad != c.pad || token != c.token {
			t.Fatalf("%q -> pad=%q token=%q err=%v", c.raw, pad, token, err)
		}
	}
}

func TestRunLifecycle(t *testing.T) {
	var gotBody map[string]any
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/runs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST", http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(Run{
			RunID: "RUN1", Tier: "wasm", Language: "go", Status: "queued",
			Limits: RunLimits{WallMs: 10000}, Channel: RunChannel{Kind: "run", ID: "RUN1"},
		})
	})
	mux.HandleFunc("/v1/runs/RUN1", func(w http.ResponseWriter, r *http.Request) {
		code := 0
		_ = json.NewEncoder(w).Encode(Run{RunID: "RUN1", Status: "succeeded", ExitCode: &code})
	})
	mux.HandleFunc("/v1/runs/RUN1/chunks", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") != "" {
			t.Errorf("after = %q", r.URL.Query().Get("after"))
		}
		_ = json.NewEncoder(w).Encode([]RunChunk{
			{Seq: 0, Stream: "stdout", Data: "hello\n"},
			{Seq: 1, Stream: "stderr", Data: "warn\n"},
		})
	})
	mux.HandleFunc("/v1/runs/RUN1/cancel", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := testClient(t, srv.URL)
	ctx := context.Background()
	run, err := c.StartRun(ctx, "FILE1", "go", "", "input")
	if err != nil {
		t.Fatal(err)
	}
	if run.RunID != "RUN1" || run.Tier != "wasm" {
		t.Fatalf("run = %+v", run)
	}
	if gotBody["fileId"] != "FILE1" || gotBody["language"] != "go" || gotBody["stdin"] != "input" {
		t.Fatalf("request body = %+v", gotBody)
	}
	cur, err := c.GetRun(ctx, "RUN1", false)
	if err != nil {
		t.Fatal(err)
	}
	if !RunFinished(cur.Status) {
		t.Fatalf("status = %q", cur.Status)
	}
	chunks, err := c.GetRunChunks(ctx, "RUN1", -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 2 || chunks[1].Data != "warn\n" {
		t.Fatalf("chunks = %+v", chunks)
	}
	if err := c.CancelRun(ctx, "RUN1"); err != nil {
		t.Fatal(err)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := map[int]int{
		401: exitcode.Auth,
		402: exitcode.Premium,
		429: exitcode.Network,
		404: exitcode.NotFound,
		413: exitcode.Constraint,
		409: exitcode.Refused,
		403: exitcode.Refused,
		500: exitcode.Network,
		418: exitcode.Generic,
	}
	c := testClient(t, "https://api.example.com")
	for status, want := range cases {
		resp := &http.Response{StatusCode: status, Header: http.Header{"Retry-After": {"1"}}}
		err := c.mapError(resp, []byte(`{"detail":"boom","status":`+itoa(status)+`}`))
		if got := exitcode.CodeOf(err); got != want {
			t.Fatalf("status %d -> code %d (%v), want %d", status, got, err, want)
		}
	}
}

func TestRunFinishedStatuses(t *testing.T) {
	for _, s := range []string{"succeeded", "failed", "canceled", "timed_out", "error"} {
		if !RunFinished(s) {
			t.Fatalf("%q should be terminal", s)
		}
	}
	for _, s := range []string{"queued", "running", "starting", ""} {
		if RunFinished(s) {
			t.Fatalf("%q should not be terminal", s)
		}
	}
}

func TestWSUrlAndCookieHeader(t *testing.T) {
	c := testClient(t, "https://api.example.com")
	if got := c.WSUrl(); got != "wss://api.example.com" {
		t.Fatalf("ws url = %q", got)
	}
	if got := c.CookieHeader(); got != "" {
		t.Fatalf("cookie header = %q", got)
	}
}

func TestLoginFlowLoopback(t *testing.T) {
	c := testClient(t, "https://api.example.test")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	creds, err := c.LoginFlow(ctx, func(loginURL string) error {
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
		rq.Set("code", "tok123")
		redirect.RawQuery = rq.Encode()
		go func() {
			resp, err := http.Get(redirect.String())
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "tok123" {
		t.Fatalf("token = %q", creds.Token)
	}
	stored, err := c.Store.Load()
	if err != nil || stored == nil || stored.Token != "tok123" {
		t.Fatalf("stored credentials = %+v err=%v", stored, err)
	}
}

// A callback with the wrong state is not our browser returning: it must be
// ignored, not abort the login. The genuine callback afterwards completes it.
func TestLoginFlowIgnoresWrongState(t *testing.T) {
	c := testClient(t, "https://api.example.test")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	creds, err := c.LoginFlow(ctx, func(loginURL string) error {
		u, _ := url.Parse(loginURL)
		redirect, _ := url.Parse(u.Query().Get("redirect"))
		state := u.Query().Get("state")

		hit := func(st, code string) {
			rq := redirect.Query()
			rq.Set("state", st)
			rq.Set("code", code)
			target := *redirect
			target.RawQuery = rq.Encode()
			resp, herr := http.Get(target.String())
			if herr == nil {
				resp.Body.Close()
			}
		}
		go func() {
			hit("wrong", "stray-tok")
			hit(state, "tok")
		}()
		return nil
	}, io.Discard)
	if err != nil {
		t.Fatalf("login flow = %v", err)
	}
	if creds == nil || creds.Token != "tok" {
		t.Fatalf("creds = %+v, want the genuine callback token", creds)
	}
}

func TestLoginFlowExchangesCode(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/auth/exchange", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "POST", http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			Code  string `json:"code"`
			State string `json:"state"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body.Code != "one-time-code" || body.State == "" {
			http.Error(w, "bad exchange", http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": "exchanged-session-token"})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c := testClient(t, srv.URL)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	creds, err := c.LoginFlow(ctx, func(loginURL string) error {
		u, _ := url.Parse(loginURL)
		q := u.Query()
		redirect, _ := url.Parse(q.Get("redirect"))
		rq := redirect.Query()
		rq.Set("state", q.Get("state"))
		rq.Set("code", "one-time-code")
		rq.Set("exchange", "1")
		redirect.RawQuery = rq.Encode()
		go func() {
			if resp, err := http.Get(redirect.String()); err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if creds.Token != "exchanged-session-token" {
		t.Fatalf("exchanged token = %q", creds.Token)
	}
}

func itoa(n int) string {
	const digits = "0123456789"
	if n == 0 {
		return "0"
	}
	var b strings.Builder
	for n > 0 {
		b.WriteByte(digits[n%10])
		n /= 10
	}
	out := []byte(b.String())
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

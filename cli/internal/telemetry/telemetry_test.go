package telemetry

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
)

func TestEnabled(t *testing.T) {
	t.Setenv("CODYPASTE_TELEMETRY", "")
	t.Setenv("CODYPASTE_TELEMETRY_URL", "")
	if Enabled() {
		t.Fatal("telemetry must be inert without an endpoint")
	}
	t.Setenv("CODYPASTE_TELEMETRY_URL", "http://example.test")
	if !Enabled() {
		t.Fatal("an endpoint should enable telemetry by default (opt-out)")
	}
	for _, off := range []string{"off", "false", "0", "no"} {
		t.Setenv("CODYPASTE_TELEMETRY", off)
		if Enabled() {
			t.Fatalf("%q should disable telemetry", off)
		}
	}
}

func TestRecordThrottlesAndRedacts(t *testing.T) {
	var calls atomic.Int32
	var mu sync.Mutex
	var payload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		payload = body
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	t.Setenv("CODYPASTE_TELEMETRY", "on")
	t.Setenv("CODYPASTE_TELEMETRY_URL", srv.URL)
	dir := t.TempDir()
	Record(dir, "connect")
	Record(dir, "connect")
	if calls.Load() != 1 {
		t.Fatalf("expected one request per day, got %d", calls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	if payload["command"] != "connect" {
		t.Fatalf("payload = %+v", payload)
	}
	if _, ok := payload["installId"]; !ok {
		t.Fatalf("no install id: %+v", payload)
	}
	for _, forbidden := range []string{"path", "file", "token", "content"} {
		if _, ok := payload[forbidden]; ok {
			t.Fatalf("payload leaks %q: %+v", forbidden, payload)
		}
	}
}

func TestRecordOffSendsNothing(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
	}))
	defer srv.Close()
	t.Setenv("CODYPASTE_TELEMETRY", "off")
	t.Setenv("CODYPASTE_TELEMETRY_URL", srv.URL)
	Record(t.TempDir(), "version")
	if calls.Load() != 0 {
		t.Fatalf("telemetry sent while off: %d", calls.Load())
	}
}

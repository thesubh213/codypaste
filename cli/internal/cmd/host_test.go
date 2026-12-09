package cmd

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/control"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/store"
)

// hostFixture starts a real offline relay plus its control endpoint and
// registers the pair as the active session, so the `host` commands talk to a
// live process exactly as they do in production.
func hostFixture(t *testing.T, dir, pin string) (*relay.Server, *store.Store) {
	t.Helper()
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	src := filepath.Join(dir, "lesson.py")
	if err := os.WriteFile(src, []byte("print('hi')\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	id, err := g.Identity()
	if err != nil {
		t.Fatal(err)
	}
	srv, err := relay.New(relay.Config{
		Mode:        relay.ModeOffline,
		SessionID:   "HOSTCTRL0001",
		SessionName: "Original Room",
		HostName:    "host",
		Docs:        []relay.DocConfig{{ID: "d1", Name: "lesson.py", Language: "python", Initial: "print('hi')\n"}},
		Bind:        "127.0.0.1",
		Port:        0,
		Pin:         pin,
		MaxPeers:    4,
		TTL:         30 * time.Minute,
		Discover:    false,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv.SetIdentity(id)
	if err := srv.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Stop() })

	ctrl, err := control.Start(control.Handler{
		Status: func() control.Status {
			info := srv.Info()
			return control.Status{
				SessionID: info.SessionID, Session: info.Session, ShortID: info.ShortID,
				File: src, Language: "python", Mode: "offline", Role: relay.RoleEditor,
				State: "CLEAN", Pin: pin, URL: srv.URL(), ExpiresAt: info.ExpiresAt,
			}
		},
		RotatePIN: srv.SetPin,
		ExtendTTL: srv.ExtendTTL,
		Rename:    srv.Rename,
		Devices: func() []control.Device {
			views := srv.Devices()
			out := make([]control.Device, 0, len(views))
			for _, v := range views {
				out = append(out, control.Device{
					Name: v.Name, Role: v.Role, Created: v.Created,
					Expires: v.Expires, Revoked: v.Revoked, Connected: v.Connected,
				})
			}
			return out
		},
		RevokeDevice: func(name string) error {
			ok, err := srv.RevokeDevice(name)
			if err != nil {
				return err
			}
			if !ok {
				return exitcode.NotFoundf("device %q not paired", name)
			}
			return nil
		},
		Stop: func() { _ = srv.Stop() },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ctrl.Close() })

	if err := st.RegisterActive(store.Active{
		ID: "HOSTCTRL1", PID: os.Getpid(), ControlURL: ctrl.URL(), ControlToken: ctrl.Token(),
		SessionID: "HOSTCTRL0001", File: src, Language: "python", Mode: "offline",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.UnregisterActive("HOSTCTRL1") })
	return srv, st
}

func TestHostPinRotates(t *testing.T) {
	dir := tempDir(t)
	srv, _ := hostFixture(t, dir, "4821")

	if _, err := captureRoot(t, globalsAt(dir), "host", "pin", "9137"); err != nil {
		t.Fatalf("host pin: %v", err)
	}
	if !srv.PinRequired() {
		t.Fatal("the relay should still require a PIN after the rotation")
	}

	out, err := captureRoot(t, globalsAt(dir), "host", "pin", "--random")
	if err != nil {
		t.Fatalf("host pin --random: %v", err)
	}
	if !strings.Contains(out, "room PIN is now") {
		t.Fatalf("random rotation output = %s", out)
	}

	// Malformed PINs are usage errors, not silent successes.
	for _, bad := range []string{"12", "1234567", "abcd"} {
		if _, err := captureRoot(t, globalsAt(dir), "host", "pin", bad); exitcode.CodeOf(err) != exitcode.Usage {
			t.Fatalf("host pin %q: expected a usage error, got %v", bad, err)
		}
	}
}

func TestHostRenameAndInfo(t *testing.T) {
	dir := tempDir(t)
	srv, _ := hostFixture(t, dir, "4821")

	if _, err := captureRoot(t, globalsAt(dir), "host", "rename", "Physics 101"); err != nil {
		t.Fatalf("host rename: %v", err)
	}
	if got := srv.Info().Session; got != "Physics 101" {
		t.Fatalf("relay session name = %q", got)
	}

	out, err := captureRoot(t, globalsAt(dir), "host", "info", "--json")
	if err != nil {
		t.Fatalf("host info: %v", err)
	}
	for _, want := range []string{`"event":"host_info"`, `"session":"Physics 101"`, `"pinRequired":true`} {
		if !strings.Contains(out, want) {
			t.Fatalf("host info missing %q: %s", want, out)
		}
	}

	human, err := captureRoot(t, globalsAt(dir), "host", "info")
	if err != nil {
		t.Fatalf("host info human: %v", err)
	}
	for _, want := range []string{"code", "pin", "expires"} {
		if !strings.Contains(human, want) {
			t.Fatalf("host info panel missing %q:\n%s", want, human)
		}
	}
}

func TestHostExtendMovesTheDeadline(t *testing.T) {
	dir := tempDir(t)
	srv, _ := hostFixture(t, dir, "")

	before := srv.ExpiresAt()
	out, err := captureRoot(t, globalsAt(dir), "host", "extend", "5m", "--json")
	if err != nil {
		t.Fatalf("host extend: %v", err)
	}
	if !strings.Contains(out, `"event":"host_extend"`) {
		t.Fatalf("extend output = %s", out)
	}
	if !srv.ExpiresAt().After(before) {
		t.Fatalf("the deadline did not move: %v -> %v", before, srv.ExpiresAt())
	}

	if _, err := captureRoot(t, globalsAt(dir), "host", "extend", "soon"); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("bad duration: %v", err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "host", "extend", "24h"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("over the cap: %v", err)
	}
}

func TestHostStopEndsTheSession(t *testing.T) {
	dir := tempDir(t)
	srv, _ := hostFixture(t, dir, "")

	if _, err := captureRoot(t, globalsAt(dir), "host", "stop"); err != nil {
		t.Fatalf("host stop: %v", err)
	}
	select {
	case <-srv.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the relay did not stop")
	}
}

// TestHostWithoutARunningSessionIsClear covers the error path a user hits when
// they run `host` with nothing live.
func TestHostWithoutARunningSessionIsClear(t *testing.T) {
	dir := tempDir(t)
	for _, args := range [][]string{
		{"host", "info"},
		{"host", "pin", "4821"},
		{"host", "extend", "5m"},
		{"host", "rename", "x"},
		{"host", "stop"},
	} {
		_, err := captureRoot(t, globalsAt(dir), args...)
		if err == nil {
			t.Fatalf("%v should fail without a running session", args)
		}
		if !strings.Contains(err.Error(), "not running") && !strings.Contains(err.Error(), "no session") {
			t.Fatalf("%v: unclear error %q", args, err)
		}
	}
}

func TestHostDevicesAndRevoke(t *testing.T) {
	dir := tempDir(t)
	srv, _ := hostFixture(t, dir, "4821")
	id, err := globalsAt(dir).Identity()
	if err != nil {
		t.Fatal(err)
	}
	out, err := captureRoot(t, globalsAt(dir), "host", "devices")
	if err != nil || !strings.Contains(out, "no paired devices") {
		t.Fatalf("empty devices = %q err=%v", out, err)
	}
	pOut, err := captureRoot(t, globalsAt(dir), "host", "devices", "--json")
	if err != nil || !strings.Contains(pOut, `"devices":[]`) {
		t.Fatalf("json empty devices = %q err=%v", pOut, err)
	}
	pairTok, _ := srv.NewPairToken()
	reqBody := `{"token":"` + pairTok + `","publicKey":"` + id.PublicKeyBase64() + `","name":"ayesha"}`
	resp, perr := http.Post(srv.URL()+"/pair", "application/json", strings.NewReader(reqBody))
	if perr != nil {
		t.Fatal(perr)
	}
	resp.Body.Close()

	out, err = captureRoot(t, globalsAt(dir), "host", "devices")
	if err != nil || !strings.Contains(out, "ayesha") {
		t.Fatalf("devices = %q err=%v", out, err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "host", "revoke", "ayesha"); err != nil {
		t.Fatalf("host revoke: %v", err)
	}
	out, err = captureRoot(t, globalsAt(dir), "host", "devices")
	if err != nil || !strings.Contains(out, "ayesha") || !strings.Contains(out, "revoked") {
		t.Fatalf("devices after revoke = %q err=%v", out, err)
	}
	jOut, err := captureRoot(t, globalsAt(dir), "host", "devices", "--json")
	if err != nil || !strings.Contains(jOut, `"revoked":true`) {
		t.Fatalf("json devices after revoke = %q err=%v", jOut, err)
	}
}

package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCanonicalDomainDefaults(t *testing.T) {
	if DefaultAPI != "https://api.codypaste.link" {
		t.Fatalf("DefaultAPI = %q", DefaultAPI)
	}
	if DefaultAppURL != "https://codypaste.link" {
		t.Fatalf("DefaultAppURL = %q", DefaultAppURL)
	}
	t.Setenv("CODYPASTE_API", "")
	t.Setenv("CODYPASTE_APP_URL", "")
	t.Setenv("CODYPASTE_PROFILE", "")
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.toml"), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API != "https://api.codypaste.link" {
		t.Fatalf("resolved api = %q", cfg.API)
	}
	if cfg.AppURL != "https://codypaste.link" {
		t.Fatalf("resolved app_url = %q", cfg.AppURL)
	}
	values, ok := cfg.GetKey("app_url")
	if !ok || values != "https://codypaste.link" {
		t.Fatalf("config get app_url = %v (%v)", values, ok)
	}
}

// Profile names reach file paths, so traversal-shaped names must be refused
// at load time no matter which layer (flag, env, file) supplied them.
func TestProfileNameValidation(t *testing.T) {
	t.Setenv("CODYPASTE_PROFILE", "")
	absent := filepath.Join(t.TempDir(), "absent.toml")
	for _, bad := range []string{"../escape", "..\\escape", "a/b", "a:b", ".", "..", "has space", ""} {
		if bad == "" {
			continue // empty falls through to the default profile
		}
		if _, err := Load(absent, Overrides{Profile: bad}); err == nil {
			t.Fatalf("profile %q accepted", bad)
		}
	}
	for _, good := range []string{"default", "work", "my-profile_2", "a.b"} {
		cfg, err := Load(absent, Overrides{Profile: good})
		if err != nil {
			t.Fatalf("profile %q rejected: %v", good, err)
		}
		if cfg.Profile != good {
			t.Fatalf("profile = %q, want %q", cfg.Profile, good)
		}
	}
	// A hostile default_profile in the file is refused the same way.
	path := writeConfig(t, "default_profile = \"../escape\"\n")
	if _, err := Load(path, Overrides{}); err == nil {
		t.Fatal("hostile default_profile accepted")
	}
}

func TestDefaults(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.toml"), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API != DefaultAPI {
		t.Fatalf("api = %q", cfg.API)
	}
	if cfg.File.Sync.DebounceMS != DefaultDebounceMS {
		t.Fatalf("debounce = %d", cfg.File.Sync.DebounceMS)
	}
	if cfg.File.Sync.MaxFileBytes != DefaultMaxBytes {
		t.Fatalf("max bytes = %d", cfg.File.Sync.MaxFileBytes)
	}
	if cfg.File.Serve.Port != DefaultServePort || cfg.File.Serve.MaxPeers != DefaultMaxPeers {
		t.Fatalf("serve defaults = %+v", cfg.File.Serve)
	}
	if !cfg.File.Entitlements.GraceOffline {
		t.Fatal("grace_offline should default true")
	}
}

func TestFlagBeatsEnvBeatsProfile(t *testing.T) {
	path := writeConfig(t, `
default_profile = "work"

[profiles.work]
api = "https://profile.example"
app_url = "https://app.example"
`)
	t.Setenv("CODYPASTE_API", "https://env.example")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.API != "https://env.example" {
		t.Fatalf("env should beat the profile, got %q", cfg.API)
	}
	if cfg.AppURL != "https://app.example" {
		t.Fatalf("profile app_url = %q", cfg.AppURL)
	}
	cfg2, err := Load(path, Overrides{API: "https://flag.example"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg2.API != "https://flag.example" {
		t.Fatalf("flag should win, got %q", cfg2.API)
	}
}

func TestSourceReporting(t *testing.T) {
	path := writeConfig(t, `
[profiles.work]
api = "https://p.example"
`)
	t.Setenv("CODYPASTE_PROFILE", "work")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, s := range cfg.List() {
		sources[s.Key] = s.Source
	}
	if sources["api"] != "profile" {
		t.Fatalf("api source = %q", sources["api"])
	}
	if sources["sync.debounce_ms"] != "default" {
		t.Fatalf("debounce source = %q", sources["sync.debounce_ms"])
	}
}

func TestValidation(t *testing.T) {
	cfg, err := Load(filepath.Join(t.TempDir(), "absent.toml"), Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("sync.conflict", "nonsense"); err == nil {
		t.Fatal("expected an invalid conflict policy to fail")
	}
	if err := cfg.SetKey("serve.max_peers", "99"); err == nil {
		t.Fatal("expected 99 peers to fail")
	}
	if err := cfg.SetKey("serve.max_peers", "50"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("unknown.key", "1"); err == nil {
		t.Fatal("expected an unknown key to fail")
	}
}

func TestSaveAndReload(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("serve.port", "7444"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("sync.conflict", "remote"); err != nil {
		t.Fatal(err)
	}
	cfg.UpsertDevice("ayesha", Device{Host: "192.168.1.42:7331", PinnedKey: "ed25519:abc"})
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if os.PathSeparator != '\\' && info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o", info.Mode().Perm())
	}
	again, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if again.File.Serve.Port != 7444 || again.File.Sync.Conflict != "remote" {
		t.Fatalf("reloaded = %+v", again.File)
	}
	if d, ok := again.Device("ayesha"); !ok || d.Host != "192.168.1.42:7331" {
		t.Fatalf("device = %+v", d)
	}
	if err := again.RenameDevice("ayesha", "ayesha-laptop"); err != nil {
		t.Fatal(err)
	}
	if !again.RemoveDevice("ayesha-laptop") {
		t.Fatal("expected removal to succeed")
	}
	if again.RemoveDevice("ayesha-laptop") {
		t.Fatal("expected a second removal to report not found")
	}
}

func TestInvalidTOMLRejected(t *testing.T) {
	path := writeConfig(t, "this is = = not toml")
	if _, err := Load(path, Overrides{}); err == nil {
		t.Fatal("expected invalid TOML to fail")
	}
}

func TestConfigPathEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "env-config.toml")
	t.Setenv("CODYPASTE_CONFIG", path)
	got, err := DefaultPath()
	if err != nil || got != path {
		t.Fatalf("DefaultPath = %q err=%v", got, err)
	}
}

func TestUnsetProfileAndDevice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.UpsertDevice("peer", Device{Host: "192.168.1.42:7331"})
	cfg.File.Profiles["work"] = Profile{API: "https://profile.example"}
	if err := cfg.UnsetKey("devices.peer"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Device("peer"); ok {
		t.Fatal("device survived unset")
	}
	if err := cfg.UnsetKey("profiles.work"); err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.File.Profiles["work"]; ok {
		t.Fatal("profile survived unset")
	}
	if err := cfg.UnsetKey("devices.ghost"); err != nil {
		t.Fatalf("unset should be idempotent for a missing device: %v", err)
	}
	if err := cfg.UnsetKey("sync.debounce_ms"); err == nil {
		t.Fatal("unsetting a scalar should explain it cannot be removed")
	}
}

// The keys GUIDE.md documents must be unsettable and fall back to their
// defaults after a save/reload cycle.
func TestUnsetDocumentedKeys(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	for key, value := range map[string]string{
		"serve.port":      "7444",
		"serve.max_peers": "40",
		"serve.listen":    "localhost",
		"serve.firewall":  "off",
		"serve.tls":       "true",
		"serve.discover":  "false",
		"sync.conflict":   "local",
	} {
		if err := cfg.SetKey(key, value); err != nil {
			t.Fatalf("set %s: %v", key, err)
		}
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{
		"serve.port", "serve.max_peers", "serve.listen", "serve.firewall",
		"serve.tls", "serve.discover", "sync.conflict",
	} {
		if err := cfg.UnsetKey(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if again.File.Serve.Port != DefaultServePort || again.File.Serve.MaxPeers != DefaultMaxPeers {
		t.Fatalf("serve defaults not restored: %+v", again.File.Serve)
	}
	if again.File.Serve.Listen != "private" {
		t.Fatalf("listen = %q, want the private default", again.File.Serve.Listen)
	}
	if again.File.Serve.Firewall != "auto" || !again.File.Serve.TLSEnabled() {
		t.Fatalf("firewall/tls = %q/%v", again.File.Serve.Firewall, again.File.Serve.TLSEnabled())
	}
	if again.File.Serve.Discover != nil && !*again.File.Serve.Discover {
		t.Fatal("discover did not fall back to the on default")
	}
	if again.File.Sync.Conflict != "ask" {
		t.Fatalf("conflict = %q, want ask", again.File.Sync.Conflict)
	}
}

func TestSetAPIAndAppURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("api", "https://api.example.test"); err != nil {
		t.Fatal(err)
	}
	if err := cfg.SetKey("app_url", "https://app.example.test"); err != nil {
		t.Fatal(err)
	}
	if cfg.API != "https://api.example.test" || cfg.AppURL != "https://app.example.test" {
		t.Fatalf("effective values = %q / %q", cfg.API, cfg.AppURL)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	again, err := Load(path, Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if again.API != cfg.API || again.AppURL != cfg.AppURL {
		t.Fatalf("reloaded = %q / %q", again.API, again.AppURL)
	}
	if err := again.UnsetKey("api"); err != nil {
		t.Fatal(err)
	}
	if err := again.UnsetKey("app_url"); err != nil {
		t.Fatal(err)
	}
	if err := again.Save(); err != nil {
		t.Fatal(err)
	}
	third, err := Load(path, Overrides{API: ""})
	if err != nil {
		t.Fatal(err)
	}
	if third.API != DefaultAPI || third.AppURL != DefaultAppURL {
		t.Fatalf("defaults not restored: %q / %q", third.API, third.AppURL)
	}
}

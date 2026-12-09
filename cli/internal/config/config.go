// Package config loads, resolves, and persists CLI configuration.
//
// Precedence (highest first): flag > CODYPASTE_* environment > profile > default.
package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
)

// Defaults.
const (
	DefaultAPI        = "https://api.codypaste.link"
	DefaultAppURL     = "https://codypaste.link"
	DefaultProfile    = "default"
	DefaultDebounceMS = 150
	DefaultApplyMS    = 300
	DefaultMaxBytes   = 2 * 1024 * 1024
	DefaultServePort  = 7331
	DefaultMaxPeers   = 25
	DefaultCacheTTL   = 300
)

// Profile is one named endpoint profile.
type Profile struct {
	API        string `toml:"api,omitempty" json:"api,omitempty"`
	AppURL     string `toml:"app_url,omitempty" json:"app_url,omitempty"`
	EditorHint string `toml:"editor_hint,omitempty" json:"editorHint,omitempty"`
}

// Sync holds file-binding defaults.
type Sync struct {
	DebounceMS    int    `toml:"debounce_ms,omitempty" json:"debounceMs"`
	ApplyWindowMS int    `toml:"apply_window_ms,omitempty" json:"applyWindowMs"`
	MaxFileBytes  int64  `toml:"max_file_bytes,omitempty" json:"maxFileBytes"`
	Conflict      string `toml:"conflict,omitempty" json:"conflict"`
}

// Serve holds relay defaults.
type Serve struct {
	Listen   string `toml:"listen,omitempty" json:"listen"`
	Port     int    `toml:"port,omitempty" json:"port"`
	MaxPeers int    `toml:"max_peers,omitempty" json:"maxPeers"`
	// TLS is nil for the default (on): self-signed TLS keyed by the device
	// identity is the default transport, and an explicit false is required to
	// serve plaintext on the LAN.
	TLS *bool `toml:"tls,omitempty" json:"tls,omitempty"`
	// Discover advertises sessions over mDNS. nil means the default (on).
	Discover *bool  `toml:"discover,omitempty" json:"discover,omitempty"`
	Firewall string `toml:"firewall,omitempty" json:"firewall"`
}

// TLSEnabled reports whether the relay serves TLS: the default, unless the
// config explicitly opted out.
func (s Serve) TLSEnabled() bool {
	return s.TLS == nil || *s.TLS
}

// Device is a paired peer.
type Device struct {
	Host      string `toml:"host,omitempty" json:"host,omitempty"`
	PinnedKey string `toml:"pinned_key,omitempty" json:"pinnedKey,omitempty"`
	AddedAt   string `toml:"added_at,omitempty" json:"addedAt,omitempty"`
}

// Entitlements configures the advisory cache.
type Entitlements struct {
	CacheTTLS    int  `toml:"cache_ttl_s,omitempty" json:"cacheTtlS"`
	GraceOffline bool `toml:"grace_offline,omitempty" json:"graceOffline"`
}

// Update stores the last update check.
type Update struct {
	LastCheck   string `toml:"last_check,omitempty" json:"lastCheck,omitempty"`
	LastVersion string `toml:"last_version,omitempty" json:"lastVersion,omitempty"`
}

// File is the on-disk TOML representation.
type File struct {
	DefaultProfile string             `toml:"default_profile"`
	Language       string             `toml:"language,omitempty"`
	Profiles       map[string]Profile `toml:"profiles,omitempty"`
	Sync           Sync               `toml:"sync"`
	Serve          Serve              `toml:"serve"`
	Devices        map[string]Device  `toml:"devices,omitempty"`
	Entitlements   Entitlements       `toml:"entitlements"`
	Update         Update             `toml:"update"`
}

// Overrides are command-line values with the highest precedence.
type Overrides struct {
	API     string
	Profile string
}

// Config is the resolved configuration.
type Config struct {
	Path    string
	File    File
	Profile string
	API     string
	AppURL  string

	meta         *toml.MetaData
	graceDefined bool
}

// Setting is one effective configuration value with its source.
type Setting struct {
	Key    string `json:"key"`
	Value  any    `json:"value"`
	Source string `json:"source"`
}

// DefaultPath resolves the config file location.
func DefaultPath() (string, error) {
	if p := os.Getenv("CODYPASTE_CONFIG"); p != "" {
		return expand(p), nil
	}
	if runtime.GOOS == "windows" {
		if dir := os.Getenv("APPDATA"); dir != "" {
			return filepath.Join(dir, "codypaste", "config.toml"), nil
		}
	}
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "codypaste", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".config", "codypaste", "config.toml"), nil
}

func expand(p string) string {
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[2:])
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// Dir is the directory holding config, sessions, snapshots, and devices.
func (c *Config) Dir() string { return filepath.Dir(c.Path) }

// Load reads the config file (or defaults when absent) and resolves values.
func Load(path string, ov Overrides) (*Config, error) {
	if path == "" {
		p, err := DefaultPath()
		if err != nil {
			return nil, err
		}
		path = p
	}
	path = expand(path)
	cfg := &Config{Path: path, File: File{}}
	meta, err := toml.DecodeFile(path, &cfg.File)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("invalid config %s: %w", path, err)
		}
		cfg.meta = nil
	} else {
		cfg.meta = &meta
		cfg.graceDefined = meta.IsDefined("entitlements", "grace_offline")
	}
	cfg.applyDefaults()
	if err := cfg.resolve(ov); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (c *Config) applyDefaults() {
	if c.File.Profiles == nil {
		c.File.Profiles = map[string]Profile{}
	}
	if c.File.Devices == nil {
		c.File.Devices = map[string]Device{}
	}
	if c.File.DefaultProfile == "" {
		c.File.DefaultProfile = DefaultProfile
	}
	if c.File.Sync.DebounceMS <= 0 {
		c.File.Sync.DebounceMS = DefaultDebounceMS
	}
	if c.File.Sync.ApplyWindowMS <= 0 {
		c.File.Sync.ApplyWindowMS = DefaultApplyMS
	}
	if c.File.Sync.MaxFileBytes <= 0 {
		c.File.Sync.MaxFileBytes = DefaultMaxBytes
	}
	if c.File.Sync.Conflict == "" {
		c.File.Sync.Conflict = "ask"
	}
	if c.File.Serve.Listen == "" {
		c.File.Serve.Listen = "private"
	}
	if c.File.Serve.Port <= 0 {
		c.File.Serve.Port = DefaultServePort
	}
	if c.File.Serve.MaxPeers <= 0 {
		c.File.Serve.MaxPeers = DefaultMaxPeers
	}
	if c.File.Serve.Firewall == "" {
		c.File.Serve.Firewall = "auto"
	}
	if c.File.Entitlements.CacheTTLS <= 0 {
		c.File.Entitlements.CacheTTLS = DefaultCacheTTL
	}
	if !c.graceDefined {
		c.File.Entitlements.GraceOffline = true
	}
	c.applyEnv()
}

func (c *Config) applyEnv() {
	if v := os.Getenv("CODYPASTE_SYNC_DEBOUNCE_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.File.Sync.DebounceMS = n
		}
	}
	if v := os.Getenv("CODYPASTE_SYNC_APPLY_WINDOW_MS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.File.Sync.ApplyWindowMS = n
		}
	}
	if v := os.Getenv("CODYPASTE_SYNC_MAX_FILE_BYTES"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			c.File.Sync.MaxFileBytes = n
		}
	}
	if v := os.Getenv("CODYPASTE_SYNC_CONFLICT"); v != "" {
		c.File.Sync.Conflict = v
	}
	if v := os.Getenv("CODYPASTE_SERVE_PORT"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			c.File.Serve.Port = n
		}
	}
	if v := os.Getenv("CODYPASTE_SERVE_LISTEN"); v != "" {
		c.File.Serve.Listen = v
	}
	if v := os.Getenv("CODYPASTE_SERVE_DISCOVER"); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			c.File.Serve.Discover = &b
		}
	}
	if v := os.Getenv("CODYPASTE_FIREWALL"); v != "" {
		c.File.Serve.Firewall = v
	}
}

func (c *Config) resolve(ov Overrides) error {
	profile := ov.Profile
	if profile == "" {
		profile = os.Getenv("CODYPASTE_PROFILE")
	}
	if profile == "" {
		profile = c.File.DefaultProfile
	}
	if profile == "" {
		profile = DefaultProfile
	}
	c.Profile = profile
	p, ok := c.File.Profiles[profile]
	if !ok {
		p = Profile{}
	}
	c.API = firstNonEmpty(ov.API, os.Getenv("CODYPASTE_API"), p.API, DefaultAPI)
	c.AppURL = firstNonEmpty(os.Getenv("CODYPASTE_APP_URL"), p.AppURL, DefaultAppURL)
	if err := validate(c); err != nil {
		return err
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// validProfileName reports whether name is a safe profile identifier:
// 1-64 characters of [A-Za-z0-9._-], never "." or "..".
func validProfileName(name string) bool {
	if name == "" || len(name) > 64 || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
			r == '.' || r == '-' || r == '_'
		if !ok {
			return false
		}
	}
	return true
}

func validate(c *Config) error {
	// The profile name ends up in file paths (credentials, anonymous-cookie
	// files), so it must never contain separators or traversal segments.
	if !validProfileName(c.Profile) {
		return fmt.Errorf("invalid profile name %q (want 1-64 letters, digits, '.', '-' or '_', not '.' or '..')", c.Profile)
	}
	switch c.File.Sync.Conflict {
	case "ask", "local", "remote", "hold":
	default:
		return fmt.Errorf("invalid sync.conflict %q (want ask|local|remote|hold)", c.File.Sync.Conflict)
	}
	if c.File.Serve.Port < 1 || c.File.Serve.Port > 65535 {
		return fmt.Errorf("invalid serve.port %d", c.File.Serve.Port)
	}
	if c.File.Serve.MaxPeers < 1 || c.File.Serve.MaxPeers > 50 {
		return fmt.Errorf("invalid serve.max_peers %d (1-50)", c.File.Serve.MaxPeers)
	}
	if c.File.Sync.MaxFileBytes > 5*1024*1024 {
		return fmt.Errorf("sync.max_file_bytes exceeds the 5 MB hard limit")
	}
	switch c.File.Serve.Firewall {
	case "", "auto", "on", "off":
	default:
		return fmt.Errorf("invalid serve.firewall %q (want auto|on|off)", c.File.Serve.Firewall)
	}
	return nil
}

// Save writes the config atomically with 0600 permissions.
func (c *Config) Save() error {
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(c.File); err != nil {
		return err
	}
	return atomicWrite(c.Path, buf.Bytes(), 0o600)
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err := tmp.Chmod(mode); err != nil && !isWindows() {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func isWindows() bool { return os.PathSeparator == '\\' }

// GetKey returns an effective value for a dotted config key.
func (c *Config) GetKey(key string) (any, bool) {
	switch strings.ToLower(key) {
	case "default_profile":
		return c.File.DefaultProfile, true
	case "language":
		return firstNonEmpty(c.File.Language, i18n.Detect()), true
	case "api":
		return c.API, true
	case "app_url":
		return c.AppURL, true
	case "profile":
		return c.Profile, true
	case "sync.debounce_ms":
		return c.File.Sync.DebounceMS, true
	case "sync.apply_window_ms":
		return c.File.Sync.ApplyWindowMS, true
	case "sync.max_file_bytes":
		return c.File.Sync.MaxFileBytes, true
	case "sync.conflict":
		return c.File.Sync.Conflict, true
	case "serve.listen":
		return c.File.Serve.Listen, true
	case "serve.port":
		return c.File.Serve.Port, true
	case "serve.max_peers":
		return c.File.Serve.MaxPeers, true
	case "serve.tls":
		return c.File.Serve.TLSEnabled(), true
	case "serve.discover":
		if c.File.Serve.Discover == nil {
			return true, true
		}
		return *c.File.Serve.Discover, true
	case "serve.firewall":
		return c.File.Serve.Firewall, true
	case "entitlements.cache_ttl_s":
		return c.File.Entitlements.CacheTTLS, true
	case "entitlements.grace_offline":
		return c.File.Entitlements.GraceOffline, true
	}
	parts := strings.Split(key, ".")
	if len(parts) == 3 {
		switch parts[0] {
		case "profiles":
			p, ok := c.File.Profiles[parts[1]]
			if !ok {
				return nil, false
			}
			switch parts[2] {
			case "api":
				return p.API, true
			case "app_url":
				return p.AppURL, true
			case "editor_hint":
				return p.EditorHint, true
			}
		case "devices":
			d, ok := c.File.Devices[parts[1]]
			if !ok {
				return nil, false
			}
			switch parts[2] {
			case "host":
				return d.Host, true
			case "pinned_key":
				return d.PinnedKey, true
			case "added_at":
				return d.AddedAt, true
			}
		}
	}
	return nil, false
}

// SetKey sets a dotted config key, validating value types.
func (c *Config) SetKey(key, raw string) error {
	key = strings.ToLower(key)
	parseInt := func(min, max int64) (int64, error) {
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < min || n > max {
			return 0, fmt.Errorf("%s must be an integer between %d and %d", key, min, max)
		}
		return n, nil
	}
	switch key {
	case "default_profile":
		if raw == "" {
			return fmt.Errorf("default_profile cannot be empty")
		}
		c.File.DefaultProfile = raw
	case "language":
		code := i18n.Canonical(raw)
		if code == "" {
			return fmt.Errorf("language must be one of: %s", i18n.AvailableCodes())
		}
		c.File.Language = code
	case "api", "app_url":
		if raw == "" {
			return fmt.Errorf("%s cannot be empty", key)
		}
		p := c.File.Profiles[c.Profile]
		if key == "api" {
			p.API = raw
			c.API = raw
		} else {
			p.AppURL = raw
			c.AppURL = raw
		}
		c.File.Profiles[c.Profile] = p
	case "sync.debounce_ms":
		n, err := parseInt(1, 60_000)
		if err != nil {
			return err
		}
		c.File.Sync.DebounceMS = int(n)
	case "sync.apply_window_ms":
		n, err := parseInt(1, 60_000)
		if err != nil {
			return err
		}
		c.File.Sync.ApplyWindowMS = int(n)
	case "sync.max_file_bytes":
		n, err := parseInt(1, 5*1024*1024)
		if err != nil {
			return err
		}
		c.File.Sync.MaxFileBytes = n
	case "sync.conflict":
		switch raw {
		case "ask", "local", "remote", "hold":
			c.File.Sync.Conflict = raw
		default:
			return fmt.Errorf("sync.conflict must be ask|local|remote|hold")
		}
	case "serve.listen":
		c.File.Serve.Listen = raw
	case "serve.port":
		n, err := parseInt(1, 65535)
		if err != nil {
			return err
		}
		c.File.Serve.Port = int(n)
	case "serve.max_peers":
		n, err := parseInt(1, 50)
		if err != nil {
			return err
		}
		c.File.Serve.MaxPeers = int(n)
	case "serve.tls":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("serve.tls must be true or false")
		}
		c.File.Serve.TLS = &b
	case "serve.discover":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("serve.discover must be true or false")
		}
		c.File.Serve.Discover = &b
	case "serve.firewall":
		switch raw {
		case "auto", "on", "off":
			c.File.Serve.Firewall = raw
		default:
			return fmt.Errorf("serve.firewall must be auto, on, or off")
		}
	case "entitlements.cache_ttl_s":
		n, err := parseInt(1, 86400)
		if err != nil {
			return err
		}
		c.File.Entitlements.CacheTTLS = int(n)
	case "entitlements.grace_offline":
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("entitlements.grace_offline must be true or false")
		}
		c.File.Entitlements.GraceOffline = b
	default:
		parts := strings.Split(key, ".")
		if len(parts) == 3 && parts[0] == "profiles" && parts[1] != "" {
			p := c.File.Profiles[parts[1]]
			switch parts[2] {
			case "api":
				p.API = raw
			case "app_url":
				p.AppURL = raw
			case "editor_hint":
				p.EditorHint = raw
			default:
				return fmt.Errorf("unknown key %q", key)
			}
			c.File.Profiles[parts[1]] = p
			return nil
		}
		if len(parts) == 3 && parts[0] == "devices" && parts[1] != "" {
			d := c.File.Devices[parts[1]]
			switch parts[2] {
			case "host":
				d.Host = raw
			case "pinned_key":
				d.PinnedKey = raw
			case "added_at":
				d.AddedAt = raw
			default:
				return fmt.Errorf("unknown key %q", key)
			}
			c.File.Devices[parts[1]] = d
			return nil
		}
		return fmt.Errorf("unknown key %q", key)
	}
	return nil
}

// UnsetKey removes a key (or an entire profile/device) from the file. Keys
// whose zero value means "use the default" can be unset; a key that would
// become meaningless is rejected with an explanation.
func (c *Config) UnsetKey(key string) error {
	parts := strings.Split(strings.ToLower(key), ".")
	if len(parts) == 1 {
		switch parts[0] {
		case "api", "app_url":
			p := c.File.Profiles[c.Profile]
			if parts[0] == "api" {
				p.API = ""
			} else {
				p.AppURL = ""
			}
			c.File.Profiles[c.Profile] = p
			return nil
		case "language":
			c.File.Language = ""
			return nil
		}
	}
	if len(parts) == 2 {
		switch parts[0] + "." + parts[1] {
		case "serve.port":
			c.File.Serve.Port = 0
			return nil
		case "serve.max_peers":
			c.File.Serve.MaxPeers = 0
			return nil
		case "serve.listen":
			c.File.Serve.Listen = ""
			return nil
		case "serve.tls":
			// nil means "use the default (on)", which is what unsetting means.
			c.File.Serve.TLS = nil
			return nil
		case "serve.discover":
			// nil means "use the default (on)", which is what unsetting means.
			c.File.Serve.Discover = nil
			return nil
		case "serve.firewall":
			c.File.Serve.Firewall = ""
			return nil
		case "sync.conflict":
			c.File.Sync.Conflict = ""
			return nil
		}
	}
	if len(parts) == 2 && (parts[0] == "profiles" || parts[0] == "devices") {
		if parts[0] == "profiles" {
			delete(c.File.Profiles, parts[1])
		} else {
			delete(c.File.Devices, parts[1])
		}
		return nil
	}
	if len(parts) == 3 {
		switch parts[0] {
		case "profiles":
			p, ok := c.File.Profiles[parts[1]]
			if !ok {
				return fmt.Errorf("unknown key %q", key)
			}
			switch parts[2] {
			case "api":
				p.API = ""
			case "app_url":
				p.AppURL = ""
			case "editor_hint":
				p.EditorHint = ""
			default:
				return fmt.Errorf("unknown key %q", key)
			}
			c.File.Profiles[parts[1]] = p
			return nil
		case "devices":
			d, ok := c.File.Devices[parts[1]]
			if !ok {
				return fmt.Errorf("unknown key %q", key)
			}
			switch parts[2] {
			case "host":
				d.Host = ""
			case "pinned_key":
				d.PinnedKey = ""
			case "added_at":
				d.AddedAt = ""
			default:
				return fmt.Errorf("unknown key %q", key)
			}
			c.File.Devices[parts[1]] = d
			return nil
		}
	}
	return fmt.Errorf("cannot unset %q; use a resettable key or remove the TOML entry", key)
}

// List returns every effective value with its source.
func (c *Config) List() []Setting {
	var out []Setting
	add := func(key string, val any, source string) {
		out = append(out, Setting{Key: key, Value: val, Source: source})
	}
	src := func(key string) string {
		if envKey(key) != "" && os.Getenv(envKey(key)) != "" {
			return "env"
		}
		if c.meta != nil && c.meta.IsDefined(splitKey(key)...) {
			return "config"
		}
		return "default"
	}
	add("default_profile", c.File.DefaultProfile, src("default_profile"))
	add("language", firstNonEmpty(c.File.Language, i18n.Detect()), c.languageSource())
	add("api", c.API, c.apiSource())
	add("app_url", c.AppURL, c.appURLSource())
	add("profile", c.Profile, "resolved")
	add("sync.debounce_ms", c.File.Sync.DebounceMS, src("sync.debounce_ms"))
	add("sync.apply_window_ms", c.File.Sync.ApplyWindowMS, src("sync.apply_window_ms"))
	add("sync.max_file_bytes", c.File.Sync.MaxFileBytes, src("sync.max_file_bytes"))
	add("sync.conflict", c.File.Sync.Conflict, src("sync.conflict"))
	add("serve.listen", c.File.Serve.Listen, src("serve.listen"))
	add("serve.port", c.File.Serve.Port, src("serve.port"))
	add("serve.max_peers", c.File.Serve.MaxPeers, src("serve.max_peers"))
	add("serve.tls", c.File.Serve.TLSEnabled(), src("serve.tls"))
	add("serve.discover", c.File.Serve.Discover == nil || *c.File.Serve.Discover, c.discoverSource())
	add("serve.firewall", c.File.Serve.Firewall, src("serve.firewall"))
	add("entitlements.cache_ttl_s", c.File.Entitlements.CacheTTLS, src("entitlements.cache_ttl_s"))
	add("entitlements.grace_offline", c.File.Entitlements.GraceOffline, src("entitlements.grace_offline"))
	names := make([]string, 0, len(c.File.Devices))
	for n := range c.File.Devices {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		d := c.File.Devices[n]
		add("devices."+n+".host", d.Host, "config")
		add("devices."+n+".pinned_key", d.PinnedKey, "config")
	}
	return out
}

func (c *Config) apiSource() string {
	if os.Getenv("CODYPASTE_API") != "" {
		return "env"
	}
	if p, ok := c.File.Profiles[c.Profile]; ok && p.API != "" {
		return "profile"
	}
	return "default"
}

func (c *Config) appURLSource() string {
	if os.Getenv("CODYPASTE_APP_URL") != "" {
		return "env"
	}
	if p, ok := c.File.Profiles[c.Profile]; ok && p.AppURL != "" {
		return "profile"
	}
	return "default"
}

func (c *Config) languageSource() string {
	if os.Getenv("CODYPASTE_LANG") != "" {
		return "env"
	}
	if c.File.Language != "" {
		return "config"
	}
	return "default"
}

func (c *Config) discoverSource() string {
	if os.Getenv("CODYPASTE_SERVE_DISCOVER") != "" {
		return "env"
	}
	if c.meta != nil && c.meta.IsDefined("serve", "discover") {
		return "config"
	}
	return "default"
}

func envKey(key string) string {
	switch key {
	case "api":
		return "CODYPASTE_API"
	case "app_url":
		return "CODYPASTE_APP_URL"
	case "language":
		return "CODYPASTE_LANG"
	case "default_profile":
		return "CODYPASTE_PROFILE"
	case "sync.debounce_ms":
		return "CODYPASTE_SYNC_DEBOUNCE_MS"
	case "sync.apply_window_ms":
		return "CODYPASTE_SYNC_APPLY_WINDOW_MS"
	case "sync.max_file_bytes":
		return "CODYPASTE_SYNC_MAX_FILE_BYTES"
	case "sync.conflict":
		return "CODYPASTE_SYNC_CONFLICT"
	case "serve.port":
		return "CODYPASTE_SERVE_PORT"
	case "serve.listen":
		return "CODYPASTE_SERVE_LISTEN"
	case "serve.discover":
		return "CODYPASTE_SERVE_DISCOVER"
	case "serve.firewall":
		return "CODYPASTE_FIREWALL"
	}
	return ""
}

func splitKey(key string) []string { return strings.Split(key, ".") }

// Device returns a configured device.
func (c *Config) Device(name string) (Device, bool) {
	d, ok := c.File.Devices[name]
	return d, ok
}

// UpsertDevice stores or replaces a device.
func (c *Config) UpsertDevice(name string, d Device) {
	if d.AddedAt == "" {
		d.AddedAt = time.Now().UTC().Format(time.RFC3339)
	}
	c.File.Devices[name] = d
}

// RemoveDevice deletes a device entry.
func (c *Config) RemoveDevice(name string) bool {
	if _, ok := c.File.Devices[name]; !ok {
		return false
	}
	delete(c.File.Devices, name)
	return true
}

// RenameDevice renames a stored device.
func (c *Config) RenameDevice(oldName, newName string) error {
	d, ok := c.File.Devices[oldName]
	if !ok {
		return fmt.Errorf("device %q not found", oldName)
	}
	if _, exists := c.File.Devices[newName]; exists {
		return fmt.Errorf("device %q already exists", newName)
	}
	delete(c.File.Devices, oldName)
	c.File.Devices[newName] = d
	return nil
}

// SetLastUpdateCheck records the last update check.
func (c *Config) SetLastUpdateCheck(version string) {
	c.File.Update.LastCheck = time.Now().UTC().Format(time.RFC3339)
	c.File.Update.LastVersion = version
}

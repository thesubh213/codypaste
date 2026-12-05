// Package credentials stores the API token in the OS keychain where available,
// with a 0600 file fallback. Tokens are never printed, logged, or placed in
// process arguments.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/zalando/go-keyring"
)

const service = "codypaste"

// keychainDisabled lets headless environments and tests use the 0600 file
// fallback without touching the OS credential store.
func keychainDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("CODYPASTE_NO_KEYCHAIN")))
	return v != "" && v != "0" && v != "false" && v != "no"
}

// Credentials is a stored login.
type Credentials struct {
	Token           string    `json:"token"`
	UserID          string    `json:"userId,omitempty"`
	Email           string    `json:"email,omitempty"`
	Name            string    `json:"name,omitempty"`
	Plan            string    `json:"plan,omitempty"`
	ExpiresAt       time.Time `json:"expiresAt,omitempty"`
	AnonymousCookie string    `json:"anonymousCookie,omitempty"`
	API             string    `json:"api,omitempty"`
}

// Store reads and writes credentials for one profile.
type Store struct {
	Dir     string
	Profile string
}

func (s *Store) key() string {
	if s.Profile == "" {
		return "default"
	}
	return s.Profile
}

func (s *Store) fallbackPath() string {
	return filepath.Join(s.Dir, "credentials.json")
}

// Load returns stored credentials, or (nil, nil) when none exist.
func (s *Store) Load() (*Credentials, error) {
	if !keychainDisabled() {
		if raw, err := keyring.Get(service, s.key()); err == nil && raw != "" {
			var c Credentials
			if err := json.Unmarshal([]byte(raw), &c); err != nil {
				return nil, fmt.Errorf("keychain entry is corrupt: %w", err)
			}
			return &c, nil
		} else if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			// Keychain unavailable: fall through to the file.
		}
	}
	data, err := os.ReadFile(s.fallbackPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var all map[string]Credentials
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("credentials file is corrupt: %w", err)
	}
	c, ok := all[s.key()]
	if !ok {
		return nil, nil
	}
	return &c, nil
}

// Save stores credentials. Keychain is preferred; the file is the fallback.
func (s *Store) Save(c *Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if !keychainDisabled() {
		if err := keyring.Set(service, s.key(), string(raw)); err == nil {
			_ = s.removeFileEntry()
			return nil
		}
	}
	return s.saveFile(c)
}

func (s *Store) saveFile(c *Credentials) error {
	all := map[string]Credentials{}
	if data, err := os.ReadFile(s.fallbackPath()); err == nil {
		_ = json.Unmarshal(data, &all)
	}
	all[s.key()] = *c
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.fallbackPath(), append(raw, '\n'), 0o600)
}

func (s *Store) removeFileEntry() error {
	data, err := os.ReadFile(s.fallbackPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var all map[string]Credentials
	if err := json.Unmarshal(data, &all); err != nil {
		return nil
	}
	delete(all, s.key())
	if len(all) == 0 {
		return os.Remove(s.fallbackPath())
	}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.fallbackPath(), append(raw, '\n'), 0o600)
}

// Delete removes credentials from both stores.
func (s *Store) Delete() error {
	if !keychainDisabled() {
		_ = keyring.Delete(service, s.key())
	}
	if err := os.Remove(s.fallbackPath()); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// KeychainAvailable probes the OS keychain. It is only called by `doctor` and
// by tests, because probing can prompt the user on some platforms.
func KeychainAvailable() bool {
	if keychainDisabled() {
		return false
	}
	const probe = "codypaste-probe"
	if err := keyring.Set(service, probe, "1"); err != nil {
		return false
	}
	defer func() { _ = keyring.Delete(service, probe) }()
	v, err := keyring.Get(service, probe)
	return err == nil && v == "1"
}

// FilePath exposes the fallback location for doctor output (never its content).
func (s *Store) FilePath() string { return s.fallbackPath() }

// SetSecret stores a named secret (device tokens, pairing credentials) in the
// keychain, with the 0600 file as a fallback.
func (s *Store) SetSecret(name, value string) error {
	if !keychainDisabled() {
		user := "secret:" + s.key() + ":" + name
		if err := keyring.Set(service, user, value); err == nil {
			return nil
		}
	}
	return s.updateSecrets(func(m map[string]string) { m[name] = value })
}

// GetSecret reads a named secret.
func (s *Store) GetSecret(name string) (string, error) {
	if !keychainDisabled() {
		user := "secret:" + s.key() + ":" + name
		if v, err := keyring.Get(service, user); err == nil && v != "" {
			return v, nil
		}
	}
	raw, err := os.ReadFile(s.secretsPath())
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var all map[string]string
	if err := json.Unmarshal(raw, &all); err != nil {
		return "", err
	}
	return all[name], nil
}

// DeleteSecret removes a named secret from both stores.
func (s *Store) DeleteSecret(name string) error {
	if !keychainDisabled() {
		_ = keyring.Delete(service, "secret:"+s.key()+":"+name)
	}
	return s.updateSecrets(func(m map[string]string) { delete(m, name) })
}

func (s *Store) secretsPath() string {
	return filepath.Join(s.Dir, "secrets.json")
}

func (s *Store) updateSecrets(mutate func(map[string]string)) error {
	all := map[string]string{}
	if raw, err := os.ReadFile(s.secretsPath()); err == nil {
		_ = json.Unmarshal(raw, &all)
	}
	mutate(all)
	if len(all) == 0 {
		err := os.Remove(s.secretsPath())
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.secretsPath(), append(raw, '\n'), 0o600)
}

// Package credentials stores the API token and device secrets in the OS
// keychain where available, then in Windows-DPAPI-protected files, then in a
// 0600 plaintext file as the last resort. Tokens are never printed, logged,
// or placed in process arguments.
package credentials

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/securestore"
	"github.com/zalando/go-keyring"
)

const (
	service             = "codypaste"
	credentialsFileName = "credentials.json"
	secretsFileName     = "secrets.json"
)

// keychainDisabled lets headless environments and tests force the plaintext
// file tier; it is shared with securestore so both layers agree.
func keychainDisabled() bool { return securestore.KeychainDisabled() }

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

	// lastTier records how the most recent fallback operation stored data.
	lastTier securestore.Tier
}

func (s *Store) key() string {
	if s.Profile == "" {
		return "default"
	}
	return s.Profile
}

func (s *Store) fallbackPath() string {
	return filepath.Join(s.Dir, credentialsFileName)
}

// LastTier reports how the most recent fallback operation stored data. An
// empty result means no fallback operation has run in this process.
func (s *Store) LastTier() securestore.Tier { return s.lastTier }

// FallbackProtected reports whether the most recent fallback operation kept
// its contents secret at rest.
func (s *Store) FallbackProtected() bool {
	return s.lastTier == "" || securestore.Protected(s.lastTier)
}

// Load returns stored credentials, or (nil, nil) when none exist.
func (s *Store) Load() (*Credentials, error) {
	if !keychainDisabled() {
		if raw, err := keyring.Get(service, s.key()); err == nil && raw != "" {
			var c Credentials
			if err := json.Unmarshal([]byte(raw), &c); err != nil {
				return nil, fmt.Errorf("keychain entry is corrupt: %w", err)
			}
			s.lastTier = securestore.TierKeychain
			return &c, nil
		} else if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			// Keychain unavailable: fall through to the protected file.
		}
	}
	raw, tier, err := securestore.UnprotectFile(s.Dir, credentialsFileName)
	if err != nil {
		if errors.Is(err, securestore.ErrNotFound) {
			return nil, nil
		}
		return nil, err
	}
	s.lastTier = tier
	var all map[string]Credentials
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, fmt.Errorf("credentials file is corrupt: %w", err)
	}
	c, ok := all[s.key()]
	if !ok {
		return nil, nil
	}
	return &c, nil
}

// Save stores credentials. Keychain is preferred; protected files come next.
func (s *Store) Save(c *Credentials) error {
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	if !keychainDisabled() {
		if err := keyring.Set(service, s.key(), string(raw)); err == nil {
			s.lastTier = securestore.TierKeychain
			_ = s.removeFileEntry()
			return nil
		}
	}
	return s.saveFile(c)
}

func (s *Store) saveFile(c *Credentials) error {
	all, err := s.readAll()
	if err != nil {
		return err
	}
	all[s.key()] = *c
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	tier, err := securestore.ProtectFile(s.Dir, credentialsFileName, append(raw, '\n'))
	if err != nil {
		return err
	}
	s.lastTier = tier
	return nil
}

// readAll reads every profile from the most protected available representation.
func (s *Store) readAll() (map[string]Credentials, error) {
	all := map[string]Credentials{}
	raw, _, err := securestore.UnprotectFile(s.Dir, credentialsFileName)
	if err != nil {
		if errors.Is(err, securestore.ErrNotFound) {
			return all, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &all); err != nil {
		// Refuse to treat a corrupt file as empty: the next save would
		// overwrite every other profile's credentials.
		return nil, fmt.Errorf("credentials file is corrupt: %w", err)
	}
	return all, nil
}

func (s *Store) removeFileEntry() error {
	raw, _, err := securestore.UnprotectFile(s.Dir, credentialsFileName)
	if err != nil {
		if errors.Is(err, securestore.ErrNotFound) {
			return nil
		}
		return err
	}
	var all map[string]Credentials
	if err := json.Unmarshal(raw, &all); err != nil {
		return fmt.Errorf("credentials file is corrupt: %w", err)
	}
	if _, ok := all[s.key()]; !ok {
		return nil
	}
	delete(all, s.key())
	if len(all) == 0 {
		return securestore.DeleteFile(s.Dir, credentialsFileName)
	}
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	_, err = securestore.ProtectFile(s.Dir, credentialsFileName, append(out, '\n'))
	return err
}

// Delete removes this profile's credentials from both stores. Other
// profiles sharing the file-tier credentials file are left untouched:
// deleting the whole file would log out every profile on the machine.
func (s *Store) Delete() error {
	if !keychainDisabled() {
		_ = keyring.Delete(service, s.key())
	}
	s.lastTier = ""
	return s.removeFileEntry()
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
// keychain, with protected files as the fallback.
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
	raw, tier, err := securestore.UnprotectFile(s.Dir, secretsFileName)
	if err != nil {
		if errors.Is(err, securestore.ErrNotFound) {
			return "", nil
		}
		return "", err
	}
	s.lastTier = tier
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

func (s *Store) updateSecrets(mutate func(map[string]string)) error {
	all := map[string]string{}
	raw, _, err := securestore.UnprotectFile(s.Dir, secretsFileName)
	if err != nil && !errors.Is(err, securestore.ErrNotFound) {
		return err
	}
	if err == nil {
		if jerr := json.Unmarshal(raw, &all); jerr != nil {
			// Refuse to treat a corrupt file as empty: writing would
			// destroy every other stored secret.
			return fmt.Errorf("secrets file is corrupt: %w", jerr)
		}
	}
	mutate(all)
	if len(all) == 0 {
		return securestore.DeleteFile(s.Dir, secretsFileName)
	}
	out, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	tier, err := securestore.ProtectFile(s.Dir, secretsFileName, append(out, '\n'))
	if err != nil {
		return err
	}
	s.lastTier = tier
	return nil
}

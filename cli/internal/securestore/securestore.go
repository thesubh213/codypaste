// Package securestore protects small secret blobs at rest with the strongest
// mechanism the platform offers: the OS keychain first, then Windows DPAPI,
// then a 0600 file as an honest last resort. Every Store and Load call reports
// the tier that holds the value, so callers can surface an unprotected-storage
// warning instead of pretending.
//
// CODYPASTE_NO_KEYCHAIN=1 disables the OS-protected tiers (keychain and DPAPI)
// and forces the plaintext file tier; headless environments and tests rely on
// it. DPAPI blobs are bound to the current user on the current machine: a
// securestore.bin copied to another machine or account refuses to decrypt.
package securestore

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/zalando/go-keyring"
)

const (
	keyringService   = "codypaste"
	blobFile         = "securestore.bin"
	fileFallbackFile = "secrets-fallback.json"
	// blobLimit bounds the protected-store file; every entry is small.
	blobLimit = 8 << 20
)

// Tier names the mechanism that currently protects a value.
type Tier string

const (
	TierKeychain Tier = "keychain"
	TierDPAPI    Tier = "dpapi"
	TierFile     Tier = "file"
)

// ErrNotFound reports that no tier holds the named entry.
var ErrNotFound = errors.New("securestore: entry not found")

// errCorruptEntry marks a keychain entry that exists but cannot be decoded.
// Load fails loudly on it instead of silently downgrading to a lower tier,
// where a stale secret might be waiting.
var errCorruptEntry = errors.New("securestore: entry is corrupt")

// Protected reports whether a tier keeps its contents secret at rest.
func Protected(t Tier) bool { return t == TierKeychain || t == TierDPAPI }

// KeychainDisabled reports whether the environment forces the plaintext file
// tier. It is the documented escape hatch for headless machines and tests.
func KeychainDisabled() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("CODYPASTE_NO_KEYCHAIN")))
	return v != "" && v != "0" && v != "false" && v != "no"
}

// Store saves secret under name, preferring the highest available tier, and
// returns the tier that now holds it. Lower tiers are cleaned up so a secret
// never lives in two places.
func Store(dir, name string, secret []byte) (Tier, error) {
	if !KeychainDisabled() {
		if err := keyringSet(dir, name, secret); err == nil {
			_ = deleteDPAPI(dir, name)
			_ = deleteFileTier(dir, name)
			return TierKeychain, nil
		}
	}
	if !KeychainDisabled() && dpapiAvailable() {
		if err := dpapiStore(dir, name, secret); err == nil {
			_ = deleteFileTier(dir, name)
			return TierDPAPI, nil
		}
	}
	return TierFile, fileStore(dir, name, secret)
}

// Load returns the named secret and the tier that protected it.
func Load(dir, name string) ([]byte, Tier, error) {
	if !KeychainDisabled() {
		if raw, err := keyringGet(dir, name); err == nil {
			return raw, TierKeychain, nil
		} else if errors.Is(err, errCorruptEntry) {
			return nil, "", err
		}
		if !KeychainDisabled() && dpapiAvailable() {
			data, err := dpapiLoad(dir, name)
			if err == nil {
				return data, TierDPAPI, nil
			}
			if !errors.Is(err, ErrNotFound) {
				// The blob exists but refuses to decrypt: tampered, moved
				// across machines, or a different user. Fail loudly instead
				// of silently accepting a downgrade.
				return nil, "", fmt.Errorf("protected storage entry %q is undecryptable: %w", name, err)
			}
		}
	}
	data, err := fileLoad(dir, name)
	if err != nil {
		return nil, "", err
	}
	return data, TierFile, nil
}

// Delete removes the named entry from every tier. Missing entries are not an
// error.
func Delete(dir, name string) error {
	if !KeychainDisabled() {
		_ = keyringDelete(dir, name)
	}
	_ = deleteDPAPI(dir, name)
	_ = deleteFileTier(dir, name)
	return nil
}

// ProtectFile stores the content of a whole config file under DPAPI where
// available and removes the plaintext original; otherwise it writes the
// plaintext file exactly as given (0600) and reports TierFile.
func ProtectFile(dir, filename string, content []byte) (Tier, error) {
	if !KeychainDisabled() && dpapiAvailable() {
		if err := dpapiStore(dir, fileKey(filename), content); err != nil {
			return "", fmt.Errorf("protect %s: %w", filename, err)
		}
		if err := os.Remove(filepath.Join(dir, filename)); err != nil && !os.IsNotExist(err) {
			return "", err
		}
		return TierDPAPI, nil
	}
	if err := fsutil.WriteFileAtomic(filepath.Join(dir, filename), content, 0o600); err != nil {
		return "", err
	}
	_ = deleteDPAPI(dir, fileKey(filename))
	return TierFile, nil
}

// UnprotectFile reads a file stored by ProtectFile. A DPAPI blob that refuses
// to decrypt is a hard error, never a silent fallback.
func UnprotectFile(dir, filename string) ([]byte, Tier, error) {
	if !KeychainDisabled() && dpapiAvailable() {
		data, err := dpapiLoad(dir, fileKey(filename))
		if err == nil {
			return data, TierDPAPI, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return nil, "", fmt.Errorf("protected storage for %s is undecryptable: %w", filename, err)
		}
	}
	path := filepath.Join(dir, filename)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, "", ErrNotFound
		}
		return nil, "", err
	}
	return data, TierFile, nil
}

// DeleteFile removes a file stored by ProtectFile from every representation.
func DeleteFile(dir, filename string) error {
	_ = deleteDPAPI(dir, fileKey(filename))
	if err := os.Remove(filepath.Join(dir, filename)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func fileKey(filename string) string { return "file:" + filename }

// keyringName scopes entries to one config directory so separate profiles and
// temporary test directories never collide inside the OS credential store.
func keyringName(dir, name string) string {
	sum := sha256.Sum256([]byte(dir))
	return fmt.Sprintf("secure:%s:%s", hex12(sum), name)
}

func hex12(sum [sha256.Size]byte) string {
	const hexdigits = "0123456789abcdef"
	out := make([]byte, 12)
	for i := range out {
		out[i] = hexdigits[(sum[i/2]>>uint(4*(1-uint(i%2))))&0xf]
	}
	return string(out)
}

func keyringSet(dir, name string, secret []byte) error {
	return keyring.Set(keyringService, keyringName(dir, name), base64.StdEncoding.EncodeToString(secret))
}

func keyringGet(dir, name string) ([]byte, error) {
	v, err := keyring.Get(keyringService, keyringName(dir, name))
	if err != nil {
		if errors.Is(err, keyring.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		return nil, fmt.Errorf("keychain entry %q is corrupt: %w: %v", name, errCorruptEntry, err)
	}
	return raw, nil
}

func keyringDelete(dir, name string) error {
	err := keyring.Delete(keyringService, keyringName(dir, name))
	if err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

// blobFileMap is the on-disk shape of both backing files.
type blobFileMap struct {
	Version int               `json:"version"`
	Entries map[string]string `json:"entries"`
}

func readBlobMap(path string) (map[string]string, error) {
	raw, err := fsutil.ReadFileLimit(path, blobLimit)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return nil, err
	}
	var m blobFileMap
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%s is corrupt: %w", filepath.Base(path), err)
	}
	if m.Entries == nil {
		m.Entries = map[string]string{}
	}
	return m.Entries, nil
}

func writeBlobMap(path string, entries map[string]string) error {
	raw, err := json.MarshalIndent(blobFileMap{Version: 1, Entries: entries}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(path, append(raw, '\n'), 0o600)
}

func dpapiStore(dir, name string, secret []byte) error {
	if !dpapiAvailable() {
		return errors.New("DPAPI is not available on this platform")
	}
	blob, err := dpapiProtect(secret)
	if err != nil {
		return err
	}
	entries, err := readBlobMap(filepath.Join(dir, blobFile))
	if err != nil {
		return err
	}
	entries[name] = base64.StdEncoding.EncodeToString(blob)
	return writeBlobMap(filepath.Join(dir, blobFile), entries)
}

func dpapiLoad(dir, name string) ([]byte, error) {
	entries, err := readBlobMap(filepath.Join(dir, blobFile))
	if err != nil {
		return nil, err
	}
	b64, ok := entries[name]
	if !ok {
		return nil, ErrNotFound
	}
	blob, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("entry %q is corrupt: %w", name, err)
	}
	if !dpapiAvailable() {
		return nil, fmt.Errorf("entry %q was protected on another platform", name)
	}
	return dpapiUnprotect(blob)
}

func deleteDPAPI(dir, name string) error {
	path := filepath.Join(dir, blobFile)
	entries, err := readBlobMap(path)
	if err != nil {
		return err
	}
	if _, ok := entries[name]; !ok {
		return nil
	}
	delete(entries, name)
	if len(entries) == 0 {
		return os.Remove(path)
	}
	return writeBlobMap(path, entries)
}

func fileStore(dir, name string, secret []byte) error {
	path := filepath.Join(dir, fileFallbackFile)
	entries, err := readBlobMap(path)
	if err != nil {
		return err
	}
	entries[name] = base64.StdEncoding.EncodeToString(secret)
	return writeBlobMap(path, entries)
}

func fileLoad(dir, name string) ([]byte, error) {
	entries, err := readBlobMap(filepath.Join(dir, fileFallbackFile))
	if err != nil {
		return nil, err
	}
	b64, ok := entries[name]
	if !ok {
		return nil, ErrNotFound
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, fmt.Errorf("entry %q is corrupt: %w", name, err)
	}
	return raw, nil
}

func deleteFileTier(dir, name string) error {
	path := filepath.Join(dir, fileFallbackFile)
	entries, err := readBlobMap(path)
	if err != nil {
		return err
	}
	if _, ok := entries[name]; !ok {
		return nil
	}
	delete(entries, name)
	if len(entries) == 0 {
		return os.Remove(path)
	}
	return writeBlobMap(path, entries)
}

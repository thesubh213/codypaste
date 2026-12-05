// Package identity manages the CLI's Ed25519 device identity.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

// Identity is a device keypair.
type Identity struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// LoadOrCreate reads the identity key from dir, generating it on first use.
func LoadOrCreate(dir string) (*Identity, error) {
	path := filepath.Join(dir, "identity.key")
	raw, err := os.ReadFile(path)
	if err == nil {
		return parse(raw)
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("read identity: %w", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	id := &Identity{priv: priv, pub: pub}
	encoded := base64.StdEncoding.EncodeToString(priv.Seed())
	if err := fsutil.WriteFileAtomic(path, []byte(encoded+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("write identity: %w", err)
	}
	return id, nil
}

func parse(raw []byte) (*Identity, error) {
	s := strings.TrimSpace(string(raw))
	seed, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, fmt.Errorf("invalid identity key %q", s)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	return &Identity{priv: priv, pub: priv.Public().(ed25519.PublicKey)}, nil
}

// PublicKey returns the public key bytes.
func (i *Identity) PublicKey() ed25519.PublicKey { return i.pub }

// PublicKeyBase64 returns the public key in base64.
func (i *Identity) PublicKeyBase64() string {
	return base64.StdEncoding.EncodeToString(i.pub)
}

// Fingerprint returns a stable SHA-256 fingerprint of the public key.
func (i *Identity) Fingerprint() string {
	sum := sha256.Sum256(i.pub)
	return "ed25519:" + hex.EncodeToString(sum[:])
}

// Sign signs data.
func (i *Identity) Sign(data []byte) []byte { return ed25519.Sign(i.priv, data) }

// Verify checks a signature against a base64 public key.
func Verify(publicKeyBase64 string, data, sig []byte) error {
	pub, err := base64.StdEncoding.DecodeString(publicKeyBase64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return fmt.Errorf("invalid public key")
	}
	if !ed25519.Verify(pub, data, sig) {
		return fmt.Errorf("signature does not verify")
	}
	return nil
}

// FingerprintOf returns the fingerprint of a base64 public key.
func FingerprintOf(publicKeyBase64 string) (string, error) {
	pub, err := base64.StdEncoding.DecodeString(publicKeyBase64)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return "", fmt.Errorf("invalid public key")
	}
	sum := sha256.Sum256(pub)
	return "ed25519:" + hex.EncodeToString(sum[:]), nil
}

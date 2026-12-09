// Package identity manages the CLI's device identity: an Ed25519 keypair for
// signing and pinning. Seeds are held in protected storage (OS keychain, Windows
// DPAPI, or a 0600 file as the last resort); identity.key carries a marker
// without secret material once protection is in place.
package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/securestore"
)

const (
	secretName    = "identity"
	keyFile       = "identity.key"
	markerVersion = 2
	storageKind   = "securestore"
)

// Identity is a device keypair.
type Identity struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

// payload is what protected storage holds: the Ed25519 seed, base64.
type payload struct {
	EDSeed string `json:"edSeed"`
}

// markerFile is what identity.key contains once the seeds live in protected
// storage. It records the fingerprint so tools can report the identity while
// the file itself holds no secret material.
type markerFile struct {
	Version     int    `json:"version"`
	Storage     string `json:"storage"`
	Fingerprint string `json:"fingerprint"`
}

// LoadOrCreate reads the identity, generating it on first use. A marker file
// without protected storage is never silently regenerated: rotating the
// identity would break every device pin that trusts it.
func LoadOrCreate(dir string) (*Identity, error) {
	data, _, err := securestore.Load(dir, secretName)
	switch {
	case err == nil:
		return fromPayload(data)
	case errors.Is(err, securestore.ErrNotFound):
		// Fall through to the legacy file.
	default:
		return nil, fmt.Errorf("read identity from protected storage: %w", err)
	}

	path := filepath.Join(dir, keyFile)
	raw, rerr := os.ReadFile(path)
	switch {
	case os.IsNotExist(rerr):
		return create(dir)
	case rerr != nil:
		return nil, fmt.Errorf("read identity: %w", rerr)
	}
	if isMarker(raw) {
		return nil, fmt.Errorf("the device identity is missing from protected storage; delete %s to reset it and re-pair devices", path)
	}
	return migrateV1(dir, path, raw)
}

func create(dir string) (*Identity, error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	id, err := newIdentity(priv, pub)
	if err != nil {
		return nil, err
	}
	if err := savePayload(dir, id, priv.Seed()); err != nil {
		return nil, err
	}
	return id, nil
}

// migrateV1 imports a plaintext base64 seed file into protected storage and
// rewrites identity.key as a marker. The Ed25519 seed is preserved so existing
// pairings keep working.
func migrateV1(dir, path string, raw []byte) (*Identity, error) {
	seed, err := decodeSeed(raw)
	if err != nil {
		return nil, err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	id, err := newIdentity(priv, pub)
	if err != nil {
		return nil, err
	}
	if err := savePayload(dir, id, seed); err != nil {
		return nil, err
	}
	return id, nil
}

func savePayload(dir string, id *Identity, edSeed []byte) error {
	blob, err := json.Marshal(payload{
		EDSeed: base64.StdEncoding.EncodeToString(edSeed),
	})
	if err != nil {
		return err
	}
	if _, err := securestore.Store(dir, secretName, blob); err != nil {
		return fmt.Errorf("protect identity: %w", err)
	}
	marker, err := json.MarshalIndent(markerFile{
		Version:     markerVersion,
		Storage:     storageKind,
		Fingerprint: id.Fingerprint(),
	}, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(filepath.Join(dir, keyFile), append(marker, '\n'), 0o600)
}

func fromPayload(data []byte) (*Identity, error) {
	var p payload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, errors.New("identity storage is corrupt")
	}
	edSeed, err := base64.StdEncoding.DecodeString(p.EDSeed)
	if err != nil || len(edSeed) != ed25519.SeedSize {
		return nil, errors.New("identity storage is corrupt")
	}
	priv := ed25519.NewKeyFromSeed(edSeed)
	return newIdentity(priv, priv.Public().(ed25519.PublicKey))
}

func newIdentity(priv ed25519.PrivateKey, pub ed25519.PublicKey) (*Identity, error) {
	return &Identity{priv: priv, pub: pub}, nil
}

// isMarker reports whether the file is a v2 marker rather than a seed.
func isMarker(raw []byte) bool {
	var m markerFile
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	return m.Version == markerVersion && m.Storage == storageKind
}

// decodeSeed parses the v1 file format without echoing any of its bytes.
func decodeSeed(raw []byte) ([]byte, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		// Never echo the file contents: they hold the private seed, and even a
		// partially written key is a secret.
		return nil, errInvalidKey
	}
	return seed, nil
}

// errInvalidKey reports a malformed identity file without exposing its bytes.
var errInvalidKey = fmt.Errorf("invalid identity key (expected a base64 Ed25519 seed); delete it to generate a new identity")

// PublicKey returns the public key bytes.
func (i *Identity) PublicKey() ed25519.PublicKey { return i.pub }

// PrivateKey returns the Ed25519 private key. The relay reuses it as the TLS
// certificate key so the pinned identity fingerprint covers the transport as
// well: a certificate that does not carry this exact key is refused.
func (i *Identity) PrivateKey() ed25519.PrivateKey { return i.priv }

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

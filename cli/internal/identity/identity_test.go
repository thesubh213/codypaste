package identity

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// tempDir replaces t.TempDir: Windows can briefly keep a pending-delete file
// visible to RemoveAll, and a failed cleanup must not fail the test.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "codypaste-id-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestLoadOrCreateIsStable(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	first, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if first.Fingerprint() != second.Fingerprint() {
		t.Fatalf("identity changed: %s vs %s", first.Fingerprint(), second.Fingerprint())
	}
	if first.PublicKeyBase64() != second.PublicKeyBase64() {
		t.Fatal("public key changed")
	}
	if first.Fingerprint()[:7] != "ed25519" {
		t.Fatalf("fingerprint = %q", first.Fingerprint())
	}
}

func TestSignAndVerify(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	id, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello")
	sig := id.Sign(msg)
	if err := Verify(id.PublicKeyBase64(), msg, sig); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if err := Verify(id.PublicKeyBase64(), []byte("tampered"), sig); err == nil {
		t.Fatal("tampered message verified")
	}
	if err := Verify("not-a-key", msg, sig); err == nil {
		t.Fatal("invalid key verified")
	}
	fp, err := FingerprintOf(id.PublicKeyBase64())
	if err != nil || fp != id.Fingerprint() {
		t.Fatalf("FingerprintOf = %q err=%v", fp, err)
	}
	if _, err := FingerprintOf("bad"); err == nil {
		t.Fatal("FingerprintOf accepted a bad key")
	}
}

func TestCorruptIdentityRejected(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "identity.key"), []byte("not base64!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("corrupt identity was accepted")
	}
}

// A malformed key must never be echoed: the file holds the private seed, and a
// truncated write still leaves most of it on disk.
func TestCorruptIdentityDoesNotLeakTheSeed(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	seed := strings.Repeat("A", 88)
	if err := os.WriteFile(filepath.Join(dir, "identity.key"), []byte(seed+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreate(dir)
	if err == nil {
		t.Fatal("a non-seed key was accepted")
	}
	if strings.Contains(err.Error(), "AAAA") || strings.Contains(err.Error(), seed) {
		t.Fatalf("error leaks the key material: %v", err)
	}
}

// The v1 plaintext seed migrates into protected storage with the same
// identity, and the plaintext file is rewritten as a marker.
func TestV1SeedMigrates(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		t.Fatal(err)
	}
	seedB64 := base64.StdEncoding.EncodeToString(seed)
	if err := os.WriteFile(filepath.Join(dir, "identity.key"), []byte(seedB64), 0o600); err != nil {
		t.Fatal(err)
	}
	migrated, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	if migrated.PublicKeyBase64() != base64.StdEncoding.EncodeToString(want) {
		t.Fatal("migration changed the identity")
	}
	marker, err := os.ReadFile(filepath.Join(dir, "identity.key"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(marker), seedB64) {
		t.Fatal("the plaintext seed survived migration")
	}
	if !strings.Contains(string(marker), `"storage": "securestore"`) {
		t.Fatalf("marker file = %s", marker)
	}
	// Loading again must come from protected storage and stay stable.
	again, err := LoadOrCreate(dir)
	if err != nil || again.Fingerprint() != migrated.Fingerprint() {
		t.Fatalf("reload = %v err=%v", again.Fingerprint(), err)
	}
}

// Protected storage wins over a stale or tampered identity.key: a garbage
// marker or seed file is ignored while an identity exists in storage.
func TestProtectedStorageTakesPrecedence(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	id, err := LoadOrCreate(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.key"), []byte("garbage\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	again, err := LoadOrCreate(dir)
	if err != nil || again.Fingerprint() != id.Fingerprint() {
		t.Fatalf("protected storage did not win: %v err=%v", again, err)
	}
}

// A marker whose protected storage is empty must fail loudly instead of
// rotating the identity.
func TestMissingProtectedIdentityRefused(t *testing.T) {
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
	dir := tempDir(t)
	if err := os.WriteFile(filepath.Join(dir, "identity.key"),
		[]byte("{\"version\":2,\"storage\":\"securestore\",\"fingerprint\":\"ed25519:aa\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreate(dir)
	if err == nil || !strings.Contains(err.Error(), "protected storage") {
		t.Fatalf("missing protected identity: err=%v", err)
	}
}

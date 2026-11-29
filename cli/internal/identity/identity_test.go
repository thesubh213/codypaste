package identity

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateIsStable(t *testing.T) {
	dir := t.TempDir()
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
	dir := t.TempDir()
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
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "identity.key"), []byte("not base64!\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreate(dir); err == nil {
		t.Fatal("corrupt identity was accepted")
	}
}

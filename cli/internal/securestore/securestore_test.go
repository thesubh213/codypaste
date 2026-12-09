package securestore

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zalando/go-keyring"
)

// forceFileTier pins every test to the honest file tier so tests never touch
// the real OS credential store on any platform.
func forceFileTier(t *testing.T) {
	t.Helper()
	t.Setenv("CODYPASTE_NO_KEYCHAIN", "1")
}

// tempDir replaces t.TempDir: Windows can briefly keep a pending-delete file
// visible to RemoveAll, and a failed cleanup must not fail the test.
func tempDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "codypaste-store-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestStoreLoadRoundTrip(t *testing.T) {
	forceFileTier(t)
	dir := tempDir(t)
	if _, _, err := Load(dir, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing entry: err=%v want ErrNotFound", err)
	}
	tier, err := Store(dir, "alpha", []byte("s3cret-value"))
	if err != nil {
		t.Fatal(err)
	}
	if tier != TierFile {
		t.Fatalf("tier = %q, want file", tier)
	}
	if Protected(tier) {
		t.Fatal("the file tier must not claim protection")
	}
	got, tier2, err := Load(dir, "alpha")
	if err != nil || tier2 != TierFile || string(got) != "s3cret-value" {
		t.Fatalf("load = %q tier=%q err=%v", got, tier2, err)
	}
	if err := Delete(dir, "alpha"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir, "alpha"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted entry still loads: %v", err)
	}
}

// TestKeychainTierRoundTrip uses go-keyring's mock provider so the keychain
// tier can be exercised on any platform.
func TestKeychainTierRoundTrip(t *testing.T) {
	keyring.MockInit()
	dir := tempDir(t)
	tier, err := Store(dir, "alpha", []byte("s3cret"))
	if err != nil {
		t.Fatal(err)
	}
	if tier != TierKeychain {
		t.Fatalf("tier = %q, want keychain", tier)
	}
	if Protected(tier) != true {
		t.Fatal("the keychain tier must claim protection")
	}
	got, tier2, err := Load(dir, "alpha")
	if err != nil || tier2 != TierKeychain || string(got) != "s3cret" {
		t.Fatalf("load = %q tier=%q err=%v", got, tier2, err)
	}
	// The file tier must not have been created.
	if _, err := os.Stat(filepath.Join(dir, fileFallbackFile)); !os.IsNotExist(err) {
		t.Fatal("keychain storage must not leave a plaintext file behind")
	}
	if err := Delete(dir, "alpha"); err != nil {
		t.Fatal(err)
	}
}

func TestCorruptBackingStoreRefused(t *testing.T) {
	forceFileTier(t)
	dir := tempDir(t)
	if _, err := Store(dir, "alpha", []byte("value")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, fileFallbackFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Corrupt the JSON so decoding cannot succeed.
	if err := os.WriteFile(path, append(raw[:len(raw)-2], 'z', 'z'), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(dir, "alpha"); err == nil {
		t.Fatal("a tampered backing store must not load")
	}
}

func TestProtectFileRoundTrip(t *testing.T) {
	forceFileTier(t)
	dir := tempDir(t)
	// A legacy plaintext file must still be readable.
	if err := os.WriteFile(filepath.Join(dir, "credentials.json"), []byte(`{"k":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	raw, tier, err := UnprotectFile(dir, "credentials.json")
	if err != nil || tier != TierFile || string(raw) != `{"k":1}` {
		t.Fatalf("legacy read = %q tier=%q err=%v", raw, tier, err)
	}
	content := []byte(`{"new":"data"}` + "\n")
	tier, err = ProtectFile(dir, "credentials.json", content)
	if err != nil {
		t.Fatal(err)
	}
	if tier != TierFile {
		t.Fatalf("tier = %q, want file", tier)
	}
	raw, tier, err = UnprotectFile(dir, "credentials.json")
	if err != nil || tier != TierFile || string(raw) != string(content) {
		t.Fatalf("round trip = %q tier=%q err=%v", raw, tier, err)
	}
	if err := DeleteFile(dir, "credentials.json"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := UnprotectFile(dir, "credentials.json"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted file: err=%v want ErrNotFound", err)
	}
}

func TestKeyringNameScopesDirectories(t *testing.T) {
	a := keyringName("C:\\config", "identity")
	b := keyringName("C:\\other", "identity")
	if a == b {
		t.Fatal("distinct directories must not share a keyring entry")
	}
	if keyringName("C:\\config", "identity") != a {
		t.Fatal("the same directory must be stable")
	}
}

func TestDPAPIRejectsTamperedBlobs(t *testing.T) {
	if !dpapiAvailable() {
		t.Skip("DPAPI requires Windows")
	}
	dir := tempDir(t)
	if err := dpapiStore(dir, "alpha", []byte("secret")); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, blobFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Flip one byte in the middle of the stored blob; decryption must fail.
	var stored blobFileMap
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	blob, err := base64.StdEncoding.DecodeString(stored.Entries["alpha"])
	if err != nil || len(blob) < 4 {
		t.Fatalf("stored blob = %d bytes err=%v", len(blob), err)
	}
	blob[len(blob)/2] ^= 0x01
	stored.Entries["alpha"] = base64.StdEncoding.EncodeToString(blob)
	out, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := dpapiLoad(dir, "alpha"); err == nil {
		t.Fatal("a tampered DPAPI blob must refuse to decrypt")
	}
}

func TestDPAPIRoundTrip(t *testing.T) {
	if !dpapiAvailable() {
		t.Skip("DPAPI requires Windows")
	}
	dir := tempDir(t)
	if err := dpapiStore(dir, "alpha", []byte("dpapi-secret")); err != nil {
		t.Fatal(err)
	}
	got, err := dpapiLoad(dir, "alpha")
	if err != nil || string(got) != "dpapi-secret" {
		t.Fatalf("load = %q err=%v", got, err)
	}
	// The plaintext must never sit in securestore.bin.
	raw, err := os.ReadFile(filepath.Join(dir, blobFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "dpapi-secret") {
		t.Fatal("plaintext leaked into the blob file")
	}
}

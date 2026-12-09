package update

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// fixture serves a release directory and returns a manifest pointing at it.
func fixture(t *testing.T, tamper func(binary []byte) []byte) (*httptest.Server, *Manifest) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	binary := []byte("#!/bin/sh\necho new\n")
	served := binary
	if tamper != nil {
		served = tamper(binary)
	}
	sum := sha256.Sum256(binary)
	checksums := []byte(hex.EncodeToString(sum[:]) + "  codypaste_" + runtime.GOOS + "_" + runtime.GOARCH + "\n")
	sig := ed25519.Sign(priv, checksums)

	mux := http.NewServeMux()
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	// The trusted signing key reaches Apply through the environment (or the
	// compiled-in buildinfo key in release builds), never via the manifest.
	t.Setenv(SigningKeyEnv, base64.StdEncoding.EncodeToString(pub))

	mux.HandleFunc("/bin", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(served) })
	mux.HandleFunc("/checksums.txt", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(checksums) })
	mux.HandleFunc("/checksums.txt.sig", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(sig) })

	plat := runtime.GOOS + "_" + runtime.GOARCH
	m := &Manifest{
		Version:      "9.9.9",
		Platforms:    map[string]Target{plat: {URL: srv.URL + "/bin", SHA256: hex.EncodeToString(sum[:])}},
		ChecksumsURL: srv.URL + "/checksums.txt",
		SignatureURL: srv.URL + "/checksums.txt.sig",
		PublicKey:    base64.StdEncoding.EncodeToString(pub),
	}
	return srv, m
}

func TestApplyVerifiesAndReplaces(t *testing.T) {
	_, m := fixture(t, nil)
	dir := t.TempDir()
	exe := filepath.Join(dir, "codypaste")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	version, err := Apply(context.Background(), m, exe)
	if err != nil {
		t.Fatal(err)
	}
	if version != "9.9.9" {
		t.Fatalf("version = %q", version)
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "#!/bin/sh\necho new\n" {
		t.Fatalf("binary = %q", raw)
	}
	if _, err := os.Stat(exe + ".old"); err != nil {
		t.Fatal("expected the previous binary to be kept as .old")
	}
}

// A tampered artifact must be refused and the original binary left untouched.
func TestTamperedBinaryRefused(t *testing.T) {
	_, m := fixture(t, func(b []byte) []byte { return append(b, []byte("evil")...) })
	dir := t.TempDir()
	exe := filepath.Join(dir, "codypaste")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), m, exe); err == nil {
		t.Fatal("expected a checksum mismatch to be refused")
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "old" {
		t.Fatalf("original binary was replaced: %q", raw)
	}
	if _, err := os.Stat(exe + ".old"); err == nil {
		t.Fatal("a failed update must not leave a .old copy behind")
	}
}

// With no trusted signing key (neither env nor compiled in), Apply must
// fail closed — even if the manifest itself nominates a key.
func TestMissingKeyRefused(t *testing.T) {
	_, m := fixture(t, nil)
	t.Setenv(SigningKeyEnv, "")
	dir := t.TempDir()
	exe := filepath.Join(dir, "codypaste")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), m, exe); err == nil {
		t.Fatal("expected a missing key to be refused")
	}
}

// The manifest's nominated key must never be trusted: when the trusted key
// (env / compiled-in) differs from the manifest signer, Apply refuses even
// though the checksums signature verifies under the manifest key.
func TestManifestKeyIsNotTrusted(t *testing.T) {
	_, m := fixture(t, nil)
	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(SigningKeyEnv, base64.StdEncoding.EncodeToString(otherPub))
	dir := t.TempDir()
	exe := filepath.Join(dir, "codypaste")
	if err := os.WriteFile(exe, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(context.Background(), m, exe); err == nil {
		t.Fatal("expected refusal when the trusted key is not the manifest signer")
	}
	raw, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "old" {
		t.Fatalf("original binary was replaced: %q", raw)
	}
}

func TestVersionComparison(t *testing.T) {
	cases := []struct {
		candidate, current string
		want               bool
	}{
		{"v0.2.0", "0.1.0", true},
		{"0.1.1", "0.1.0", true},
		{"0.1.0", "0.1.0", false},
		{"0.0.9", "0.1.0", false},
		{"1.0.0", "0.9.9", true},
	}
	for _, c := range cases {
		if got := newer(c.candidate, c.current); got != c.want {
			t.Fatalf("newer(%q,%q) = %v, want %v", c.candidate, c.current, got, c.want)
		}
	}
}

func TestNoUpdateEnvDisablesChecks(t *testing.T) {
	t.Setenv(NoUpdateEnv, "1")
	m, isNewer, err := Check(context.Background(), "http://127.0.0.1:1/never")
	if err != nil || m != nil || isNewer {
		t.Fatalf("m=%v newer=%v err=%v", m, isNewer, err)
	}
}

func TestCheckReadsManifest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/latest.json" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"version": "2.0.0", "minimum_supported": "0.1.0"})
	}))
	defer srv.Close()
	m, isNewer, err := Check(context.Background(), srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if m.Version != "2.0.0" || !isNewer {
		t.Fatalf("m=%+v newer=%v", m, isNewer)
	}
}

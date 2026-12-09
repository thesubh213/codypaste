// Package update implements the self-update flow with signature verification.
// It fails closed: a binary whose signature or checksum does not verify is
// refused and the original binary is left untouched.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

// ReleaseBase is where latest.json lives. GitHub's "latest release" asset
// redirect makes this URL a stable alias that never needs a custom domain.
const ReleaseBase = buildinfo.RepoURL + "/releases/latest/download"

// Manifest is latest.json.
type Manifest struct {
	Version        string            `json:"version"`
	MinimumSupport string            `json:"minimum_supported"`
	Platforms      map[string]Target `json:"platforms"`
	ChecksumsURL   string            `json:"checksumsUrl"`
	SignatureURL   string            `json:"signatureUrl"`
	// PublicKey is retained for wire compatibility but never trusted: the
	// signing key comes from CODYPASTE_UPDATE_PUBKEY or the release build.
	PublicKey string `json:"publicKey"`
}

// Target is one platform artifact.
type Target struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
}

// NoUpdateEnv disables all update checks when set.
const NoUpdateEnv = "CODYPASTE_NO_UPDATE"

// BaseEnv overrides the release feed base (mirrors, self-hosted feeds, tests).
const BaseEnv = "CODYPASTE_UPDATE_BASE"

// SigningKeyEnv overrides the trusted public key (used by tests).
const SigningKeyEnv = "CODYPASTE_UPDATE_PUBKEY"

// Check fetches latest.json and reports whether a newer version exists.
func Check(ctx context.Context, base string) (*Manifest, bool, error) {
	if os.Getenv(NoUpdateEnv) == "1" {
		return nil, false, nil
	}
	if base == "" {
		base = os.Getenv(BaseEnv)
	}
	if base == "" {
		base = ReleaseBase
	}
	client := &http.Client{Timeout: 5 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(base, "/")+"/latest.json", nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("update check failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("update check returned HTTP %d", resp.StatusCode)
	}
	var m Manifest
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m); err != nil {
		return nil, false, fmt.Errorf("latest.json is invalid: %w", err)
	}
	return &m, newer(m.Version, buildinfo.Version), nil
}

// newer compares the numeric core of dotted versions. Prerelease suffixes are
// ignored: the feed points at stable GitHub releases.
func newer(candidate, current string) bool {
	c := parseVersion(candidate)
	d := parseVersion(current)
	for i := 0; i < 3; i++ {
		if c[i] != d[i] {
			return c[i] > d[i]
		}
	}
	return false
}

func parseVersion(v string) [3]int {
	var out [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	for i, part := range strings.SplitN(v, ".", 3) {
		n := 0
		for _, r := range part {
			if r < '0' || r > '9' {
				break
			}
			n = n*10 + int(r-'0')
		}
		out[i] = n
	}
	return out
}

// Apply downloads, verifies, and atomically replaces the current binary.
func Apply(ctx context.Context, m *Manifest, exePath string) (string, error) {
	if m == nil {
		return "", fmt.Errorf("no release manifest")
	}
	// Trust anchor: the environment override (tests/self-hosted mirrors) or
	// the key compiled into the binary at release time. The manifest's own
	// publicKey field is deliberately ignored: trusting it would let
	// whoever serves latest.json nominate their own signing key and have
	// the client verify the attacker's signature with the attacker's key.
	key := strings.TrimSpace(os.Getenv(SigningKeyEnv))
	if key == "" {
		key = strings.TrimSpace(buildinfo.UpdateSigningKey)
	}
	if key == "" {
		return "", exitcode.Refusedf("no trusted release signing key is compiled into this binary; refusing to update")
	}
	pub, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		return "", exitcode.Refusedf("release signing key is invalid; refusing to update")
	}
	platform := runtime.GOOS + "_" + runtime.GOARCH
	target, ok := m.Platforms[platform]
	if !ok {
		return "", exitcode.NotFoundf("no prebuilt artifact for %s", platform)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	binary, err := fetch(ctx, client, target.URL, 64<<20)
	if err != nil {
		return "", exitcode.Networkf("download failed: %v", err)
	}
	sum := sha256.Sum256(binary)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, target.SHA256) {
		return "", exitcode.Refusedf("downloaded binary checksum mismatch; refusing to update")
	}

	checksums, err := fetch(ctx, client, m.ChecksumsURL, 1<<20)
	if err != nil {
		return "", exitcode.Networkf("could not fetch checksums: %v", err)
	}
	sig, err := fetch(ctx, client, m.SignatureURL, 4096)
	if err != nil {
		return "", exitcode.Networkf("could not fetch checksums signature: %v", err)
	}
	if !ed25519.Verify(pub, checksums, sig) {
		return "", exitcode.Refusedf("checksums signature does not verify; refusing to update")
	}
	if !checksumsMention(checksums, got, filepath.Base(target.URL)) {
		return "", exitcode.Refusedf("signed checksums do not list this artifact; refusing to update")
	}

	dir := filepath.Dir(exePath)
	tmp, err := os.CreateTemp(dir, ".codypaste-update-*")
	if err != nil {
		return "", exitcode.Refusedf("cannot write next to the current binary: %v", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(binary); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(exePath); err == nil {
			_ = os.Chmod(tmpName, info.Mode().Perm())
		}
	}

	previous := exePath + ".old"
	_ = os.Remove(previous)
	if err := os.Rename(exePath, previous); err != nil {
		return "", exitcode.Refusedf("cannot replace the running binary: %v", err)
	}
	if err := fsutil.Replace(tmpName, exePath); err != nil {
		_ = os.Rename(previous, exePath)
		return "", exitcode.Refusedf("cannot install the new binary: %v", err)
	}
	cleanup = false
	return m.Version, nil
}

func fetch(ctx context.Context, client *http.Client, url string, limit int64) ([]byte, error) {
	if url == "" {
		return nil, fmt.Errorf("missing URL in the release manifest")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", buildinfo.UserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d for %s", resp.StatusCode, url)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("response from %s exceeds the %d-byte limit", url, limit)
	}
	return raw, nil
}

func checksumsMention(checksums []byte, sha, name string) bool {
	for _, line := range strings.Split(string(checksums), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 1 {
			continue
		}
		// The hash is the cryptographic binding; the artifact name is
		// advisory because mirrors may rename the file. A signed checksums
		// file listing our exact hash is sufficient.
		if strings.EqualFold(fields[0], sha) {
			return true
		}
	}
	return false
}

// ErrNotRequested reports an update that was not requested.
var ErrNotRequested = errors.New("update not requested")

// Package fsutil provides atomic file writes and small filesystem helpers.
package fsutil

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// AtomicWrite writes data to path via a temporary file in the same directory,
// fsync, and rename. The parent directory must exist.
func AtomicWrite(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".codypaste-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(name)
		}
	}()
	if runtime.GOOS != "windows" {
		if err := tmp.Chmod(mode); err != nil {
			_ = tmp.Close()
			return err
		}
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := Replace(name, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// Replace renames src onto dst, retrying briefly on transient sharing
// violations (editors on Windows often hold the target open).
func Replace(src, dst string) error {
	var err error
	for _, delay := range []time.Duration{0, 50 * time.Millisecond, 100 * time.Millisecond, 200 * time.Millisecond} {
		if delay > 0 {
			time.Sleep(delay)
		}
		err = os.Rename(src, dst)
		if err == nil {
			return nil
		}
		if !isRetryable(err) {
			return err
		}
	}
	return err
}

func isRetryable(err error) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	// ERROR_ACCESS_DENIED (5) and ERROR_SHARING_VIOLATION (32) are transient
	// while an editor has the file open.
	var pe *os.PathError
	if errors.As(err, &pe) {
		msg := pe.Err.Error()
		return contains(msg, "being used by another process") ||
			contains(msg, "Access is denied") ||
			contains(msg, "sharing violation")
	}
	return false
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// WriteFileAtomic writes a file, creating the parent directory with 0700.
func WriteFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return AtomicWrite(path, data, mode)
}

// ReadFileLimit reads up to limit bytes and fails if the file is larger.
func ReadFileLimit(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("file is %d bytes, limit is %d", info.Size(), limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file grew past the %d byte limit while reading", limit)
	}
	return data, nil
}

// Token returns a cryptographically random uppercase token of n characters
// from an unambiguous base32 alphabet. Bytes are rejection-sampled so every
// character is exactly equally likely (256 is not a multiple of 30).
func Token(n int) string {
	const alphabet = "ABCDEFGHJKMNPQRSTVWXYZ23456789"
	if n <= 0 {
		return ""
	}
	// 256 - (256 % 30) = 240; bytes at or above the cutoff are discarded.
	const cutoff = 256 - (256 % len(alphabet))
	out := make([]byte, 0, n)
	buf := make([]byte, n+16)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			panic(fmt.Errorf("crypto/rand failed: %w", err))
		}
		for _, b := range buf {
			if int(b) >= cutoff {
				continue
			}
			out = append(out, alphabet[int(b)%len(alphabet)])
			if len(out) == n {
				break
			}
		}
	}
	return string(out)
}

// RandomHex returns n random bytes hex encoded.
func RandomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		panic(fmt.Errorf("crypto/rand failed: %w", err))
	}
	return hex.EncodeToString(buf)
}

// Exists reports whether path exists.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// TempDir creates a temporary directory (test and one-shot helper).
func TempDir(pattern string) (string, error) { return os.MkdirTemp("", pattern) }

// RemoveAll removes a tree.
func RemoveAll(dir string) error { return os.RemoveAll(dir) }

// DirSize returns the total size of files under dir.
func DirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

// Package machineid derives a stable, non-reversible device fingerprint for
// lease device binding. The raw machine identifier never leaves the machine:
// Fingerprint returns SHA-256(raw ‖ product), so the same machine produces the
// same fingerprint for this product and a different one for any other.
package machineid

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"
)

// Product salt separates fingerprints across products that read the same OS
// identifier.
const productSalt = "codypaste-cli-v1"

// Fingerprint returns the device-bound lease fingerprint, or an error when no
// OS-level machine identifier can be read. Callers embed the fingerprint in a
// lease; a copied lease fails on any other device.
func Fingerprint() (string, error) {
	raw, err := platformID()
	if err != nil {
		return "", err
	}
	raw = strings.TrimSpace(strings.ToLower(raw))
	if raw == "" {
		return "", errUnavailable
	}
	sum := sha256.Sum256(append([]byte(raw), []byte("\x00"+productSalt)...))
	return "fp1:" + hex.EncodeToString(sum[:]), nil
}

// FingerprintOrHostname is the fallback for environments without an OS
// machine identifier (some containers, exotic platforms): the hostname salted
// the same way. It is stable per machine name and never raw.
func FingerprintOrHostname() string {
	if fp, err := Fingerprint(); err == nil {
		return fp
	}
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "unknown-host"
	}
	sum := sha256.Sum256(append([]byte("hostname:"+host), []byte("\x00"+productSalt)...))
	return "fp1:" + hex.EncodeToString(sum[:])
}

// errUnavailable reports a missing OS machine identifier without echoing any
// partial value.
var errUnavailable = errText{}

type errText struct{}

func (errText) Error() string {
	return "no OS machine identifier is available on this platform"
}

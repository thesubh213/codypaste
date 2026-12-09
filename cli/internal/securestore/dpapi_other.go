//go:build !windows

package securestore

import "errors"

// dpapiAvailable reports that there is no DPAPI outside Windows. macOS and
// Linux rely on the OS keychain tier; without it the honest file tier is used
// and callers are expected to say so.
func dpapiAvailable() bool { return false }

func dpapiProtect([]byte) ([]byte, error) {
	return nil, errors.New("DPAPI is not available on this platform")
}

func dpapiUnprotect([]byte) ([]byte, error) {
	return nil, errors.New("DPAPI is not available on this platform")
}

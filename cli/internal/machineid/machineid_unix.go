//go:build !windows && !darwin

package machineid

import (
	"os"
)

// platformID reads the Linux /etc/machine-id, with the D-Bus variant as the
// fallback.
func platformID() (string, error) {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		raw, err := os.ReadFile(path)
		if err == nil && len(raw) > 0 {
			return string(raw), nil
		}
	}
	return "", errUnavailable
}

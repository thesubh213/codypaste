//go:build !windows

package session

import "os"

// processElevated reports whether this process can change firewall rules.
func processElevated() bool { return os.Geteuid() == 0 }

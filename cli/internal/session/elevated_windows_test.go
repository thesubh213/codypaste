//go:build windows

package session

import "golang.org/x/sys/windows"

// processElevated reports whether this process can change firewall rules.
func processElevated() bool {
	return windows.GetCurrentProcessToken().IsElevated()
}

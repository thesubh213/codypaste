// Package appopen opens URLs in the user's browser.
package appopen

import (
	"fmt"
	"os/exec"
	"runtime"
)

var (
	lookPath     = exec.LookPath
	startCommand = func(name string, args ...string) error {
		c := exec.Command(name, args...)
		c.Stdout = nil
		c.Stderr = nil
		c.Stdin = nil
		return c.Start()
	}
)

// commandFor returns the platform opener and its arguments.
func commandFor(goos, u string) (string, []string) {
	switch goos {
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", u}
	case "darwin":
		return "open", []string{u}
	default:
		return "xdg-open", []string{u}
	}
}

// URL opens u in the default browser.
func URL(u string) error {
	cmd, args := commandFor(runtime.GOOS, u)
	if _, err := lookPath(cmd); err != nil {
		return fmt.Errorf("no browser opener available: %w", err)
	}
	return startCommand(cmd, args...)
}

func supported(goos string) bool {
	if goos == "windows" || goos == "darwin" {
		return true
	}
	cmd, _ := commandFor(goos, "")
	_, err := lookPath(cmd)
	return err == nil
}

// Supported reports whether an opener exists.
func Supported() bool { return supported(runtime.GOOS) }

//go:build darwin

package firewall

import "strings"

func isElevated() bool { return false }

func ensureProto(port int, proto string, mode Mode) (Result, error) {
	return Result{
		Port:    port,
		Proto:   strings.ToUpper(proto),
		Action:  "manual",
		Command: GuidanceFor(proto, port),
		Detail:  "macOS manages incoming connections per application",
	}, nil
}

func statusProto(port int, proto string) Rule {
	return Rule{
		Port:      port,
		Proto:     strings.ToUpper(proto),
		Supported: false,
		Detail:    "macOS firewall rules are per-application; allow codypaste in System Settings",
	}
}

// Package firewall adds (or explains how to add) a host firewall rule so peers
// on the local network can reach the relay TCP port (and mDNS discovery can
// reach its UDP port).
//
// Automation is deliberately conservative: a rule is only created when the
// process already has the privilege to do it, and the exact copy-paste command
// is always returned so a user can run it themselves. Nothing here ever
// disables a firewall or widens an existing rule beyond one inbound port.
package firewall

import (
	"fmt"
	"os/exec"
	"runtime"
	"strings"
)

// Mode controls what Ensure attempts.
type Mode string

const (
	// Auto adds the rule when privileged and prints guidance otherwise.
	Auto Mode = "auto"
	// On requires the rule to exist or be added, and reports failure.
	On Mode = "on"
	// Off never touches the firewall.
	Off Mode = "off"
)

// Protocols used by CodyPaste.
const (
	TCP = "TCP"
	UDP = "UDP"
)

// MDNSPort carries DNS-SD discovery traffic.
const MDNSPort = 5353

// ParseMode validates a --firewall value.
func ParseMode(v string) (Mode, error) {
	switch Mode(strings.ToLower(strings.TrimSpace(v))) {
	case "", Auto:
		return Auto, nil
	case On:
		return On, nil
	case Off:
		return Off, nil
	default:
		return "", fmt.Errorf("--firewall must be auto, on, or off (got %q)", v)
	}
}

// Result describes what Ensure did.
type Result struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`
	Action  string `json:"action"` // allowed | present | skipped | manual | unsupported
	Added   bool   `json:"added"`
	Command string `json:"command,omitempty"`
	Detail  string `json:"detail,omitempty"`
}

// Rule is a point-in-time firewall check for doctor.
type Rule struct {
	Port       int    `json:"port"`
	Proto      string `json:"proto"`
	Supported  bool   `json:"supported"`
	Privileged bool   `json:"privileged"`
	Allowed    bool   `json:"allowed"`
	Detail     string `json:"detail,omitempty"`
}

// RuleName is the stable rule name used for add/show/remove.
func RuleName(port int) string { return ruleName(TCP, port) }

func ruleName(proto string, port int) string {
	if proto == "" {
		proto = TCP
	}
	return fmt.Sprintf("CodyPaste %s %d", strings.ToUpper(proto), port)
}

// runCommand is replaceable in tests.
var runCommand = func(name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	return cmd.CombinedOutput()
}

// EnsureTCP applies mode to one inbound TCP port.
func EnsureTCP(port int, mode Mode) (Result, error) { return ensure(port, TCP, mode) }

// EnsureUDP applies mode to one inbound UDP port (mDNS uses 5353).
func EnsureUDP(port int, mode Mode) (Result, error) { return ensure(port, UDP, mode) }

func ensure(port int, proto string, mode Mode) (Result, error) {
	switch mode {
	case Off:
		return Result{Port: port, Proto: proto, Action: "skipped", Detail: "firewall handling disabled"}, nil
	case Auto, On:
		return ensureProto(port, proto, mode)
	default:
		return Result{Port: port, Proto: proto, Action: "skipped", Detail: "unknown mode"}, nil
	}
}

// StatusTCP reports the state of the TCP rule.
func StatusTCP(port int) Rule { return statusProto(port, TCP) }

// StatusUDP reports the state of the UDP rule.
func StatusUDP(port int) Rule { return statusProto(port, UDP) }

// Guidance returns the exact manual command(s) for this OS and protocol.
func Guidance(port int) string { return GuidanceFor(TCP, port) }

// GuidanceFor returns the manual command(s) for one protocol.
func GuidanceFor(proto string, port int) string {
	proto = strings.ToUpper(proto)
	if proto == "" {
		proto = TCP
	}
	switch runtime.GOOS {
	case "windows":
		return fmt.Sprintf(`New-NetFirewallRule -DisplayName "%s" -Direction Inbound -Protocol %s -LocalPort %d -Action Allow -Profile Private`, ruleName(proto, port), proto, port)
	case "linux":
		return fmt.Sprintf("sudo ufw allow %d/%s\nsudo firewall-cmd --add-port=%d/%s --permanent && sudo firewall-cmd --reload", port, strings.ToLower(proto), port, strings.ToLower(proto))
	case "darwin":
		return "System Settings → Network → Firewall → Options → allow incoming connections for codypaste"
	default:
		return fmt.Sprintf("allow inbound %s %d to the codypaste binary", proto, port)
	}
}

// commandLine renders a shell-ish representation for status output.
func commandLine(name string, args ...string) string {
	return strings.TrimSpace(name + " " + strings.Join(args, " "))
}

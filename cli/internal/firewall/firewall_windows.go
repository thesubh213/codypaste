//go:build windows

package firewall

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

func isElevated() bool {
	token := windows.GetCurrentProcessToken()
	return token.IsElevated()
}

func ensureProto(port int, proto string, mode Mode) (Result, error) {
	result := Result{Port: port, Proto: proto}
	if statusProto(port, proto).Allowed {
		result.Action = "present"
		result.Detail = "an inbound rule already exists"
		return result, nil
	}
	addArgs := []string{
		"advfirewall", "firewall", "add", "rule",
		"name=" + ruleName(proto, port), "dir=in", "action=allow",
		"protocol=" + strings.ToUpper(proto), fmt.Sprintf("localport=%d", port), "profile=private",
	}
	result.Command = commandLine("netsh", addArgs...)
	if !isElevated() {
		result.Action = "manual"
		result.Detail = "administrator privileges are required to add the rule"
		if mode == On {
			return result, fmt.Errorf("firewall rule needs administrator privileges; run:\n  %s", GuidanceFor(proto, port))
		}
		return result, nil
	}
	out, err := runCommand("netsh", addArgs...)
	if err != nil {
		result.Action = "manual"
		result.Detail = strings.TrimSpace(string(out))
		if result.Detail == "" {
			result.Detail = err.Error()
		}
		return result, fmt.Errorf("could not add the firewall rule: %s", result.Detail)
	}
	result.Action = "allowed"
	result.Added = true
	result.Detail = fmt.Sprintf("inbound %s %d allowed on the private profile", strings.ToUpper(proto), port)
	return result, nil
}

func statusProto(port int, proto string) Rule {
	st := Rule{Port: port, Proto: proto, Supported: true, Privileged: isElevated()}
	out, err := runCommand("netsh", "advfirewall", "firewall", "show", "rule", "name="+ruleName(proto, port))
	text := strings.TrimSpace(string(out))
	// netsh exits non-zero and prints "No rules match the specified criteria."
	// when the rule is absent. A zero exit means at least one rule matched.
	if err != nil {
		st.Detail = text
		if st.Detail == "" {
			st.Detail = err.Error()
		}
		return st
	}
	st.Allowed = true
	st.Detail = "rule " + ruleName(proto, port) + " is present"
	return st
}

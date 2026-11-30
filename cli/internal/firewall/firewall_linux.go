//go:build linux

package firewall

import (
	"fmt"
	"os"
	"strings"
)

func isElevated() bool { return os.Geteuid() == 0 }

func ensureProto(port int, proto string, mode Mode) (Result, error) {
	upper := strings.ToUpper(proto)
	lower := strings.ToLower(proto)
	result := Result{Port: port, Proto: upper}
	if status := statusProto(port, upper); status.Allowed {
		result.Action = "present"
		result.Detail = status.Detail
		return result, nil
	} else if !status.Supported {
		result.Action = "unsupported"
		result.Detail = status.Detail
		result.Command = GuidanceFor(upper, port)
		if mode == On {
			return result, fmt.Errorf("no supported firewall manager found (ufw/firewalld); add the rule manually:\n  %s", result.Command)
		}
		return result, nil
	}
	if !isElevated() {
		result.Action = "manual"
		result.Detail = "root privileges are required to change the firewall"
		result.Command = GuidanceFor(upper, port)
		if mode == On {
			return result, fmt.Errorf("firewall rule needs root privileges; run:\n  sudo ufw allow %d/%s", port, lower)
		}
		return result, nil
	}
	if out, err := runCommand("ufw", "status"); err == nil && strings.Contains(string(out), "Status: active") {
		args := []string{"allow", fmt.Sprintf("%d/%s", port, lower)}
		result.Command = commandLine("ufw", args...)
		if out, err := runCommand("ufw", args...); err != nil {
			result.Action = "manual"
			result.Detail = strings.TrimSpace(string(out))
			return result, fmt.Errorf("could not add the firewall rule: %s", result.Detail)
		}
		result.Action = "allowed"
		result.Added = true
		result.Detail = fmt.Sprintf("ufw allowed %d/%s", port, lower)
		return result, nil
	}
	if out, err := runCommand("firewall-cmd", "--state"); err == nil && strings.Contains(string(out), "running") {
		args := []string{fmt.Sprintf("--add-port=%d/%s", port, lower), "--permanent"}
		result.Command = commandLine("firewall-cmd", args...)
		if out, err := runCommand("firewall-cmd", args...); err != nil {
			result.Action = "manual"
			result.Detail = strings.TrimSpace(string(out))
			return result, fmt.Errorf("could not add the firewall rule: %s", result.Detail)
		}
		_, _ = runCommand("firewall-cmd", "--reload")
		result.Action = "allowed"
		result.Added = true
		result.Detail = fmt.Sprintf("firewalld allowed %d/%s", port, lower)
		return result, nil
	}
	result.Action = "manual"
	result.Command = GuidanceFor(upper, port)
	result.Detail = "no active ufw or firewalld found"
	if mode == On {
		return result, fmt.Errorf("no active ufw or firewalld; add the rule manually:\n  %s", result.Command)
	}
	return result, nil
}

func statusProto(port int, proto string) Rule {
	lower := strings.ToLower(proto)
	st := Rule{Port: port, Proto: strings.ToUpper(proto), Privileged: isElevated()}
	if out, err := runCommand("ufw", "status"); err == nil {
		st.Supported = true
		text := string(out)
		if strings.Contains(text, fmt.Sprintf("%d/%s", port, lower)) && strings.Contains(strings.ToLower(text), "allow") {
			st.Allowed = true
			st.Detail = fmt.Sprintf("ufw allows %d/%s", port, lower)
			return st
		}
		st.Detail = fmt.Sprintf("ufw is present but does not allow %d/%s", port, lower)
		return st
	}
	if out, err := runCommand("firewall-cmd", "--state"); err == nil && strings.Contains(string(out), "running") {
		st.Supported = true
		if out, err := runCommand("firewall-cmd", "--query-port", fmt.Sprintf("%d/%s", port, lower)); err == nil &&
			strings.Contains(string(out), "yes") {
			st.Allowed = true
			st.Detail = fmt.Sprintf("firewalld allows %d/%s", port, lower)
			return st
		}
		st.Detail = fmt.Sprintf("firewalld is running but does not allow %d/%s", port, lower)
		return st
	}
	st.Detail = "no active ufw or firewalld; add the rule manually if needed"
	return st
}

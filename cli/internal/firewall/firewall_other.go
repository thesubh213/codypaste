//go:build !windows && !linux && !darwin

package firewall

import (
	"fmt"
	"strings"
)

func isElevated() bool { return false }

func ensureProto(port int, proto string, mode Mode) (Result, error) {
	res := Result{Port: port, Proto: strings.ToUpper(proto), Action: "unsupported",
		Command: GuidanceFor(proto, port), Detail: "automatic firewall rules are not implemented on this OS"}
	if mode == On {
		return res, fmt.Errorf("automatic firewall rules are not implemented on this OS; add the rule manually:\n  %s", res.Command)
	}
	return res, nil
}

func statusProto(port int, proto string) Rule {
	return Rule{Port: port, Proto: strings.ToUpper(proto), Supported: false,
		Detail: "automatic firewall checks are not implemented on this OS"}
}

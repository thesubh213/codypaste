package buildinfo

import (
	"runtime"
	"strings"
	"testing"
)

func TestGetAndString(t *testing.T) {
	info := Get()
	if info.OS != runtime.GOOS || info.Arch != runtime.GOARCH || info.GoVersion != runtime.Version() {
		t.Fatalf("info = %+v", info)
	}
	if info.Protocol != 1 || info.ContractVersion != 1 || info.Schema != 1 {
		t.Fatalf("constants = %+v", info)
	}
	s := info.String()
	for _, want := range []string{"codypaste", "protocol"} {
		if !strings.Contains(s, want) {
			t.Fatalf("String() = %q", s)
		}
	}
	if !strings.HasPrefix(UserAgent, "codypaste-cli/") {
		t.Fatalf("UserAgent = %q", UserAgent)
	}
	if Short() != Version {
		t.Fatalf("Short = %q", Short())
	}
}

package buildinfo

import (
	"runtime"
	"strings"
	"testing"
)

func TestCanonicalProjectDomain(t *testing.T) {
	if PublicBase != "https://codypaste.link" {
		t.Fatalf("PublicBase = %q, want https://codypaste.link", PublicBase)
	}
	if RepoURL != "https://github.com/thesubh213/codypaste" {
		t.Fatalf("RepoURL = %q", RepoURL)
	}
	if ReleaseURL != RepoURL+"/releases/latest" {
		t.Fatalf("ReleaseURL = %q", ReleaseURL)
	}
	if InstallUnix != "curl -fsSL https://codypaste.link/install.sh | sh" {
		t.Fatalf("InstallUnix = %q", InstallUnix)
	}
	if InstallWindows != "irm https://codypaste.link/install.ps1 | iex" {
		t.Fatalf("InstallWindows = %q", InstallWindows)
	}
	for _, value := range []string{PublicBase, InstallUnix, InstallWindows} {
		if strings.Contains(value, "codypaste.app") || strings.Contains(value, "codypaste.dev") {
			t.Fatalf("legacy domain in %q", value)
		}
	}
}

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

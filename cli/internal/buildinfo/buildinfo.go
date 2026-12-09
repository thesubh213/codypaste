// Package buildinfo carries version metadata injected at build time.
package buildinfo

import (
	"fmt"
	"runtime"
)

// Injected with -ldflags "-X github.com/thesubh213/codypaste/cli/internal/buildinfo.Version=..."
var (
	Version = "dev"
	Commit  = "none"
	Date    = "unknown"
	// UpdateSigningKey is the base64 Ed25519 public key that must sign the
	// release checksums file for `codypaste update` to install anything.
	// It is injected at release build time; empty means self-update refuses
	// to install (fail closed). The key is never taken from the release
	// manifest itself — a manifest-supplied key would let whoever serves
	// latest.json nominate their own signer.
	UpdateSigningKey = ""
)

const (
	// Protocol is the sync protocol version the CLI speaks.
	Protocol = 1
	// ContractVersion is the LAN lease/protocol contract version. Version 2
	// adds the app-layer AEAD channel, default-on TLS keyed by the device
	// identity, and credential-gated data routes.
	ContractVersion = 2
	// JSONSchema is the stable version of the --json NDJSON schema.
	JSONSchema = 1
)

// Canonical project URLs. Everything the CLI prints or links to uses these.
const (
	PublicBase     = "https://codypaste.link"
	RepoURL        = "https://github.com/thesubh213/codypaste"
	ReleaseURL     = RepoURL + "/releases/latest"
	InstallUnix    = "curl -fsSL " + PublicBase + "/install.sh | sh"
	InstallWindows = "irm " + PublicBase + "/install.ps1 | iex"
)

// UserAgent identifies the CLI to the API. It is a variable so the injected
// Version is reflected.
var UserAgent = "codypaste-cli/" + Version

// Info is the machine-readable version payload.
type Info struct {
	Version         string `json:"version"`
	Commit          string `json:"commit"`
	BuildDate       string `json:"buildDate"`
	GoVersion       string `json:"goVersion"`
	OS              string `json:"os"`
	Arch            string `json:"arch"`
	Protocol        int    `json:"protocol"`
	ContractVersion int    `json:"contractVersion"`
	Schema          int    `json:"schema"`
}

// Get returns the current build information.
func Get() Info {
	return Info{
		Version:         Version,
		Commit:          Commit,
		BuildDate:       Date,
		GoVersion:       runtime.Version(),
		OS:              runtime.GOOS,
		Arch:            runtime.GOARCH,
		Protocol:        Protocol,
		ContractVersion: ContractVersion,
		Schema:          JSONSchema,
	}
}

// String renders the one-line human version string.
func (i Info) String() string {
	return fmt.Sprintf("codypaste %s (%s, built %s, %s/%s, protocol %d)",
		i.Version, i.Commit, i.BuildDate, i.OS, i.Arch, i.Protocol)
}

// Short is a compact version suitable for status lines.
func Short() string { return Version }

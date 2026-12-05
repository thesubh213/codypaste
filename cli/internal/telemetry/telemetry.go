// Package telemetry implements opt-out, anonymous aggregate telemetry.
//
// No event is sent unless an operator configures CODYPASTE_TELEMETRY_URL. The
// payload never contains file content, paths, session ids, or tokens. Sending
// is throttled to once per 24 hours and disabled by CODYPASTE_TELEMETRY=off or
// --telemetry=off.
package telemetry

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
)

// Enabled reports whether telemetry is on. The default is on (opt-out), but
// nothing leaves the machine without a configured endpoint.
func Enabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("CODYPASTE_TELEMETRY"))) {
	case "off", "false", "0", "no":
		return false
	}
	return os.Getenv("CODYPASTE_TELEMETRY_URL") != ""
}

// Record sends one anonymous event at most once per day. It never blocks for
// more than a second and never fails a command.
func Record(dir, command string) {
	if !Enabled() {
		return
	}
	lastPath := filepath.Join(dir, "telemetry.last")
	if raw, err := os.ReadFile(lastPath); err == nil {
		if ts, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64); err == nil {
			if time.Since(time.Unix(ts, 0)) < 24*time.Hour {
				return
			}
		}
	}
	installPath := filepath.Join(dir, "telemetry.id")
	installID := ""
	if raw, err := os.ReadFile(installPath); err == nil {
		installID = strings.TrimSpace(string(raw))
	}
	if installID == "" {
		installID = fsutil.RandomHex(16)
		_ = fsutil.WriteFileAtomic(installPath, []byte(installID+"\n"), 0o600)
	}
	payload, _ := json.Marshal(map[string]any{
		"schema":    buildinfo.JSONSchema,
		"installId": installID,
		"version":   buildinfo.Version,
		"os":        buildinfo.Get().OS,
		"arch":      buildinfo.Get().Arch,
		"command":   command,
		"at":        time.Now().UTC().Format(time.RFC3339),
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, os.Getenv("CODYPASTE_TELEMETRY_URL"), bytes.NewReader(payload))
	if err == nil {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", buildinfo.UserAgent)
		if resp, err := (&http.Client{Timeout: time.Second}).Do(req); err == nil {
			resp.Body.Close()
		}
	}
	_ = fsutil.WriteFileAtomic(lastPath, []byte(strconv.FormatInt(time.Now().Unix(), 10)+"\n"), 0o600)
}

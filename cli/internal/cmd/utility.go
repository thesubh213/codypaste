package cmd

import (
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/api"
	"github.com/thesubh213/codypaste/cli/internal/appopen"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/credentials"
	"github.com/thesubh213/codypaste/cli/internal/entitlements"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/firewall"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
	"github.com/thesubh213/codypaste/cli/internal/update"
)

func newDeviceCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "device",
		Short: "Manage paired devices",
	}
	cmd.AddCommand(
		deviceAdd(g),
		deviceList(g),
		deviceRemove(g),
		deviceRename(g),
		devicePing(g),
		devicePair(g),
	)
	return cmd
}

func deviceAdd(g *Globals) *cobra.Command {
	var host, code, pin string
	var save bool
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "Pair a device by IP and PIN",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			if host == "" {
				return exitcode.Usagef("--host is required (ip[:port])")
			}
			p := firstNonEmpty(code, pin)
			if p == "" {
				return exitcode.Usagef("--code is required (the PIN the host printed)")
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			base, err := client.ResolveRelayTarget(host)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			rc, err := client.NewRelayClient(base, g.Timeout)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			info, ierr := rc.Info(ctx)
			if ierr != nil {
				cancel()
				return exitcode.Networkf("cannot reach %s: %v", host, ierr)
			}
			if info.Contract != buildinfo.ContractVersion {
				cancel()
				return exitcode.Incompatiblef("relay speaks contract %d; this CLI speaks %d", info.Contract, buildinfo.ContractVersion)
			}
			res, err := rc.Join(ctx, p, hostname(), id)
			cancel()
			if err != nil {
				e := exitcode.Pairingf("pairing failed: %v", err)
				if strings.Contains(strings.ToLower(err.Error()), "too many") {
					e = exitcode.Pairingf("pairing locked out after 5 attempts; wait 10 minutes")
				}
				return e
			}
			fp, _ := identity.FingerprintOf(res.HostPublic)
			cfg.UpsertDevice(name, config.Device{Host: host, PinnedKey: fp})
			// Store the secrets before persisting the device entry: a pairing
			// whose token cannot be stored must fail loudly here, not leave a
			// saved device that can never authenticate.
			if cs, cerr := g.Credentials(); cerr == nil && res.Token != "" {
				if err := cs.SetSecret("device:"+name, res.Token); err != nil {
					return exitcode.Refusedf("paired, but the device token could not be stored securely: %v; pair again", err)
				}
				// The host's device registry is per-process, so keep the room
				// PIN too: `connect --device` mints a fresh token with it.
				if err := cs.SetSecret("devicepin:"+name, p); err != nil {
					return exitcode.Refusedf("paired, but the room PIN could not be stored securely: %v; pair again", err)
				}
			}
			if save {
				if err := cfg.Save(); err != nil {
					return exitcode.Refusedf("cannot save the device: %v", err)
				}
			}
			out := g.Output()
			out.Result("device_added", map[string]any{
				"name": name, "host": host, "sessionId": res.SessionID,
				"role": res.Role, "pinnedKey": fp, "expiresAt": res.ExpiresAt,
			})
			if !g.JSON {
				out.Human("%s paired %s at %s", out.Green("+"), out.Bold(name), host)
				out.Human("  session %s · role %s", res.SessionID, res.Role)
				if fp != "" {
					out.Human("  pinned key %s", out.Dim(fp))
				}
				out.Human("  connect with: %s", out.Dim("codypaste connect --device "+name+" --pin <room-pin> --file <path>"))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&host, "host", "", "host address ip[:port]")
	cmd.Flags().StringVar(&code, "code", "", "room PIN printed by the host")
	cmd.Flags().StringVar(&pin, "pin", "", "alias for --code")
	cmd.Flags().BoolVar(&save, "save", true, "save the device to config")
	return cmd
}

func devicePair(g *Globals) *cobra.Command {
	var token, name string
	cmd := &cobra.Command{
		Use:   "pair --token <token>",
		Short: "Pair with a one-time token (no shared LAN)",
		Long: `The host prints a token that embeds its address, e.g.
http://192.168.1.42:7331#7FQ2K9XW. Tokens are single-use and expire in 10 minutes.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if token == "" {
				return exitcode.Usagef("--token is required (copy the host's one-time token)")
			}
			base, secret, err := parsePairToken(token)
			if err != nil {
				return exitcode.Pairingf("%v", err)
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			rc, err := client.NewRelayClient(base, g.Timeout)
			if err != nil {
				return exitcode.Pairingf("%v", err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			info, ierr := rc.Info(ctx)
			if ierr != nil {
				cancel()
				return exitcode.Pairingf("cannot reach the relay at %s: %v", base, ierr)
			}
			if info.Contract != buildinfo.ContractVersion {
				cancel()
				return exitcode.Incompatiblef("relay speaks contract %d; this CLI speaks %d", info.Contract, buildinfo.ContractVersion)
			}
			res, err := rc.Pair(ctx, secret, "", hostname(), id)
			cancel()
			if err != nil {
				return exitcode.Pairingf("pairing failed: %v", err)
			}
			deviceName := name
			if deviceName == "" {
				if u, perr := url.Parse(base); perr == nil && u.Hostname() != "" {
					deviceName = u.Hostname()
				} else {
					deviceName = "paired-device"
				}
			}
			fp, _ := identity.FingerprintOf(res.HostPublic)
			cfg.UpsertDevice(deviceName, config.Device{Host: base, PinnedKey: fp})
			if cs, cerr := g.Credentials(); cerr == nil && res.DeviceToken != "" {
				if err := cs.SetSecret("device:"+deviceName, res.DeviceToken); err != nil {
					return exitcode.Refusedf("paired, but the device token could not be stored securely: %v; pair again", err)
				}
			}
			if err := cfg.Save(); err != nil {
				return exitcode.Refusedf("cannot save the device: %v", err)
			}
			out := g.Output()
			out.Result("device_paired", map[string]any{
				"name": deviceName, "host": base, "sessionId": res.SessionID,
				"pinnedKey": fp, "expiresAt": res.ExpiresAt,
			})
			if !g.JSON {
				out.Human("%s paired %s at %s", out.Green("+"), out.Bold(deviceName), base)
				out.Human("  connect with: %s", out.Dim("codypaste connect --device "+deviceName+" --file <path>"))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&token, "token", "", "one-time pairing token")
	cmd.Flags().StringVar(&name, "name", "", "device name to store")
	return cmd
}

// parsePairToken accepts `http://host:port#secret` or `host:port#secret`.
func parsePairToken(raw string) (base, secret string, err error) {
	raw = strings.TrimSpace(raw)
	hash := strings.LastIndex(raw, "#")
	if hash < 0 {
		return "", "", fmt.Errorf("token must look like http://host:port#secret")
	}
	base, secret = raw[:hash], raw[hash+1:]
	if base == "" || secret == "" {
		return "", "", fmt.Errorf("token must look like http://host:port#secret")
	}
	if !strings.Contains(base, "://") {
		base = "http://" + base
	}
	return base, secret, nil
}

func deviceList(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List paired devices",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			out := g.Output()
			if g.JSON {
				names := make([]string, 0, len(cfg.File.Devices))
				for name := range cfg.File.Devices {
					names = append(names, name)
				}
				sort.Strings(names)
				devices := make([]map[string]any, 0, len(names))
				for _, name := range names {
					d := cfg.File.Devices[name]
					devices = append(devices, map[string]any{"name": name, "host": d.Host, "pinnedKey": d.PinnedKey, "addedAt": d.AddedAt})
				}
				out.Result("devices", map[string]any{"devices": devices})
				return nil
			}
			if len(cfg.File.Devices) == 0 {
				out.Human("no paired devices")
				return nil
			}
			names := make([]string, 0, len(cfg.File.Devices))
			for name := range cfg.File.Devices {
				names = append(names, name)
			}
			sort.Strings(names)
			out.Human("  %s", out.Dim("paired devices"))
			for _, name := range names {
				d := cfg.File.Devices[name]
				out.Human("  %s %-18s %s", out.Green("+"), out.Bold(name), d.Host)
				if d.PinnedKey != "" {
					out.Human("    %s", out.Dim(d.PinnedKey))
				}
			}
			return nil
		},
	}
	return cmd
}

func deviceRemove(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "remove <name>",
		Short: "Forget a paired device",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			if !cfg.RemoveDevice(args[0]) {
				return exitcode.NotFoundf("device %q not found", args[0])
			}
			if cs, cerr := g.Credentials(); cerr == nil {
				_ = cs.DeleteSecret("device:" + args[0])
				_ = cs.DeleteSecret("devicepin:" + args[0])
			}
			if err := cfg.Save(); err != nil {
				return exitcode.Refusedf("%v", err)
			}
			g.Output().Result("device_removed", map[string]any{"name": args[0]})
			g.Output().Info("%s removed %s and its pinned key", g.Output().Red("−"), args[0])
			return nil
		},
	}
	return cmd
}

func deviceRename(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rename <old> <new>",
		Short: "Rename a paired device",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			if err := cfg.RenameDevice(args[0], args[1]); err != nil {
				return exitcode.NotFoundf("%v", err)
			}
			if err := cfg.Save(); err != nil {
				return exitcode.Refusedf("%v", err)
			}
			// Device tokens and PINs are keyed by name; move them so a renamed
			// device keeps working without re-pairing.
			if cs, cerr := g.Credentials(); cerr == nil {
				for _, prefix := range []string{"device:", "devicepin:"} {
					if v, _ := cs.GetSecret(prefix + args[0]); v != "" {
						// Copy first, delete second: losing the only copy of
						// the token mid-rename would force a re-pair.
						if err := cs.SetSecret(prefix+args[1], v); err != nil {
							return exitcode.Refusedf("device renamed in config, but its stored credentials could not be moved: %v; re-pair the device", err)
						}
						_ = cs.DeleteSecret(prefix + args[0])
					}
				}
			}
			g.Output().Result("device_renamed", map[string]any{"from": args[0], "to": args[1]})
			g.Output().Info("renamed %s -> %s", args[0], args[1])
			return nil
		},
	}
	return cmd
}

func devicePing(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ping <name>",
		Short: "RTT, version, and capabilities of a paired device",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			d, ok := cfg.Device(args[0])
			if !ok {
				return exitcode.NotFoundf("device %q not found", args[0])
			}
			base, err := client.ResolveRelayTarget(d.Host)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			rc, err := client.NewRelayClient(base, g.Timeout)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			// Stored credentials authorize /relay-info for live presence.
			if cs, cerr := g.Credentials(); cerr == nil {
				rc.Token, _ = cs.GetSecret("device:" + args[0])
				rc.Pin, _ = cs.GetSecret("devicepin:" + args[0])
			}
			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			info, err := rc.Info(ctx)
			cancel()
			if err != nil {
				return exitcode.Networkf("device %q did not answer: %v", args[0], err)
			}
			rtt := time.Since(start)
			if info.Contract != buildinfo.ContractVersion {
				return exitcode.Incompatiblef("device speaks contract %d; this CLI speaks %d (upgrade %s)", info.Contract, buildinfo.ContractVersion, info.Version)
			}
			out := g.Output()
			out.Result("device_ping", map[string]any{
				"name": args[0], "host": d.Host, "rttMs": rtt.Milliseconds(),
				"version": info.Version, "protocol": info.Protocol, "contract": info.Contract,
				"mode": info.Mode, "peers": info.Peers, "maxPeers": info.MaxPeers,
			})
			if !g.JSON {
				out.Human("%s %s · %s · rtt %dms", out.Green("●"), out.Bold(args[0]), info.Version, rtt.Milliseconds())
				out.Human("  mode %s · %d/%d peers · pin %v", info.Mode, info.Peers, info.MaxPeers, info.PinRequired)
			}
			return nil
		},
	}
	return cmd
}

// openURL is the browser opener used by `open` and `auth login`; tests and
// embedders can replace it without launching a real browser.
var openURL = appopen.URL

func newStatusCmd(g *Globals) *cobra.Command {
	var watch, all bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Sessions, peers, sync state, entitlements",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !watch {
				return renderStatus(g, all)
			}
			ctx, cancel := Ctx()
			defer cancel()
			return runStatusWatch(ctx, g, all)
		},
	}
	cmd.Flags().BoolVar(&watch, "watch", false, "refresh in place on a TTY")
	cmd.Flags().BoolVar(&all, "all", false, "include sessions that are not running")
	return cmd
}

// runStatusWatch redraws the status panel until ctx is cancelled.
func runStatusWatch(ctx context.Context, g *Globals, all bool) error {
	out := g.Output()
	if !g.JSON && !out.TTY {
		return exitcode.Usagef("--watch needs a TTY; use --json for machine output")
	}
	// NO_COLOR / --no-color promise no ANSI at all, so --watch falls back to
	// printing a fresh panel per tick instead of cursor moves.
	ansi := !g.JSON && out.TTY && !out.NoColor
	if ansi {
		out.HideCursor()
		defer out.ShowCursor()
		fmt.Fprint(out.Out, "\x1b[2J\x1b[H")
	}
	for {
		if g.JSON {
			if err := renderStatus(g, all); err != nil {
				return err
			}
		} else {
			view, err := statusText(g, all, false)
			if err != nil {
				return err
			}
			lines := strings.Split(strings.TrimSuffix(view, "\n"), "\n")
			if width := out.Width(); width > 1 {
				for i := range lines {
					lines[i] = output.TruncateVisible(lines[i], width-1)
				}
			}
			if ansi {
				fmt.Fprint(out.Out, "\x1b[H")
				for _, line := range lines {
					fmt.Fprint(out.Out, line, "\x1b[K\n")
				}
				fmt.Fprint(out.Out, "\x1b[J")
			} else {
				fmt.Fprint(out.Out, strings.Join(lines, "\n")+"\n")
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(time.Second):
		}
	}
}

// credentialsStorageProtected reports whether the credentials store currently
// holds secrets protected by keychain/DPAPI (true when no unprotected
// fallback tier has been recorded).
func credentialsStorageProtected(g *Globals) bool {
	st, err := g.Credentials()
	if err != nil {
		return true
	}
	_, _ = st.Load()
	return st.FallbackProtected()
}

// collectStatus gathers running processes and stored sessions.
func collectStatus(g *Globals, all bool, fetchPlan bool) ([]client.ControlStatus, []store.Session, entitlements.Entitlements, error) {
	st, err := g.Store()
	if err != nil {
		return nil, nil, entitlements.Free(), err
	}
	actives, err := st.ListActive()
	if err != nil {
		return nil, nil, entitlements.Free(), err
	}
	live := make([]client.ControlStatus, 0, len(actives))
	for _, a := range actives {
		cc := client.NewControlClient(a.ControlURL, a.ControlToken)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		state, cerr := cc.Status(ctx)
		cancel()
		if cerr != nil {
			_ = st.UnregisterActive(a.ID)
			continue
		}
		live = append(live, *state)
	}
	sessions, err := st.ListSessions()
	if err != nil {
		return nil, nil, entitlements.Free(), err
	}
	if sessions == nil {
		sessions = []store.Session{}
	}
	var ents entitlements.Entitlements
	if fetchPlan {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		ents = g.Entitlements().Current(ctx)
		cancel()
	} else {
		ents = planEntitlements(g)
	}
	_ = all
	return live, sessions, ents, nil
}

// renderStatus prints one status snapshot.
func renderStatus(g *Globals, all bool) error {
	out := g.Output()
	if g.JSON {
		live, sessions, ents, err := collectStatus(g, all, true)
		if err != nil {
			return err
		}
		out.Result("status", map[string]any{
			"running":          live,
			"sessions":         sessions,
			"entitlements":     ents.Public(),
			"storageProtected": credentialsStorageProtected(g),
			"version":          buildinfo.Version,
		})
		return nil
	}
	view, err := statusText(g, all, true)
	if err != nil {
		return err
	}
	_, err = io.WriteString(out.Out, view)
	return err
}

// statusText renders the human status panel.
func statusText(g *Globals, all bool, fetchPlan bool) (string, error) {
	out := g.Output()
	live, sessions, plan, err := collectStatus(g, all, fetchPlan)
	if err != nil {
		return "", err
	}

	var b strings.Builder
	now := time.Now()
	if len(live) == 0 {
		fmt.Fprintf(&b, "  %s no running sessions\n", out.Dim("○"))
	} else {
		for i, s := range live {
			if i > 0 {
				b.WriteString("\n")
			}
			dot := out.Green("●")
			switch s.Mode {
			case "offline":
				dot = out.Yellow("▲")
			case "device":
				dot = out.Cyan("◈")
			}
			meta := []string{s.Mode}
			if s.Role != "" {
				meta = append(meta, s.Role)
			}
			if s.RTTp99Ms > 0 {
				meta = append(meta, fmt.Sprintf("p99 %dms", s.RTTp99Ms))
			}
			meta = append(meta, "plan "+plan.Plan)
			fmt.Fprintf(&b, "  %s %s  %s\n", dot, out.Bold(s.SessionID), out.Dim(strings.Join(meta, " · ")))
			kv := func(label, value string) {
				fmt.Fprintf(&b, "    %s  %s\n", out.Dim(fmt.Sprintf("%-7s", label)), value)
			}
			if s.File != "" {
				kv("file", s.File)
			}
			peers := make([]string, 0, len(s.Peers))
			for _, p := range s.Peers {
				state := "idle"
				if p.Typing {
					state = "typing"
				}
				if p.Editing > 0 {
					state = fmt.Sprintf("L%d", p.Editing)
				}
				peers = append(peers, fmt.Sprintf("%s %s", p.Name, out.Dim("("+firstNonEmpty(p.Kind, "cli")+", "+state+")")))
			}
			kv("peers", firstNonEmpty(strings.Join(peers, ", "), out.Dim("none")))
			kv("sync", fmt.Sprintf("%s · ↑%s · pid %d", syncLabel(s.State), humanBytes(s.UpdatedBytes), s.Pid))
			if s.SHA256 != "" {
				kv("sha-256", s.SHA256[:16]+"…")
			}
			if s.URL != "" {
				kv("link", out.Cyan(s.URL))
			}
			if s.Pin != "" {
				kv("pin", out.Bold(s.Pin))
			}
			if s.ExpiresAt != "" {
				kv("expires", out.Dim(relTime(s.ExpiresAt, now)))
			}
		}
	}
	if all || len(live) == 0 {
		if len(sessions) > 0 {
			b.WriteString("\n  " + out.Dim("stored sessions") + "\n")
			for _, s := range sessions {
				fmt.Fprintf(&b, "    %s %-14s %-24s %-9s %s\n",
					out.Dim("·"), s.ID, firstNonEmpty(filepath.Base(s.File), "-"), s.Mode,
					out.Dim(relTime(s.UpdatedAt, now)))
			}
		}
	}
	if !credentialsStorageProtected(g) {
		fmt.Fprintf(&b, "  %s %s\n", out.Yellow("▲"), "storage: file fallback (unencrypted)")
	}
	b.WriteString("\n  " + out.Dim(fmt.Sprintf("plan %s · history %dd · snapshots %d · execution %s",
		plan.Plan, plan.Limits.HistoryDays, plan.Limits.Snapshots, plan.Limits.Sandbox)) + "\n")
	return b.String(), nil
}

// relTime renders a timestamp relative to now, falling back to the raw value.
func relTime(raw string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return raw
	}
	future := t.After(now)
	d := now.Sub(t)
	if future {
		d = -d
	}
	var out string
	switch {
	case d < time.Minute:
		return "now"
	case d < time.Hour:
		out = fmt.Sprintf("%dm", int(math.Round(d.Minutes())))
	case d < 24*time.Hour:
		out = fmt.Sprintf("%dh", int(math.Round(d.Hours())))
	default:
		out = fmt.Sprintf("%dd", int(d.Hours()/24))
	}
	if future {
		return "in " + out
	}
	return out + " ago"
}

func syncLabel(state string) string {
	switch strings.ToUpper(state) {
	case "CLEAN":
		return "CLEAN"
	case "DIRTY":
		return "DIRTY (held)"
	case "APPLYING":
		return "APPLYING"
	case "OFFLINE":
		return "OFFLINE"
	case "DISPLAY":
		return "STREAMING"
	case "":
		return "CLEAN"
	default:
		return strings.ToUpper(state)
	}
}

func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1fkB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1fMB", float64(n)/(1024*1024))
	}
}

func newOpenCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "open <url|id>",
		Short: "Open a session in the browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			target := args[0]
			if !strings.Contains(target, "://") {
				target = strings.TrimSuffix(cfg.AppURL, "/") + "/p/" + target
			}
			if err := openURL(target); err != nil {
				return exitcode.Refusedf("could not open a browser: %v", err)
			}
			g.Output().Result("opened", map[string]any{"url": target})
			return nil
		},
	}
	return cmd
}

func newLsCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List your sessions/projects",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.Store()
			if err != nil {
				return err
			}
			out := g.Output()
			sessions, err := st.ListSessions()
			if err != nil {
				return err
			}
			if sessions == nil {
				sessions = []store.Session{}
			}
			workspaces := []api.Workspace{}
			warn := ""
			if client, err := g.APIClient(); err == nil {
				if !client.LoggedIn() {
					// No identity: there is no server answer to wait for.
					warn = "not signed in; showing local sessions only"
				} else {
					ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
					if ws, werr := client.ListWorkspaces(ctx); werr == nil {
						workspaces = ws
					} else {
						warn = werr.Error()
					}
					cancel()
				}
			}
			if g.JSON {
				out.Result("list", map[string]any{"sessions": sessions, "workspaces": workspaces})
				return nil
			}
			if warn != "" {
				out.Verbosef("%s", warn)
			}
			if len(workspaces) > 0 {
				out.Human("%s", out.Bold("workspaces"))
				for _, w := range workspaces {
					out.Human("  %s %s · %s", out.Dim("·"), w.Name, firstNonEmpty(w.Role, "member"))
				}
			}
			if len(sessions) == 0 && len(workspaces) == 0 {
				out.Human("nothing yet. Start with %s", out.Dim("codypaste connect <file>"))
				return nil
			}
			if len(sessions) > 0 {
				out.Human("%s", out.Bold("local sessions"))
				for _, s := range sessions {
					out.Human("  %s %s · %s · %s", out.Dim("·"), s.ID, firstNonEmpty(s.File, "-"), s.Mode)
				}
			}
			return nil
		},
	}
	return cmd
}

func newAuthCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Account utilities",
	}
	login := &cobra.Command{
		Use:   "login",
		Short: "Sign in through the browser device flow",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			ctx, cancel := Ctx()
			defer cancel()
			creds, err := client.LoginFlow(ctx, openURL, g.Output().Err)
			if err != nil {
				return err
			}
			actor, merr := client.Me(ctx)
			out := g.Output()
			fields := map[string]any{"signedIn": true}
			if merr == nil {
				fields["userId"] = actor.UserID
				fields["email"] = actor.Email
				fields["plan"] = actor.Plan
				creds.UserID, creds.Email, creds.Plan = actor.UserID, actor.Email, actor.Plan
				if cs, err := g.Credentials(); err == nil {
					if serr := cs.Save(creds); serr != nil {
						fmt.Fprintf(os.Stderr, "warning: signed in, but profile details could not be stored: %v\n", serr)
					}
				}
			}
			// Best-effort lease fetch right after login: verify against pinned
			// publisher keys before storing. Failure is non-fatal (for example,
			// local dev or servers without lease signing keys).
			if cfg, cerr := g.Config(); cerr == nil {
				if res, lerr := client.RefreshLease(ctx); lerr == nil {
					m := entitlements.NewManager(cfg.Dir(), 0)
					if e, verr := m.VerifyAndSaveLease(res.Lease); verr == nil {
						fields["leaseExpiresAt"] = e.ExpiresAt.UTC().Format(time.RFC3339)
					}
				}
			}
			out.Result("signed_in", fields)
			if !g.JSON {
				out.Human("%s signed in%s", out.Green("✓"), func() string {
					if creds.Email != "" {
						return " as " + creds.Email
					}
					return ""
				}())
			}
			return nil
		},
	}
	logout := &cobra.Command{
		Use:   "logout",
		Short: "Sign out and delete stored credentials",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			err = client.Logout(ctx)
			cancel()
			cs, cerr := g.Credentials()
			if cerr == nil {
				_ = cs.Delete()
			}
			g.Output().Result("signed_out", map[string]any{})
			if err != nil {
				return err
			}
			g.Output().Info("signed out")
			return nil
		},
	}
	whoami := &cobra.Command{
		Use:   "whoami",
		Short: "Show the current identity",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			out := g.Output()
			if !client.LoggedIn() {
				fields := map[string]any{"anonymous": true, "plan": "free"}
				out.Result("whoami", fields)
				if !g.JSON {
					out.Human("%s anonymous · plan free", out.Dim("○"))
				}
				return nil
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			actor, err := client.Me(ctx)
			cancel()
			if err != nil {
				return err
			}
			out.Result("whoami", map[string]any{
				"userId": actor.UserID, "email": actor.Email, "name": actor.Name,
				"plan": actor.Plan, "anonymous": actor.Anonymous,
			})
			if !g.JSON {
				out.Human("%s %s · %s · plan %s", out.Green("●"), firstNonEmpty(actor.Name, actor.Email), actor.UserID, firstNonEmpty(actor.Plan, "free"))
			}
			return nil
		},
	}
	cmd.AddCommand(login, logout, whoami)
	return cmd
}

func newConfigCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Read and write configuration",
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "get <key>",
			Short: "Print one effective value",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				v, ok := cfg.GetKey(args[0])
				if !ok {
					return exitcode.NotFoundf("unknown key %q", args[0])
				}
				if g.JSON {
					g.Output().Result("config", map[string]any{"key": args[0], "value": v})
					return nil
				}
				g.Output().Human("%v", v)
				return nil
			},
		},
		&cobra.Command{
			Use:   "set <key> <value>",
			Short: "Set a value",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				if err := cfg.SetKey(args[0], args[1]); err != nil {
					return exitcode.Usagef("%v", err)
				}
				if err := cfg.Save(); err != nil {
					return exitcode.Refusedf("%v", err)
				}
				g.Output().Result("config_set", map[string]any{"key": args[0], "value": args[1]})
				g.Output().Info("%s = %s", args[0], args[1])
				return nil
			},
		},
		&cobra.Command{
			Use:   "unset <key>",
			Short: "Remove a value",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				if err := cfg.UnsetKey(args[0]); err != nil {
					return exitcode.Usagef("%v", err)
				}
				if err := cfg.Save(); err != nil {
					return exitcode.Refusedf("%v", err)
				}
				g.Output().Result("config_unset", map[string]any{"key": args[0]})
				return nil
			},
		},
		&cobra.Command{
			Use:   "list",
			Short: "Print every effective value and its source",
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				settings := cfg.List()
				if g.JSON {
					g.Output().Result("config", map[string]any{"settings": settings, "path": cfg.Path})
					return nil
				}
				for _, s := range settings {
					g.Output().Human("%-28s %-24v %s", s.Key, s.Value, g.Output().Dim(s.Source))
				}
				return nil
			},
		},
		&cobra.Command{
			Use:   "edit",
			Short: "Open the config file in $EDITOR",
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				if !fsutil.Exists(cfg.Path) {
					if err := cfg.Save(); err != nil {
						return exitcode.Refusedf("cannot create %s: %v", cfg.Path, err)
					}
				}
				editor := firstNonEmpty(os.Getenv("VISUAL"), os.Getenv("EDITOR"))
				if editor == "" {
					if runtime.GOOS == "windows" {
						editor = "notepad"
					} else {
						g.Output().Human("%s", cfg.Path)
						return nil
					}
				}
				fields := strings.Fields(editor)
				execCmd := exec.Command(fields[0], append(fields[1:], cfg.Path)...)
				execCmd.Stdin = os.Stdin
				execCmd.Stdout = os.Stdout
				execCmd.Stderr = os.Stderr
				if err := execCmd.Run(); err != nil {
					return exitcode.Refusedf("editor %q failed: %v", editor, err)
				}
				return nil
			},
		},
	)
	return cmd
}

func newDoctorCmd(g *Globals) *cobra.Command {
	var net bool
	var firewallCheck bool
	var fsPath string
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose configuration, network, and filesystem issues",
		RunE: func(cmd *cobra.Command, args []string) error {
			type check struct {
				Name   string `json:"name"`
				OK     bool   `json:"ok"`
				Detail string `json:"detail,omitempty"`
			}
			out := g.Output()
			var results []check
			push := func(name string, ok bool, detail string) {
				results = append(results, check{Name: name, OK: ok, Detail: detail})
			}

			push("version", true, buildinfo.Get().String())
			push("protocol", buildinfo.Protocol == 1, fmt.Sprintf("protocol %d · contract %d · schema %d", buildinfo.Protocol, buildinfo.ContractVersion, buildinfo.JSONSchema))

			cfg, err := g.Config()
			if err != nil {
				push("config", false, err.Error())
			} else {
				detail := cfg.Path
				if !fsutil.Exists(cfg.Path) {
					detail += " (not created yet; defaults in use)"
				}
				push("config", true, detail)
			}

			if cs, err := g.Credentials(); err == nil {
				creds, lerr := cs.Load()
				ok := lerr == nil
				detail := "no stored credentials (anonymous mode)"
				if creds != nil && creds.Token != "" {
					detail = "stored token present"
				}
				if !output.IsTerminal(os.Stdout) {
					detail += " · keychain probe skipped (non-TTY)"
				} else {
					detail += fmt.Sprintf(" · keychain %v", credentials.KeychainAvailable())
				}
				push("credentials", ok, detail)
			}

			if cfg != nil {
				dir := cfg.Dir()
				writable := true
				testPath := filepath.Join(dir, ".doctor-write-test")
				if err := fsutil.WriteFileAtomic(testPath, []byte("ok"), 0o600); err != nil {
					writable = false
				} else {
					_ = os.Remove(testPath)
				}
				push("state dir", writable, dir)
			}

			if net {
				addNetworkChecks(g, push)
			}

			if firewallCheck {
				port := config.DefaultServePort
				if cfg != nil && cfg.File.Serve.Port > 0 {
					port = cfg.File.Serve.Port
				}
				for _, rule := range []firewall.Rule{
					firewall.StatusTCP(port),
					firewall.StatusUDP(firewall.MDNSPort),
				} {
					detail := rule.Detail
					if !rule.Supported {
						detail += fmt.Sprintf(" · manual: %s", firewall.GuidanceFor(rule.Proto, rule.Port))
					}
					push("firewall "+strings.ToLower(rule.Proto), rule.Allowed, detail)
				}
			}

			if fsPath != "" {
				checkFile(g, fsPath, cfg, push)
			}

			allOK := true
			for _, r := range results {
				if !r.OK {
					allOK = false
				}
			}
			if g.JSON {
				out.Result("doctor", map[string]any{"ok": allOK, "checks": results})
			} else {
				for _, r := range results {
					mark := out.Green("✓")
					if !r.OK {
						mark = out.Red("✗")
					}
					out.Human("%s %-14s %s", mark, r.Name, out.Dim(r.Detail))
				}
			}
			if !allOK {
				return exitcode.New(exitcode.Generic, "doctor found problems")
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&net, "net", false, "check DNS/TLS/WebSocket reachability")
	cmd.Flags().BoolVar(&firewallCheck, "firewall", false, "check the relay and discovery firewall rules")
	cmd.Flags().StringVar(&fsPath, "fs", "", "check filesystem permissions and limits for a file")
	return cmd
}

func addNetworkChecks(g *Globals, push func(name string, ok bool, detail string)) {
	client, err := g.APIClient()
	if err != nil {
		push("api", false, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
	defer cancel()
	rtt, serverTime, err := client.Ping(ctx)
	if err != nil {
		push("api", false, err.Error())
		return
	}
	push("api", true, fmt.Sprintf("%s · %dms", client.Base, rtt.Milliseconds()))
	if !serverTime.IsZero() {
		skew := time.Since(serverTime)
		if skew < 0 {
			skew = -skew
		}
		if skew > 2*time.Minute {
			push("clock", false, fmt.Sprintf("local clock differs from the API by %s; enable NTP", skew.Round(time.Second)))
		} else {
			push("clock", true, fmt.Sprintf("within %s of the API", skew.Round(time.Second)))
		}
	}

	wsURL := client.WSUrl()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.Replace(strings.Replace(wsURL, "wss://", "https://", 1), "ws://", "http://", 1)+"/healthz", nil)
	if req != nil {
		resp, werr := (&http.Client{Timeout: g.Timeout}).Do(req)
		if werr != nil {
			push("websocket host", false, werr.Error())
		} else {
			resp.Body.Close()
			push("websocket host", true, fmt.Sprintf("HTTP %d", resp.StatusCode))
		}
	}
}

func checkFile(g *Globals, path string, cfg *config.Config, push func(name string, ok bool, detail string)) {
	path = expandPath(path)
	limit := int64(config.DefaultMaxBytes)
	if cfg != nil {
		limit = cfg.File.Sync.MaxFileBytes
	}
	d := syncfile.Describe(path, "auto", "auto", limit)
	d.Language = detectLanguage(path)
	if d.Missing {
		push("file", false, d.Error)
		return
	}
	if d.OverLimit {
		push("file size", false, fmt.Sprintf("%d bytes exceeds the %d byte limit", d.Bytes, d.LimitBytes))
	} else {
		push("file size", true, fmt.Sprintf("%d / %d bytes", d.Bytes, d.LimitBytes))
	}
	if d.Writable {
		push("file writable", true, filepath.Dir(path))
	} else {
		push("file writable", false, "cannot open for writing")
	}
	if d.Binary != "" {
		push("encoding", false, d.Binary+" (binary); the CLI edits text files only")
		return
	}
	if d.Error != "" {
		push("file readable", false, d.Error)
		push("encoding", false, d.Error)
		return
	}
	detail := d.Encoding
	parts := []string{detail}
	if d.ByteOrder != "" {
		parts = append(parts, "byte order "+strings.ToUpper(d.ByteOrder))
	}
	if d.BOM {
		parts = append(parts, "BOM")
	}
	parts = append(parts, "line endings "+d.LineEnding)
	parts = append(parts, d.Language)
	push("encoding", true, strings.Join(parts, " · "))
}

func newUpdateCmd(g *Globals) *cobra.Command {
	var checkOnly, yes bool
	cmd := &cobra.Command{
		Use:   "update",
		Short: "Check for and install a CLI update (verifies signatures)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if os.Getenv(update.NoUpdateEnv) == "1" {
				return exitcode.Refusedf("update checks are disabled by %s", update.NoUpdateEnv)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			m, newer, err := update.Check(ctx, "")
			if err != nil {
				return exitcode.Networkf("%v", err)
			}
			out := g.Output()
			if m == nil || !newer {
				out.Result("update", map[string]any{"current": buildinfo.Version, "updateAvailable": false})
				if !g.JSON {
					out.Human("codypaste %s is up to date", buildinfo.Version)
				}
				return nil
			}
			out.Result("update", map[string]any{"current": buildinfo.Version, "latest": m.Version, "updateAvailable": true})
			if checkOnly {
				if !g.JSON {
					out.Human("update available: %s -> %s", buildinfo.Version, m.Version)
					out.Human("  install with: codypaste update")
				}
				return nil
			}
			exe, err := os.Executable()
			if err != nil {
				return exitcode.Refusedf("cannot locate the running binary: %v", err)
			}
			version, err := update.Apply(ctx, m, exe)
			if err != nil {
				return err
			}
			if cfg, cerr := g.Config(); cerr == nil {
				cfg.SetLastUpdateCheck(version)
				_ = cfg.Save()
			}
			out.Result("updated", map[string]any{"from": buildinfo.Version, "to": version})
			if !g.JSON {
				out.Human("%s updated %s -> %s", out.Green("✓"), buildinfo.Version, version)
			}
			_ = yes
			return nil
		},
	}
	cmd.Flags().BoolVar(&checkOnly, "check", false, "report available versions without installing")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not prompt")
	return cmd
}

func newVersionCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "version",
		Short: "Print version and protocol information",
		RunE: func(cmd *cobra.Command, args []string) error {
			info := buildinfo.Get()
			g.Output().Result("version", map[string]any{
				"version": info.Version, "commit": info.Commit, "buildDate": info.BuildDate,
				"goVersion": info.GoVersion, "os": info.OS, "arch": info.Arch,
				"protocol": info.Protocol, "contractVersion": info.ContractVersion, "schema": info.Schema,
			})
			if !g.JSON {
				g.Output().Human("%s", info.String())
			}
			return nil
		},
	}
	return cmd
}

// hostname returns a short machine name for presence and pairing.
func hostname() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return "codypaste-cli"
	}
	if i := strings.IndexByte(h, '.'); i > 0 {
		h = h[:i]
	}
	return h
}

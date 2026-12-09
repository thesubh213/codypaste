package cmd

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
)

// newHostCmd groups controls that only the process owning the relay can run.
func newHostCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Host controls for a running session (rotate PIN, extend, rename, stop)",
		Long: `Controls for the room you are hosting. They reach the running process through
its loopback control endpoint, so they work from any terminal on the host.

  codypaste host pin 4821
  codypaste host extend 30m
  codypaste host rename "Workshop 2"
  codypaste host stop`,
	}
	cmd.AddCommand(hostPin(g), hostExtend(g), hostRename(g), hostStop(g), hostInfo(g), hostDevices(g), hostDeviceRevoke(g))
	return cmd
}

// hostTarget resolves the session id and its live control client.
func hostTarget(g *Globals, explicit string) (string, *client.ControlClient, error) {
	sid, err := resolveSessionID(g, explicit)
	if err != nil {
		return "", nil, err
	}
	cc, live := liveControl(g, sid)
	if !live {
		return sid, nil, exitcode.NotFoundf("session %s is not running; start it with `codypaste serve` or `codypaste connect`", sid)
	}
	return sid, cc, nil
}

func hostPin(g *Globals) *cobra.Command {
	var sessionID string
	var random bool
	cmd := &cobra.Command{
		Use:   "pin [code]",
		Short: "Rotate the room PIN",
		Long: `Replaces the room PIN. Pass a 4-6 digit code, or --random to generate one.
The new PIN is printed and broadcast to connected peers.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pin := ""
			if len(args) > 0 {
				pin = strings.TrimSpace(args[0])
			}
			if random || pin == "" {
				n, _ := strconv.ParseUint(fsutil.RandomHex(2), 16, 16)
				pin = fmt.Sprintf("%04d", n%10000)
			}
			if len(pin) < 4 || len(pin) > 6 || !isDigits(pin) {
				return exitcode.Usagef("a PIN must be 4-6 digits")
			}
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = target.RotatePIN(ctx, pin)
			cancel()
			if err != nil {
				return exitcode.Refusedf("cannot rotate the PIN: %v", err)
			}
			out := g.Output()
			out.Result("host_pin", map[string]any{"sessionId": sid, "pin": pin})
			if !g.JSON {
				out.Human("%s room PIN is now %s", out.Green("✓"), out.Bold(pin))
				out.Human("  share the new PIN; the join page will ask for it")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	cmd.Flags().BoolVar(&random, "random", false, "generate a random 4-digit PIN")
	return cmd
}

func hostExtend(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "extend <duration>",
		Short: "Push the auto-stop deadline out (capped at 8h from now)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			d, err := time.ParseDuration(args[0])
			if err != nil || d <= 0 {
				return exitcode.Usagef("the extension must look like 30m or 2h")
			}
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			next, xerr := target.ExtendTTL(ctx, d)
			cancel()
			if xerr != nil {
				return exitcode.Constraintf("%v; restart with a larger --ttl", xerr)
			}
			out := g.Output()
			out.Result("host_extend", map[string]any{"sessionId": sid, "expiresAt": next.UTC().Format(time.RFC3339)})
			if !g.JSON {
				out.Human("%s session now ends %s", out.Green("✓"), out.Bold(next.UTC().Format(time.RFC3339)))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func hostRename(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "rename <name>",
		Short: "Rename the running room",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = target.Rename(ctx, args[0])
			cancel()
			if err != nil {
				return exitcode.Refusedf("cannot rename the room: %v", err)
			}
			out := g.Output()
			out.Result("host_rename", map[string]any{"sessionId": sid, "name": args[0]})
			if !g.JSON {
				out.Human("%s room renamed to %s", out.Green("✓"), out.Bold(args[0]))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func hostStop(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "stop",
		Short: "Stop the session cleanly",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = target.Stop(ctx)
			cancel()
			if err != nil {
				return exitcode.Refusedf("cannot stop the session: %v", err)
			}
			out := g.Output()
			out.Result("host_stop", map[string]any{"sessionId": sid})
			if !g.JSON {
				out.Human("%s stopping %s", out.Green("✓"), out.Bold(sid))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func hostInfo(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "info",
		Short: "Show the join code, PIN requirement, peers, and expiry",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			cc, live := liveControl(g, sid)
			if !live {
				return exitcode.NotFoundf("session %s is not running", sid)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			st, serr := cc.Status(ctx)
			cancel()
			if serr != nil {
				return exitcode.Refusedf("%v", serr)
			}
			out := g.Output()
			fields := map[string]any{
				"sessionId": st.SessionID, "shortId": st.ShortID, "session": st.Session,
				"url": st.URL, "mode": st.Mode, "pinRequired": st.Pin != "",
				"expiresAt": st.ExpiresAt, "peers": len(st.Peers),
			}
			if st.ShortID != "" {
				fields["joinCode"] = shortid.Format(st.ShortID)
			}
			out.Result("host_info", fields)
			if !g.JSON {
				out.Human("%s %s · %s · %d peer(s)", out.Green("●"), out.Bold(st.SessionID), st.Mode, len(st.Peers))
				if st.ShortID != "" {
					out.Human("  %-10s %s", out.Dim("code"), out.Bold(shortid.Format(st.ShortID)))
				}
				if st.URL != "" {
					out.Human("  %-10s %s", out.Dim("link"), out.Cyan(st.URL))
				}
				if st.Pin != "" {
					out.Human("  %-10s %s", out.Dim("pin"), out.Bold(st.Pin))
				}
				if st.ExpiresAt != "" {
					out.Human("  %-10s %s", out.Dim("expires"), st.ExpiresAt)
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

// hostDevices lists the paired devices the running host knows. Tokens are
// never shown; the list is what a revocation decision is made from.
func hostDevices(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "devices",
		Short: "List the devices paired with the running host",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			devices, err := target.Devices(ctx)
			cancel()
			if err != nil {
				return exitcode.Refusedf("cannot list devices: %v", err)
			}
			out := g.Output()
			if devices == nil {
				devices = []client.ControlDevice{}
			}
			out.Result("host_devices", map[string]any{"sessionId": sid, "devices": devices})
			if !g.JSON {
				if len(devices) == 0 {
					out.Human("no paired devices in this session")
					return nil
				}
				for _, d := range devices {
					marker := out.Green("+")
					state := out.Dim("offline")
					if d.Connected {
						state = out.Green("connected")
					}
					if d.Revoked {
						marker = out.Red("×")
						state = out.Yellow("revoked")
					}
					out.Human("  %s %-20s %-8s %s", marker, out.Bold(d.Name), d.Role, state)
					if d.Expires != "" {
						out.Human("    %s", out.Dim("token expires "+d.Expires))
					}
				}
				out.Human("  revoke with: %s", out.Dim("codypaste host revoke <name>"))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

// hostDeviceRevoke revokes a paired device immediately: its token stops
// working and its live connection is closed.
func hostDeviceRevoke(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:     "revoke <name>",
		Aliases: []string{"remove"},
		Short:   "Revoke a paired device and disconnect it",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, target, err := hostTarget(g, sessionID)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			err = target.RevokeDevice(ctx, args[0])
			cancel()
			if err != nil {
				return exitcode.NotFoundf("cannot revoke %q: %v", args[0], err)
			}
			out := g.Output()
			out.Result("host_device_revoked", map[string]any{"sessionId": sid, "name": args[0]})
			if !g.JSON {
				out.Human("%s revoked %s; its token no longer works", out.Green("✓"), out.Bold(args[0]))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

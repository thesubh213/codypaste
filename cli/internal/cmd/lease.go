package cmd

import (
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/entitlements"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/machineid"
)

// newLeaseCmd manages the device's signed plan lease: the offline-authoritative
// proof of the current plan. The hosted API signs it; the CLI verifies it
// against pinned publisher keys, so no cached file can forge it.
func newLeaseCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "lease",
		Short: "Show or refresh the signed plan lease",
		Long: `The plan lease is a short-lived statement signed by the CodyPaste API and
bound to this device. It unlocks Pro features offline until it expires, and no
local file can forge it.

  codypaste lease status    show the stored lease
  codypaste lease refresh   fetch a fresh lease (requires sign-in)`,
	}
	cmd.AddCommand(leaseStatus(g), leaseRefresh(g))
	return cmd
}

func leaseStatus(g *Globals) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the stored lease",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := g.Output()
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			m := entitlements.NewManager(cfg.Dir(), 0)
			e, lerr := m.LoadLease()
			if lerr != nil {
				fields := map[string]any{"plan": "free", "lease": false}
				if exitcode.CodeOf(lerr) == exitcode.Generic && lerr != nil {
					fields["reason"] = lerr.Error()
				}
				out.Result("lease", fields)
				if !g.JSON {
					out.Human("%s no valid lease · plan free", out.Dim("○"))
					out.Human("  refresh with: %s", out.Dim("codypaste lease refresh"))
				}
				return nil
			}
			fp, _ := machineid.Fingerprint()
			fields := map[string]any{
				"plan": e.Plan, "lease": true,
				"expiresAt": e.ExpiresAt.UTC().Format(time.RFC3339),
			}
			out.Result("lease", fields)
			if !g.JSON {
				out.Human("%s valid %s lease for this device", out.Green("●"), out.Bold(e.Plan))
				out.Human("  expires %s", out.Dim(e.ExpiresAt.UTC().Format(time.RFC3339)))
				out.Human("  device  %s", out.Dim(shortFP(fp)))
			}
			return nil
		},
	}
}

func leaseRefresh(g *Globals) *cobra.Command {
	return &cobra.Command{
		Use:   "refresh",
		Short: "Fetch a fresh plan lease from the API",
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			ctx, cancel := Ctx()
			defer cancel()
			res, err := client.RefreshLease(ctx)
			if err != nil {
				return err
			}
			cfg, cerr := g.Config()
			if cerr != nil {
				return cerr
			}
			m := entitlements.NewManager(cfg.Dir(), 0)
			if err := m.SaveLease(res.Lease); err != nil {
				return exitcode.Refusedf("cannot store the lease: %v", err)
			}
			// The stored lease must verify before we claim success.
			e, verr := m.LoadLease()
			if verr != nil {
				return exitcode.Refusedf("the lease the API returned does not verify against the pinned publisher key: %v", verr)
			}
			out := g.Output()
			out.Result("lease_refreshed", map[string]any{
				"plan":      e.Plan,
				"expiresAt": e.ExpiresAt.UTC().Format(time.RFC3339),
			})
			if !g.JSON {
				out.Human("%s %s lease stored for this device", out.Green("✓"), out.Bold(e.Plan))
				out.Human("  expires %s", out.Dim(e.ExpiresAt.UTC().Format(time.RFC3339)))
			}
			return nil
		},
	}
}

// shortFP abbreviates a fingerprint for display.
func shortFP(fp string) string {
	if len(fp) > 19 {
		return fp[:19] + "…"
	}
	return fp
}

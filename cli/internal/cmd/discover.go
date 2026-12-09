package cmd

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/discovery"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
)

// newDiscoverCmd lists sessions on the local network and in the local index.
func newDiscoverCmd(g *Globals) *cobra.Command {
	var timeout time.Duration
	var noMDNS, watch bool
	cmd := &cobra.Command{
		Use:     "discover",
		Aliases: []string{"nearby", "scan"},
		Short:   "Find CodyPaste sessions on the local network",
		Long: `Find sessions hosted by people near you.

Two sources are merged:
  · mDNS/DNS-SD advertisements from every CodyPaste host on the network
  · the local index written by hosts on this machine (works when multicast is blocked)

Join the result with: codypaste join <CODE> [--pin <PIN>] [--file <path>]`,
		Example: `  codypaste discover
  codypaste discover --timeout 5s
  codypaste discover --json
  codypaste discover --watch`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := g.Output()
			scan := func() []discovery.Service {
				return scanServices(g, timeout, noMDNS)
			}
			if !watch {
				if !g.JSON && !g.Quiet {
					out.Info("%s", i18n.T("discover.scanning", timeout.Round(500*time.Millisecond)))
				}
				renderDiscover(g, scan(), 0, false)
				return nil
			}
			return watchDiscover(g, scan, timeout)
		},
	}
	cmd.Flags().DurationVar(&timeout, "timeout", 2500*time.Millisecond, "how long to listen for advertisements")
	cmd.Flags().BoolVar(&noMDNS, "no-mdns", false, "use only the local index (skip multicast)")
	cmd.Flags().BoolVar(&watch, "watch", false, "keep scanning and print each newly appeared session (Ctrl+C to stop)")
	return cmd
}

// scanServices runs one discovery round: local index plus mDNS, merged,
// enriched against live relays, and sorted by code.
func scanServices(g *Globals, timeout time.Duration, noMDNS bool) []discovery.Service {
	cfg, err := g.Config()
	if err != nil {
		return nil
	}
	out := g.Output()
	local := discovery.NewIndex(cfg.Dir()).List()
	var network []discovery.Service
	if !noMDNS {
		ctx, cancel := context.WithTimeout(context.Background(), timeout+time.Second)
		services, berr := discovery.Browse(ctx, timeout)
		cancel()
		if berr != nil {
			out.Verbosef("mdns unavailable: %v", berr)
		} else {
			network = services
		}
	}
	services := discovery.Merge(local, network)
	live := make([]discovery.Service, 0, len(services))
	for i := range services {
		if enrichService(&services[i]) {
			live = append(live, services[i])
		}
	}
	sort.Slice(live, func(i, j int) bool { return live[i].ShortID < live[j].ShortID })
	return live
}

// renderDiscover prints one batch. total overrides the reported count in
// watch mode (pass 0 to report len(batch)); watch batches carry watch:true.
func renderDiscover(g *Globals, batch []discovery.Service, total int, watchMode bool) {
	out := g.Output()
	count := len(batch)
	if total > 0 {
		count = total
	}
	if g.JSON {
		payload := map[string]any{
			"services": batch,
			"count":    count,
			"version":  versionString(),
		}
		if watchMode {
			payload["watch"] = true
		}
		out.Result("discover", payload)
		return
	}
	if len(batch) == 0 {
		out.Human("  %s %s", out.Dim("○"), i18n.T("discover.empty"))
		out.Human("  %s", out.Dim(i18n.T("discover.hint")))
		return
	}
	out.Human("  %s", out.Bold(i18n.T("discover.title")))
	out.Human("  %-9s %-18s %-31s %-9s %-7s %-4s %s",
		out.Dim(i18n.T("discover.code")), out.Dim(i18n.T("discover.session")),
		out.Dim(i18n.T("discover.address")), out.Dim(i18n.T("discover.mode")),
		out.Dim(i18n.T("discover.peers")), out.Dim(i18n.T("discover.pin")),
		out.Dim(i18n.T("discover.file")))
	for _, svc := range batch {
		pin := "—"
		if svc.PinRequired {
			pin = "yes"
		}
		peers := "—"
		if svc.MaxPeers > 0 {
			peers = fmt.Sprintf("%d/%d", svc.Peers, svc.MaxPeers)
		}
		source := ""
		if svc.Source == discovery.SourceLocal {
			source = " " + out.Dim("("+i18n.T("discover.local")+")")
		}
		out.Human("  %-9s %-18s %-31s %-9s %-7s %-4s %s%s",
			out.Bold(svc.DisplayCode()), clip(svc.Name, 18), clip(svc.URL, 31),
			clip(svc.Mode, 9), peers, pin, clip(svc.File, 24), source)
	}
	out.Human("")
	out.Human("  %s", out.Dim(i18n.T("discover.hint")))
}

// diffFresh returns services that are new or changed since the previous
// round and updates seen in place. Codes that vanished are forgotten, so a
// host that restarts later counts as new again.
func diffFresh(seen map[string]string, live []discovery.Service) []discovery.Service {
	var fresh []discovery.Service
	liveIDs := make(map[string]bool, len(live))
	for _, svc := range live {
		liveIDs[svc.ShortID] = true
		fp := svc.URL + "\n" + svc.Name
		if prev, ok := seen[svc.ShortID]; !ok || prev != fp {
			fresh = append(fresh, svc)
		}
		seen[svc.ShortID] = fp
	}
	for id := range seen {
		if !liveIDs[id] {
			delete(seen, id)
		}
	}
	return fresh
}

// watchDiscover rescans on the timeout cadence and renders only sessions
// that were not in the previous round (new code, or same code at a new
// address/name). The first round always renders, even when empty.
func watchDiscover(g *Globals, scan func() []discovery.Service, timeout time.Duration) error {
	ctx, cancel := Ctx()
	defer cancel()
	interval := timeout
	if interval < 500*time.Millisecond {
		interval = 500 * time.Millisecond
	}
	seen := map[string]string{}
	first := true
	for {
		live := scan()
		fresh := diffFresh(seen, live)
		if first || len(fresh) > 0 {
			renderDiscover(g, fresh, len(live), true)
			first = false
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(interval):
		}
	}
}

// enrichService confirms a candidate is live and fills the live fields.
func enrichService(svc *discovery.Service) bool {
	if svc.URL == "" || !discovery.ProbeableURL(svc.URL) {
		return false
	}
	rc, err := client.NewRelayClient(svc.URL, 1500*time.Millisecond)
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()
	info, err := rc.Info(ctx)
	if err != nil {
		return false
	}
	if shortid.Valid(info.ShortID) {
		svc.ShortID = shortid.Normalize(info.ShortID)
	}
	if info.Session != "" {
		svc.Name = info.Session
	}
	svc.Mode = string(info.Mode)
	svc.PinRequired = info.PinRequired
	svc.Peers = info.Peers
	svc.MaxPeers = info.MaxPeers
	if len(info.Docs) > 0 {
		if info.Docs[0].Name != "" {
			svc.File = info.Docs[0].Name
		}
		if info.Docs[0].Language != "" {
			svc.Language = info.Docs[0].Language
		}
	}
	return true
}

func clip(s string, n int) string {
	if n <= 1 {
		return s
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

// newLangCmd shows and changes the UI language.
func newLangCmd(g *Globals) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "lang",
		Aliases: []string{"language", "translations"},
		Short:   "Show or change the UI language",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return showLanguages(g, true)
		},
	}
	cmd.AddCommand(
		&cobra.Command{
			Use:   "list",
			Short: "List available translations",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return showLanguages(g, false)
			},
		},
		&cobra.Command{
			Use:   "show",
			Short: "Print the active language",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				return showLanguages(g, true)
			},
		},
		&cobra.Command{
			Use:   "set <code>",
			Short: "Persist a new UI language",
			Args:  cobra.ExactArgs(1),
			RunE: func(cmd *cobra.Command, args []string) error {
				code := i18n.Canonical(args[0])
				if code == "" {
					return exitcode.Usagef("unsupported language %q (available: %s)", args[0], i18n.AvailableCodes())
				}
				cfg, err := g.Config()
				if err != nil {
					return err
				}
				if err := cfg.SetKey("language", code); err != nil {
					return exitcode.Usagef("%v", err)
				}
				if err := cfg.Save(); err != nil {
					return exitcode.Refusedf("cannot save the config: %v", err)
				}
				if err := i18n.Set(code); err != nil {
					return err
				}
				out := g.Output()
				out.Result("language", map[string]any{"code": code})
				out.Info("%s", i18n.T("lang.set", code, languageName(code)))
				return nil
			},
		},
	)
	return cmd
}

func showLanguages(g *Globals, extended bool) error {
	cur := i18n.Current()
	out := g.Output()
	if g.JSON {
		out.Result("language", map[string]any{"current": cur, "languages": i18n.Languages()})
		return nil
	}
	if extended {
		out.Human("%s", i18n.T("lang.current", cur, languageName(cur)))
	}
	out.Human("  %s", out.Bold(i18n.T("lang.list")))
	for _, l := range i18n.Languages() {
		mark := " "
		if l.Code == cur {
			mark = "*"
		}
		out.Human("  %s %-3s %-12s %s", out.Green(mark), l.Code, l.Name, l.Native)
	}
	if extended {
		out.Human("  %s", out.Dim(i18n.T("lang.note")))
	}
	return nil
}

func languageName(code string) string {
	for _, l := range i18n.Languages() {
		if l.Code == code {
			return l.Native
		}
	}
	return strings.ToUpper(code)
}

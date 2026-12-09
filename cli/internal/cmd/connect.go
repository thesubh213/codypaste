package cmd

import (
	"context"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/api"
	"github.com/thesubh213/codypaste/cli/internal/appopen"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/discovery"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/firewall"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/qr"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/session"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// bindFlags are shared by connect and serve.
type bindFlags struct {
	file        string
	join        string
	device      string
	sessionID   string
	language    string
	createMiss  bool
	encoding    string
	lineEndings string
	followLinks bool

	watch       bool
	once        bool
	readOnly    bool
	noWrite     bool
	takeLocal   bool
	takeRemote  bool
	conflict    string
	debounce    time.Duration
	applyWindow time.Duration
	idleTimeout time.Duration

	serve    bool
	lan      bool
	pin      string
	offline  bool
	listen   string
	port     int
	tls      bool
	spill    string
	ttl      time.Duration
	maxPeers int
	role     string

	format string
	open   bool
	qr     bool

	printToken     bool
	allowPublic    bool
	noDiscover     bool
	firewall       string
	portSet        bool
	tlsSet         bool
	name           string
	preview        int
	allowPlaintext bool
}

func addBindFlags(cmd *cobra.Command, f *bindFlags, hosting bool) {
	cmd.Flags().StringVar(&f.join, "join", "", "join an existing session instead of creating")
	cmd.Flags().StringVar(&f.device, "device", "", "connect through a paired device / LAN relay")
	cmd.Flags().StringVar(&f.sessionID, "session", "", "bind to a specific document in a multi-file project")

	cmd.Flags().StringVar(&f.file, "file", "", "explicit file path")
	cmd.Flags().StringVar(&f.language, "language", "", "override extension detection")
	cmd.Flags().BoolVar(&f.createMiss, "create-if-missing", false, "create the file if absent")
	cmd.Flags().StringVar(&f.encoding, "encoding", "auto", "file encoding: auto|utf-8|utf-16|utf-16le|utf-16be")
	cmd.Flags().StringVar(&f.lineEndings, "line-endings", "auto", "line endings: lf|crlf|auto")
	cmd.Flags().BoolVar(&f.followLinks, "follow-symlinks", true, "resolve and bind the real path")

	cmd.Flags().BoolVar(&f.watch, "watch", true, "stay alive after the session is created")
	cmd.Flags().BoolVar(&f.once, "once", false, "exit after the first successful sync")
	cmd.Flags().BoolVar(&f.readOnly, "read-only", false, "bind as viewer; never write remotely-sourced edits")
	cmd.Flags().BoolVar(&f.noWrite, "no-write", false, "display-only; apply nothing to disk")
	cmd.Flags().BoolVar(&f.takeLocal, "take-local", false, "on first conflict: local content wins")
	cmd.Flags().BoolVar(&f.takeRemote, "take-remote", false, "on first conflict: remote content wins")
	cmd.Flags().StringVar(&f.conflict, "conflict", "", "conflict policy: ask|local|remote|hold")
	cmd.Flags().DurationVar(&f.debounce, "debounce", 0, "file-settle window (default 150ms)")
	cmd.Flags().DurationVar(&f.applyWindow, "apply-window", 0, "echo-suppression window (default 300ms)")
	cmd.Flags().DurationVar(&f.idleTimeout, "idle-timeout", 0, "exit after inactivity (0 = never)")

	cmd.Flags().BoolVar(&f.serve, "serve", hosting, "accept other peers directly")
	cmd.Flags().BoolVar(&f.lan, "lan", false, "advertise on the local network (implies --serve)")
	cmd.Flags().StringVar(&f.pin, "pin", "", "room PIN required to join")
	cmd.Flags().BoolVar(&f.offline, "offline", false, "no cloud; local authority only (implies --serve)")
	cmd.Flags().StringVar(&f.listen, "listen", "", "bind address (default: private interfaces only)")
	cmd.Flags().IntVar(&f.port, "port", 0, "port (default 7331)")
	cmd.Flags().BoolVar(&f.tls, "tls", false, "self-signed TLS; prints a fingerprint")
	cmd.Flags().StringVar(&f.spill, "spill", "", "opt-in local spill directory for outages")
	cmd.Flags().DurationVar(&f.ttl, "ttl", 0, "auto-stop after duration (default 8h, max 8h)")

	cmd.Flags().StringVar(&f.format, "format", "", "output format: text|json")
	cmd.Flags().BoolVar(&f.open, "open", false, "open the share link in a browser")
	cmd.Flags().BoolVar(&f.qr, "qr", false, "print a QR code for the join URL")
	cmd.Flags().BoolVar(&f.allowPublic, "i-know-this-is-public", false, "allow binding a public address (prints a warning)")
	cmd.Flags().BoolVar(&f.noDiscover, "no-discover", false, "do not advertise the session on the LAN")
	cmd.Flags().StringVar(&f.firewall, "firewall", "", "firewall handling: auto|on|off (default auto)")
	cmd.Flags().StringVar(&f.name, "name", "", "display name for this participant (default: hostname)")
	cmd.Flags().IntVar(&f.preview, "preview", 0, "print the first N lines of the file in the banner")
}

func addServeFlags(cmd *cobra.Command, f *bindFlags) {
	cmd.Flags().StringVar(&f.encoding, "encoding", "auto", "file encoding: auto|utf-8|utf-16|utf-16le|utf-16be")
	cmd.Flags().StringVar(&f.lineEndings, "line-endings", "auto", "line endings: lf|crlf|auto")
	cmd.Flags().BoolVar(&f.lan, "lan", false, "advertise on the LAN")
	cmd.Flags().BoolVar(&f.offline, "offline", false, "air-gapped; no cloud contact at all")
	cmd.Flags().StringVar(&f.pin, "pin", "", "4-6 digit room PIN (auto-generated offline)")
	cmd.Flags().StringVar(&f.role, "role", relay.RoleEditor, "default role for peers who join")
	cmd.Flags().IntVar(&f.maxPeers, "max-peers", 0, "1-50 (default 25; plan-capped)")
	cmd.Flags().StringVar(&f.listen, "listen", "", "default: RFC1918 interfaces only")
	cmd.Flags().IntVar(&f.port, "port", 0, "default 7331")
	cmd.Flags().BoolVar(&f.tls, "tls", false, "self-signed TLS; prints fingerprint + CA hint")
	cmd.Flags().StringVar(&f.spill, "spill", "", "opt-in local spill for outages (<= 1 GB)")
	cmd.Flags().DurationVar(&f.ttl, "ttl", 0, "auto-stop after duration (default 8h, max 8h)")
	cmd.Flags().BoolVar(&f.qr, "qr", false, "print join QR")
	cmd.Flags().BoolVar(&f.printToken, "print-token", false, "print a one-time peer code for a specific person")
	cmd.Flags().BoolVar(&f.allowPublic, "i-know-this-is-public", false, "allow binding a public address (prints a warning)")
	cmd.Flags().BoolVar(&f.noDiscover, "no-discover", false, "do not advertise the session on the LAN")
	cmd.Flags().StringVar(&f.firewall, "firewall", "", "firewall handling: auto|on|off (default auto)")
	cmd.Flags().StringVar(&f.name, "name", "", "session and host name shown to peers (default: hostname)")
	cmd.Flags().IntVar(&f.preview, "preview", 0, "print the first N lines of the file in the banner")
	cmd.Flags().BoolVar(&f.allowPlaintext, "allow-plaintext", false, "serve legacy unsealed sync frames (debugging only; TLS and auth still apply)")
}

// resolveFile picks the positional path or --file.
func resolveFile(cmd *cobra.Command, f *bindFlags) (string, error) {
	path := f.file
	if path == "" && len(cmd.Flags().Args()) > 0 {
		path = cmd.Flags().Args()[0]
	}
	if path == "" {
		return "", nil
	}
	path = expandPath(path)
	if f.followLinks {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
	}
	return path, nil
}

func languageFor(path, override string) (string, error) {
	if override != "" {
		return normalizeLanguage(override)
	}
	if path == "" {
		return "text", nil
	}
	return normalizeLanguage(detectLanguage(path))
}

func (f *bindFlags) validate(cmd *cobra.Command) error {
	if _, err := syncfile.NormalizeEncoding(f.encoding); err != nil {
		return err
	}
	switch strings.ToLower(f.format) {
	case "", "text", "json":
	default:
		return exitcode.Usagef("--format must be text or json")
	}
	switch strings.ToLower(f.lineEndings) {
	case "", "auto", "lf", "crlf":
	default:
		return exitcode.Usagef("--line-endings must be lf, crlf, or auto")
	}
	switch strings.ToLower(f.conflict) {
	case "", "ask", "local", "remote", "hold":
	default:
		return exitcode.Usagef("--conflict must be ask, local, remote, or hold")
	}
	if f.takeLocal && f.takeRemote {
		return exitcode.Usagef("--take-local and --take-remote are mutually exclusive")
	}
	if (f.takeLocal || f.takeRemote) && f.conflict != "" {
		return exitcode.Usagef("--take-local/--take-remote and --conflict are mutually exclusive")
	}
	if f.readOnly && f.noWrite {
		return exitcode.Usagef("--read-only and --no-write are mutually exclusive")
	}
	if f.offline && f.lan {
		return exitcode.Usagef("--offline and --lan cannot be combined: offline sessions are a separate trust domain")
	}
	if f.offline && f.device != "" {
		return exitcode.Usagef("--offline cannot join a paired device")
	}
	if f.pin != "" && (!isDigits(f.pin) || len(f.pin) < 4 || len(f.pin) > 6) {
		return exitcode.Usagef("--pin must be 4-6 digits")
	}
	if f.maxPeers < 0 || f.maxPeers > 50 {
		return exitcode.Usagef("--max-peers must be between 1 and 50")
	}
	if cmd != nil && cmd.Flags().Changed("max-peers") && f.maxPeers == 0 {
		return exitcode.Usagef("--max-peers must be between 1 and 50")
	}
	if f.port < 0 || f.port > 65535 {
		return exitcode.Usagef("--port must be between 1 and 65535")
	}
	if cmd != nil && cmd.Flags().Changed("port") && f.port == 0 {
		return exitcode.Usagef("--port must be between 1 and 65535")
	}
	if f.ttl < 0 || f.ttl > 8*time.Hour {
		return exitcode.Usagef("--ttl must be between 0 and 8h")
	}
	if f.spill != "" {
		if info, err := os.Stat(f.spill); err == nil && !info.IsDir() {
			return exitcode.Usagef("--spill must be a directory")
		}
	}
	switch strings.ToLower(f.role) {
	case "", relay.RoleEditor, relay.RoleCommenter, relay.RoleViewer:
	default:
		return exitcode.Usagef("--role must be editor, commenter, or viewer")
	}
	if f.firewall != "" {
		if _, err := firewall.ParseMode(f.firewall); err != nil {
			return exitcode.Usagef("%v", err)
		}
	}
	if f.preview < 0 || f.preview > 200 {
		return exitcode.Usagef("--preview must be between 1 and 200 lines")
	}
	return nil
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func bindConfig(g *Globals, f *bindFlags, cfg *config.Config, path, lang, mode string, sid string) session.Config {
	debounce := f.debounce
	if debounce <= 0 {
		debounce = time.Duration(cfg.File.Sync.DebounceMS) * time.Millisecond
	}
	applyWindow := f.applyWindow
	if applyWindow <= 0 {
		applyWindow = time.Duration(cfg.File.Sync.ApplyWindowMS) * time.Millisecond
	}
	conflict := f.conflict
	if conflict == "" {
		conflict = cfg.File.Sync.Conflict
	}
	port := f.port
	if port <= 0 {
		port = cfg.File.Serve.Port
	}
	maxPeers := f.maxPeers
	if maxPeers <= 0 {
		maxPeers = cfg.File.Serve.MaxPeers
	}
	listen := f.listen
	if listen == "" {
		listen = cfg.File.Serve.Listen
	}
	out := g.Output()
	if strings.EqualFold(f.format, "json") {
		g.JSON = true
		out = output.New(output.Options{JSON: true, Quiet: g.Quiet, Verbose: g.Verbose, NoColor: g.NoColor})
		g.Out = out
	}
	serve := f.serve || f.lan || f.offline
	if !serve {
		var ignored []string
		for _, flag := range []struct {
			name string
			used bool
		}{
			{"--pin", f.pin != ""},
			{"--tls", f.tls},
			{"--spill", f.spill != ""},
			{"--listen", f.listen != ""},
			{"--port", f.port > 0},
			{"--max-peers", f.maxPeers > 0},
			{"--ttl", f.ttl > 0},
			{"--i-know-this-is-public", f.allowPublic},
		} {
			if flag.used {
				ignored = append(ignored, flag.name)
			}
		}
		if len(ignored) > 0 {
			out.Warn("hosting flag(s) %s ignored without --serve/--lan/--offline", strings.Join(ignored, ", "))
		}
	}
	leases, _ := relay.VerifierFromEnv()
	plan := planEntitlements(g)
	if capPeers := plan.PeersPerServe(); maxPeers > capPeers {
		// Never silently degrade a gated limit.
		out.Warn("peer cap reduced from %d to %d on the %s plan", maxPeers, capPeers, plan.Plan)
		maxPeers = capPeers
	}
	discover := true
	if cfg.File.Serve.Discover != nil {
		discover = *cfg.File.Serve.Discover
	}
	if f.noDiscover {
		discover = false
	}
	firewallMode := firstNonEmpty(f.firewall, cfg.File.Serve.Firewall, "auto")
	role := firstNonEmpty(f.role, relay.RoleEditor)
	if f.readOnly || f.noWrite {
		role = relay.RoleViewer
	}
	// An explicit --tls/--tls=false overrides the config default; otherwise
	// config (nil = default on) decides.
	tls := f.tls || cfg.File.Serve.TLSEnabled()
	if f.tlsSet {
		tls = f.tls
	}
	return session.Config{
		Out:                  out,
		ConfigDir:            cfg.Dir(),
		Mode:                 session.Mode(mode),
		SessionID:            sid,
		File:                 path,
		Language:             lang,
		Role:                 role,
		Name:                 f.name,
		Serve:                serve,
		Listen:               listen,
		Port:                 port,
		Pin:                  f.pin,
		MaxPeers:             maxPeers,
		TLS:                  tls,
		AllowPublic:          f.allowPublic,
		TTL:                  f.ttl,
		LeaseHours:           plan.LeaseHours(),
		SpillDir:             f.spill,
		Leases:               leases,
		Discover:             discover,
		Firewall:             firewallMode,
		PortFallback:         !f.portSet,
		ReadOnly:             f.readOnly,
		NoWrite:              f.noWrite,
		Debounce:             debounce,
		ApplyWindow:          applyWindow,
		MaxBytes:             cfg.File.Sync.MaxFileBytes,
		LineEndings:          f.lineEndings,
		Encoding:             f.encoding,
		Conflict:             conflict,
		CreateIfMissing:      f.createMiss,
		Once:                 f.once,
		IdleTimeout:          f.idleTimeout,
		TakeLocal:            f.takeLocal,
		TakeRemote:           f.takeRemote,
		Open:                 f.open,
		QR:                   f.qr,
		PrintToken:           f.printToken,
		Preview:              f.preview,
		AllowPlaintextFrames: f.allowPlaintext,
		JSON:                 out.JSON,
		Verbose:              g.Verbose,
		Timeout:              g.Timeout,
	}
}

func newConnectCmd(g *Globals) *cobra.Command {
	f := &bindFlags{}
	cmd := &cobra.Command{
		Use:   "connect [file]",
		Short: "Create or join a session bound to a file",
		Long:  "Bind a local file to a collaborative session. Creates a new session by default; --join joins an existing one; --device routes through a paired machine.",
		Args:  cobra.MaximumNArgs(1),
		Example: `  codypaste connect src/server.ts
  codypaste connect src/server.ts --lan --pin 4821
  codypaste connect --device ayesha-laptop --file ./lesson.py`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := f.validate(cmd); err != nil {
				return err
			}
			f.portSet = cmd.Flags().Changed("port")
			f.tlsSet = cmd.Flags().Changed("tls")
			if _, err := relay.VerifierFromEnv(); err != nil {
				return exitcode.Usagef("%v", err)
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			path, err := resolveFile(cmd, f)
			if err != nil {
				return err
			}
			if path == "" && f.join == "" && f.device == "" {
				return exitcode.Usagef("connect needs a file: codypaste connect <file> (or --join/--device for display mode)")
			}
			if f.join != "" && f.device != "" {
				return exitcode.Usagef("--join and --device cannot be combined")
			}
			if f.offline && f.join != "" {
				return exitcode.Usagef("offline sessions cannot join a cloud session")
			}

			var target, lease, shareToken, cookie, deviceToken, pinValue, docID, shareURL, shortCode, fingerprint, hostEDPub string
			mode := string(session.Cloud)
			sid := ""
			joinExisting := false
			remoteOffline := false

			lang, err := languageFor(path, f.language)
			if err != nil {
				return err
			}

			switch {
			case f.device != "":
				d, ok := cfg.Device(f.device)
				if !ok {
					return exitcode.NotFoundf("device %q is not paired; run `codypaste device add %s --host <ip>`", f.device, f.device)
				}
				target = d.Host
				if !strings.Contains(target, "://") {
					target = "http://" + target
				}
				mode = string(session.Device)
				joinExisting = true
				if cs, cerr := g.Credentials(); cerr == nil {
					if tok, _ := cs.GetSecret("device:" + f.device); tok != "" {
						deviceToken = tok
					}
					if f.pin == "" {
						if stored, _ := cs.GetSecret("devicepin:" + f.device); stored != "" {
							pinValue = stored
						}
					}
				}
				if f.pin != "" {
					pinValue = f.pin
				}
				rc, err := client.NewRelayClient(target, g.Timeout)
				if err != nil {
					return exitcode.Usagef("%v", err)
				}
				// Stored credentials authorize /relay-info for full metadata.
				rc.Token = deviceToken
				rc.Pin = pinValue
				pingCtx, pingCancel := context.WithTimeout(context.Background(), g.Timeout)
				info, ierr := rc.Info(pingCtx)
				pingCancel()
				if ierr != nil {
					return exitcode.Networkf("device %q is not reachable at %s: %v", f.device, d.Host, ierr)
				}
				if info.Contract != buildinfo.ContractVersion {
					return exitcode.Incompatiblef("device %q speaks contract %d; this CLI speaks %d", f.device, info.Contract, buildinfo.ContractVersion)
				}
				if d.PinnedKey != "" && info.Fingerprint != "" && d.PinnedKey != info.Fingerprint {
					return exitcode.Pairingf("device %q presented a different key (%s); re-pair with `codypaste device add %s --host %s`", f.device, info.Fingerprint, f.device, d.Host)
				}
				remoteOffline = info.Mode == "offline" || info.Authority == "host"
				fingerprint = info.Fingerprint
				hostEDPub = info.PublicKey
				if len(info.Docs) > 0 {
					docID = info.Docs[0].ID
				}
				if pinValue == "" && deviceToken == "" {
					return exitcode.Pairingf("device %q has no stored credentials; re-pair with `codypaste device add %s --host %s --code <pin>`", f.device, f.device, d.Host)
				}
			case f.join != "":
				joinArg := f.join
				if !strings.Contains(joinArg, "://") && shortid.LooksLike(joinArg) {
					base, rec, ok := shortTarget(g, cfg, joinArg)
					if !ok {
						return exitcode.NotFoundf("%s", i18n.T("join.codeNotFound", shortid.Format(shortid.Normalize(joinArg))))
					}
					joinArg = base
					shortCode = rec.ShortID
					if lang == "" && rec.Language != "" {
						lang = rec.Language
					}
				}
				if local, base, secret, joinDoc := classifyJoinTarget(joinArg); local {
					rc, err := client.NewRelayClient(base, g.Timeout)
					if err != nil {
						return exitcode.Usagef("%v", err)
					}
					// The room PIN authorizes /relay-info metadata.
					rc.Pin = f.pin
					ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
					info, ierr := rc.Info(ctx)
					cancel()
					if ierr != nil {
						return exitcode.Networkf("cannot reach the relay: %v", ierr)
					}
					if info.Contract != buildinfo.ContractVersion {
						return exitcode.Incompatiblef("relay speaks contract %d; this CLI speaks %d", info.Contract, buildinfo.ContractVersion)
					}
					target = base
					lease = secret
					pinValue = f.pin
					docID = joinDoc
					if docID == "" && len(info.Docs) > 0 {
						docID = info.Docs[0].ID
					}
					mode = string(session.Device)
					joinExisting = true
					remoteOffline = info.Mode == "offline" || info.Authority == "host"
					fingerprint = info.Fingerprint
					hostEDPub = info.PublicKey
					if shortCode == "" {
						shortCode = info.ShortID
					}
					break
				}
				padID, token, err := api.ParseShareURL(joinArg)
				if err != nil {
					return err
				}
				client, err := g.APIClient()
				if err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				pad, perr := client.GetPad(ctx, padID)
				cancel()
				if perr != nil {
					return perr
				}
				sid = pad.PadID
				shareToken = token
				target = client.WSUrl()
				docID = pad.FileID
				cookie = client.CookieHeader()
				joinExisting = true
				if u, perr := url.Parse(joinArg); perr == nil && u.Scheme != "" {
					u.Fragment, u.RawQuery = "", ""
					shareURL = u.String()
				}
			}

			if f.lan || f.offline || f.serve {
				if f.offline {
					mode = string(session.Offline)
				} else if mode == string(session.Cloud) {
					mode = string(session.LAN)
				}
				if err := checkServeLimit(g); err != nil {
					return err
				}
			}
			if sid == "" {
				sid = st.NewID()
			}
			if target == "" && !f.lan && !f.offline && !f.serve {
				// Default connect creates a cloud session for the file.
				client, err := g.APIClient()
				if err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				pad, perr := client.CreatePadOptions(ctx, api.PadOptions{Language: lang})
				cancel()
				if perr != nil {
					return perr
				}
				sid = pad.PadID
				docID = pad.FileID
				target = client.WSUrl()
				cookie = client.CookieHeader()
				shareURL = pad.ShareURL
			}

			sc := bindConfig(g, f, cfg, path, lang, mode, sid)
			sc.Store = st
			sc.Ident = id
			if shortCode != "" {
				sc.ShortID = shortCode
			}
			sc.TargetURL = target
			sc.DocID = docID
			sc.FileID = docID
			sc.Fingerprint = fingerprint
			sc.HostEDPub = hostEDPub
			if f.sessionID != "" {
				sc.DocID = f.sessionID
			}
			sc.ShareURL = shareURL
			sc.Lease = lease
			sc.ShareToken = shareToken
			sc.Cookie = cookie
			sc.Token = deviceToken
			sc.Join = joinExisting
			sc.JoinPIN = pinValue
			sc.RemoteOffline = remoteOffline
			if cmd.Flags().Changed("watch") && !f.watch {
				sc.Once = true
			}
			if pinValue != "" {
				sc.Pin = pinValue
			}

			rt, err := session.New(sc)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			if err := rt.Run(); err != nil {
				return err
			}
			res := rt.Result()
			g.Output().Event("done", map[string]any{
				"sessionId": res.SessionID, "mode": res.Mode, "file": res.File,
				"bytesUp": res.BytesUp, "bytesDown": res.BytesDown, "durationSec": res.DurationSec,
			})
			return nil
		},
	}
	addBindFlags(cmd, f, false)
	return cmd
}

func newCreateCmd(g *Globals) *cobra.Command {
	var language, template string
	var ttlDays int
	var open, qrFlag bool
	cmd := &cobra.Command{
		Use:   "create [file]",
		Short: "Create a session, print a link, don't bind",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := ""
			if len(args) > 0 {
				path = expandPath(args[0])
			}
			lang := language
			if lang == "" && path != "" {
				lang = detectLanguage(path)
			}
			lang, err := normalizeLanguage(lang)
			if err != nil {
				return err
			}
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			pad, err := client.CreatePadOptions(ctx, api.PadOptions{
				Language: lang, TemplateID: template, TTLDays: ttlDays,
			})
			cancel()
			if err != nil {
				return err
			}
			out := g.Output()
			if st, serr := g.Store(); serr == nil {
				_ = st.SaveSession(store.Session{
					ID:       pad.PadID,
					File:     path,
					FileID:   pad.FileID,
					Language: firstNonEmpty(lang, pad.Language),
					Mode:     "cloud",
					Role:     pad.Role,
					ShareURL: pad.ShareURL,
				})
			}
			out.Result("created", map[string]any{
				"sessionId": pad.PadID,
				"fileId":    pad.FileID,
				"shareUrl":  pad.ShareURL,
				"language":  pad.Language,
				"role":      pad.Role,
				"expiresAt": pad.ExpiresAt,
			})
			if !g.JSON {
				out.Human("%s session %s · %s", out.Green("●"), out.Bold(pad.PadID), firstNonEmpty(pad.Language, "text"))
				out.Human("  -> %s", out.Cyan(pad.ShareURL))
				if path != "" {
					out.Human("  bind it with: %s", out.Dim("codypaste connect --join "+pad.ShareURL+" --file "+path))
				}
			}
			if qrFlag && !g.JSON {
				_ = qr.Print(os.Stdout, pad.ShareURL)
			}
			if open {
				_ = appopen.URL(pad.ShareURL)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&language, "language", "", "session language")
	cmd.Flags().StringVar(&template, "template", "", "starter template id")
	cmd.Flags().IntVar(&ttlDays, "ttl-days", 0, "session lifetime in days")
	cmd.Flags().BoolVar(&open, "open", false, "open the share link in a browser")
	cmd.Flags().BoolVar(&qrFlag, "qr", false, "print a QR code for the share link")
	return cmd
}

func newJoinCmd(g *Globals) *cobra.Command {
	var file, device, token, language, password, pin, conflict, name, encoding, lineEndings string
	var readOnly, noWrite, takeLocal, takeRemote, once bool
	cmd := &cobra.Command{
		Use:   "join <url|id>",
		Short: "Join a session (display mode unless --file)",
		Long: `Join a cloud session by link or ID, or a LAN relay by its URL.
Display-only unless --file binds a local copy; writes nothing otherwise.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if conflict != "" {
				switch strings.ToLower(conflict) {
				case "ask", "local", "remote", "hold":
				default:
					return exitcode.Usagef("--conflict must be ask, local, remote, or hold")
				}
			}
			if takeLocal && takeRemote {
				return exitcode.Usagef("--take-local and --take-remote are mutually exclusive")
			}
			if (takeLocal || takeRemote) && conflict != "" {
				return exitcode.Usagef("--take-local/--take-remote and --conflict are mutually exclusive")
			}
			if readOnly && noWrite {
				return exitcode.Usagef("--read-only and --no-write are mutually exclusive")
			}
			if _, err := syncfile.NormalizeEncoding(encoding); err != nil {
				return err
			}
			switch strings.ToLower(lineEndings) {
			case "", "auto", "lf", "crlf":
			default:
				return exitcode.Usagef("--line-endings must be lf, crlf, or auto")
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			path := ""
			if file != "" {
				path = expandPath(file)
			}
			lang, err := normalizeLanguage(language)
			if err != nil {
				return err
			}
			if lang == "text" && language == "" && path != "" {
				lang, err = normalizeLanguage(detectLanguage(path))
				if err != nil {
					return err
				}
			}

			sc := session.Config{
				Out:         g.Output(),
				ConfigDir:   cfg.Dir(),
				File:        path,
				Language:    lang,
				Name:        name,
				ReadOnly:    readOnly,
				NoWrite:     noWrite || path == "",
				Debounce:    time.Duration(cfg.File.Sync.DebounceMS) * time.Millisecond,
				ApplyWindow: time.Duration(cfg.File.Sync.ApplyWindowMS) * time.Millisecond,
				MaxBytes:    cfg.File.Sync.MaxFileBytes,
				LineEndings: lineEndings,
				Encoding:    encoding,
				Conflict:    cfg.File.Sync.Conflict,
				TakeLocal:   takeLocal,
				TakeRemote:  takeRemote,
				Once:        once,
				JSON:        g.JSON,
				Verbose:     g.Verbose,
				Store:       st,
				Ident:       id,
				Join:        true,
				Timeout:     g.Timeout,
			}

			switch {
			case device != "":
				d, ok := cfg.Device(device)
				if !ok {
					return exitcode.NotFoundf("device %q is not paired; run `codypaste device add %s --host <ip>`", device, device)
				}
				base := d.Host
				if !strings.Contains(base, "://") {
					base = "http://" + base
				}
				if cs, cerr := g.Credentials(); cerr == nil {
					sc.Token, _ = cs.GetSecret("device:" + device)
					sc.JoinPIN, _ = cs.GetSecret("devicepin:" + device)
				}
				if pin != "" {
					sc.JoinPIN = pin
				}
				rc, err := client.NewRelayClient(base, g.Timeout)
				if err != nil {
					return exitcode.Usagef("%v", err)
				}
				// Stored credentials authorize /relay-info for full metadata.
				rc.Token = sc.Token
				rc.Pin = sc.JoinPIN
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				info, ierr := rc.Info(ctx)
				cancel()
				if ierr != nil {
					return exitcode.Networkf("device %q is not reachable: %v", device, ierr)
				}
				if info.Contract != buildinfo.ContractVersion {
					return exitcode.Incompatiblef("device %q speaks contract %d; this CLI speaks %d", device, info.Contract, buildinfo.ContractVersion)
				}
				if d.PinnedKey != "" && info.Fingerprint != "" && d.PinnedKey != info.Fingerprint {
					return exitcode.Pairingf("device %q presented a different key; re-pair it", device)
				}
				sc.Mode = session.Device
				sc.TargetURL = base
				sc.RemoteOffline = info.Mode == "offline" || info.Authority == "host"
				sc.Fingerprint = info.Fingerprint
				sc.HostEDPub = info.PublicKey
				if len(info.Docs) > 0 {
					sc.DocID = info.Docs[0].ID
				}
				if lang == "" && len(info.Docs) > 0 {
					sc.Language = info.Docs[0].Language
				}
				if sc.Token == "" && sc.JoinPIN == "" {
					return exitcode.Pairingf("device %q has no stored credentials; re-pair it", device)
				}
			default:
				joinArg := args[0]
				var shortRec discovery.Record
				if !strings.Contains(joinArg, "://") && shortid.LooksLike(joinArg) {
					base, rec, ok := shortTarget(g, cfg, joinArg)
					if !ok {
						return exitcode.NotFoundf("%s", i18n.T("join.codeNotFound", shortid.Format(shortid.Normalize(joinArg))))
					}
					joinArg = base
					shortRec = rec
					if sc.ShortID == "" {
						sc.ShortID = rec.ShortID
					}
					if lang == "" && rec.Language != "" {
						lang = rec.Language
					}
				}
				local, base, secret, docID := classifyJoinTarget(joinArg)
				if local {
					rc, err := client.NewRelayClient(base, g.Timeout)
					if err != nil {
						return exitcode.Usagef("%v", err)
					}
					// The room PIN authorizes /relay-info metadata.
					rc.Pin = pin
					ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
					info, ierr := rc.Info(ctx)
					cancel()
					if ierr != nil {
						return exitcode.Networkf("cannot reach the relay: %v", ierr)
					}
					if info.Contract != buildinfo.ContractVersion {
						return exitcode.Incompatiblef("relay speaks contract %d; this CLI speaks %d", info.Contract, buildinfo.ContractVersion)
					}
					sc.Mode = session.Device
					sc.TargetURL = base
					sc.DocID = docID
					sc.Lease = secret
					sc.JoinPIN = pin
					sc.RemoteOffline = info.Mode == "offline" || info.Authority == "host"
					sc.Fingerprint = info.Fingerprint
					sc.HostEDPub = info.PublicKey
					if sc.ShortID == "" {
						sc.ShortID = info.ShortID
					}
					if sc.DocID == "" && len(info.Docs) > 0 {
						sc.DocID = info.Docs[0].ID
					}
					if docID != "" || shortRec.ShortID != "" {
						sc.Language = firstNonEmpty(lang, sc.Language)
					}
					if sc.Lease == "" && sc.JoinPIN == "" {
						return exitcode.Pairingf("this relay needs a PIN: pass --pin (or pair it with `codypaste device add`)")
					}
					break
				}

				padID, shareToken, err := api.ParseShareURL(joinArg)
				if err != nil {
					return err
				}
				if token != "" {
					shareToken = token
				}
				client, err := g.APIClient()
				if err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				pad, err := client.GetPad(ctx, padID)
				cancel()
				if err != nil {
					return err
				}
				sc.Mode = session.Cloud
				sc.SessionID = pad.PadID
				sc.Role = pad.Role
				sc.DocID = pad.FileID
				sc.FileID = pad.FileID
				sc.Cookie = client.CookieHeader()
				if readOnly || pad.Role == relay.RoleViewer {
					sc.ReadOnly = true
				}
				sc.TargetURL = client.WSUrl()
				sc.ShareToken = shareToken
				sc.Password = password
				sc.Language = firstNonEmpty(lang, pad.Language)
				if u, perr := url.Parse(joinArg); perr == nil && u.Scheme != "" {
					u.Fragment, u.RawQuery = "", ""
					sc.ShareURL = u.String()
				}
			}
			if sc.SessionID == "" {
				sc.SessionID = st.NewID()
			}
			if sc.Language == "" {
				sc.Language = "text"
			}
			if readOnly || noWrite {
				sc.Role = relay.RoleViewer
			}
			if conflict != "" {
				sc.Conflict = conflict
			}
			rt, err := session.New(sc)
			if err != nil {
				return err
			}
			return rt.Run()
		},
	}
	cmd.Flags().StringVar(&file, "file", "", "bind to a local file (otherwise display-only)")
	cmd.Flags().StringVar(&device, "device", "", "resolve the session through a paired device")
	cmd.Flags().StringVar(&token, "token", "", "share token for link fragments omitted from a copied URL")
	cmd.Flags().StringVar(&pin, "pin", "", "room PIN for a LAN relay")
	cmd.Flags().StringVar(&name, "name", "", "display name shown to peers (default: hostname)")
	cmd.Flags().BoolVar(&readOnly, "read-only", false, "viewer binding")
	cmd.Flags().StringVar(&password, "password", "", "for password-protected links (prompted if omitted)")
	cmd.Flags().StringVar(&language, "language", "", "override detection")
	cmd.Flags().StringVar(&encoding, "encoding", "auto", "file encoding: auto|utf-8|utf-16|utf-16le|utf-16be")
	cmd.Flags().StringVar(&lineEndings, "line-endings", "auto", "line endings: lf|crlf|auto")
	cmd.Flags().BoolVar(&noWrite, "no-write", false, "display-only; apply nothing to disk")
	cmd.Flags().BoolVar(&takeLocal, "take-local", false, "on first conflict: local content wins")
	cmd.Flags().BoolVar(&takeRemote, "take-remote", false, "on first conflict: remote content wins")
	cmd.Flags().StringVar(&conflict, "conflict", "", "conflict policy: ask|local|remote|hold")
	cmd.Flags().BoolVar(&once, "once", false, "exit after the first successful sync")
	return cmd
}

// classifyJoinTarget decides whether a join argument points at a LAN relay.
func classifyJoinTarget(raw string) (local bool, base, secret, docID string) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		return false, "", "", ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return false, "", "", ""
	}
	host := strings.ToLower(u.Hostname())
	if isCloudHost(host) {
		return false, "", "", ""
	}
	if u.Port() == "" && host != "localhost" && !isPrivateHost(host) {
		return false, "", "", ""
	}
	secret = u.Fragment
	if strings.HasPrefix(secret, "lease=") {
		secret = strings.TrimPrefix(secret, "lease=")
	}
	if secret == "" {
		secret = u.Query().Get("lease")
	}
	if secret == "" {
		secret = u.Query().Get("token")
	}
	docID = u.Query().Get("doc")
	base = u.Scheme + "://" + u.Host
	return true, base, secret, docID
}

// isCloudHost recognizes the project's own hosts. A leading dot is required so
// "evilcodypaste.link" is not treated as first-party. Legacy .app/.dev links
// still parse as cloud links so old shared URLs keep working.
func isCloudHost(host string) bool {
	for _, domain := range []string{"codypaste.link", "codypaste.app", "codypaste.dev"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

// shortTarget resolves a bare short code through the local index first and mDNS
// second. It verifies /relay-info so a stale index entry does not surface as a
// confusing network error later.
func shortTarget(g *Globals, cfg *config.Config, raw string) (string, discovery.Record, bool) {
	code := shortid.Normalize(raw)
	if !shortid.Valid(code) {
		return "", discovery.Record{}, false
	}
	if g != nil && !g.JSON && !g.Quiet {
		g.Output().Info("%s", i18n.T("join.resolving", shortid.Format(code)))
	}
	try := func(base string, rec discovery.Record) (string, discovery.Record, bool) {
		base = strings.TrimSuffix(base, "/")
		rc, err := client.NewRelayClient(base, 2*time.Second)
		if err != nil {
			return "", discovery.Record{}, false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		info, ierr := rc.Info(ctx)
		cancel()
		if ierr != nil {
			return "", discovery.Record{}, false
		}
		rec.ShortID = firstNonEmpty(info.ShortID, code)
		rec.Name = firstNonEmpty(rec.Name, info.Session)
		rec.URL = base
		rec.Mode = string(info.Mode)
		rec.PinRequired = info.PinRequired
		rec.SessionID = info.SessionID
		if len(info.Docs) > 0 {
			rec.File = firstNonEmpty(rec.File, info.Docs[0].Name)
			rec.Language = firstNonEmpty(rec.Language, info.Docs[0].Language)
		}
		return base, rec, true
	}
	if cfg != nil {
		if rec, ok := discovery.NewIndex(cfg.Dir()).Lookup(code); ok && rec.URL != "" {
			if base, full, ok := try(rec.URL, rec); ok {
				return base, full, true
			}
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	if svc, ok := discovery.Resolve(ctx, code, 2*time.Second); ok && svc.URL != "" && discovery.ProbeableURL(svc.URL) {
		return try(svc.URL, discovery.Record{
			ShortID: svc.ShortID, Name: svc.Name, URL: svc.URL, Mode: svc.Mode,
			File: svc.File, Language: svc.Language, PinRequired: svc.PinRequired,
		})
	}
	return "", discovery.Record{}, false
}

func isPrivateHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast())
}

func newServeCmd(g *Globals) *cobra.Command {
	f := &bindFlags{}
	cmd := &cobra.Command{
		Use:   "serve [file]",
		Short: "Host a session on the LAN / offline",
		Long: `Host a session for the people in the room. Binds to private interfaces only;
a public bind requires --i-know-this-is-public and prints a warning.`,
		Args: cobra.MaximumNArgs(1),
		Example: `  codypaste serve lesson.py --lan --pin 4821
  codypaste serve lesson.py --offline`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := f.validate(cmd); err != nil {
				return err
			}
			f.portSet = cmd.Flags().Changed("port")
			f.tlsSet = cmd.Flags().Changed("tls")
			if f.printToken && (g.JSON || strings.EqualFold(f.format, "json")) {
				return exitcode.Usagef("pairing tokens are never emitted in --json; run --print-token without --json")
			}
			if _, err := relay.VerifierFromEnv(); err != nil {
				return exitcode.Usagef("%v", err)
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			path, err := resolveFile(cmd, f)
			if err != nil {
				return err
			}
			if path == "" {
				return exitcode.Usagef("serve needs a file: codypaste serve <file> [--lan|--offline]")
			}
			lang, err := languageFor(path, f.language)
			if err != nil {
				return err
			}
			if !f.createMiss {
				if _, serr := os.Stat(path); serr != nil {
					return exitcode.NotFoundf("%s does not exist (pass --create-if-missing to create it)", path)
				}
			}
			mode := string(session.LAN)
			if f.offline {
				mode = string(session.Offline)
			}
			if err := checkServeLimit(g); err != nil {
				return err
			}
			sid := st.NewID()
			sc := bindConfig(g, f, cfg, path, lang, mode, sid)
			sc.Serve = true
			sc.Store = st
			sc.Ident = id
			rt, err := session.New(sc)
			if err != nil {
				return err
			}
			if err := rt.Run(); err != nil {
				return err
			}
			res := rt.Result()
			g.Output().Event("stopped", map[string]any{
				"sessionId": res.SessionID, "durationSec": res.DurationSec,
				"bytesUp": res.BytesUp, "bytesDown": res.BytesDown,
			})
			return nil
		},
	}
	addServeFlags(cmd, f)
	cmd.Flags().BoolVar(&f.createMiss, "create-if-missing", false, "create the file if absent")
	return cmd
}

func newRelayCmd(g *Globals) *cobra.Command {
	f := &bindFlags{}
	cmd := &cobra.Command{
		Use:   "relay",
		Short: "Run a LAN relay with no file binding",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := f.validate(cmd); err != nil {
				return err
			}
			f.portSet = cmd.Flags().Changed("port")
			f.tlsSet = cmd.Flags().Changed("tls")
			if f.printToken && (g.JSON || strings.EqualFold(f.format, "json")) {
				return exitcode.Usagef("pairing tokens are never emitted in --json; run --print-token without --json")
			}
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			id, err := g.Identity()
			if err != nil {
				return err
			}
			mode := string(session.LAN)
			if f.offline {
				mode = string(session.Offline)
			}
			if err := checkServeLimit(g); err != nil {
				return err
			}
			sc := bindConfig(g, f, cfg, "", "text", mode, st.NewID())
			sc.Serve = true
			sc.Store = st
			sc.Ident = id
			rt, err := session.New(sc)
			if err != nil {
				return err
			}
			return rt.Run()
		},
	}
	addServeFlags(cmd, f)
	return cmd
}

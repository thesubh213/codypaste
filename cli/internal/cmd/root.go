// Package cmd wires the CLI's command tree.
package cmd

import (
	"context"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/api"
	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/credentials"
	"github.com/thesubh213/codypaste/cli/internal/entitlements"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
	"github.com/thesubh213/codypaste/cli/internal/identity"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/telemetry"
	"github.com/thesubh213/codypaste/cli/internal/update"
)

// Globals are the values shared by every command.
type Globals struct {
	Out *output.Output

	JSON     bool
	Quiet    bool
	Verbose  bool
	NoColor  bool
	API      string
	Profile  string
	Insecure bool
	Timeout  time.Duration

	configPath string
	noUpdate   bool
	telemetry  string
	lang       string

	cfg       *config.Config
	cfgErr    error
	store     *store.Store
	storeErr  error
	ident     *identity.Identity
	identErr  error
	creds     *credentials.Store
	credsErr  error
	api       *api.Client
	apiErr    error
	ents      *entitlements.Manager
	outMu     sync.Mutex
	cfgOnce   sync.Once
	storeOnce sync.Once
	identOnce sync.Once
	credsOnce sync.Once
	apiOnce   sync.Once
	entsOnce  sync.Once
}

// Out returns the output sink.
func (g *Globals) Output() *output.Output {
	g.outMu.Lock()
	defer g.outMu.Unlock()
	if g.Out == nil {
		g.Out = output.New(output.Options{Out: os.Stdout, Err: os.Stderr})
	}
	return g.Out
}

// Config loads configuration once (safe for concurrent first use).
func (g *Globals) Config() (*config.Config, error) {
	g.cfgOnce.Do(func() {
		cfg, err := config.Load(g.configPath, config.Overrides{API: g.API, Profile: g.Profile})
		if err != nil {
			g.cfgErr = exitcode.Usagef("%v", err)
			return
		}
		g.cfg = cfg
	})
	return g.cfg, g.cfgErr
}

// Store returns the local state store.
func (g *Globals) Store() (*store.Store, error) {
	g.storeOnce.Do(func() {
		cfg, err := g.Config()
		if err != nil {
			g.storeErr = err
			return
		}
		g.store = store.New(cfg.Dir())
	})
	return g.store, g.storeErr
}

// Identity returns the device identity.
func (g *Globals) Identity() (*identity.Identity, error) {
	g.identOnce.Do(func() {
		cfg, err := g.Config()
		if err != nil {
			g.identErr = err
			return
		}
		id, err := identity.LoadOrCreate(cfg.Dir())
		if err != nil {
			g.identErr = exitcode.Refusedf("cannot load the device identity: %v", err)
			return
		}
		g.ident = id
	})
	return g.ident, g.identErr
}

// Credentials returns the credential store.
func (g *Globals) Credentials() (*credentials.Store, error) {
	g.credsOnce.Do(func() {
		cfg, err := g.Config()
		if err != nil {
			g.credsErr = err
			return
		}
		g.creds = &credentials.Store{Dir: cfg.Dir(), Profile: cfg.Profile}
	})
	return g.creds, g.credsErr
}

// API returns the API client.
func (g *Globals) APIClient() (*api.Client, error) {
	g.apiOnce.Do(func() {
		cfg, err := g.Config()
		if err != nil {
			g.apiErr = err
			return
		}
		client, err := api.New(cfg.API, cfg.Profile, g.Insecure, g.Timeout)
		if err != nil {
			g.apiErr = err
			return
		}
		cs, cerr := g.Credentials()
		if cerr == nil {
			if err := client.SetStore(cs); err != nil {
				g.Output().Verbosef("credentials: %v", err)
			}
		}
		g.api = client
	})
	return g.api, g.apiErr
}

// Entitlements returns the advisory plan manager.
func (g *Globals) Entitlements() *entitlements.Manager {
	g.entsOnce.Do(func() {
		cfg, err := g.Config()
		if err != nil {
			g.ents = entitlements.NewManager(os.TempDir(), 0)
			return
		}
		m := entitlements.NewManager(cfg.Dir(), time.Duration(cfg.File.Entitlements.CacheTTLS)*time.Second)
		if client, err := g.APIClient(); err == nil {
			m.Fetcher = client.Entitlements
			if client.LoggedIn() {
				m.LeaseFetcher = func(ctx context.Context) (string, error) {
					res, err := client.RefreshLease(ctx)
					if err != nil {
						return "", err
					}
					return res.Lease, nil
				}
			}
		}
		g.ents = m
	})
	return g.ents
}

// Ctx returns a context cancelled on SIGINT/SIGTERM.
func Ctx() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	ch := make(chan os.Signal, 2)
	signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
	go func() {
		if _, ok := <-ch; ok {
			cancel()
		}
	}()
	return ctx, cancel
}

// NewRoot builds the command tree.
func NewRoot(g *Globals) *cobra.Command {
	if g.Timeout <= 0 {
		g.Timeout = 15 * time.Second
	}
	root := &cobra.Command{
		Use:   "codypaste",
		Short: "Bind a local file to a live collaborative session",
		Long: `CodyPaste binds a local file to a live collaborative session, hosts sessions
for the people in your room, and pairs directly with another developer's machine.

Keep your editor. The binary handles the rest.`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Example: `  codypaste connect src/server.ts
  codypaste serve  src/server.ts --lan
  codypaste connect --device ayesha-laptop`,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			if err := validateTelemetry(g.telemetry); err != nil {
				return err
			}
			if err := applyLanguage(g); err != nil {
				return err
			}
			g.Out = output.New(output.Options{
				JSON:    g.JSON,
				Quiet:   g.Quiet,
				Verbose: g.Verbose,
				NoColor: g.NoColor,
			})
			applyTelemetry(g)
			if dir, err := configDirPath(g); err == nil {
				telemetry.Record(dir, cmd.Name())
			}
			maybeCheckUpdate(g, cmd.Name())
			return nil
		},
	}
	root.SetFlagErrorFunc(func(cmd *cobra.Command, err error) error {
		return exitcode.Usagef("%v", err)
	})
	pf := root.PersistentFlags()
	// Register with the current values as defaults: pflag assigns the default
	// at registration time, and an embedded Globals (tests, mods) may already
	// carry a value that must not be clobbered by building the tree.
	pf.BoolVar(&g.JSON, "json", g.JSON, "NDJSON events on stdout, logs on stderr")
	pf.BoolVar(&g.Quiet, "quiet", g.Quiet, "errors only")
	pf.BoolVar(&g.Verbose, "verbose", g.Verbose, "protocol/timing diagnostics (never file content)")
	pf.BoolVar(&g.NoColor, "no-color", g.NoColor, "disable ANSI output")
	pf.StringVar(&g.API, "api", g.API, "override the API endpoint")
	pf.StringVar(&g.Profile, "profile", g.Profile, "config profile")
	pf.BoolVar(&g.Insecure, "insecure-localhost", g.Insecure, "allow plaintext http/ws for loopback only")
	pf.DurationVar(&g.Timeout, "timeout", g.Timeout, "per-operation network timeout")
	pf.StringVar(&g.configPath, "config", g.configPath, "alternate config file")
	pf.BoolVar(&g.noUpdate, "no-update-check", g.noUpdate, "skip the version check for this run")
	pf.StringVar(&g.telemetry, "telemetry", g.telemetry, "override telemetry: on|off")
	pf.StringVar(&g.lang, "lang", g.lang, "UI language (see `codypaste lang list`)")

	root.AddCommand(
		newConnectCmd(g),
		newCreateCmd(g),
		newJoinCmd(g),
		newServeCmd(g),
		newRelayCmd(g),
		newInspectCmd(g),
		newConvertCmd(g),
		newDeviceCmd(g),
		newStatusCmd(g),
		newOpenCmd(g),
		newLsCmd(g),
		newRunCmd(g),
		newSnapshotCmd(g),
		newDiffCmd(g),
		newRestoreCmd(g),
		newHistoryCmd(g),
		newExportCmd(g),
		newImportCmd(g),
		newWatchCmd(g),
		newDiscoverCmd(g),
		newLangCmd(g),
		newChatCmd(g),
		newInviteCmd(g),
		newMembersCmd(g),
		newHostCmd(g),
		newRoleCmd(g),
		newLeaveCmd(g),
		newKickCmd(g),
		newAuthCmd(g),
		newLeaseCmd(g),
		newConfigCmd(g),
		newDoctorCmd(g),
		newUpdateCmd(g),
		newVersionCmd(g),
		newPublishCmd(g),
	)
	return root
}

func applyTelemetry(g *Globals) {
	if g.telemetry == "" {
		return
	}
	switch strings.ToLower(g.telemetry) {
	case "off", "false", "0":
		os.Setenv("CODYPASTE_TELEMETRY", "off")
	case "on", "true", "1":
		os.Setenv("CODYPASTE_TELEMETRY", "on")
	}
}

// validateTelemetry rejects unknown values instead of silently ignoring them.
func validateTelemetry(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "on", "off", "true", "false", "1", "0":
		return nil
	}
	return exitcode.Usagef("--telemetry must be on or off (got %q)", v)
}

// applyLanguage resolves --lang, CODYPASTE_LANG, the config file, then the
// ambient locale. An unknown --lang is a usage error, never a silent English.
func applyLanguage(g *Globals) error {
	tag := firstNonEmpty(g.lang, os.Getenv("CODYPASTE_LANG"))
	if tag == "" {
		if cfg, err := g.Config(); err == nil {
			tag = cfg.File.Language
		}
	}
	if tag == "" {
		i18n.DetectAndSet()
		return nil
	}
	if err := i18n.Set(tag); err != nil {
		return exitcode.Usagef("%v", err)
	}
	return nil
}

// configDirPath resolves the config directory without validating the file.
func configDirPath(g *Globals) (string, error) {
	p := g.configPath
	if p == "" {
		var err error
		p, err = config.DefaultPath()
		if err != nil {
			return "", err
		}
	}
	return filepath.Dir(expandPath(p)), nil
}

// maybeCheckUpdate runs a daily, non-blocking-ish version check. It never runs
// during a long-lived sync session and is skipped by --no-update-check.
func maybeCheckUpdate(g *Globals, command string) {
	if g.noUpdate || os.Getenv(update.NoUpdateEnv) == "1" || !g.Output().TTY || g.JSON {
		return
	}
	switch command {
	case "serve", "relay", "connect", "join", "watch", "discover", "lang", "version", "update", "config", "doctor", "completion", "help", "auth":
		return
	}
	cfg, err := g.Config()
	if err != nil {
		return
	}
	if cfg.File.Update.LastCheck != "" {
		if last, err := time.Parse(time.RFC3339, cfg.File.Update.LastCheck); err == nil && time.Since(last) < 24*time.Hour {
			return
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	m, newer, err := update.Check(ctx, "")
	cancel()
	// Record the attempt even when the feed is unreachable, so a missing feed
	// does not add a network timeout to every command.
	known := cfg.File.Update.LastVersion
	cfg.SetLastUpdateCheck(known)
	if err == nil && newer && m != nil {
		cfg.SetLastUpdateCheck(m.Version)
		g.Output().Info("a newer codypaste is available: %s (run `codypaste update`)", m.Version)
	}
	_ = cfg.Save()
}

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	g := &Globals{}
	root := NewRoot(g)
	if err := root.Execute(); err != nil {
		// Cobra reports unknown commands and flag/argument problems without a
		// coded error; map them to the documented usage exit code so scripts
		// can branch correctly.
		if exitcode.CodeOf(err) == exitcode.Generic && isUsageError(err.Error()) {
			err = exitcode.Usagef("%s", err.Error())
		}
		return g.Output().PrintError(err)
	}
	return exitcode.OK
}

// isUsageError recognizes cobra's uncoded command-line errors.
func isUsageError(msg string) bool {
	for _, s := range []string{
		"unknown command", "unknown flag", "unknown shorthand flag",
		"flag needs an argument", "invalid argument", "requires at least",
		"requires exactly", "accepts ", "must be one of", "expected ",
	} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// expandPath resolves ~ and makes a path absolute.
func expandPath(p string) string {
	if p == "" {
		return p
	}
	if strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

// detectLanguage maps a file name or extension to the shared language name.
func detectLanguage(path string) string {
	base := strings.ToLower(filepath.Base(path))
	switch base {
	case "dockerfile", "containerfile":
		return "dockerfile"
	case "makefile", "gnumakefile":
		return "makefile"
	case "cmakelists.txt":
		return "cmake"
	case ".gitignore", ".dockerignore", ".editorconfig":
		return "text"
	}
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ts", ".tsx", ".mts", ".cts":
		return "typescript"
	case ".js", ".jsx", ".mjs", ".cjs":
		return "javascript"
	case ".py", ".pyi":
		return "python"
	case ".go":
		return "go"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".c", ".h":
		return "c"
	case ".cpp", ".cc", ".hpp", ".cxx", ".hh":
		return "cpp"
	case ".cs":
		return "csharp"
	case ".rb":
		return "ruby"
	case ".php":
		return "php"
	case ".swift":
		return "swift"
	case ".kt", ".kts":
		return "kotlin"
	case ".scala":
		return "scala"
	case ".sh", ".bash", ".zsh", ".fish":
		return "shell"
	case ".ps1", ".psm1":
		return "powershell"
	case ".bat", ".cmd":
		return "batch"
	case ".sql":
		return "sql"
	case ".html", ".htm":
		return "html"
	case ".css":
		return "css"
	case ".scss":
		return "scss"
	case ".json", ".jsonc":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".xml":
		return "xml"
	case ".md", ".markdown", ".mdx":
		return "markdown"
	case ".lua":
		return "lua"
	case ".r":
		return "r"
	case ".dart":
		return "dart"
	case ".ex", ".exs":
		return "elixir"
	case ".hs":
		return "haskell"
	case ".clj", ".cljs", ".cljc":
		return "clojure"
	case ".vim":
		return "vim"
	case ".proto":
		return "protobuf"
	case ".graphql", ".gql":
		return "graphql"
	case ".vue":
		return "vue"
	case ".svelte":
		return "svelte"
	case ".astro":
		return "astro"
	case ".zig":
		return "zig"
	case ".asm", ".s":
		return "assembly"
	case ".tex":
		return "latex"
	case ".ini", ".cfg", ".conf", ".env", ".properties":
		return "ini"
	case ".csv":
		return "csv"
	case ".gradle", ".groovy":
		return "groovy"
	case ".pl", ".pm":
		return "perl"
	case ".erl", ".hrl":
		return "erlang"
	case ".fs", ".fsx":
		return "fsharp"
	case ".nix":
		return "nix"
	case ".tf", ".hcl":
		return "hcl"
	case ".txt", ".log", "":
		return "text"
	default:
		return "text"
	}
}

// supportedLanguage reports whether the language is in the shared set.
func supportedLanguage(lang string) bool {
	switch lang {
	case "typescript", "javascript", "python", "go", "rust", "java", "c", "cpp",
		"csharp", "ruby", "php", "swift", "kotlin", "scala", "shell", "powershell",
		"batch", "sql", "html", "css", "scss", "json", "yaml", "toml", "xml",
		"markdown", "lua", "r", "dart", "elixir", "haskell", "clojure", "vim",
		"protobuf", "graphql", "vue", "svelte", "astro", "zig", "assembly",
		"latex", "ini", "csv", "groovy", "perl", "erlang", "fsharp", "nix", "hcl",
		"dockerfile", "makefile", "cmake", "text":
		return true
	}
	return false
}

// normalizeLanguage accepts aliases and validates.
func normalizeLanguage(lang string) (string, error) {
	l := strings.ToLower(strings.TrimSpace(lang))
	switch l {
	case "ts":
		l = "typescript"
	case "js":
		l = "javascript"
	case "py":
		l = "python"
	case "golang":
		l = "go"
	case "rs":
		l = "rust"
	case "c++":
		l = "cpp"
	case "sh", "bash", "zsh", "fish":
		l = "shell"
	case "ps1", "pwsh":
		l = "powershell"
	case "bat", "cmd":
		l = "batch"
	case "md", "mdx":
		l = "markdown"
	case "yml":
		l = "yaml"
	case "c#", "cs":
		l = "csharp"
	case "f#", "fs":
		l = "fsharp"
	case "docker", "containerfile":
		l = "dockerfile"
	case "make", "gnumake":
		l = "makefile"
	case "tex":
		l = "latex"
	case "asm":
		l = "assembly"
	case "protobuf", "proto":
		l = "protobuf"
	}
	if l == "" {
		return "text", nil
	}
	if !supportedLanguage(l) {
		return "", exitcode.Constraintf("unsupported language %q", lang)
	}
	return l, nil
}

// versionString is used by both `version` and `doctor`.
func versionString() string { return buildinfo.Get().String() }

// firstNonEmpty returns the first non-empty string.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

// planEntitlements resolves the plan without touching the network: the signed
// device lease or free. Local caps and clamps are advisory; the server remains
// the authority.
func planEntitlements(g *Globals) entitlements.Entitlements {
	return g.Entitlements().Local()
}

// checkServeLimit enforces the concurrent-serve cap for host commands.
func checkServeLimit(g *Globals) error {
	plan := planEntitlements(g)
	limit := plan.Limits.ConcurrentServes
	if limit <= 0 {
		limit = 1
	}
	st, err := g.Store()
	if err != nil {
		return err
	}
	actives, err := st.ListActive()
	if err != nil {
		return err
	}
	count := 0
	for _, a := range actives {
		if a.Mode != "lan" && a.Mode != "offline" {
			continue
		}
		cc := client.NewControlClient(a.ControlURL, a.ControlToken)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, cerr := cc.Status(ctx)
		cancel()
		if cerr == nil {
			count++
		} else {
			_ = st.UnregisterActive(a.ID)
		}
	}
	if count >= limit {
		return exitcode.Premiumf("a %s plan allows %d concurrent serve; stop the running session or upgrade", plan.Plan, limit)
	}
	return nil
}

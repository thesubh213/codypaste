package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/control"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/relay"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// watchedFile is one bound file inside `codypaste watch`.
type watchedFile struct {
	path   string
	docID  string
	lang   string
	bridge *syncfile.Bridge
}

// runWatchHost binds every matched file into one relay session.
func runWatchHost(parent context.Context, g *Globals, matches []string, root string) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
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
	out := g.Output()
	plan := planEntitlements(g)
	sid := st.NewID()
	code := shortid.NewCode()
	localID := fsutil.Token(12)

	var (
		mu    sync.Mutex
		srv   *relay.Server
		files []*watchedFile
		docs  []relay.DocConfig
	)
	for i, path := range matches {
		lang, err := normalizeLanguage(detectLanguage(path))
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if rel == "" || strings.HasPrefix(rel, "..") {
			rel = filepath.Base(path)
		}
		docID := fmt.Sprintf("f%d", i+1)
		opts := syncfile.Options{
			Path:        path,
			Debounce:    time.Duration(cfg.File.Sync.DebounceMS) * time.Millisecond,
			ApplyWindow: time.Duration(cfg.File.Sync.ApplyWindowMS) * time.Millisecond,
			MaxBytes:    cfg.File.Sync.MaxFileBytes,
			LineEndings: "auto",
			Encoding:    "auto",
			OnLocalUpdate: func(update []byte) {
				mu.Lock()
				s := srv
				mu.Unlock()
				if s != nil {
					s.BroadcastToDoc(docID, update)
				}
			},
			OnWrite: func(int) { out.Verbosef("↑ synced %s", rel) },
			OnRemoteApplied: func(string) {
				out.Verbosef("↓ applied remote changes to %s", rel)
			},
			OnWarning: func(msg string) { out.Warn("%s: %s", rel, msg) },
			Verbosef:  func(f string, a ...any) { out.Verbosef(f, a...) },
		}
		b := syncfile.New(opts)
		if err := b.Open(); err != nil {
			for _, f := range files {
				f.bridge.Close()
			}
			return exitcode.Refusedf("%s: %v", path, err)
		}
		files = append(files, &watchedFile{path: path, docID: docID, lang: lang, bridge: b})
		docs = append(docs, relay.DocConfig{ID: docID, Name: rel, Language: lang, Bridge: b})
	}

	pinNum, _ := strconv.ParseUint(fsutil.RandomHex(2), 16, 16)
	pin := fmt.Sprintf("%04d", pinNum%10000)
	started := time.Now()
	listen := cfg.File.Serve.Listen
	if listen == "" {
		listen = "private"
	}
	port := cfg.File.Serve.Port
	maxPeers := plan.PeersPerServe()
	ttl := time.Duration(plan.LeaseHours()) * time.Hour
	if ttl <= 0 {
		ttl = 4 * time.Hour
	}

	server, err := relay.New(relay.Config{
		Mode:         relay.ModeOffline,
		SessionID:    sid,
		SessionName:  hostname(),
		HostName:     hostname(),
		Docs:         docs,
		Bind:         listen,
		Port:         port,
		Pin:          pin,
		MaxPeers:     maxPeers,
		DefaultRole:  relay.RoleEditor,
		TTL:          ttl,
		ShortID:      code,
		Discover:     cfg.File.Serve.Discover == nil || *cfg.File.Serve.Discover,
		DiscoveryDir: cfg.Dir(),
		PortFallback: true,
	})
	if err != nil {
		for _, f := range files {
			f.bridge.Close()
		}
		return exitcode.Refusedf("%v", err)
	}
	server.SetIdentity(id)
	if err := server.Start(); err != nil {
		for _, f := range files {
			f.bridge.Close()
		}
		return exitcode.Networkf("%v", err)
	}
	mu.Lock()
	srv = server
	mu.Unlock()

	ctrl, err := control.Start(control.Handler{
		Status: func() control.Status {
			info := server.Info()
			return control.Status{
				SessionID: sid,
				Session:   hostname(),
				ShortID:   code,
				File:      fmt.Sprintf("%d files", len(files)),
				Language:  "multi",
				Mode:      "offline",
				Role:      relay.RoleEditor,
				State:     "CLEAN",
				Peers:     server.Members(""),
				URL:       server.URL(),
				Pin:       pin,
				StartedAt: started.UTC().Format(time.RFC3339),
				ExpiresAt: info.ExpiresAt,
				UptimeSec: int64(time.Since(started).Seconds()),
			}
		},
		Members: func() []protocol.Peer { return server.Members("") },
		Chat: func(body string) error {
			server.Chat(protocol.ChatMessage{Body: body, From: hostname(), Kind: "chat"})
			return nil
		},
		Stop: func() { cancel() },
	})
	if err != nil {
		_ = server.Stop()
		return exitcode.Networkf("cannot start the control endpoint: %v", err)
	}
	defer ctrl.Close()

	_ = st.RegisterActive(store.Active{
		ID: localID, ShortID: code, PID: os.Getpid(), ControlURL: ctrl.URL(), ControlToken: ctrl.Token(),
		SessionID: sid, File: fmt.Sprintf("%d files", len(files)), Language: "multi",
		Mode: "offline", Role: relay.RoleEditor,
	})
	defer func() {
		_ = st.UnregisterActive(localID)
		_ = st.SaveSession(store.Session{
			ID: sid, ShortID: code, File: fmt.Sprintf("%d files", len(files)), Language: "multi",
			Mode: "offline", Role: relay.RoleEditor,
		})
		_ = server.Stop()
		for _, f := range files {
			f.bridge.Close()
		}
	}()

	docsInfo := make([]map[string]any, 0, len(files))
	for _, f := range files {
		name := f.path
		if rel, err := filepath.Rel(root, f.path); err == nil {
			name = filepath.ToSlash(rel)
		}
		docsInfo = append(docsInfo, map[string]any{
			"id": f.docID, "name": name, "path": f.path, "language": f.lang,
		})
	}
	out.Result("watch", map[string]any{
		"sessionId": sid, "shortId": code, "files": len(files), "url": server.URL(), "pin": pin, "mode": "offline",
		"docs": docsInfo,
	})
	if !g.JSON {
		out.Human("%s session %s · %d files", out.Green("●"), out.Bold(sid), len(files))
		out.Human("  -> %s", out.Cyan(server.URL()))
		out.Human("  code %s", out.Bold(shortid.Format(code)))
		out.Human("  pin %s", out.Bold(pin))
		for _, f := range files {
			out.Human("  watching %s · %s", f.path, f.lang)
		}
		out.Human("  %s", out.Yellow("▲ OFFLINE · this machine is the only copy"))
	}

	var wg sync.WaitGroup
	for _, f := range files {
		wg.Add(1)
		go func(f *watchedFile) {
			defer wg.Done()
			_ = f.bridge.Run(ctx)
		}(f)
	}
	go func() {
		select {
		case <-server.Done():
			cancel()
		case <-ctx.Done():
		}
	}()
	<-ctx.Done()
	wg.Wait()
	return nil
}

// globFiles expands a glob under root, honoring ignore patterns. Patterns
// without `**` use filepath.Glob; `**` enables a recursive walk where each
// occurrence matches any number of path segments.
func globFiles(root, pattern string, ignores []string, limit int) ([]string, error) {
	if !strings.Contains(pattern, "**") {
		var out []string
		full := filepath.Join(root, pattern)
		matches, err := filepath.Glob(full)
		if err != nil {
			return nil, fmt.Errorf("invalid glob %q: %w", pattern, err)
		}
		for _, m := range matches {
			info, err := os.Stat(m)
			if err != nil || info.IsDir() {
				continue
			}
			if ignored(m, root, ignores) {
				continue
			}
			out = append(out, m)
		}
		return out, nil
	}
	re, err := globRegexp(pattern)
	if err != nil {
		return nil, fmt.Errorf("invalid glob %q: %w", pattern, err)
	}
	var out []string
	stop := errors.New("glob limit reached")
	werr := filepath.WalkDir(root, func(path string, d os.DirEntry, werr error) error {
		if werr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			rel = path
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if rel != "." && ignoredDir(rel, d.Name(), ignores) {
				return filepath.SkipDir
			}
			return nil
		}
		if !re.MatchString(rel) {
			return nil
		}
		if ignored(path, root, ignores) {
			return nil
		}
		out = append(out, path)
		if limit > 0 && len(out) > limit {
			return stop
		}
		return nil
	})
	if werr != nil && !errors.Is(werr, stop) {
		return nil, werr
	}
	return out, nil
}

// globRegexp translates a doublestar-style pattern into a regular expression.
func globRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		c := pattern[i]
		switch c {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				i++ // consume the second star
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					// `**/` matches zero or more whole directories.
					b.WriteString("(?:.*/)?")
					i++ // consume the slash
				} else {
					b.WriteString(".*")
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		case '.', '+', '(', ')', '|', '^', '$', '\\', '[', ']', '{', '}':
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// ignoredDir reports whether a directory matches an ignore pattern.
func ignoredDir(rel, base string, patterns []string) bool {
	for _, p := range patterns {
		clean := strings.TrimSuffix(filepath.ToSlash(p), "/")
		if clean == "" {
			continue
		}
		if ok, err := filepath.Match(clean, rel); err == nil && ok {
			return true
		}
		if ok, err := filepath.Match(clean, base); err == nil && ok {
			return true
		}
		if strings.HasPrefix(rel+"/", clean+"/") {
			return true
		}
	}
	return false
}

func ignored(path, root string, patterns []string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		rel = path
	}
	rel = filepath.ToSlash(rel)
	base := filepath.Base(path)
	for _, p := range patterns {
		if ok, err := filepath.Match(p, rel); err == nil && ok {
			return true
		}
		if ok, err := filepath.Match(p, base); err == nil && ok {
			return true
		}
		if strings.HasSuffix(p, "/") && strings.Contains(rel, strings.TrimSuffix(p, "/")+"/") {
			return true
		}
	}
	return false
}

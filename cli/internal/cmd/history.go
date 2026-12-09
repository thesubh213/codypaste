package cmd

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/api"
	"github.com/thesubh213/codypaste/cli/internal/client"
	"github.com/thesubh213/codypaste/cli/internal/config"
	"github.com/thesubh213/codypaste/cli/internal/diff"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/fsutil"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

// resolveSessionID accepts an explicit id, an active session, or the sole
// stored session.
func resolveSessionID(g *Globals, explicit string) (string, error) {
	st, err := g.Store()
	if err != nil {
		return "", err
	}
	if explicit != "" {
		return explicit, nil
	}
	actives, err := st.ListActive()
	if err != nil {
		return "", err
	}
	live := make([]store.Active, 0, len(actives))
	for _, a := range actives {
		if _, ok := liveControl(g, a.SessionID); ok {
			live = append(live, a)
		} else {
			_ = st.UnregisterActive(a.ID)
		}
	}
	// Several processes can share one remote session (a host and a client on
	// the same machine). Deduplicate by session id, preferring the host.
	unique := make([]string, 0, len(live))
	preferred := map[string]string{}
	for _, a := range live {
		if _, seen := preferred[a.SessionID]; !seen {
			unique = append(unique, a.SessionID)
			preferred[a.SessionID] = a.Mode
		} else if a.Mode == "lan" || a.Mode == "offline" {
			preferred[a.SessionID] = a.Mode
		}
	}
	if len(unique) == 1 {
		return unique[0], nil
	}
	if len(unique) > 1 {
		return "", exitcode.Usagef("several sessions are running (%s); pass --session", strings.Join(unique, ", "))
	}
	sessions, err := st.ListSessions()
	if err != nil {
		return "", err
	}
	if len(sessions) == 1 {
		return sessions[0].ID, nil
	}
	if len(sessions) == 0 {
		return "", exitcode.NotFoundf("no session found; run `codypaste connect <file>` first")
	}
	ids := make([]string, 0, len(sessions))
	for _, s := range sessions {
		ids = append(ids, s.ID)
	}
	return "", exitcode.Usagef("several sessions exist (%s); pass --session", strings.Join(ids, ", "))
}

// liveControl reaches a running process for a session, if any. When several
// processes share a session (host + client on one machine), the host wins.
func liveControl(g *Globals, sessionID string) (*client.ControlClient, bool) {
	st, err := g.Store()
	if err != nil {
		return nil, false
	}
	actives, err := st.ListActive()
	if err != nil {
		return nil, false
	}
	var fallback *client.ControlClient
	for _, a := range actives {
		if a.SessionID != sessionID {
			continue
		}
		cc := client.NewControlClient(a.ControlURL, a.ControlToken)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, cerr := cc.Status(ctx)
		cancel()
		if cerr != nil {
			_ = st.UnregisterActive(a.ID)
			continue
		}
		if a.Mode == "lan" || a.Mode == "offline" {
			return cc, true
		}
		if fallback == nil {
			fallback = cc
		}
	}
	if fallback != nil {
		return fallback, true
	}
	return nil, false
}

// snapshotCount counts a session's named snapshots.
func snapshotCount(g *Globals, sessionID string) int {
	st, err := g.Store()
	if err != nil {
		return 0
	}
	snaps, err := st.ListSnapshots(sessionID)
	if err != nil {
		return 0
	}
	return len(snaps)
}

func newSnapshotCmd(g *Globals) *cobra.Command {
	var description, sessionID string
	cmd := &cobra.Command{
		Use:   "snapshot [name]",
		Short: "Create a named snapshot",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			// Fail before any side effect when the plan is exhausted.
			existing := snapshotCount(g, sid)
			if err := g.Entitlements().SnapshotCheck(context.Background(), existing); err != nil {
				return err
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			if name == "" {
				name = fmt.Sprintf("snapshot-%s", time.Now().UTC().Format("20060102-150405"))
			}
			text, src, err := readSessionText(g, sid)
			if err != nil {
				return err
			}
			snapshotID := fsutil.Token(10)
			snap, err := st.SaveSnapshot(snapshotID, sid, name, description, text)
			if err != nil {
				return exitcode.Refusedf("cannot save snapshot: %v", err)
			}
			if sess, err := st.LoadSession(sid); err == nil {
				sess.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
				_ = st.SaveSession(*sess)
			}
			out := g.Output()
			out.Result("snapshot", map[string]any{
				"id": snap.ID, "sessionId": sid, "name": snap.Name, "bytes": snap.Bytes,
				"sha256": snap.SHA256, "createdAt": snap.CreatedAt, "source": src,
			})
			if !g.JSON {
				out.Human("%s snapshot %s · %s · %d bytes", out.Green("✓"), out.Bold(snap.ID), snap.Name, snap.Bytes)
				if existing+1 >= 5 {
					out.Human("  %s", out.Dim(fmt.Sprintf("%d/5 free snapshots used", existing+1)))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&description, "description", "", "snapshot description")
	cmd.Flags().StringVar(&sessionID, "session", "", "session id (defaults to the only one)")
	return cmd
}

// readSessionText prefers a live process, then the store.
func readSessionText(g *Globals, sessionID string) (string, string, error) {
	if cc, ok := liveControl(g, sessionID); ok {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		text, err := cc.Text(ctx)
		cancel()
		if err == nil {
			return text, "live", nil
		}
	}
	st, err := g.Store()
	if err != nil {
		return "", "", err
	}
	text, err := st.LoadContent(sessionID)
	if err != nil {
		if sess, serr := st.LoadSession(sessionID); serr == nil && sess.File != "" {
			raw, rerr := fsutil.ReadFileLimit(sess.File, 5*1024*1024)
			if rerr == nil {
				return string(raw), "file", nil
			}
		}
		return "", "", exitcode.NotFoundf("no content stored for session %s; start it with `codypaste connect` first", sessionID)
	}
	return text, "store", nil
}

func newHistoryCmd(g *Globals) *cobra.Command {
	var limit int
	var sessionID string
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List snapshots",
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := g.Store()
			if err != nil {
				return err
			}
			plan := planEntitlements(g)
			cutoff := time.Time{}
			if plan.Limits.HistoryDays > 0 {
				cutoff = time.Now().Add(-time.Duration(plan.Limits.HistoryDays) * 24 * time.Hour)
			}
			withinRetention := func(s store.Snapshot) bool {
				if cutoff.IsZero() {
					return true
				}
				created, err := time.Parse(time.RFC3339, s.CreatedAt)
				return err != nil || created.After(cutoff)
			}
			var snaps []store.Snapshot
			if sessionID != "" {
				snaps, err = st.ListSnapshots(sessionID)
				if err != nil {
					return err
				}
			} else {
				sessions, serr := st.ListSessions()
				if serr != nil {
					return serr
				}
				seen := map[string]bool{}
				for _, s := range sessions {
					ss, _ := st.ListSnapshots(s.ID)
					snaps = append(snaps, ss...)
					seen[s.ID] = true
				}
				// A device client does not own the canonical session record,
				// but its snapshots still belong to that session id.
				if actives, aerr := st.ListActive(); aerr == nil {
					for _, a := range actives {
						if seen[a.SessionID] {
							continue
						}
						seen[a.SessionID] = true
						ss, _ := st.ListSnapshots(a.SessionID)
						snaps = append(snaps, ss...)
					}
				}
				sort.Slice(snaps, func(i, j int) bool { return snaps[i].CreatedAt > snaps[j].CreatedAt })
			}
			if !cutoff.IsZero() {
				filtered := snaps[:0]
				for _, s := range snaps {
					if withinRetention(s) {
						filtered = append(filtered, s)
					}
				}
				snaps = filtered
			}
			if limit > 0 && len(snaps) > limit {
				snaps = snaps[:limit]
			}
			if snaps == nil {
				snaps = []store.Snapshot{}
			}
			out := g.Output()
			if g.JSON {
				out.Result("history", map[string]any{"snapshots": snaps, "retentionDays": plan.Limits.HistoryDays})
				return nil
			}
			if len(snaps) == 0 {
				out.Human("no snapshots within your %d-day retention. Create one with %s", plan.Limits.HistoryDays, out.Dim("codypaste snapshot <name>"))
				return nil
			}
			for _, s := range snaps {
				out.Human("%s %s · %s · %d bytes · %s", out.Dim("·"), out.Bold(s.ID), s.Name, s.Bytes, s.CreatedAt)
				if s.Description != "" {
					out.Human("    %s", out.Dim(s.Description))
				}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "maximum entries")
	cmd.Flags().StringVar(&sessionID, "session", "", "limit to one session")
	return cmd
}

func newDiffCmd(g *Globals) *cobra.Command {
	var from, to, file, sessionID string
	cmd := &cobra.Command{
		Use:   "diff",
		Short: "Compare a snapshot with another snapshot or the current session",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := g.Entitlements().Require(context.Background(), "diff"); err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			if from == "" {
				snaps, serr := st.ListSnapshots(sid)
				if serr != nil {
					return serr
				}
				if len(snaps) == 0 {
					return exitcode.NotFoundf("no snapshots to diff against")
				}
				from = snaps[0].ID
			}
			fromSnap, fromSession, err := st.FindSnapshot(from)
			if err != nil {
				return exitcode.NotFoundf("snapshot %q not found", from)
			}
			leftText, err := st.LoadSnapshotContent(fromSession, fromSnap.ID)
			if err != nil {
				return err
			}
			var rightText, rightLabel string
			if to == "" || to == "current" {
				rightText, _, err = readSessionText(g, sid)
				if err != nil {
					return err
				}
				rightLabel = "current"
			} else {
				toSnap, toSession, terr := st.FindSnapshot(to)
				if terr != nil {
					return exitcode.NotFoundf("snapshot %q not found", to)
				}
				rightText, err = st.LoadSnapshotContent(toSession, toSnap.ID)
				if err != nil {
					return err
				}
				rightLabel = toSnap.Name
			}
			_ = file
			res := diff.Compute(leftText, rightText, diff.Options{})
			out := g.Output()
			if g.JSON {
				out.Result("diff", map[string]any{
					"from": fromSnap.Name, "to": rightLabel,
					"added": res.Added, "removed": res.Removed,
					"hunks": res.Hunks, "truncated": res.Truncated,
				})
				return nil
			}
			out.Human("%s → %s · +%d -%d", out.Bold(fromSnap.Name), rightLabel, res.Added, res.Removed)
			if len(res.Hunks) == 0 {
				out.Human("no changes")
				return nil
			}
			io.WriteString(out.Out, diff.Render(res, out))
			return nil
		},
	}
	cmd.Flags().StringVar(&from, "from", "", "left snapshot")
	cmd.Flags().StringVar(&to, "to", "", "right snapshot or 'current'")
	cmd.Flags().StringVar(&file, "file", "", "limit to one file (single-file sessions)")
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func newRestoreCmd(g *Globals) *cobra.Command {
	var yes bool
	var sessionID string
	cmd := &cobra.Command{
		Use:   "restore <snapshot>",
		Short: "Restore a snapshot into the live session and bound file",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := g.Entitlements().Require(context.Background(), "restore"); err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			snap, snapSession, err := st.FindSnapshot(args[0])
			if err != nil {
				return exitcode.NotFoundf("snapshot %q not found", args[0])
			}
			sid := firstNonEmpty(sessionID, snapSession)
			text, err := st.LoadSnapshotContent(snapSession, snap.ID)
			if err != nil {
				return err
			}
			out := g.Output()
			if !yes && outputIsTerminal(os.Stdin) {
				fmt.Fprintf(os.Stderr, "restore %s (%s, %d bytes) into %s? [y/N] ", snap.ID, snap.Name, snap.Bytes, sid)
				var answer string
				buf := make([]byte, 0, 64)
				answer, _ = readLine(os.Stdin, &buf)
				if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(answer)), "y") {
					out.Info("restore cancelled")
					return nil
				}
			}
			// Resolve the restore target before any side effect. A restore
			// that has nowhere to go must fail loudly rather than pretend.
			cc, live := liveControl(g, sid)
			targetFile := ""
			if !live {
				if sess, serr := st.LoadSession(sid); serr == nil {
					targetFile = sess.File
				}
				if targetFile == "" {
					return exitcode.NotFoundf("session %s is not running and has no bound file; start it with `codypaste connect` first", sid)
				}
			}
			// Pre-restore safety snapshot, mirroring the API's behavior. If
			// the current text differs and the snapshot cannot be saved, the
			// restore must not proceed: overwriting without a way back is
			// exactly the accident the snapshot exists to prevent.
			if cur, _, cerr := readSessionText(g, sid); cerr == nil && cur != text {
				snapshotID := fsutil.Token(10)
				if _, serr := st.SaveSnapshot(snapshotID, sid, "pre-restore", "automatic safety snapshot", cur); serr != nil {
					return exitcode.Refusedf("cannot save the pre-restore safety snapshot: %v; restore aborted", serr)
				}
			}
			if live {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err = cc.Restore(ctx, text)
				cancel()
				if err != nil {
					return exitcode.Refusedf("restore failed: %v", err)
				}
			} else {
				mode := os.FileMode(0o644)
				if info, serr := os.Stat(targetFile); serr == nil {
					mode = info.Mode().Perm()
				}
				// Keep the file's encoding, byte order, BOM, and line endings;
				// writing the canonical text verbatim would turn a UTF-16/CRLF
				// file into plain UTF-8/LF.
				limit := int64(config.DefaultMaxBytes)
				if cfg, cerr := g.Config(); cerr == nil {
					limit = cfg.File.Sync.MaxFileBytes
				}
				data := syncfile.EncodeForFile(targetFile, text, "auto", "auto", limit)
				if err := fsutil.WriteFileAtomic(targetFile, data, mode); err != nil {
					return exitcode.Refusedf("cannot write %s: %v", targetFile, err)
				}
			}
			if err := st.SaveContent(sid, text); err != nil {
				out.Verbosef("could not store content: %v", err)
			}
			out.Result("restored", map[string]any{"snapshot": snap.ID, "name": snap.Name, "sessionId": sid, "bytes": snap.Bytes})
			if !g.JSON {
				out.Human("%s restored %s (%s) into %s", out.Green("✓"), out.Bold(snap.ID), snap.Name, sid)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "do not prompt")
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

// exportSnapshot is a snapshot record plus its content, so a JSON export is
// lossless without requiring the zip format.
type exportSnapshot struct {
	store.Snapshot
	Content string `json:"content"`
}

// exportEntry is one session in an export.
type exportEntry struct {
	Session   store.Session    `json:"session"`
	Content   string           `json:"content"`
	Snapshots []exportSnapshot `json:"snapshots"`
}

func buildExportEntry(st *store.Store, sess store.Session, content string) exportEntry {
	snaps, _ := st.ListSnapshots(sess.ID)
	out := exportEntry{Session: sess, Content: content, Snapshots: make([]exportSnapshot, 0, len(snaps))}
	for _, snap := range snaps {
		body, _ := st.LoadSnapshotContent(sess.ID, snap.ID)
		out.Snapshots = append(out.Snapshots, exportSnapshot{Snapshot: snap, Content: body})
	}
	return out
}

func newExportCmd(g *Globals) *cobra.Command {
	var sessionID, format string
	cmd := &cobra.Command{
		Use:   "export <path>",
		Short: "Export your own data (never gated)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dest := expandPath(args[0])
			st, err := g.Store()
			if err != nil {
				return err
			}
			sessions, err := st.ListSessions()
			if err != nil {
				return err
			}
			if sessionID != "" {
				filtered := make([]store.Session, 0, 1)
				for _, s := range sessions {
					if s.ID == sessionID {
						filtered = append(filtered, s)
					}
				}
				sessions = filtered
			}
			entries := make([]exportEntry, 0, len(sessions))
			seen := map[string]bool{}
			for _, s := range sessions {
				content, _ := st.LoadContent(s.ID)
				entries = append(entries, buildExportEntry(st, s, content))
				seen[s.ID] = true
			}
			// Include running sessions (for example a device client, which does
			// not own the canonical record) by asking their control endpoint.
			if actives, aerr := st.ListActive(); aerr == nil {
				for _, a := range actives {
					if seen[a.SessionID] {
						continue
					}
					if sessionID != "" && a.SessionID != sessionID {
						continue
					}
					cc := client.NewControlClient(a.ControlURL, a.ControlToken)
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					status, serr := cc.Status(ctx)
					text, terr := cc.Text(ctx)
					cancel()
					if serr != nil || terr != nil {
						continue
					}
					sess := store.Session{
						ID: a.SessionID, File: firstNonEmpty(status.File, a.File),
						Language:  firstNonEmpty(status.Language, a.Language),
						Mode:      firstNonEmpty(status.Mode, a.Mode),
						Role:      firstNonEmpty(status.Role, a.Role),
						UpdatedAt: time.Now().UTC().Format(time.RFC3339),
					}
					entries = append(entries, buildExportEntry(st, sess, text))
					seen[a.SessionID] = true
				}
			}
			if len(entries) == 0 {
				return exitcode.NotFoundf("nothing to export yet")
			}
			if strings.EqualFold(format, "json") || strings.HasSuffix(dest, ".json") {
				payload := map[string]any{
					"exportedAt": time.Now().UTC().Format(time.RFC3339),
					"version":    "1",
					"sessions":   entries,
				}
				raw, err := json.MarshalIndent(payload, "", "  ")
				if err != nil {
					return err
				}
				if err := fsutil.WriteFileAtomic(dest, append(raw, '\n'), 0o600); err != nil {
					return exitcode.Refusedf("cannot write %s: %v", dest, err)
				}
				g.Output().Result("exported", map[string]any{"path": dest, "sessions": len(entries), "format": "json"})
				g.Output().Info("%s exported %d session(s) to %s", g.Output().Green("✓"), len(entries), dest)
				return nil
			}
			if f := strings.ToLower(format); f == "md" || f == "markdown" || strings.HasSuffix(dest, ".md") {
				if err := fsutil.WriteFileAtomic(dest, []byte(renderExportMarkdown(entries)), 0o600); err != nil {
					return exitcode.Refusedf("cannot write %s: %v", dest, err)
				}
				g.Output().Result("exported", map[string]any{"path": dest, "sessions": len(entries), "format": "markdown"})
				g.Output().Info("%s exported %d session(s) to %s", g.Output().Green("✓"), len(entries), dest)
				return nil
			}
			if f := strings.ToLower(format); f == "html" || strings.HasSuffix(dest, ".html") || strings.HasSuffix(dest, ".htm") {
				if err := fsutil.WriteFileAtomic(dest, []byte(renderExportHTML(entries)), 0o600); err != nil {
					return exitcode.Refusedf("cannot write %s: %v", dest, err)
				}
				g.Output().Result("exported", map[string]any{"path": dest, "sessions": len(entries), "format": "html"})
				g.Output().Info("%s exported %d session(s) to %s", g.Output().Green("✓"), len(entries), dest)
				return nil
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
				return exitcode.Refusedf("%v", err)
			}
			f, err := os.Create(dest)
			if err != nil {
				return exitcode.Refusedf("cannot write %s: %v", dest, err)
			}
			defer f.Close()
			zw := zip.NewWriter(f)
			manifest := map[string]any{"exportedAt": time.Now().UTC().Format(time.RFC3339), "version": "1"}
			for _, e := range entries {
				base := "sessions/" + e.Session.ID
				if err := zipWrite(zw, base+"/content.txt", e.Content); err != nil {
					return err
				}
				if e.Session.File != "" {
					if err := zipWrite(zw, base+"/bound-file-name.txt", e.Session.File); err != nil {
						return err
					}
				}
				for _, s := range e.Snapshots {
					if err := zipWrite(zw, base+"/snapshots/"+s.ID+".txt", s.Content); err != nil {
						return err
					}
					meta, _ := json.MarshalIndent(s.Snapshot, "", "  ")
					if err := zipWrite(zw, base+"/snapshots/"+s.ID+".json", string(meta)); err != nil {
						return err
					}
				}
			}
			raw, _ := json.MarshalIndent(manifest, "", "  ")
			if err := zipWrite(zw, "manifest.json", string(raw)); err != nil {
				return err
			}
			if err := zw.Close(); err != nil {
				return exitcode.Refusedf("cannot finish the archive: %v", err)
			}
			g.Output().Result("exported", map[string]any{"path": dest, "sessions": len(entries), "format": "zip"})
			g.Output().Info("%s exported %d session(s) to %s", g.Output().Green("✓"), len(entries), dest)
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "export one session")
	cmd.Flags().StringVar(&format, "format", "zip", "zip|json|markdown|html")
	return cmd
}

// renderExportMarkdown renders a handoff-friendly Markdown export.
func renderExportMarkdown(entries []exportEntry) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# CodyPaste export\n\n")
	fmt.Fprintf(&b, "Exported %s · %d session(s)\n\n", time.Now().UTC().Format(time.RFC3339), len(entries))
	for _, e := range entries {
		fmt.Fprintf(&b, "## %s\n\n", e.Session.ID)
		meta := []string{}
		if e.Session.File != "" {
			meta = append(meta, "file `"+filepath.Base(e.Session.File)+"`")
		}
		if e.Session.Language != "" {
			meta = append(meta, e.Session.Language)
		}
		if e.Session.Mode != "" {
			meta = append(meta, e.Session.Mode)
		}
		if len(meta) > 0 {
			fmt.Fprintf(&b, "%s\n\n", strings.Join(meta, " · "))
		}
		fmt.Fprintf(&b, "```\n%s\n```\n\n", strings.TrimSuffix(e.Content, "\n"))
		if len(e.Snapshots) > 0 {
			fmt.Fprintf(&b, "### Snapshots (%d)\n\n", len(e.Snapshots))
			for _, s := range e.Snapshots {
				fmt.Fprintf(&b, "- **%s** · %s · %s · %d bytes\n", s.Name, s.ID, s.CreatedAt, s.Bytes)
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// renderExportHTML renders a self-contained HTML export: no scripts, inline
// styles, and every session in a <pre> so the file opens anywhere.
func renderExportHTML(entries []exportEntry) string {
	var b strings.Builder
	esc := htmlEscape
	b.WriteString("<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">")
	b.WriteString("<title>CodyPaste export</title><style>")
	b.WriteString("body{font:15px/1.6 -apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,Arial,sans-serif;max-width:60rem;margin:0 auto;padding:2rem;background:#f2eee5;color:#16140f}")
	b.WriteString("h1,h2{font-family:Georgia,serif;font-weight:400;letter-spacing:-.02em}")
	b.WriteString("pre{background:#f7f3ea;border:1px solid rgba(20,19,15,.14);padding:1rem;overflow-x:auto;font:13px/1.6 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;white-space:pre-wrap}")
	b.WriteString(".meta{color:#625c50;font-size:12px;margin:0 0 1rem}.snap{color:#625c50;font-size:13px}")
	b.WriteString("</style></head><body>")
	fmt.Fprintf(&b, "<h1>CodyPaste export</h1><p class=\"meta\">Exported %s · %d session(s)</p>\n",
		time.Now().UTC().Format(time.RFC3339), len(entries))
	for _, e := range entries {
		fmt.Fprintf(&b, "<h2>%s</h2>\n<p class=\"meta\">", esc(e.Session.ID))
		var meta []string
		if e.Session.File != "" {
			meta = append(meta, esc(filepath.Base(e.Session.File)))
		}
		if e.Session.Language != "" {
			meta = append(meta, esc(e.Session.Language))
		}
		if e.Session.Mode != "" {
			meta = append(meta, esc(e.Session.Mode))
		}
		b.WriteString(strings.Join(meta, " · "))
		b.WriteString("</p>\n")
		fmt.Fprintf(&b, "<pre>%s</pre>\n", esc(strings.TrimSuffix(e.Content, "\n")))
		if len(e.Snapshots) > 0 {
			fmt.Fprintf(&b, "<p class=\"snap\">%d snapshot(s): ", len(e.Snapshots))
			parts := make([]string, 0, len(e.Snapshots))
			for _, s := range e.Snapshots {
				parts = append(parts, esc(s.Name)+" ("+s.ID+")")
			}
			b.WriteString(strings.Join(parts, ", "))
			b.WriteString("</p>\n")
		}
	}
	b.WriteString("</body></html>\n")
	return b.String()
}

// htmlEscape escapes the five characters that matter inside HTML text.
func htmlEscape(s string) string {
	return strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"\"", "&quot;",
		"'", "&#39;",
	).Replace(s)
}

func zipWrite(zw *zip.Writer, name, content string) error {
	w, err := zw.Create(name)
	if err != nil {
		return exitcode.Refusedf("cannot add %s to the archive: %v", name, err)
	}
	_, err = io.WriteString(w, content)
	return err
}

func newImportCmd(g *Globals) *cobra.Command {
	var format string
	cmd := &cobra.Command{
		Use:   "import <path>",
		Short: "Import a project archive into local sessions",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := g.Entitlements().Require(context.Background(), "import"); err != nil {
				return err
			}
			path := expandPath(args[0])
			st, err := g.Store()
			if err != nil {
				return err
			}
			count, snapshots, err := importArchive(st, path, format)
			if err != nil {
				return err
			}
			g.Output().Result("imported", map[string]any{"sessions": count, "snapshots": snapshots, "path": path})
			g.Output().Info("%s imported %d session(s), %d snapshot(s)", g.Output().Green("✓"), count, snapshots)
			return nil
		},
	}
	cmd.Flags().StringVar(&format, "format", "", "zip|json")
	return cmd
}

// importArchive restores sessions (and their snapshots) from a JSON or zip
// export. The export format is intentionally lossless.
func importArchive(st *store.Store, path, format string) (int, int, error) {
	if strings.HasSuffix(strings.ToLower(path), ".json") || strings.EqualFold(format, "json") {
		raw, err := fsutil.ReadFileLimit(path, 32<<20)
		if err != nil {
			return 0, 0, exitcode.NotFoundf("cannot read %s: %v", path, err)
		}
		var payload struct {
			Sessions []struct {
				Session struct {
					ID       string `json:"id"`
					File     string `json:"file"`
					Language string `json:"language"`
					Mode     string `json:"mode"`
					Role     string `json:"role"`
				} `json:"session"`
				Content   string `json:"content"`
				Snapshots []struct {
					store.Snapshot
					Content string `json:"content"`
				} `json:"snapshots"`
			} `json:"sessions"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			return 0, 0, exitcode.Constraintf("not a CodyPaste export: %v", err)
		}
		count, snapshotCount := 0, 0
		for _, s := range payload.Sessions {
			if s.Session.ID == "" {
				continue
			}
			if err := st.SaveContent(s.Session.ID, s.Content); err != nil {
				return 0, 0, exitcode.Constraintf("invalid session id %q in the export", s.Session.ID)
			}
			_ = st.SaveSession(store.Session{
				ID: s.Session.ID, File: s.Session.File, Language: s.Session.Language,
				Mode: firstNonEmpty(s.Session.Mode, "imported"), Role: firstNonEmpty(s.Session.Role, "editor"),
			})
			count++
			for _, snap := range s.Snapshots {
				if snap.ID == "" {
					continue
				}
				if snap.SessionID == "" {
					snap.SessionID = s.Session.ID
				}
				if err := st.RestoreSnapshot(snap.Snapshot, snap.Content); err != nil {
					return 0, 0, exitcode.Constraintf("invalid snapshot %q in the export: %v", snap.ID, err)
				}
				snapshotCount++
			}
		}
		if count == 0 {
			return 0, 0, exitcode.Constraintf("no importable sessions in %s", path)
		}
		return count, snapshotCount, nil
	}

	zr, err := zip.OpenReader(path)
	if err != nil {
		return 0, 0, exitcode.NotFoundf("cannot open %s as a zip archive: %v", path, err)
	}
	defer zr.Close()
	type zipSession struct {
		content string
		file    string
		snaps   map[string]store.Snapshot
		text    map[string]string
	}
	sessions := map[string]*zipSession{}
	readZip := func(f *zip.File, limit int64) (string, error) {
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		defer rc.Close()
		raw, err := io.ReadAll(io.LimitReader(rc, limit))
		if err != nil {
			return "", err
		}
		return string(raw), nil
	}
	for _, f := range zr.File {
		parts := strings.Split(f.Name, "/")
		if len(parts) < 3 || parts[0] != "sessions" {
			continue
		}
		sid := parts[1]
		zs := sessions[sid]
		if zs == nil {
			zs = &zipSession{snaps: map[string]store.Snapshot{}, text: map[string]string{}}
			sessions[sid] = zs
		}
		switch {
		case len(parts) == 3 && parts[2] == "content.txt":
			body, err := readZip(f, 8<<20)
			if err != nil {
				return 0, 0, exitcode.Constraintf("cannot read %s: %v", f.Name, err)
			}
			zs.content = body
		case len(parts) == 3 && parts[2] == "bound-file-name.txt":
			body, err := readZip(f, 1<<20)
			if err == nil {
				zs.file = strings.TrimSpace(body)
			}
		case len(parts) == 4 && parts[2] == "snapshots" && strings.HasSuffix(parts[3], ".json"):
			body, err := readZip(f, 1<<20)
			if err != nil {
				continue
			}
			var snap store.Snapshot
			if json.Unmarshal([]byte(body), &snap) != nil {
				continue
			}
			id := strings.TrimSuffix(parts[3], ".json")
			if snap.ID == "" {
				snap.ID = id
			}
			zs.snaps[snap.ID] = snap
		case len(parts) == 4 && parts[2] == "snapshots" && strings.HasSuffix(parts[3], ".txt"):
			body, err := readZip(f, 8<<20)
			if err == nil {
				zs.text[strings.TrimSuffix(parts[3], ".txt")] = body
			}
		}
	}
	count, snapshotCount := 0, 0
	for sid, zs := range sessions {
		if err := st.SaveContent(sid, zs.content); err != nil {
			return 0, 0, exitcode.Constraintf("invalid session id %q in the archive", sid)
		}
		_ = st.SaveSession(store.Session{
			ID: sid, File: zs.file, Mode: "imported", Role: "editor",
		})
		count++
		for id, snap := range zs.snaps {
			if snap.SessionID == "" {
				snap.SessionID = sid
			}
			if err := st.RestoreSnapshot(snap, zs.text[id]); err != nil {
				return 0, 0, exitcode.Constraintf("invalid snapshot %q in the archive: %v", id, err)
			}
			snapshotCount++
		}
	}
	if count == 0 {
		return 0, 0, exitcode.Constraintf("no importable sessions in %s", path)
	}
	return count, snapshotCount, nil
}

func newWatchCmd(g *Globals) *cobra.Command {
	var root string
	var ignores []string
	var maxFiles int
	var includeIgnored, strict bool
	cmd := &cobra.Command{
		Use:   "watch <glob>",
		Short: "Bind many files in one process (Pro)",
		Long: `Binds several files to one process. Each file is an independent document with
its own watcher and dirty-hold state; a single control endpoint reports on all
of them.

Generated directories and dependency trees (node_modules, .git, dist, build,
vendor, __pycache__, …) and binary files are skipped by default. Add patterns
to .codypasteignore at --root, or pass --ignore; use --include-ignored to
disable the defaults and --strict to fail instead of skipping a binary.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := g.Entitlements().Require(context.Background(), "watch"); err != nil {
				return exitcode.Premiumf("%s · free users bind one file per process", err.Error())
			}
			if maxFiles <= 0 {
				maxFiles = 50
			}
			if maxFiles > 50 {
				return exitcode.Constraintf("--max-files cannot exceed 50")
			}
			base := root
			if base == "" {
				base = "."
			}
			base = expandPath(base)
			patterns := append([]string(nil), ignores...)
			if !includeIgnored {
				patterns = append(patterns, DefaultWatchIgnores...)
			}
			if extra := loadIgnoreFile(base); len(extra) > 0 {
				patterns = append(patterns, extra...)
			}
			matches, err := globFiles(base, args[0], patterns, maxFiles)
			if err != nil {
				return exitcode.Usagef("%v", err)
			}
			if len(matches) == 0 {
				return exitcode.NotFoundf("no files match %q under %s", args[0], base)
			}
			synced, skipped, perr := partitionSyncable(matches, strict)
			if perr != nil {
				return perr
			}
			if len(synced) == 0 {
				return exitcode.NotFoundf("all %d matching files are binary or unreadable; pass --strict to see why", len(matches))
			}
			if len(skipped) > 0 && !g.JSON {
				g.Output().Warn("skipping %d binary/unreadable file(s): %s", len(skipped), summarizeSkipped(skipped, 3))
			}
			if len(synced) > maxFiles {
				return exitcode.Constraintf("%d files match, limit is %d", len(synced), maxFiles)
			}
			if err := checkServeLimit(g); err != nil {
				return err
			}
			ctx, cancel := Ctx()
			defer cancel()
			return runWatchHost(ctx, g, synced, base)
		},
	}
	cmd.Flags().StringVar(&root, "root", "", "root directory for the glob")
	cmd.Flags().StringArrayVar(&ignores, "ignore", nil, "extra ignore patterns (in addition to .codypasteignore)")
	cmd.Flags().IntVar(&maxFiles, "max-files", 50, "maximum bound files")
	cmd.Flags().BoolVar(&includeIgnored, "include-ignored", false, "disable the built-in generated-directory ignores")
	cmd.Flags().BoolVar(&strict, "strict", false, "fail on the first binary or unreadable file instead of skipping it")
	return cmd
}

// DefaultWatchIgnores are the directories that predictably hold generated or
// dependency content. A binary in one of them should never break a watch.
var DefaultWatchIgnores = []string{
	"node_modules/", ".git/", ".hg/", ".svn/", "dist/", "build/", "out/",
	"target/", "vendor/", "bin/", "obj/", ".next/", ".nuxt/", ".vite/",
	".cache/", "coverage/", "__pycache__/", ".venv/", "venv/", ".tox/",
	".idea/", ".gradle/", ".terraform/",
	"*.lock", "package-lock.json", "pnpm-lock.yaml", "yarn.lock",
	"*.min.js", "*.min.css", "*.map", "*.wasm", "*.png", "*.jpg", "*.jpeg",
	"*.gif", "*.webp", "*.ico", "*.pdf", "*.zip", "*.gz", "*.7z", "*.rar",
	"*.exe", "*.dll", "*.so", "*.dylib", "*.a", "*.o", "*.pyc", "*.class",
	"*.sqlite", "*.db", "*.mp3", "*.ogg", "*.mp4", "*.mov",
}

// loadIgnoreFile reads .codypasteignore (one pattern per line, # comments).
func loadIgnoreFile(root string) []string {
	for _, name := range []string{".codypasteignore", ".codypaste-ignore"} {
		raw, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			continue
		}
		out := make([]string, 0, 16)
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			out = append(out, line)
		}
		return out
	}
	return nil
}

// partitionSyncable drops binary and unreadable files, plus text files whose
// encoding cannot be determined without an explicit --encoding (BOM-less UTF-16
// outside the automatic detector's reach). With strict, the first refusal stops
// the command so a caller can see exactly what failed.
func partitionSyncable(paths []string, strict bool) ([]string, []string, error) {
	keep := make([]string, 0, len(paths))
	var skipped []string
	for _, p := range paths {
		raw, err := fsutil.ReadFileLimit(p, 5*1024*1024)
		if err != nil {
			if strict {
				return nil, nil, exitcode.Refusedf("%s: %v", p, err)
			}
			skipped = append(skipped, p)
			continue
		}
		if syncfile.LooksBinary(raw) {
			if strict {
				return nil, nil, exitcode.Constraintf("%s is binary; remove it from the glob or drop --strict", p)
			}
			skipped = append(skipped, p)
			continue
		}
		// A text file that auto-detection cannot decode needs an explicit
		// --encoding, which `watch` cannot apply per file. Skip it instead of
		// failing the whole session.
		if _, _, ierr := syncfile.Inspect(raw, "auto", "auto", 5*1024*1024); ierr != nil {
			if strict {
				return nil, nil, exitcode.Constraintf("%s: %v", p, ierr)
			}
			skipped = append(skipped, p)
			continue
		}
		keep = append(keep, p)
	}
	return keep, skipped, nil
}

func summarizeSkipped(paths []string, max int) string {
	if len(paths) <= max {
		return strings.Join(paths, ", ")
	}
	return strings.Join(paths[:max], ", ") + fmt.Sprintf(", +%d more", len(paths)-max)
}

func newRunCmd(g *Globals) *cobra.Command {
	var sandbox, forwardStdin, noShare bool
	var language string
	var timeout time.Duration
	var env []string
	var envFiles []string
	var sessionID string
	cmd := &cobra.Command{
		Use:   "run [file] [-- <args>]",
		Short: "Execute locally, stream output into the session",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			var path string
			var extra []string
			dash := cmd.ArgsLenAtDash()
			if len(args) > 0 {
				path = args[0]
			}
			if dash > 0 {
				extra = args[dash:]
			} else if dash == 0 {
				path = ""
				extra = args[0:]
			}
			if sandbox && len(envFiles) > 0 {
				return exitcode.Usagef("--env-file applies to local runs only; --sandbox executes on the platform")
			}
			if sandbox {
				if path == "" {
					return exitcode.Usagef("run --sandbox needs a file bound to a cloud session")
				}
				path = expandPath(path)
				return runSandbox(g, path, extra, language, timeout, forwardStdin, noShare, sessionID)
			}
			if path == "" {
				return exitcode.Usagef("run needs a file: codypaste run <file> [-- args]")
			}
			path = expandPath(path)
			if info, serr := os.Stat(path); serr != nil || info.IsDir() {
				return exitcode.NotFoundf("%s does not exist or is a directory", path)
			}
			for _, kv := range env {
				if !strings.Contains(kv, "=") {
					return exitcode.Usagef("--env expects KEY=VAL, got %q", kv)
				}
			}
			mergedEnv := env
			if len(envFiles) > 0 {
				fileEnv, ferr := loadEnvFiles(envFiles)
				if ferr != nil {
					return ferr
				}
				// File values first, --env last: explicit flags win on
				// duplicate keys (os/exec keeps the last value).
				mergedEnv = append(fileEnv, env...)
			}
			lang, err := normalizeLanguage(firstNonEmpty(language, detectLanguage(path)))
			if err != nil {
				return err
			}
			interp, interpArgs, err := interpreterFor(lang, path)
			if err != nil {
				return err
			}
			ctx, cancel := Ctx()
			defer cancel()
			if timeout > 0 {
				var timeoutCancel context.CancelFunc
				ctx, timeoutCancel = context.WithTimeout(ctx, timeout)
				defer timeoutCancel()
			}
			cmdArgs := append(interpArgs, extra...)
			proc := exec.CommandContext(ctx, interp, cmdArgs...)
			proc.Env = append(os.Environ(), mergedEnv...)
			if forwardStdin {
				proc.Stdin = os.Stdin
			}
			var cc *client.ControlClient
			if !noShare {
				if sid, err := resolveSessionID(g, sessionID); err == nil {
					if live, ok := liveControl(g, sid); ok {
						cc = live
					}
				}
			}

			var streamMu sync.Mutex
			seq := 0
			out := g.Output()
			proc.Stdout = &runStreamWriter{mu: &streamMu, out: out, local: os.Stdout, stream: "stdout", cc: cc, seq: &seq, json: g.JSON}
			proc.Stderr = &runStreamWriter{mu: &streamMu, out: out, local: os.Stderr, stream: "stderr", cc: cc, seq: &seq, json: g.JSON}
			if err := proc.Start(); err != nil {
				return exitcode.Refusedf("cannot start %s: %v", interp, err)
			}
			waitErr := proc.Wait()
			if ctx.Err() == context.DeadlineExceeded {
				return exitcode.New(exitcode.Generic, "command timed out after %s", timeout)
			}
			code := 0
			if proc.ProcessState != nil {
				code = proc.ProcessState.ExitCode()
			}
			if code < 0 {
				// Killed by a signal or context cancellation: ExitCode()
				// reports -1, which is not a process exit code scripts can
				// branch on, so surface the generic failure code instead.
				if cc != nil {
					streamMu.Lock()
					seq++
					finalSeq := seq
					cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
					negCode := -1
					_ = cc.RunOutput(cctx, protocol.RunOutput{Seq: finalSeq, Done: true, Code: &negCode})
					ccancel()
					streamMu.Unlock()
				}
				return exitcode.New(exitcode.Generic, "command was killed before it could exit")
			}
			if waitErr != nil && code == 0 {
				return exitcode.New(exitcode.Generic, "command failed: %v", waitErr)
			}
			if cc != nil {
				streamMu.Lock()
				seq++
				finalSeq := seq
				cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
				_ = cc.RunOutput(cctx, protocol.RunOutput{Seq: finalSeq, Done: true, Code: &code})
				ccancel()
				streamMu.Unlock()
			}
			out.Result("run", map[string]any{"exitCode": code, "language": lang, "file": path})
			if code != 0 {
				return exitcode.New(code, "command exited %d", code)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&sandbox, "sandbox", false, "run on the platform (WASM free / containers Pro)")
	cmd.Flags().BoolVar(&forwardStdin, "stdin", false, "forward terminal stdin")
	cmd.Flags().BoolVar(&noShare, "no-share", false, "do not stream output into the session")
	cmd.Flags().StringVar(&language, "language", "", "override interpreter selection")
	cmd.Flags().DurationVar(&timeout, "timeout", 0, "kill after duration")
	cmd.Flags().StringArrayVar(&env, "env", nil, "KEY=VAL (repeatable; local mode only; overrides --env-file)")
	cmd.Flags().StringArrayVar(&envFiles, "env-file", nil, "read KEY=VAL pairs from a file (repeatable; local mode only)")
	cmd.Flags().StringVar(&sessionID, "session", "", "session to stream into")
	return cmd
}

// runStreamWriter forwards child output to the local terminal (or NDJSON in
// --json mode) and to a running session, serializing frames so interleaved
// stdout/stderr chunks cannot race or reorder sequence numbers.
type runStreamWriter struct {
	mu     *sync.Mutex
	out    *output.Output
	local  io.Writer
	stream string
	cc     *client.ControlClient
	seq    *int
	json   bool
}

func (w *runStreamWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.json {
		w.out.Event("run_output", map[string]any{"stream": w.stream, "data": string(p)})
	} else if w.local != nil {
		_, _ = w.local.Write(p)
	}
	if w.cc != nil {
		*w.seq++
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = w.cc.RunOutput(ctx, protocol.RunOutput{Stream: w.stream, Data: string(p), Seq: *w.seq})
		cancel()
	}
	return len(p), nil
}

// runSandbox queues an execution on the platform (WASM on free, containers on
// Pro) and streams its chunks. The server is the authority on entitlements.
func runSandbox(g *Globals, path string, extra []string, language string, timeout time.Duration, forwardStdin, noShare bool, sessionID string) error {
	if len(extra) > 0 {
		return exitcode.Usagef("sandbox runs do not accept `--` arguments; pass input with --stdin or edit the file")
	}
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return exitcode.NotFoundf("%s does not exist or is a directory", path)
	}
	lang, err := normalizeLanguage(firstNonEmpty(language, detectLanguage(path)))
	if err != nil {
		return err
	}
	st, err := g.Store()
	if err != nil {
		return err
	}
	sid, err := resolveSessionID(g, sessionID)
	if err != nil {
		return err
	}
	sess, err := st.LoadSession(sid)
	if err != nil || sess.FileID == "" {
		return exitcode.Constraintf("sandbox execution needs a cloud-bound file; run `codypaste connect %s` against the API first", path)
	}
	if sess.File != "" && !samePath(sess.File, path) {
		return exitcode.Constraintf("this session is bound to %s; run that file or reconnect with %s", sess.File, path)
	}
	apiClient, err := g.APIClient()
	if err != nil {
		return err
	}
	ctx, cancel := Ctx()
	defer cancel()
	if timeout > 0 {
		var timeoutCancel context.CancelFunc
		ctx, timeoutCancel = context.WithTimeout(ctx, timeout)
		defer timeoutCancel()
	}
	stdin := ""
	if forwardStdin {
		raw, _ := io.ReadAll(io.LimitReader(os.Stdin, 256<<10))
		stdin = string(raw)
	}
	run, err := apiClient.StartRun(ctx, sess.FileID, lang, "", stdin)
	if err != nil {
		return err
	}
	finished := false
	defer func() {
		if !finished {
			cctx, ccancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = apiClient.CancelRun(cctx, run.RunID)
			ccancel()
		}
	}()
	out := g.Output()
	out.Event("run_started", map[string]any{
		"runId": run.RunID, "tier": run.Tier, "language": run.Language, "limits": run.Limits,
	})
	if !g.JSON {
		out.Info("%s run %s queued · %s · wall %dms", out.Dim("◌"), out.Bold(run.RunID), firstNonEmpty(run.Tier, lang), run.Limits.WallMs)
	}
	var cc *client.ControlClient
	if !noShare {
		if live, ok := liveControl(g, sid); ok {
			cc = live
		}
	}
	lastSeq := -1
	ctlSeq := 0
	emit := func(ch api.RunChunk) {
		if g.JSON {
			out.Event("run_output", map[string]any{"stream": ch.Stream, "data": ch.Data, "seq": ch.Seq})
		} else {
			w := io.Writer(os.Stdout)
			if strings.EqualFold(ch.Stream, "stderr") {
				w = os.Stderr
			}
			_, _ = io.WriteString(w, ch.Data)
		}
		if cc != nil {
			ctlSeq++
			cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = cc.RunOutput(cctx, protocol.RunOutput{Stream: ch.Stream, Data: ch.Data, Seq: ctlSeq})
			ccancel()
		}
	}
	var final *api.Run
	for {
		cur, rerr := apiClient.GetRun(ctx, run.RunID, false)
		if rerr != nil {
			if timeout > 0 && ctx.Err() == context.DeadlineExceeded {
				return exitcode.New(exitcode.Generic, "sandbox run timed out after %s", timeout)
			}
			return rerr
		}
		final = cur
		chunks, cerr := apiClient.GetRunChunks(ctx, run.RunID, lastSeq)
		if cerr != nil {
			// Older gateways may only support include=chunks on the run.
			if withChunks, gerr := apiClient.GetRun(ctx, run.RunID, true); gerr == nil {
				chunks = withChunks.Chunks
			}
		}
		for _, ch := range chunks {
			if ch.Seq <= lastSeq {
				continue
			}
			lastSeq = ch.Seq
			emit(ch)
		}
		if api.RunFinished(cur.Status) {
			break
		}
		if ctx.Err() != nil {
			if timeout > 0 && ctx.Err() == context.DeadlineExceeded {
				return exitcode.New(exitcode.Generic, "sandbox run timed out after %s", timeout)
			}
			return nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(300 * time.Millisecond):
		}
	}
	finished = true
	code := 0
	status := ""
	if final != nil {
		status = final.Status
		if final.ExitCode != nil {
			code = *final.ExitCode
		} else if !strings.EqualFold(status, "succeeded") {
			code = 1
		}
	}
	if cc != nil {
		ctlSeq++
		cctx, ccancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = cc.RunOutput(cctx, protocol.RunOutput{Seq: ctlSeq, Done: true, Code: &code})
		ccancel()
	}
	out.Result("run", map[string]any{
		"runId": run.RunID, "status": status, "exitCode": code,
		"tier": firstNonEmpty(run.Tier, "wasm"), "language": lang, "file": path,
	})
	if code != 0 {
		return exitcode.New(code, "run %s %s", run.RunID, firstNonEmpty(status, "failed"))
	}
	return nil
}

// samePath compares two file paths case-insensitively on Windows.
func samePath(a, b string) bool {
	aa, err1 := filepath.Abs(a)
	bb, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return a == b
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(aa, bb)
	}
	return aa == bb
}

// interpreterFor maps a language to a local interpreter invocation.
// loadEnvFiles reads KEY=VAL pairs from each file in order and returns them
// as environment entries for exec.
func loadEnvFiles(paths []string) ([]string, error) {
	var out []string
	for _, p := range paths {
		pairs, err := parseEnvFile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, pairs...)
	}
	return out, nil
}

// parseEnvFile parses one dotenv-style file: blank lines and #-comments are
// skipped, an optional "export " prefix is allowed, and a value wrapped in
// matching single or double quotes is unquoted. Inline comments are part of
// the value, so secrets containing '#' survive intact.
func parseEnvFile(path string) ([]string, error) {
	path = expandPath(path)
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, exitcode.NotFoundf("--env-file %s does not exist", path)
		}
		return nil, exitcode.Refusedf("cannot read --env-file %s: %v", path, err)
	}
	var out []string
	for i, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		eq := strings.Index(line, "=")
		if eq <= 0 {
			return nil, exitcode.Usagef("%s:%d: expected KEY=VAL, got %q", path, i+1, line)
		}
		key := strings.TrimSpace(line[:eq])
		if !validEnvKey(key) {
			return nil, exitcode.Usagef("%s:%d: invalid variable name %q", path, i+1, key)
		}
		value := strings.TrimSpace(line[eq+1:])
		if len(value) >= 2 {
			if q := value[0]; (q == '"' || q == '\'') && value[len(value)-1] == q {
				value = value[1 : len(value)-1]
			}
		}
		out = append(out, key+"="+value)
	}
	return out, nil
}

func validEnvKey(key string) bool {
	if key == "" {
		return false
	}
	for i, r := range key {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_'
		if i > 0 {
			ok = ok || (r >= '0' && r <= '9')
		}
		if !ok {
			return false
		}
	}
	return true
}

func interpreterFor(lang, path string) (string, []string, error) {
	switch lang {
	case "go":
		return "go", []string{"run", path}, nil
	case "python":
		if interp := firstNonEmpty(lookup("python3"), lookup("python")); interp != "" {
			return interp, []string{path}, nil
		}
		return "", nil, exitcode.Constraintf("python is not installed or not on PATH")
	case "javascript", "text":
		if interp := firstNonEmpty(lookup("node"), lookup("bun")); interp != "" {
			return interp, []string{path}, nil
		}
		return "", nil, exitcode.Constraintf("node or bun is required to run JavaScript")
	case "typescript":
		if bun := lookup("bun"); bun != "" {
			return bun, []string{"run", path}, nil
		}
		if deno := lookup("deno"); deno != "" {
			return deno, []string{"run", path}, nil
		}
		if tsx := lookup("tsx"); tsx != "" {
			return tsx, []string{path}, nil
		}
		if tsn := lookup("ts-node"); tsn != "" {
			return tsn, []string{path}, nil
		}
		return "", nil, exitcode.Constraintf("no TypeScript runner found; install bun, deno, tsx, or ts-node")
	case "shell":
		if runtime.GOOS == "windows" {
			return firstNonEmpty(os.Getenv("COMSPEC"), "cmd.exe"), []string{"/c", path}, nil
		}
		return "/bin/sh", []string{path}, nil
	case "ruby":
		return "ruby", []string{path}, nil
	case "php":
		return "php", []string{path}, nil
	case "rust", "c", "cpp":
		return "", nil, exitcode.Constraintf("%s is a compiled language; compile it first or use `--sandbox` on Pro", lang)
	case "java":
		return "java", []string{path}, nil
	default:
		return "", nil, exitcode.Constraintf("no local interpreter known for %s; `--sandbox` is a Pro feature", lang)
	}
}

func lookup(name string) string {
	if name == "" {
		return ""
	}
	p, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return p
}

func newChatCmd(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "chat [message]",
		Short: "Send a chat message, or open a chat prompt",
		RunE: func(cmd *cobra.Command, args []string) error {
			message := strings.Join(args, " ")
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			out := g.Output()
			send := func(body string) error {
				if cc, ok := liveControl(g, sid); ok {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					err := cc.Chat(ctx, body)
					cancel()
					if err == nil {
						return nil
					}
				}
				client, err := g.APIClient()
				if err != nil {
					return err
				}
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				defer cancel()
				_, err = client.PostChat(ctx, sid, body)
				return err
			}
			if message == "" {
				if !outputIsTerminal(os.Stdin) {
					return exitcode.Usagef("chat needs a message when stdin is not a TTY")
				}
				out.Human("chat with session %s (empty line or /quit to leave)", sid)
				buf := make([]byte, 0, 1024)
				for {
					fmt.Fprint(os.Stderr, "chat> ")
					line, err := readLine(os.Stdin, &buf)
					if err != nil || line == "/quit" || line == "/exit" {
						return nil
					}
					if strings.TrimSpace(line) == "" {
						continue
					}
					if err := send(line); err != nil {
						return exitcode.Networkf("%v", err)
					}
					out.Result("chat", map[string]any{"sessionId": sid, "body": line, "sent": true})
				}
			}
			if err := send(message); err != nil {
				return err
			}
			out.Result("chat", map[string]any{"sessionId": sid, "body": message, "sent": true})
			if !g.JSON {
				out.Info("sent to %s", sid)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

// readLine reads one line without buffering ahead past the newline.
func readLine(f *os.File, buf *[]byte) (string, error) {
	*buf = (*buf)[:0]
	one := make([]byte, 1)
	for {
		n, err := f.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSuffix(string(*buf), "\r"), nil
			}
			*buf = append(*buf, one[0])
		}
		if err != nil {
			if len(*buf) > 0 {
				return string(*buf), nil
			}
			return "", err
		}
	}
}

func newInviteCmd(g *Globals) *cobra.Command {
	var role, email, expires, workspace string
	cmd := &cobra.Command{
		Use:   "invite",
		Short: "Create a share invite",
		RunE: func(cmd *cobra.Command, args []string) error {
			out := g.Output()
			// A running local session can be invited without any cloud call.
			if sid, err := resolveSessionID(g, ""); err == nil {
				if cc, ok := liveControl(g, sid); ok {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					status, serr := cc.Status(ctx)
					cancel()
					if serr == nil && status.URL != "" {
						out.Result("invited", map[string]any{
							"sessionId": sid, "url": status.URL, "pin": status.Pin,
							"role": firstNonEmpty(role, "editor"), "mode": status.Mode,
						})
						if !g.JSON {
							out.Human("%s invite for session %s", out.Green("✓"), out.Bold(sid))
							out.Human("  url %s", out.Cyan(status.URL))
							if status.Pin != "" {
								out.Human("  pin %s", out.Bold(status.Pin))
							}
							out.Human("  role %s", firstNonEmpty(role, "editor"))
							out.Human("  peer: %s", out.Dim("codypaste connect --device <name> --pin "+firstNonEmpty(status.Pin, "<pin>")+" --file <path>"))
						}
						_ = email
						return nil
					}
				}
			}
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			workspaceID, err := pickWorkspace(g, client, workspace)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			url, err := client.CreateInvite(ctx, workspaceID, firstNonEmpty(role, "editor"), email, expires)
			cancel()
			if err != nil {
				return err
			}
			_ = email
			out.Result("invited", map[string]any{"workspaceId": workspaceID, "role": role, "url": url})
			if !g.JSON {
				out.Human("%s invite ready: %s", out.Green("✓"), out.Cyan(url))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&role, "role", "editor", "role granted by the invite")
	cmd.Flags().StringVar(&email, "email", "", "send the invite to an address")
	cmd.Flags().StringVar(&expires, "expires", "", "expiry like 24h")
	cmd.Flags().StringVar(&workspace, "workspace", "", "workspace id or name")
	return cmd
}

// pickWorkspace resolves --workspace to an id, accepting a name.
func pickWorkspace(g *Globals, client *api.Client, explicit string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
	defer cancel()
	spaces, err := client.ListWorkspaces(ctx)
	if err != nil {
		return "", err
	}
	if explicit != "" {
		for _, w := range spaces {
			if w.ID == explicit {
				return w.ID, nil
			}
		}
		for _, w := range spaces {
			if strings.EqualFold(w.Name, explicit) {
				return w.ID, nil
			}
		}
		return "", exitcode.NotFoundf("workspace %q not found", explicit)
	}
	if len(spaces) == 1 {
		return spaces[0].ID, nil
	}
	if len(spaces) == 0 {
		return "", exitcode.NotFoundf("no workspaces available; create one in the web app first")
	}
	names := make([]string, 0, len(spaces))
	for _, w := range spaces {
		names = append(names, w.Name)
	}
	return "", exitcode.Usagef("several workspaces (%s); pass --workspace", strings.Join(names, ", "))
}

func newMembersCmd(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "members",
		Short: "List session participants",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			out := g.Output()
			if cc, ok := liveControl(g, sid); ok {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				peers, err := cc.Members(ctx)
				cancel()
				if err == nil {
					if g.JSON {
						out.Result("members", map[string]any{"sessionId": sid, "peers": peers})
						return nil
					}
					for _, p := range peers {
						out.Human("%s %-16s %-8s %s", out.Dim("·"), p.Name, p.Role, firstNonEmpty(p.Kind, "cli"))
					}
					return nil
				}
			}
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			members, err := client.ListMembers(ctx, sid)
			cancel()
			if err != nil {
				return err
			}
			if g.JSON {
				out.Result("members", map[string]any{"sessionId": sid, "members": members})
				return nil
			}
			for _, m := range members {
				out.Human("%s %-16s %-8s %s", out.Dim("·"), firstNonEmpty(m.Name, m.Email), m.Role, m.ID)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func newRoleCmd(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "role <peer> <viewer|commenter|editor>",
		Short: "Change a participant's role (owner only)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			peer, role := args[0], args[1]
			switch role {
			case "viewer", "commenter", "editor":
			default:
				return exitcode.Usagef("role must be viewer, commenter, or editor")
			}
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			cc, ok := liveControl(g, sid)
			if !ok {
				return exitcode.NotFoundf("session %s is not running locally; start it to change roles", sid)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = cc.SetRole(ctx, peer, role)
			cancel()
			if err != nil {
				return exitcode.Refusedf("%v", err)
			}
			g.Output().Result("role_changed", map[string]any{"peer": peer, "role": role})
			g.Output().Info("%s is now %s", peer, role)
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func newLeaveCmd(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "leave",
		Short: "Leave a running session",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			cc, ok := liveControl(g, sid)
			if !ok {
				return exitcode.NotFoundf("session %s is not running", sid)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = cc.Stop(ctx)
			cancel()
			if err != nil {
				return exitcode.Refusedf("%v", err)
			}
			g.Output().Result("left", map[string]any{"sessionId": sid})
			g.Output().Info("left %s", sid)
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func newKickCmd(g *Globals) *cobra.Command {
	var sessionID string
	cmd := &cobra.Command{
		Use:   "kick <peer>",
		Short: "Disconnect a participant (host/owner only)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			cc, ok := liveControl(g, sid)
			if !ok {
				return exitcode.NotFoundf("session %s is not running", sid)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err = cc.Kick(ctx, args[0])
			cancel()
			if err != nil {
				return exitcode.Refusedf("%v", err)
			}
			g.Output().Result("kicked", map[string]any{"peer": args[0]})
			g.Output().Info("removed %s from the session", args[0])
			return nil
		},
	}
	cmd.Flags().StringVar(&sessionID, "session", "", "session id")
	return cmd
}

func newPublishCmd(g *Globals) *cobra.Command {
	var workspace string
	var sessionID string
	cmd := &cobra.Command{
		Use:   "publish",
		Short: "Publish an offline session to the cloud",
		RunE: func(cmd *cobra.Command, args []string) error {
			sid, err := resolveSessionID(g, sessionID)
			if err != nil {
				return err
			}
			st, err := g.Store()
			if err != nil {
				return err
			}
			sess, err := st.LoadSession(sid)
			if err != nil {
				return exitcode.NotFoundf("session %s not found", sid)
			}
			if sess.Mode != "offline" {
				return exitcode.Refusedf("only offline sessions can be published (this one is %s)", sess.Mode)
			}
			client, err := g.APIClient()
			if err != nil {
				return err
			}
			if !client.LoggedIn() {
				return exitcode.Authf("publishing needs an account; run `codypaste auth login`")
			}
			text, _, err := readSessionText(g, sid)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
			pad, err := client.CreatePad(ctx, sess.Language)
			cancel()
			if err != nil {
				return err
			}
			if err := st.SaveContent(pad.PadID, text); err != nil {
				return err
			}
			_ = st.SaveSession(store.Session{
				ID: pad.PadID, File: sess.File, Language: sess.Language, Mode: "cloud",
				Role: "editor", ShareURL: pad.ShareURL, Published: true,
			})
			sess.Published = true
			_ = st.SaveSession(*sess)
			workspaceID := ""
			if workspace != "" {
				ctx, cancel := context.WithTimeout(context.Background(), g.Timeout)
				workspaceID, err = client.ClaimPad(ctx, pad.PadID, workspace)
				cancel()
				if err != nil {
					return exitcode.New(exitcode.Generic, "published the content but could not attach it to workspace %q: %v", workspace, err)
				}
			}
			out := g.Output()
			out.Result("published", map[string]any{
				"sessionId": pad.PadID, "shareUrl": pad.ShareURL, "from": sid,
				"workspaceId": workspaceID,
			})
			if !g.JSON {
				out.Human("%s published %s -> %s", out.Green("✓"), sid, out.Cyan(pad.ShareURL))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&workspace, "workspace", "", "publish into a workspace")
	cmd.Flags().StringVar(&sessionID, "session", "", "offline session id")
	return cmd
}

// Helpers referenced above that would otherwise duplicate imports.
func outputIsTerminal(f *os.File) bool { return f != nil && isTerminalFile(f) }

func isTerminalFile(f *os.File) bool {
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

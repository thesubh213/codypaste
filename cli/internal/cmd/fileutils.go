package cmd

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/output"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

func newInspectCmd(g *Globals) *cobra.Command {
	var encoding, lineEndings string
	cmd := &cobra.Command{
		Use:   "inspect <file>",
		Short: "Report encoding, byte order, BOM, line endings, and limits",
		Long: `Reads a file through the same decoder a session uses and reports exactly
what would happen if you bound it: encoding, byte order, BOM, line endings,
final newline, size against the cap, language, mode, and SHA-256 fingerprint.

Binary files are named (PNG, PDF, ZIP, …) instead of a vague refusal.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := syncfile.NormalizeEncoding(encoding); err != nil {
				return err
			}
			switch strings.ToLower(lineEndings) {
			case "", "auto", "lf", "crlf":
			default:
				return exitcode.Usagef("--line-endings must be lf, crlf, or auto")
			}
			path := expandPath(args[0])
			cfg, err := g.Config()
			if err != nil {
				return err
			}
			d := syncfile.Describe(path, lineEndings, encoding, cfg.File.Sync.MaxFileBytes)
			d.Language = detectLanguage(path)
			out := g.Output()
			if g.JSON {
				out.Result("inspect", map[string]any{"file": d})
			} else {
				renderInspection(out, d)
			}
			switch {
			case d.Missing:
				return exitcode.NotFoundf("%s does not exist", path)
			case d.OverLimit:
				return exitcode.Constraintf("%s is %d bytes, limit is %d", path, d.Bytes, d.LimitBytes)
			case d.Binary != "":
				return exitcode.Constraintf("cannot sync %s: %s", filepath.Base(path), d.Binary)
			case d.Error != "":
				return exitcode.Constraintf("%s", d.Error)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&encoding, "encoding", "auto", "file encoding: auto|utf-8|utf-16|utf-16le|utf-16be")
	cmd.Flags().StringVar(&lineEndings, "line-endings", "auto", "line endings: lf|crlf|auto")
	return cmd
}

// renderInspection prints the human form of a file description.
func renderInspection(out *output.Output, d syncfile.Description) {
	mark := out.Green("✓")
	if d.Error != "" {
		mark = out.Red("✗")
	}
	out.Human("%s %s", mark, out.Bold(d.Path))
	row := func(label, value string) {
		out.Human("  %-14s %s", out.Dim(label), value)
	}
	if d.Binary != "" {
		row("binary", out.Yellow(d.Binary))
	} else if d.Encoding != "" {
		row("encoding", d.Encoding)
	}
	if d.ByteOrder != "" {
		row("byte order", strings.ToUpper(d.ByteOrder))
	}
	if d.Encoding != "binary" && d.Encoding != "unknown" {
		bom := "no"
		if d.BOM {
			bom = "yes"
		}
		row("bom", bom)
		if d.LineEnding != "" {
			row("line endings", d.LineEnding)
		}
		row("final newline", map[bool]string{true: "yes", false: "no"}[d.FinalNewline])
	}
	row("language", d.Language)
	row("size", fmt.Sprintf("%d / %d bytes", d.Bytes, d.LimitBytes))
	if d.TextBytes > 0 && d.TextBytes != d.Bytes {
		row("text size", fmt.Sprintf("%d bytes", d.TextBytes))
	}
	if d.Lines > 0 {
		row("lines", fmt.Sprint(d.Lines))
	}
	if d.Mode != "" {
		row("mode", d.Mode)
	}
	row("writable", map[bool]string{true: "yes", false: "no"}[d.Writable])
	if d.SHA256 != "" {
		row("sha-256", d.SHA256)
	}
	if d.Error != "" {
		out.Human("  %s %s", out.Red("!"), d.Error)
	}
}

func newConvertCmd(g *Globals) *cobra.Command {
	var to, bom, lineEndings, dest string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "convert <file>",
		Short: "Re-encode a text file (UTF-8 / UTF-16) atomically",
		Long: `Converts a text file between UTF-8, UTF-16 LE, and UTF-16 BE while
round-tripping line endings, BOM, mode, and the final newline. Writes are
atomic. --dry-run reports the result without touching any file.

  codypaste convert lesson.py --to utf-16le --bom on --dry-run`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := syncfile.NormalizeEncoding(to)
			if err != nil {
				return err
			}
			if target == syncfile.EncodingAuto {
				return exitcode.Usagef("--to is required: utf-8, utf-16le, or utf-16be")
			}
			switch strings.ToLower(bom) {
			case "", "auto", "on", "off":
			default:
				return exitcode.Usagef("--bom must be auto, on, or off")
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
			path := expandPath(args[0])
			res, cerr := syncfile.Convert(syncfile.ConvertOptions{
				Path:        path,
				Dest:        expandPath(dest),
				To:          target,
				BOM:         strings.ToLower(bom),
				LineEndings: strings.ToLower(lineEndings),
				DryRun:      dryRun,
				MaxBytes:    cfg.File.Sync.MaxFileBytes,
			})
			out := g.Output()
			if cerr != nil {
				return cerr
			}
			if g.JSON {
				out.Result("converted", map[string]any{"conversion": res})
				return nil
			}
			label := out.Bold(res.Dest)
			if dryRun {
				label += out.Dim(" (dry run)")
			}
			if !res.Changed {
				out.Human("%s %s is already %s · no changes", out.Green("✓"), label, res.DestEncoding)
				return nil
			}
			out.Human("%s %s → %s · %d → %d bytes", out.Green("✓"), res.Source.Path, res.DestEncoding, res.Source.Bytes, res.DestBytes)
			if res.Source.Encoding != "" && res.Source.Encoding != res.DestEncoding {
				out.Human("  %s %s → %s", out.Dim("encoding"), res.Source.Encoding, res.DestEncoding)
			}
			out.Human("  %s %s", out.Dim("sha-256"), res.DestSHA256)
			if dryRun {
				out.Human("  %s", out.Dim("nothing was written (--dry-run)"))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "target encoding: utf-8|utf-16le|utf-16be")
	cmd.Flags().StringVar(&bom, "bom", "auto", "byte-order mark: auto|on|off")
	cmd.Flags().StringVar(&lineEndings, "line-endings", "auto", "line endings: auto|lf|crlf")
	cmd.Flags().StringVar(&dest, "out", "", "write to a new path (default: in place)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "report without writing")
	return cmd
}

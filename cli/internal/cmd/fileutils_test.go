package cmd

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/thesubh213/codypaste/cli/internal/control"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
	"github.com/thesubh213/codypaste/cli/internal/store"
	"github.com/thesubh213/codypaste/cli/internal/syncfile"
)

func utf16LE(text string, bom bool) []byte {
	var out []byte
	if bom {
		out = append(out, 0xFF, 0xFE)
	}
	var pair [2]byte
	for _, unit := range utf16.Encode([]rune(text)) {
		binary.LittleEndian.PutUint16(pair[:], unit)
		out = append(out, pair[0], pair[1])
	}
	return out
}

func TestInspectCommand(t *testing.T) {
	dir := t.TempDir()
	utf16Path := filepath.Join(dir, "lesson.py")
	if err := os.WriteFile(utf16Path, utf16LE("print('hi')\n", true), 0o644); err != nil {
		t.Fatal(err)
	}
	g := globalsAt(dir)
	out, err := captureRoot(t, g, "inspect", utf16Path, "--json")
	if err != nil {
		t.Fatalf("inspect: %v (%s)", err, out)
	}
	for _, want := range []string{`"event":"inspect"`, `"encoding":"utf-16le"`, `"byteOrder":"le"`, `"bom":true`, `"language":"python"`, `"sha256":"`} {
		if !strings.Contains(out, want) {
			t.Fatalf("inspect missing %q: %s", want, out)
		}
	}

	human, err := captureRoot(t, globalsAt(dir), "inspect", utf16Path)
	if err != nil {
		t.Fatalf("inspect human: %v", err)
	}
	for _, want := range []string{"encoding", "byte order", "LE", "line endings", "sha-256", "language"} {
		if !strings.Contains(human, want) {
			t.Fatalf("inspect human missing %q:\n%s", want, human)
		}
	}
}

func TestInspectRefusesBinaryAndBadFlags(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "pixel.png")
	if err := os.WriteFile(png, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0}, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := captureRoot(t, globalsAt(dir), "inspect", png, "--json")
	if exitcode.CodeOf(err) != exitcode.Constraint || !strings.Contains(out, `"binary":"PNG image"`) {
		t.Fatalf("binary inspect: code=%d out=%s err=%v", exitcode.CodeOf(err), out, err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "inspect", png, "--encoding", "nonsense"); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("bad encoding: %v", err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "inspect", png, "--line-endings", "cr"); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("bad line endings: %v", err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "inspect", filepath.Join(dir, "missing.txt")); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("missing file: %v", err)
	}
}

func TestConvertCommand(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(path, []byte("alpha\nbeta\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRoot(t, globalsAt(dir), "convert", path, "--to", "utf-16le", "--dry-run"); err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if raw, _ := os.ReadFile(path); string(raw) != "alpha\nbeta\n" {
		t.Fatal("dry run wrote to disk")
	}

	out, err := captureRoot(t, globalsAt(dir), "convert", path, "--to", "utf-16le", "--json")
	if err != nil {
		t.Fatalf("convert: %v", err)
	}
	if !strings.Contains(out, `"event":"converted"`) || !strings.Contains(out, `"destEncoding":"utf-16le"`) {
		t.Fatalf("convert output = %s", out)
	}
	if raw, _ := os.ReadFile(path); string(raw[:2]) != "\xff\xfe" {
		t.Fatal("convert did not write a UTF-16 LE BOM")
	}

	for _, args := range [][]string{
		{"convert", path},
		{"convert", path, "--to", "auto"},
		{"convert", path, "--to", "utf-8", "--bom", "maybe"},
		{"convert", path, "--to", "utf-8", "--line-endings", "cr"},
	} {
		if _, err := captureRoot(t, globalsAt(dir), args...); err == nil {
			t.Fatalf("%v should be rejected", args)
		}
	}
}

func TestStatusJSONCarriesFingerprint(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "bound.txt")
	if err := os.WriteFile(src, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctrl, err := control.Start(control.Handler{
		Status: func() control.Status {
			return control.Status{
				SessionID: "SESSSHA1", File: src, Language: "text", Mode: "offline",
				State: "CLEAN", SHA256: syncfile.Fingerprint("hello\n"), Encoding: "utf-8",
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	if err := st.RegisterActive(store.Active{
		ID: "live1", PID: os.Getpid(), ControlURL: ctrl.URL(), ControlToken: ctrl.Token(),
		SessionID: "SESSSHA1", File: src, Language: "text", Mode: "offline",
	}); err != nil {
		t.Fatal(err)
	}
	out, err := captureRoot(t, globalsAt(dir), "status", "--json")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if !strings.Contains(out, `"sha256":"`+syncfile.Fingerprint("hello\n")+`"`) {
		t.Fatalf("status JSON has no fingerprint: %s", out)
	}

	panel, err := captureRoot(t, globalsAt(dir), "status")
	if err != nil {
		t.Fatalf("status human: %v", err)
	}
	if !strings.Contains(panel, "sha-256") {
		t.Fatalf("status panel has no fingerprint row:\n%s", panel)
	}
}

func TestWatchIgnoreFileAndDefaults(t *testing.T) {
	dir := t.TempDir()
	mustWrite := func(rel, body string) {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A plausible project: two real sources, six generated trees, a binary, and
	// an ignore file that weeds out one source.
	mustWrite("src/a.ts", "export const a = 1\n")
	mustWrite("src/b.ts", "export const b = 2\n")
	mustWrite("src/skipme.ts", "export const skip = true\n")
	mustWrite("node_modules/dep/index.ts", "module.exports = 1\n")
	mustWrite("dist/bundle.ts", "bundle\n")
	mustWrite("build/out.ts", "out\n")
	mustWrite("vendor/v.ts", "vendor\n")
	mustWrite("__pycache__/x.ts", "cache\n")
	mustWrite(".git/hook.ts", "git\n")
	mustWrite(".codypasteignore", "# generated\n\nsrc/skipme.ts\n")
	mustWrite("src/logo.png", string([]byte{0x89, 'P', 'N', 'G'}))

	matches, err := globFiles(dir, "**/*.ts", DefaultWatchIgnores, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"node_modules", "dist/", "build/", "vendor", "__pycache__", ".git"} {
		for _, m := range matches {
			if strings.Contains(filepath.ToSlash(m), bad) {
				t.Fatalf("%s was not ignored: %v", bad, matches)
			}
		}
	}
	if len(matches) != 3 {
		t.Fatalf("default ignores should leave only the three src files, got %v", matches)
	}

	extra := loadIgnoreFile(dir)
	if len(extra) != 1 || extra[0] != "src/skipme.ts" {
		t.Fatalf("ignore file = %v", extra)
	}
	patterns := append(append([]string(nil), DefaultWatchIgnores...), extra...)
	matches, err = globFiles(dir, "**/*.ts", patterns, 50)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]string, 0, len(matches))
	for _, m := range matches {
		got = append(got, filepath.ToSlash(filepath.Base(m)))
	}
	if strings.Join(got, ",") != "a.ts,b.ts" {
		t.Fatalf(".codypasteignore did not filter: %v", got)
	}

	synced, skipped, perr := partitionSyncable([]string{
		filepath.Join(dir, "src/a.ts"),
		filepath.Join(dir, "src/b.ts"),
		filepath.Join(dir, "src/logo.png"),
	}, false)
	if perr != nil {
		t.Fatal(perr)
	}
	if len(synced) != 2 || len(skipped) != 1 || !strings.HasSuffix(skipped[0], "logo.png") {
		t.Fatalf("partition = %v / %v", synced, skipped)
	}
	if _, _, serr := partitionSyncable([]string{filepath.Join(dir, "src/logo.png")}, true); serr == nil {
		t.Fatal("--strict must fail on a binary file")
	}
}

func TestExportMarkdownAndHTML(t *testing.T) {
	dir := t.TempDir()
	g := globalsAt(dir)
	st, err := g.Store()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveSession(store.Session{ID: "SESSEXP1", File: filepath.Join(dir, "a.ts"), Language: "typescript", Mode: "offline"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveContent("SESSEXP1", "export const a = `<1>`\n"); err != nil {
		t.Fatal(err)
	}

	md := filepath.Join(dir, "out.md")
	if _, err := captureRoot(t, globalsAt(dir), "export", md, "--format", "markdown"); err != nil {
		t.Fatalf("markdown export: %v", err)
	}
	raw, _ := os.ReadFile(md)
	for _, want := range []string{"# CodyPaste export", "## SESSEXP1", "```", "export const a"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("markdown export missing %q:\n%s", want, raw)
		}
	}

	htmlPath := filepath.Join(dir, "out.html")
	if _, err := captureRoot(t, globalsAt(dir), "export", htmlPath, "--format", "html"); err != nil {
		t.Fatalf("html export: %v", err)
	}
	page, _ := os.ReadFile(htmlPath)
	for _, want := range []string{"<!doctype html>", "<pre>", "SESSEXP1"} {
		if !strings.Contains(string(page), want) {
			t.Fatalf("html export missing %q:\n%s", want, page)
		}
	}
	if strings.Contains(string(page), "<script") {
		t.Fatal("html export must not contain scripts")
	}
	if !strings.Contains(string(page), "&lt;1&gt;") {
		t.Fatal("html export did not escape markup")
	}

	// An extension decides the format even without --format.
	auto := filepath.Join(dir, "auto.html")
	if _, err := captureRoot(t, globalsAt(dir), "export", auto); err != nil {
		t.Fatalf("auto html export: %v", err)
	}
	if raw, _ := os.ReadFile(auto); !strings.Contains(string(raw), "<!doctype html>") {
		t.Fatal("a .html destination should render HTML")
	}
}

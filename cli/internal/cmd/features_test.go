package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/thesubh213/codypaste/cli/internal/discovery"
	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func TestParseEnvFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, ".env")
	content := "# a comment\n" +
		"\n" +
		"PLAIN=hello\n" +
		"export EXPORTED=world\n" +
		"  SPACED = padded value  \n" +
		"DOUBLE=\"quoted value\"\n" +
		"SINGLE='single # not a comment'\n" +
		"HASH_HASH=value # keeps the rest\n" +
		"EMPTY=\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := parseEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PLAIN=hello",
		"EXPORTED=world",
		"SPACED=padded value",
		"DOUBLE=quoted value",
		"SINGLE=single # not a comment",
		"HASH_HASH=value # keeps the rest",
		"EMPTY=",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("parseEnvFile =\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestParseEnvFileErrors(t *testing.T) {
	dir := t.TempDir()

	if _, err := parseEnvFile(filepath.Join(dir, "missing.env")); exitcode.CodeOf(err) != exitcode.NotFound {
		t.Fatalf("missing file code = %d err=%v, want NotFound", exitcode.CodeOf(err), err)
	}

	bad := filepath.Join(dir, "bad.env")
	if err := os.WriteFile(bad, []byte("OK=1\nNOTAPair\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseEnvFile(bad); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("pairless line code = %d err=%v, want Usage", exitcode.CodeOf(err), err)
	}

	badKey := filepath.Join(dir, "badkey.env")
	if err := os.WriteFile(badKey, []byte("9LIVES=x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := parseEnvFile(badKey); exitcode.CodeOf(err) != exitcode.Usage {
		t.Fatalf("bad key code = %d err=%v, want Usage", exitcode.CodeOf(err), err)
	}
}

// loadEnvFiles concatenates in flag order; later files (and the --env flag
// appended after them by the run command) win on duplicate keys.
func TestLoadEnvFilesOrder(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.env")
	b := filepath.Join(dir, "b.env")
	if err := os.WriteFile(a, []byte("K=from-a\nONLY_A=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("K=from-b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadEnvFiles([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "K=from-a") || !strings.Contains(joined, "K=from-b") {
		t.Fatalf("merged env = %q", joined)
	}
	if strings.Index(joined, "K=from-a") > strings.Index(joined, "K=from-b") {
		t.Fatalf("later file must come last so it wins: %q", joined)
	}
}

func TestRunHasEnvFileFlag(t *testing.T) {
	g := &Globals{}
	c := newRunCmd(g)
	if c.Flags().Lookup("env-file") == nil {
		t.Fatal("--env-file flag missing on run")
	}
	d := newDiscoverCmd(g)
	if d.Flags().Lookup("watch") == nil {
		t.Fatal("--watch flag missing on discover")
	}
}

// diffFresh reports only new or changed services and forgets vanished codes.
func TestDiffFresh(t *testing.T) {
	seen := map[string]string{}
	a := discovery.Service{ShortID: "ABCDEF", URL: "https://h1:1", Name: "one"}
	b := discovery.Service{ShortID: "GHIJKL", URL: "https://h2:2", Name: "two"}

	if fresh := diffFresh(seen, []discovery.Service{a, b}); len(fresh) != 2 {
		t.Fatalf("first round fresh = %d, want 2", len(fresh))
	}
	if fresh := diffFresh(seen, []discovery.Service{a, b}); len(fresh) != 0 {
		t.Fatalf("unchanged round fresh = %d, want 0", len(fresh))
	}
	aMoved := a
	aMoved.URL = "https://h9:9"
	if fresh := diffFresh(seen, []discovery.Service{aMoved, b}); len(fresh) != 1 || fresh[0].ShortID != "ABCDEF" {
		t.Fatalf("moved round fresh = %+v", fresh)
	}
	// b vanishes and returns: forgotten while gone, fresh on return.
	diffFresh(seen, []discovery.Service{aMoved})
	if fresh := diffFresh(seen, []discovery.Service{aMoved, b}); len(fresh) != 1 || fresh[0].ShortID != "GHIJKL" {
		t.Fatalf("returned round fresh = %+v", fresh)
	}
}

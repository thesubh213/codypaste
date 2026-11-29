package fsutil

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestToken(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		tok := Token(12)
		if len(tok) != 12 {
			t.Fatalf("len = %d", len(tok))
		}
		for _, r := range tok {
			if !strings.ContainsRune("ABCDEFGHJKMNPQRSTVWXYZ23456789", r) {
				t.Fatalf("token %q has ambiguous character %q", tok, r)
			}
		}
		if seen[tok] {
			t.Fatalf("duplicate token %q", tok)
		}
		seen[tok] = true
	}
}

func TestRandomHex(t *testing.T) {
	a, b := RandomHex(16), RandomHex(16)
	if len(a) != 32 || a == b {
		t.Fatalf("RandomHex = %q / %q", a, b)
	}
}

func TestAtomicWriteAndLimit(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "file.txt")
	if err := AtomicWrite(path, []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != "hello\n" {
		t.Fatalf("write = %q err=%v", raw, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".codypaste-tmp") {
			t.Fatalf("temporary file left behind: %s", e.Name())
		}
	}
	if _, err := ReadFileLimit(path, 3); err == nil {
		t.Fatal("ReadFileLimit accepted an oversize file")
	}
	got, err := ReadFileLimit(path, 6)
	if err != nil || string(got) != "hello\n" {
		t.Fatalf("ReadFileLimit = %q err=%v", got, err)
	}
	if !Exists(path) || Exists(filepath.Join(dir, "missing")) {
		t.Fatal("Exists is wrong")
	}
	if DirSize(dir) != 6 {
		t.Fatalf("DirSize = %d", DirSize(dir))
	}
}

func TestWriteFileAtomicCreatesParent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "dir", "f.txt")
	if err := WriteFileAtomic(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}

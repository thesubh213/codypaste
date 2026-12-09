package syncfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTemp(t *testing.T, dir, name string, raw []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestFingerprintStable(t *testing.T) {
	a := Fingerprint("alpha\nbeta\n")
	b := Fingerprint("alpha\nbeta\n")
	if a != b || len(a) != 64 {
		t.Fatalf("fingerprint = %q / %q", a, b)
	}
	if Fingerprint("alpha\nbeta") == a {
		t.Fatal("a changed final newline must change the fingerprint")
	}
}

func TestDescribeUTF8AndUTF16(t *testing.T) {
	dir := t.TempDir()
	utf8 := writeTemp(t, dir, "a.ts", []byte("const x = 1;\r\nconst y = 2;\r\n"))
	d := Describe(utf8, "auto", "auto", 1<<20)
	if d.Error != "" {
		t.Fatalf("describe utf8: %v", d.Error)
	}
	if d.Encoding != "utf-8" || d.LineEnding != "crlf" || d.BOM || !d.FinalNewline {
		t.Fatalf("utf8 description = %+v", d)
	}
	if d.Lines != 2 || !d.Writable || d.SHA256 == "" {
		t.Fatalf("utf8 counters = %+v", d)
	}

	utf16 := writeTemp(t, dir, "b.py", encodeUTF16ForTest("print(1)\nprint(2)\n", "le", true))
	d16 := Describe(utf16, "auto", "auto", 1<<20)
	if d16.Error != "" {
		t.Fatalf("describe utf16: %v", d16.Error)
	}
	if d16.Encoding != "utf-16le" || d16.ByteOrder != "le" || !d16.BOM || !d16.UTF16BOM {
		t.Fatalf("utf16 description = %+v", d16)
	}
	if d16.LineEnding != "lf" || d16.Lines != 2 {
		t.Fatalf("utf16 endings = %+v", d16)
	}
}

func TestDescribeNamesBinary(t *testing.T) {
	dir := t.TempDir()
	png := writeTemp(t, dir, "x.png", []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0})
	d := Describe(png, "auto", "auto", 1<<20)
	if d.Binary != "PNG image" || d.Encoding != "binary" || d.Error == "" {
		t.Fatalf("binary description = %+v", d)
	}
	if !strings.Contains(d.Error, "PNG image") {
		t.Fatalf("binary error = %q", d.Error)
	}
}

func TestDescribeMissingAndOverLimit(t *testing.T) {
	dir := t.TempDir()
	missing := Describe(filepath.Join(dir, "nope.txt"), "auto", "auto", 16)
	if !missing.Missing || missing.Error == "" {
		t.Fatalf("missing description = %+v", missing)
	}
	big := writeTemp(t, dir, "big.txt", []byte(strings.Repeat("x", 64)))
	over := Describe(big, "auto", "auto", 16)
	if !over.OverLimit || over.Error == "" {
		t.Fatalf("over-limit description = %+v", over)
	}
}

func TestConvertRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := writeTemp(t, dir, "lesson.py", []byte("alpha\nbeta\ngamma\n"))
	textSHA := Fingerprint("alpha\nbeta\ngamma\n")

	res, err := Convert(ConvertOptions{Path: path, To: "utf-16le", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatalf("convert to utf-16le: %v", err)
	}
	if res.DestEncoding != "utf-16le" || !res.Changed || res.DestBytes != 36 {
		t.Fatalf("result = %+v", res)
	}
	after, _ := os.ReadFile(path)
	if !strings.HasPrefix(string(after), "\xff\xfe") {
		t.Fatal("utf-16le conversion did not write a BOM")
	}

	back, err := Convert(ConvertOptions{Path: path, To: "utf-8", BOM: "off", LineEndings: "crlf", MaxBytes: 1 << 20})
	if err != nil {
		t.Fatalf("convert to utf-8: %v", err)
	}
	if back.DestEncoding != "utf-8" || back.Source.Encoding != "utf-16le" {
		t.Fatalf("back result = %+v", back)
	}
	final, _ := os.ReadFile(path)
	if want := "alpha\r\nbeta\r\ngamma\r\n"; string(final) != want {
		t.Fatalf("final bytes = %q, want %q", final, want)
	}
	if Describe(path, "auto", "auto", 1<<20).SHA256 != textSHA {
		t.Fatal("text fingerprint changed across the round trip")
	}
}

func TestConvertDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("one\ntwo\n")
	path := writeTemp(t, dir, "dry.txt", raw)
	res, err := Convert(ConvertOptions{Path: path, To: "utf-16be", DryRun: true, MaxBytes: 1 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun || res.DestEncoding != "utf-16be" || res.DestBytes == 0 {
		t.Fatalf("dry result = %+v", res)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(raw) {
		t.Fatal("dry run changed the file")
	}
}

func TestConvertRefusesBinaryAndBadTarget(t *testing.T) {
	dir := t.TempDir()
	bin := writeTemp(t, dir, "x.zip", []byte("PK\x03\x04rest"))
	if _, err := Convert(ConvertOptions{Path: bin, To: "utf-8", MaxBytes: 1 << 20}); err == nil {
		t.Fatal("binary conversion must fail")
	}
	txt := writeTemp(t, dir, "x.txt", []byte("ok\n"))
	if _, err := Convert(ConvertOptions{Path: txt, To: "latin1", MaxBytes: 1 << 20}); err == nil {
		t.Fatal("unknown target must fail")
	}
	if _, err := Convert(ConvertOptions{Path: txt, To: "auto", MaxBytes: 1 << 20}); err == nil {
		t.Fatal("auto target must fail")
	}
}

func TestConvertWritesToSeparateDest(t *testing.T) {
	dir := t.TempDir()
	src := writeTemp(t, dir, "src.txt", []byte("keep\n"))
	dest := filepath.Join(dir, "out.txt")
	if _, err := Convert(ConvertOptions{Path: src, Dest: dest, To: "utf-16le", MaxBytes: 1 << 20}); err != nil {
		t.Fatal(err)
	}
	original, _ := os.ReadFile(src)
	if string(original) != "keep\n" {
		t.Fatal("the source file must not change when --out is used")
	}
	converted, _ := os.ReadFile(dest)
	if !strings.HasPrefix(string(converted), "\xff\xfe") {
		t.Fatal("dest is not utf-16le")
	}
}

func TestLooksBinary(t *testing.T) {
	if LooksBinary([]byte("plain text\n")) {
		t.Fatal("text is not binary")
	}
	if !LooksBinary([]byte("a\x00b")) {
		t.Fatal("NUL bytes are binary")
	}
	if !LooksBinary([]byte("PK\x03\x04")) {
		t.Fatal("a ZIP header is binary")
	}
	if LooksBinary(encodeUTF16ForTest("hello", "le", true)) {
		t.Fatal("UTF-16 text is not binary")
	}
}

func TestDetectLineEndings(t *testing.T) {
	cases := map[string]string{
		"a\nb\n":     "lf",
		"a\r\nb\r\n": "crlf",
		"a\r\nb\n":   "mixed",
		"":           "lf",
	}
	for text, want := range cases {
		if got := DetectLineEndings(text); got != want {
			t.Fatalf("DetectLineEndings(%q) = %q, want %q", text, got, want)
		}
	}
}

// EncodeForFile is what `restore` uses when no live bridge exists: it must
// produce bytes in the target file's own encoding, not canonical UTF-8.
func TestEncodeForFilePreservesEncoding(t *testing.T) {
	dir := t.TempDir()
	writes := []struct {
		name string
		raw  []byte
		want []byte
	}{
		{"utf8-lf.txt", []byte("a\nb\n"), []byte("x\ny\n")},
		{"utf8-bom.txt", append([]byte{0xEF, 0xBB, 0xBF}, "a\nb\n"...), append([]byte{0xEF, 0xBB, 0xBF}, "x\ny\n"...)},
		{"crlf.txt", []byte("a\r\nb\r\n"), []byte("x\r\ny\r\n")},
		{"utf16le.txt", encodeUTF16ForTest("a\nb\n", "le", true), encodeUTF16ForTest("x\ny\n", "le", true)},
	}
	for _, tc := range writes {
		path := filepath.Join(dir, tc.name)
		if err := os.WriteFile(path, tc.raw, 0o644); err != nil {
			t.Fatal(err)
		}
		got := EncodeForFile(path, "x\ny\n", "auto", "auto", 1<<20)
		if string(got) != string(tc.want) {
			t.Fatalf("%s: got %x, want %x", tc.name, got, tc.want)
		}
	}
	// A missing target gets plain UTF-8.
	if got := EncodeForFile(filepath.Join(dir, "absent.txt"), "x\n", "auto", "auto", 1<<20); string(got) != "x\n" {
		t.Fatalf("missing file encoding = %q", got)
	}
}

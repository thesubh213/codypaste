package syncfile

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/thesubh213/codypaste/cli/internal/exitcode"
)

func encodeUTF16ForTest(text, order string, bom bool) []byte {
	var bo binary.ByteOrder = binary.LittleEndian
	if order == "be" {
		bo = binary.BigEndian
	}
	var out []byte
	if bom {
		if order == "be" {
			out = append(out, 0xFE, 0xFF)
		} else {
			out = append(out, 0xFF, 0xFE)
		}
	}
	var pair [2]byte
	for _, unit := range utf16.Encode([]rune(text)) {
		bo.PutUint16(pair[:], unit)
		out = append(out, pair[0], pair[1])
	}
	return out
}

func decodeUTF16ForTest(raw []byte, order string) string {
	body := raw
	if bytes.HasPrefix(body, []byte{0xFF, 0xFE}) || bytes.HasPrefix(body, []byte{0xFE, 0xFF}) {
		body = body[2:]
	}
	var bo binary.ByteOrder = binary.LittleEndian
	if order == "be" {
		bo = binary.BigEndian
	}
	units := make([]uint16, len(body)/2)
	for i := range units {
		units[i] = bo.Uint16(body[i*2:])
	}
	return string(utf16.Decode(units))
}

func TestUTF16RoundTrip(t *testing.T) {
	cases := []struct {
		name  string
		order string
		bom   bool
		text  string
		want  string
	}{
		{"le-bom", "le", true, "hello\nworld\n", "hello\nworld\n"},
		{"be-bom", "be", true, "hello\nworld\n", "hello\nworld\n"},
		{"le-crlf", "le", true, "one\r\ntwo\r\n", "one\ntwo\n"},
		{"be-emoji", "be", true, "a 🎉 b\n", "a 🎉 b\n"},
		{"le-no-bom", "le", false, "plain ascii\n", "plain ascii\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := encodeUTF16ForTest(tc.text, tc.order, tc.bom)
			text, enc, err := Inspect(raw, "auto", "auto", 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			if text != tc.want {
				t.Fatalf("text = %q, want %q", text, tc.want)
			}
			if enc.UTF16 != tc.order {
				t.Fatalf("endianness = %q, want %q", enc.UTF16, tc.order)
			}
			if enc.UTF16BOM != tc.bom {
				t.Fatalf("BOM = %v, want %v", enc.UTF16BOM, tc.bom)
			}
			if got := Encode(text, enc); !bytes.Equal(got, raw) {
				t.Fatalf("round trip bytes differ: %x != %x", got, raw)
			}
		})
	}
}

func TestUTF16RemoteEditPreservesEncoding(t *testing.T) {
	dir := tempDir(t)
	path := filepath.Join(dir, "u16.txt")
	raw := encodeUTF16ForTest("one\r\ntwo\r\n", "le", true)
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	b := New(Options{Path: path})
	if err := b.Open(); err != nil {
		t.Fatal(err)
	}
	if got := b.Doc().Text(); got != "one\ntwo\n" {
		t.Fatalf("canonical text = %q", got)
	}
	peer := clone(t, b.Doc())
	update, err := peer.ApplyDiff("one\ntwo\n", "one\nTWO 🎉\n")
	if err != nil {
		t.Fatal(err)
	}
	if err := b.ApplyRemote(update); err != nil {
		t.Fatal(err)
	}
	written, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(written, []byte{0xFF, 0xFE}) {
		t.Fatalf("UTF-16 LE BOM lost: %x", written)
	}
	if got := decodeUTF16ForTest(written, "le"); got != "one\r\nTWO 🎉\r\n" {
		t.Fatalf("written text = %q", got)
	}
	b.Close()
}

func TestUTF16ForcedEncoding(t *testing.T) {
	raw := encodeUTF16ForTest("abc\n", "be", false)
	text, enc, err := Inspect(raw, "auto", "utf-16be", 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if text != "abc\n" || enc.UTF16 != "be" || enc.UTF16BOM {
		t.Fatalf("forced BE = %q %+v", text, enc)
	}

	if _, _, err := Inspect(raw, "auto", "utf-8", 1<<20); err == nil {
		t.Fatal("UTF-16 file accepted as utf-8")
	}

	le := encodeUTF16ForTest("abc\n", "le", true)
	if _, _, err := Inspect(le, "auto", "utf-16be", 1<<20); err == nil {
		t.Fatal("LE BOM accepted as utf-16be")
	}
	if _, _, err := Inspect([]byte("abc\n"), "auto", "bogus", 1<<20); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("unsupported encoding code = %d", exitcode.CodeOf(err))
	}
}

func TestBOMLessUTF16DetectionRequiresASCII(t *testing.T) {
	le := encodeUTF16ForTest("codypaste\n", "le", false)
	if _, _, err := Inspect(le, "auto", "auto", 1<<20); err != nil {
		t.Fatalf("BOM-less LE was not detected: %v", err)
	}
	be := encodeUTF16ForTest("codypaste\n", "be", false)
	if got, enc, err := Inspect(be, "auto", "auto", 1<<20); err != nil || enc.UTF16 != "be" || got != "codypaste\n" {
		t.Fatalf("BOM-less BE = %q %+v %v", got, enc, err)
	}

	// A binary blob with NULs must never be mistaken for text.
	binaryBlob := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1A, '\n', 0, 0, 0, 13}
	_, _, err := Inspect(binaryBlob, "auto", "auto", 1<<20)
	if exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("PNG code = %d", exitcode.CodeOf(err))
	}
	if !strings.Contains(err.Error(), "PNG image") {
		t.Fatalf("PNG error did not name the format: %v", err)
	}
}

func TestUTF16ExpandedSizeLimit(t *testing.T) {
	raw := encodeUTF16ForTest("hello\n", "le", true)
	if _, _, err := Inspect(raw, "auto", "auto", 4); exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("expanded text over limit code = %d", exitcode.CodeOf(err))
	}
}

// BOM-less UTF-16 in a non-Latin script is not "ASCII-heavy", so automatic
// detection cannot claim it. The refusal must still name UTF-16 and point at
// --encoding instead of calling the file binary, and forcing the encoding must
// decode it.
func TestBOMLessUTF16NonASCIIIsActionable(t *testing.T) {
	raw := encodeUTF16ForTest("你好世界\nこんにちは\n", "le", false)
	if detectBOMLessUTF16(raw) != "" {
		t.Skip("the sample is ASCII-heavy enough for automatic detection")
	}
	_, _, err := Inspect(raw, "auto", "auto", 1<<20)
	if exitcode.CodeOf(err) != exitcode.Constraint {
		t.Fatalf("code = %d (%v)", exitcode.CodeOf(err), err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "UTF-16") || !strings.Contains(msg, "--encoding") {
		t.Fatalf("refusal is not actionable: %v", err)
	}
	if strings.Contains(msg, "binary)") && !strings.Contains(msg, "UTF-16") {
		t.Fatalf("the file was mislabeled as plain binary: %v", err)
	}
	text, enc, ferr := Inspect(raw, "auto", "utf-16le", 1<<20)
	if ferr != nil {
		t.Fatalf("forced utf-16le: %v", ferr)
	}
	if enc.UTF16 != "le" || text != "你好世界\nこんにちは\n" {
		t.Fatalf("forced decode = %q %+v", text, enc)
	}
}

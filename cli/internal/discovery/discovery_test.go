package discovery

import (
	"bytes"
	"context"
	"encoding/binary"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAppendAndParseName(t *testing.T) {
	var b bytes.Buffer
	appendName(&b, "abcd12._codypaste._tcp.local.")
	msg := append(make([]byte, 12), b.Bytes()...)
	name, next, err := parseName(msg, 12)
	if err != nil {
		t.Fatal(err)
	}
	if name != "abcd12._codypaste._tcp.local." {
		t.Fatalf("name = %q", name)
	}
	if next != len(msg) {
		t.Fatalf("next = %d, want %d", next, len(msg))
	}
}

func TestParseCompressedName(t *testing.T) {
	// Offset 12: "local." ; offset 20: "_codypaste" + pointer to 12.
	var b bytes.Buffer
	appendName(&b, "local.")
	msg := append(make([]byte, 12), b.Bytes()...)
	offset := len(msg)
	msg = append(msg, 10)
	msg = append(msg, []byte("_codypaste")...)
	msg = append(msg, 0xC0, 12)
	name, _, err := parseName(msg, offset)
	if err != nil {
		t.Fatal(err)
	}
	if name != "_codypaste.local." {
		t.Fatalf("name = %q", name)
	}
}

func TestAnnouncementRoundTrip(t *testing.T) {
	txt := []string{"code=K7M2QX", "name=lab", "mode=offline", "file=lesson.py", "lang=python", "pin=1", "url=http://192.168.1.42:7331", "ver=1.0.0"}
	packet := buildAnnouncement(
		"k7m2qx."+ServiceType, ServiceType, "host1.local.",
		7331, 120, txt, []net.IP{net.IPv4(192, 168, 1, 42)},
	)
	pkt, err := parsePacket(packet)
	if err != nil {
		t.Fatal(err)
	}
	if pkt.Flags&dnsFlagResponse == 0 {
		t.Fatal("response flag missing")
	}
	var srv *dnsRecord
	var fields []string
	addrs := map[string]net.IP{}
	ptrOK := false
	for i := range pkt.Records {
		rec := pkt.Records[i]
		switch rec.Type {
		case dnsTypePTR:
			if strings.EqualFold(rec.Target, "k7m2qx."+ServiceType) {
				ptrOK = true
			}
		case dnsTypeSRV:
			srv = &pkt.Records[i]
		case dnsTypeTXT:
			fields = append(fields, rec.TXT...)
		case dnsTypeA:
			addrs[strings.ToLower(strings.TrimSuffix(rec.Name, "."))] = rec.IP
		}
	}
	if !ptrOK || srv == nil || len(fields) == 0 {
		t.Fatalf("incomplete packet: ptr=%v srv=%v txt=%v", ptrOK, srv, fields)
	}
	svc := serviceFromRecords("k7m2qx."+ServiceType, srv, fields, addrs)
	if svc.ShortID != "k7m2qx" {
		t.Fatalf("shortID = %q", svc.ShortID)
	}
	if svc.Port != 7331 || !svc.PinRequired || svc.File != "lesson.py" {
		t.Fatalf("service = %+v", svc)
	}
	if svc.Host != "192.168.1.42" {
		t.Fatalf("host = %q", svc.Host)
	}
	if svc.URL != "http://192.168.1.42:7331" {
		t.Fatalf("url = %q", svc.URL)
	}
}

func TestQueryPacket(t *testing.T) {
	packet := buildQuery(ServiceType, dnsTypePTR)
	pkt, err := parsePacket(packet)
	if err != nil {
		t.Fatal(err)
	}
	if len(pkt.Questions) != 1 {
		t.Fatalf("questions = %d", len(pkt.Questions))
	}
	if !strings.EqualFold(pkt.Questions[0].Name, ServiceType) {
		t.Fatalf("qname = %q", pkt.Questions[0].Name)
	}
	if binary.BigEndian.Uint16(packet[4:6]) != 1 {
		t.Fatal("QDCOUNT is not 1")
	}
}

func TestParseMalformed(t *testing.T) {
	if _, err := parsePacket([]byte{1, 2, 3}); err == nil {
		t.Fatal("expected an error for a short packet")
	}
	// A name pointer to itself must terminate with an error, not loop.
	msg := make([]byte, 12+2)
	msg[4], msg[5] = 1, 0 // one question
	msg[12], msg[13] = 0xC0, 12
	if _, err := parsePacket(msg); err == nil {
		t.Fatal("expected an error for a self-referencing name")
	}
}

func TestIndexLifecycle(t *testing.T) {
	dir := t.TempDir()
	ix := NewIndex(dir)
	if err := ix.Put(Record{
		ShortID: "k7m2qx", Name: "lab", URL: "http://192.168.1.42:7331",
		Mode: "offline", File: "lesson.py", PinRequired: true,
	}); err != nil {
		t.Fatal(err)
	}
	rec, ok := ix.Lookup("K7-M2QX")
	if !ok {
		t.Fatal("lookup failed")
	}
	if rec.URL != "http://192.168.1.42:7331" || !rec.PinRequired {
		t.Fatalf("record = %+v", rec)
	}
	list := ix.List()
	if len(list) != 1 {
		t.Fatalf("list = %d", len(list))
	}
	if err := ix.Put(Record{ShortID: "not a code!"}); err == nil {
		t.Fatal("expected an error for an invalid code")
	}
	if err := ix.Remove("k7m2qx"); err != nil {
		t.Fatal(err)
	}
	if _, ok := ix.Lookup("k7m2qx"); ok {
		t.Fatal("record was not removed")
	}
}

func TestIndexPrunesExpired(t *testing.T) {
	dir := t.TempDir()
	ix := NewIndex(dir)
	if err := os.MkdirAll(ix.Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"shortId":"EXPR12","url":"http://x","updatedAt":"2020-01-01T00:00:00Z","expiresAt":"2020-01-01T00:00:00Z"}`)
	if err := os.WriteFile(filepath.Join(ix.Dir, "EXPR12.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := ix.List(); len(got) != 0 {
		t.Fatalf("expired record was not pruned: %+v", got)
	}
}

func TestMergePrefersNetwork(t *testing.T) {
	local := []Record{{ShortID: "AAAA22", Name: "local-name", URL: "http://127.0.0.1:1", Mode: "offline"}}
	network := []Service{{ShortID: "AAAA22", Name: "net-name", URL: "http://10.0.0.2:7331", Source: SourceMDNS}}
	merged := Merge(local, network)
	if len(merged) != 1 {
		t.Fatalf("merged = %d", len(merged))
	}
	if merged[0].URL != "http://10.0.0.2:7331" || merged[0].Name != "net-name" {
		t.Fatalf("merged = %+v", merged[0])
	}
}

func TestProbeableURL(t *testing.T) {
	cases := map[string]bool{
		"http://192.168.1.5:7331":     true,
		"http://10.0.0.4:7331/":       true,
		"http://172.16.3.2":           true,
		"https://127.0.0.1:7331":      true,
		"http://localhost:7331":       true,
		"http://codypaste.local:7331": true,
		"http://169.254.1.2:7331":     true,
		"http://169.254.169.254":      false,
		"http://8.8.8.8":              false,
		"https://example.com":         false,
		"file:///etc/passwd":          false,
		"ftp://192.168.1.2":           false,
		"":                            false,
	}
	for raw, want := range cases {
		if got := ProbeableURL(raw); got != want {
			t.Errorf("ProbeableURL(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestHostLabel(t *testing.T) {
	label := hostLabel()
	if label == "" || strings.ContainsAny(label, "._") {
		t.Fatalf("label = %q", label)
	}
}

// TestAdvertiseBrowse is an integration check of the real multicast path. It
// skips when the environment blocks multicast (common in CI and containers).
func TestAdvertiseBrowse(t *testing.T) {
	adv, err := Advertise(Service{
		ShortID:  "TEST22",
		Name:     "discovery-test",
		Port:     7331,
		URL:      "http://192.0.2.10:7331",
		Mode:     "offline",
		File:     "test.py",
		Language: "python",
		Version:  "test",
	})
	if err != nil {
		t.Skipf("multicast unavailable: %v", err)
	}
	defer adv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	svc, ok := Resolve(ctx, "TEST-22", 2*time.Second)
	if !ok {
		t.Skip("no advertisement observed; multicast is likely blocked here")
	}
	if svc.ShortID != "TEST22" || svc.Port != 7331 || svc.File != "test.py" {
		t.Fatalf("resolved = %+v", svc)
	}
}

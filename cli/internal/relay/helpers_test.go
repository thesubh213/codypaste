package relay

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestResolveListen(t *testing.T) {
	if bind, urls, err := ResolveListen("localhost", false); err != nil || bind != "127.0.0.1" || len(urls) != 1 {
		t.Fatalf("localhost -> %q %v %v", bind, urls, err)
	}
	if _, _, err := ResolveListen("0.0.0.0", false); err == nil {
		t.Fatal("public bind accepted without the override")
	}
	if bind, urls, err := ResolveListen("0.0.0.0", true); err != nil || bind != "0.0.0.0" || len(urls) == 0 {
		t.Fatalf("0.0.0.0 override -> %q %v %v", bind, urls, err)
	}
	if bind, _, err := ResolveListen("10.1.2.3", false); err != nil || bind != "10.1.2.3" {
		t.Fatalf("private IP -> %q %v", bind, err)
	}
	if _, _, err := ResolveListen("8.8.8.8", false); err == nil {
		t.Fatal("public IP accepted without the override")
	}
	if bind, _, err := ResolveListen("10.0.0.0/8", false); err != nil || bind != "10.0.0.0" {
		t.Fatalf("CIDR -> %q %v", bind, err)
	}
	if _, _, err := ResolveListen("10.0.0.0/not-a-cidr", false); err == nil {
		t.Fatal("invalid CIDR accepted")
	}
	if _, _, err := ResolveListen("definitely-not-a-real-host.invalid", false); err == nil {
		t.Fatal("unresolvable host accepted")
	}
	if bind, _, err := ResolveListen("", false); err != nil || bind == "" {
		t.Fatalf("default bind -> %q %v", bind, err)
	}
}

func TestLineAt(t *testing.T) {
	text := "one\ntwo\nthree\n"
	cases := map[int]int{
		0:  0,
		1:  1,
		3:  1,
		4:  2,
		7:  2,
		8:  3,
		9:  3,
		13: 3,
		14: 4,
		15: 4,
	}
	for units, want := range cases {
		if got := lineAt(text, units); got != want {
			t.Fatalf("lineAt(%d) = %d, want %d", units, got, want)
		}
	}
	if got := lineAt("a😀b\nc", 5); got != 2 {
		t.Fatalf("emoji lineAt = %d", got)
	}
}

func TestSelfSigned(t *testing.T) {
	_, idKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	mat, err := SelfSigned([]string{"127.0.0.1", "relay.test"}, idKey)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(mat.Fingerprint, "sha256:") || len(mat.PEM) == 0 {
		t.Fatalf("material = %+v", mat)
	}
	cert, err := x509.ParseCertificate(mat.Certificate.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	foundIP := false
	for _, ip := range cert.IPAddresses {
		if ip.String() == "127.0.0.1" {
			foundIP = true
		}
	}
	if !foundIP {
		t.Fatalf("certificate SANs = %v", cert.IPAddresses)
	}
	if !strings.Contains(strings.Join(cert.DNSNames, ","), "relay.test") {
		t.Fatalf("DNS SANs = %v", cert.DNSNames)
	}
	// The certificate must carry the identity key so the pinned fingerprint
	// covers the transport.
	certPub, ok := cert.PublicKey.(ed25519.PublicKey)
	if !ok || string(certPub) != string(idKey.Public().(ed25519.PublicKey)) {
		t.Fatal("certificate is not keyed by the identity key")
	}
}

func TestPINHash(t *testing.T) {
	h := HashPIN("4821")
	if !strings.HasPrefix(h, "sha256:") || !PINMatches("4821", h) {
		t.Fatalf("hash = %q", h)
	}
	if PINMatches("0000", h) {
		t.Fatal("wrong PIN matched")
	}
	if !PINMatches("anything", "") {
		t.Fatal("an empty claim must accept any PIN (no pin configured)")
	}
}

func TestConfigurationValidation(t *testing.T) {
	cases := []Config{
		{},
		{SessionID: "S1"},
		{SessionID: "S1", Docs: []DocConfig{{ID: "d1"}, {ID: "d1"}}},
		{SessionID: "S1", Docs: []DocConfig{{ID: "d1"}}, TTL: 9 * time.Hour, Bind: "127.0.0.1"},
		{SessionID: "S1", Docs: []DocConfig{{ID: "d1"}}, MaxPeers: 51, Bind: "127.0.0.1"},
		{SessionID: "S1", Docs: []DocConfig{{ID: "d1"}}, Mode: "wat", Bind: "127.0.0.1"},
		{SessionID: "S1", Docs: []DocConfig{{ID: "d1"}}, Mode: ModeOffline, Bind: "0.0.0.0"},
	}
	for i, cfg := range cases {
		if _, err := New(cfg); err == nil {
			t.Fatalf("case %d should have been rejected: %+v", i, cfg)
		}
	}
}

func TestRelayHTTPBasics(t *testing.T) {
	srv, _ := startTestRelay(t, "4821", "hello\n")
	client := &http.Client{Timeout: 5 * time.Second}

	resp, err := client.Get(srv.URL() + "/relay-info")
	if err != nil {
		t.Fatal(err)
	}
	var info Info
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if info.SessionID != "TESTRELAY01" || info.Mode != ModeOffline || !info.PinRequired {
		t.Fatalf("info = %+v", info)
	}
	// Unauthenticated callers get redacted metadata: no documents, sizes,
	// digests, or presence.
	if len(info.Docs) != 0 || !info.DocsHidden || info.Peers != 0 {
		t.Fatalf("unauthenticated relay-info must be redacted = %+v", info)
	}

	// The correct room PIN authorizes the full metadata.
	resp, err = client.Get(srv.URL() + "/relay-info?pin=4821")
	if err != nil {
		t.Fatal(err)
	}
	var authed Info
	if err := json.NewDecoder(resp.Body).Decode(&authed); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if authed.DocsHidden || len(authed.Docs) != 1 || authed.Docs[0].ID != "d1" || authed.Docs[0].Language != "text" {
		t.Fatalf("authorized docs = %+v", authed.Docs)
	}
	if len(srv.DocIDs()) != 1 || srv.PrimaryDoc() != "d1" {
		t.Fatalf("doc ids = %v primary=%q", srv.DocIDs(), srv.PrimaryDoc())
	}
	if members := srv.Members(""); len(members) != 1 || members[0].Kind != "host" {
		t.Fatalf("members = %+v", members)
	}

	resp, err = client.Get(srv.URL() + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || strings.Contains(string(body), "TESTRELAY01") {
		t.Fatalf("healthz must answer liveness without leaking the session id = %d %s", resp.StatusCode, body)
	}

	resp, err = client.Get(srv.URL() + "/")
	if err != nil {
		t.Fatal(err)
	}
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "CodyPaste") ||
		!strings.Contains(string(body), "Session code") || !strings.Contains(string(body), "Offline") {
		t.Fatalf("index = %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(string(body), info.ShortID) {
		t.Fatalf("index does not show the short code %q", info.ShortID)
	}
	qrResp, qerr := client.Get(srv.URL() + "/qr.png")
	if qerr != nil || qrResp.StatusCode != 200 {
		t.Fatalf("qr.png = %v %v", qrResp, qerr)
	}
	qrResp.Body.Close()

	for path, want := range map[string]int{
		"/j/UNKNOWN":        404,
		"/control/x":        404,
		"/sync?doc=missing": 404,
	} {
		resp, err := client.Get(srv.URL() + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("%s -> %d, want %d", path, resp.StatusCode, want)
		}
	}

	resp, err = client.Get(srv.URL() + "/pair")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET /pair = %d", resp.StatusCode)
	}
	resp, err = client.Post(srv.URL()+"/pair", "application/json", strings.NewReader("{bad"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("bad /pair JSON = %d", resp.StatusCode)
	}
}

func TestSpillLimitAndHasSpill(t *testing.T) {
	dir := t.TempDir()
	if HasSpill(dir, "key") {
		t.Fatal("empty dir has a spill")
	}
	s, err := OpenSpill(dir, "key")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append([]byte("data")); err != nil {
		t.Fatal(err)
	}
	if !HasSpill(dir, "key") {
		t.Fatal("spill not detected")
	}
	s.max = 8
	if err := s.Append([]byte("more than the limit")); err == nil {
		t.Fatal("spill limit was not enforced")
	}
	if nilSpill, err := OpenSpill("", "key"); err != nil || nilSpill != nil {
		t.Fatalf("OpenSpill(\"\") = %v %v", nilSpill, err)
	}
	if nilSpill, err := OpenSpill(dir, "key"); err != nil || nilSpill == nil {
		t.Fatal("reopen failed")
	}
}

func TestStopIsIdempotent(t *testing.T) {
	srv, _ := startTestRelay(t, "", "x")
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := srv.Stop(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-srv.Done():
	default:
		t.Fatal("Done did not close")
	}
}

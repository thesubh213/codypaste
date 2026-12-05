package relay

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/thesubh213/codypaste/cli/internal/shortid"
)

func TestJoinPageContent(t *testing.T) {
	srv, _ := startTestRelay(t, "4821", "hello\n")
	info := srv.Info()
	client := &http.Client{Timeout: 5 * time.Second}

	get := func(path string) (*http.Response, string) {
		t.Helper()
		resp, err := client.Get(srv.URL() + path)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp, string(body)
	}

	resp, body := get("/")
	if resp.StatusCode != 200 {
		t.Fatalf("GET / = %d", resp.StatusCode)
	}
	for _, want := range []string{
		shortid.Format(info.ShortID),
		"Session code",
		"codypaste join",
		"/qr.png",
		"relay-info",
		"firewall",
		"Text files only",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("join page missing %q", want)
		}
	}
	if strings.Contains(body, "--pin 4821") || strings.Contains(body, `value="4821"`) {
		t.Error("join page embeds the room PIN")
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "default-src 'none'") ||
		!strings.Contains(csp, "img-src 'self' data:") {
		t.Errorf("CSP = %q", csp)
	}
	if !strings.Contains(body, `src="/qr.png?v=`) {
		t.Error("join page does not load the same-origin QR image")
	}
	if resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Error("missing nosniff header")
	}

	_, hindi := get("/?lang=hi")
	for _, want := range []string{"सत्र कोड", "कमरे का पिन", "केवल टेक्स्ट फ़ाइलें"} {
		if !strings.Contains(hindi, want) {
			t.Errorf("Hindi join page missing %q", want)
		}
	}

	_, portuguese := get("/?lang=pt")
	for _, want := range []string{"Código da sessão", "Somente arquivos de texto"} {
		if !strings.Contains(portuguese, want) {
			t.Errorf("Portuguese join page missing %q", want)
		}
	}

	_, chinese := get("/?lang=zh")
	for _, want := range []string{"会话代码", "仅支持文本文件"} {
		if !strings.Contains(chinese, want) {
			t.Errorf("Chinese join page missing %q", want)
		}
	}

	if resp, _ := get("/j/" + info.ShortID); resp.StatusCode != 200 {
		t.Errorf("/j/<code> = %d", resp.StatusCode)
	}
	if resp, _ := get("/j/WRONG1"); resp.StatusCode != 404 {
		t.Errorf("/j/WRONG1 = %d, want 404", resp.StatusCode)
	}

	resp, png := get("/qr.png")
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("qr = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if len(png) < 8 || png[1] != 'P' || png[2] != 'N' || png[3] != 'G' {
		t.Fatalf("qr body does not look like PNG (%d bytes)", len(png))
	}

	if resp, _ := get("/favicon.svg"); resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "svg") {
		t.Errorf("favicon = %d %s", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}

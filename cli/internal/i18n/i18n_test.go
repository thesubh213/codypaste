package i18n

import (
	"strings"
	"testing"
)

func TestDetectFromEnv(t *testing.T) {
	t.Setenv("CODYPASTE_LANG", "hi-IN")
	if got := Detect(); got != "hi" {
		t.Fatalf("Detect = %q, want hi", got)
	}
	t.Setenv("CODYPASTE_LANG", "xx")
	t.Setenv("LANG", "de_DE.UTF-8")
	if got := Detect(); got != "de" {
		t.Fatalf("Detect fallback = %q, want de", got)
	}
}

func TestSetAndT(t *testing.T) {
	t.Cleanup(func() { _ = Set("en") })
	if err := Set("es-ES"); err != nil {
		t.Fatal(err)
	}
	if Current() != "es" {
		t.Fatalf("Current = %q", Current())
	}
	if got := T("web.heading"); got != "Únete a una sesión de código en vivo" {
		t.Fatalf("T(web.heading) = %q", got)
	}
	if got := T("banner.session", "ABC123"); got != "sesión ABC123" {
		t.Fatalf("formatted T = %q", got)
	}
}

func TestUnsupportedLanguage(t *testing.T) {
	if err := Set("klingon"); err == nil {
		t.Fatal("expected an error for an unsupported language")
	}
	if !strings.Contains(AvailableCodes(), "en") {
		t.Fatalf("AvailableCodes = %q", AvailableCodes())
	}
}

func TestFallbackToEnglish(t *testing.T) {
	t.Cleanup(func() { _ = Set("en") })
	_ = Set("fr")
	// web.pinInCommand only exists in English; French must still render it.
	if got := T("web.pinInCommand"); got == "" || got == "web.pinInCommand" {
		t.Fatalf("fallback failed: %q", got)
	}
	if got := T("no.such.key"); got != "no.such.key" {
		t.Fatalf("unknown key = %q", got)
	}
}

func TestPageStrings(t *testing.T) {
	en := PageStrings("en")
	if en["heading"] == "" || en["codeLabel"] == "" {
		t.Fatalf("missing English page strings: %v", en)
	}
	hi := PageStrings("hi")
	if hi["heading"] == en["heading"] {
		t.Fatal("Hindi page strings did not override English")
	}
	for key, val := range hi {
		if val == "" {
			t.Fatalf("empty value for %q", key)
		}
	}
	if PageStrings("nope")["heading"] == "" {
		t.Fatal("unknown language should fall back to English strings")
	}
	for key := range en {
		if strings.HasPrefix(key, "web.") {
			t.Fatalf("page key %q still has the web. prefix", key)
		}
	}
}

func TestEveryCatalogHasEveryWebKey(t *testing.T) {
	for key := range catalogs["en"] {
		if !strings.HasPrefix(key, "web.") {
			continue
		}
		for _, lang := range Supported {
			if _, ok := catalogs[lang.Code][key]; !ok {
				t.Errorf("%s is missing %q", lang.Code, key)
			}
		}
	}
}

func TestEveryCatalogIsCompleteEnough(t *testing.T) {
	required := []string{
		"web.heading", "web.codeLabel", "web.copy", "web.pinLabel", "web.unlock",
		"web.steps", "web.peers", "web.expires", "web.file", "web.language",
		"web.fileNote", "web.step1", "web.step2", "web.step3", "web.offline",
		"web.mode", "web.qr", "web.hostNote", "web.footer",
		"discover.title", "discover.hint", "banner.session", "banner.code",
	}
	for _, lang := range Supported {
		for _, key := range required {
			if TIn(lang.Code, key) == key {
				t.Errorf("%s is missing %q", lang.Code, key)
			}
		}
	}
}

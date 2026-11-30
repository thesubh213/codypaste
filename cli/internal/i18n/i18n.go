// Package i18n provides the CLI's small, dependency-free message catalog.
//
// Two surfaces share one catalog: terminal strings and the browser join page.
// Browser keys are prefixed "web." so the relay can serve exactly the strings
// the page needs in the language the visitor asked for.
package i18n

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
)

// Language describes one supported translation.
type Language struct {
	Code   string `json:"code"`
	Name   string `json:"name"`
	Native string `json:"native"`
}

// Supported lists the translations that ship in the binary. English is the
// fallback for every missing key.
var Supported = []Language{
	{Code: "en", Name: "English", Native: "English"},
	{Code: "es", Name: "Spanish", Native: "Español"},
	{Code: "fr", Name: "French", Native: "Français"},
	{Code: "de", Name: "German", Native: "Deutsch"},
	{Code: "hi", Name: "Hindi", Native: "हिन्दी"},
	{Code: "ja", Name: "Japanese", Native: "日本語"},
	{Code: "pt", Name: "Portuguese", Native: "Português"},
	{Code: "zh", Name: "Chinese", Native: "中文"},
}

var (
	mu      sync.RWMutex
	current = "en"
)

// Languages returns the supported translations sorted by code.
func Languages() []Language {
	out := append([]Language(nil), Supported...)
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// Current returns the active language code.
func Current() string {
	mu.RLock()
	defer mu.RUnlock()
	return current
}

// Canonical maps a BCP-47-ish tag to a supported primary subtag. It returns
// "" when the language is not shipped.
func Canonical(tag string) string {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return ""
	}
	tag = strings.ReplaceAll(tag, "_", "-")
	if i := strings.IndexAny(tag, "-."); i > 0 {
		tag = tag[:i]
	}
	for _, l := range Supported {
		if l.Code == tag {
			return tag
		}
	}
	return ""
}

// Set activates a language. It accepts a full tag ("hi-IN") or a bare code and
// reports an error for languages that are not shipped.
func Set(tag string) error {
	code := Canonical(tag)
	if code == "" {
		return fmt.Errorf("unsupported language %q (available: %s)", tag, AvailableCodes())
	}
	mu.Lock()
	current = code
	mu.Unlock()
	return nil
}

// AvailableCodes is a comma-separated list for error messages.
func AvailableCodes() string {
	codes := make([]string, 0, len(Supported))
	for _, l := range Supported {
		codes = append(codes, l.Code)
	}
	sort.Strings(codes)
	return strings.Join(codes, ", ")
}

// Detect returns the language from the environment, falling back to English.
// CODYPASTE_LANG wins so scripts can pin a language per invocation.
func Detect() string {
	for _, name := range []string{"CODYPASTE_LANG", "LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if code := Canonical(os.Getenv(name)); code != "" {
			return code
		}
	}
	return "en"
}

// DetectAndSet applies Detect() and never fails.
func DetectAndSet() string {
	code := Detect()
	_ = Set(code)
	return code
}

// T translates key in the active language, formatting with args. An unknown key
// or language returns the English string, then the key itself, so output never
// silently disappears.
func T(key string, args ...any) string {
	mu.RLock()
	code := current
	mu.RUnlock()
	return TIn(code, key, args...)
}

// TIn translates key for a specific language.
func TIn(code, key string, args ...any) string {
	msg := lookup(code, key)
	if msg == "" {
		msg = lookup("en", key)
	}
	if msg == "" {
		msg = key
	}
	if len(args) == 0 {
		return msg
	}
	return fmt.Sprintf(msg, args...)
}

// Has reports whether the active catalog defines key.
func Has(key string) bool {
	mu.RLock()
	code := current
	mu.RUnlock()
	return lookup(code, key) != "" || lookup("en", key) != ""
}

func lookup(code, key string) string {
	catalog, ok := catalogs[code]
	if !ok {
		return ""
	}
	return catalog[key]
}

// PageStrings returns every "web." string for code, with the prefix removed and
// English filling gaps. It is what the relay embeds into the join page.
func PageStrings(code string) map[string]string {
	if Canonical(code) == "" {
		code = "en"
	}
	out := map[string]string{}
	for key, val := range catalogs["en"] {
		if strings.HasPrefix(key, "web.") {
			out[strings.TrimPrefix(key, "web.")] = val
		}
	}
	for key, val := range catalogs[code] {
		if strings.HasPrefix(key, "web.") {
			out[strings.TrimPrefix(key, "web.")] = val
		}
	}
	return out
}

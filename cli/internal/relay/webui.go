package relay

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/thesubh213/codypaste/cli/internal/buildinfo"
	"github.com/thesubh213/codypaste/cli/internal/i18n"
	"github.com/thesubh213/codypaste/cli/internal/protocol"
	"github.com/thesubh213/codypaste/cli/internal/shortid"
	"rsc.io/qr"
)

// joinDoc is one document rendered on the join page.
type joinDoc struct {
	ID          string
	Name        string
	Language    string
	Bytes       int64
	Lines       int64
	SHA256      string
	SHA256Short string
	Encoding    string
	Peers       int
	DownloadURL string
	PreviewURL  string
	JoinCommand string
	SizeLabel   string
}

// joinPageData is everything the join page renders. Strings live in a map so
// the translation catalog and the template stay in sync without a second
// struct per language.
type joinPageData struct {
	Lang           string
	Languages      []i18n.Language
	T              map[string]string
	Unlocked       bool
	Session        string
	Code           string
	RawCode        string
	FileName       string
	DocLang        string
	Mode           string
	ModeLabel      string
	PinRequired    bool
	Peers          int
	MaxPeers       int
	Members        []protocol.Peer
	Docs           []joinDoc
	MultiFile      bool
	Fingerprint    string
	ExpiresISO     string
	ExpiresUnix    int64
	TLS            bool
	BaseURL        string
	HostPort       string
	PageURL        string
	JoinCommand    string
	URLCommand     string
	PairCommand    string
	InstallUnix    string
	InstallWindows string
	ReleaseURL     string
	RepoURL        string
	Version        string
	Port           int
	ChatEnabled    bool
}

var joinTemplate = template.Must(template.New("join").Parse(joinPageHTML))

// handleIndex serves the browser join page.
func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	s.renderJoinPage(w, r)
}

// handleJoinPage serves /j/<code>, validating the code so stale or mistyped
// links get a clear answer instead of a misleading page.
func (s *Server) handleJoinPage(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.URL.Path, "/j/")
	code := shortid.Normalize(strings.TrimSuffix(raw, "/"))
	if code == "" {
		http.Redirect(w, r, "/", http.StatusFound)
		return
	}
	if code != s.cfg.ShortID {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		lang := requestLanguage(r)
		tr := i18n.PageStrings(lang)
		fmt.Fprintf(w, `<!doctype html><html lang="%s"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title>
<style>
:root{color-scheme:dark;--bg:#14120d;--panel:#1a1813;--text:#f2eee5;--muted:#b4ab9a;--line:rgba(242,238,229,.16);--accent:#ff8a5c;--accent-strong:#ff8a5c}
@media (prefers-color-scheme:light){:root{color-scheme:light;--bg:#f2eee5;--panel:#f7f3ea;--text:#16140f;--muted:#625c50;--line:rgba(20,19,15,.14);--accent:#b7370a;--accent-strong:#b7370a}}
*{box-sizing:border-box}
body{font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,Arial,sans-serif;background:radial-gradient(900px 500px at 20%% -10%%,rgba(255,77,0,.08),transparent 60%%),var(--bg);color:var(--text);max-width:34rem;margin:16vh auto;padding:0 1.5rem}
.card{border:1px solid var(--line);background:var(--panel);border-radius:4px;padding:26px;box-shadow:6px 6px 0 rgba(20,19,15,.10)}
h1{font-family:Georgia,"Times New Roman",serif;font-weight:400;font-size:clamp(28px,5vw,40px);line-height:1.05;letter-spacing:-.02em;margin:0 0 10px}
p{color:var(--muted);margin:0 0 14px}
code{background:var(--panel);border:1px solid var(--line);padding:.15rem .4rem;border-radius:3px;color:var(--text)}
a{color:var(--accent-strong);text-decoration:none}a:hover{text-decoration:underline}
</style></head><body><div class="card">
<h1>%s</h1><p>%s</p><p><a href="/">%s</a></p></div></body></html>`,
			lang, template.HTMLEscapeString(tr["title"]), template.HTMLEscapeString(tr["ended"]),
			template.HTMLEscapeString(tr["codeLabel"]+": "+shortid.Format(s.cfg.ShortID)), template.HTMLEscapeString(tr["heading"]))
		return
	}
	s.renderJoinPage(w, r)
}

func (s *Server) renderJoinPage(w http.ResponseWriter, r *http.Request) {
	lang := requestLanguage(r)
	data := s.joinPageData(lang, r)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
	if err := joinTemplate.Execute(w, data); err != nil {
		// Headers are already sent; nothing useful can replace the response.
		return
	}
}

// handleQR renders the join page URL as a PNG for the page itself.
func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	code, err := qr.Encode(s.pageURL(), qr.M)
	if err != nil {
		http.Error(w, "cannot render QR", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(code.PNG())
}

// handleFavicon serves an inline SVG mark.
func (s *Server) handleFavicon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	_, _ = w.Write([]byte(faviconSVG))
}

func (s *Server) pageURL() string {
	base := strings.TrimSuffix(s.URL(), "/")
	if base == "" {
		base = "http://127.0.0.1"
	}
	return base + "/j/" + s.cfg.ShortID
}

func (s *Server) joinPageData(lang string, r *http.Request) joinPageData {
	tr := i18n.PageStrings(lang)
	unlocked := s.requestAuthorized(r)
	info := s.Info()
	if !unlocked {
		// Content-derived metadata never renders for an unauthenticated page
		// view; the panels show their locked notices instead.
		info.Docs = nil
		info.Peers = 0
	}
	base := strings.TrimSuffix(s.URL(), "/")
	hostPort := ""
	if u, err := url.Parse(base); err == nil {
		hostPort = u.Host
	}
	code := shortid.Format(s.cfg.ShortID)
	pinRequired := s.cfg.Pin != ""
	pinArg := ""
	if pinRequired {
		pinArg = " --pin <PIN>"
	}
	pairPin := ""
	if pinRequired {
		pairPin = " --code <PIN>"
	}
	tr["hostNote"] = strings.ReplaceAll(tr["hostNote"], "{port}", fmt.Sprint(s.port))
	modeLabel := tr["cloud"]
	if s.cfg.Mode == ModeOffline {
		modeLabel = tr["offline"]
	}

	docs := make([]joinDoc, 0, len(info.Docs))
	for _, d := range info.Docs {
		name := d.Name
		if name == "" {
			name = d.ID
		}
		fileArg := " --file " + quoteArg(name)
		docArg := ""
		if len(info.Docs) > 1 {
			docArg = " --session " + d.ID
		}
		jd := joinDoc{
			ID:          d.ID,
			Name:        name,
			Language:    d.Language,
			Bytes:       d.Bytes,
			Lines:       d.Lines,
			SHA256:      d.SHA256,
			SHA256Short: shortFingerprint(d.SHA256),
			Encoding:    d.Encoding,
			Peers:       d.Peers,
			DownloadURL: "/download?doc=" + url.QueryEscape(d.ID),
			PreviewURL:  "/preview?lines=20&doc=" + url.QueryEscape(d.ID),
			JoinCommand: "codypaste join " + code + pinArg + fileArg + docArg,
			SizeLabel:   humanBytes(d.Bytes),
		}
		if d.Language == "" {
			jd.Language = "text"
		}
		docs = append(docs, jd)
	}
	primary := joinDoc{}
	if len(docs) > 0 {
		primary = docs[0]
	}
	fileArg := ""
	if primary.Name != "" {
		fileArg = " --file " + quoteArg(primary.Name)
	}
	page := s.pageURL()
	chatEnabled := s.cfg.Mode == ModeOffline || s.cfg.Pin == ""
	_ = chatEnabled
	return joinPageData{
		Lang:           lang,
		Languages:      i18n.Languages(),
		T:              tr,
		Unlocked:       unlocked,
		Session:        s.cfg.SessionName,
		Code:           code,
		RawCode:        s.cfg.ShortID,
		FileName:       primary.Name,
		DocLang:        firstNonEmptyString(primary.Language, "text"),
		Mode:           string(s.cfg.Mode),
		ModeLabel:      modeLabel,
		PinRequired:    pinRequired,
		Peers:          info.Peers,
		MaxPeers:       info.MaxPeers,
		Members:        s.Members(""),
		Docs:           docs,
		MultiFile:      len(docs) > 1,
		ExpiresISO:     info.ExpiresAt,
		ExpiresUnix:    s.expires.Unix(),
		TLS:            s.cfg.TLS,
		Fingerprint:    info.Fingerprint,
		BaseURL:        base,
		HostPort:       hostPort,
		PageURL:        page,
		JoinCommand:    "codypaste join " + code + pinArg + fileArg,
		URLCommand:     "codypaste join " + base + pinArg + fileArg,
		PairCommand:    "codypaste device add " + deviceLabel(s.cfg.HostName) + " --host " + hostPort + pairPin,
		InstallUnix:    buildinfo.InstallUnix,
		InstallWindows: buildinfo.InstallWindows,
		ReleaseURL:     buildinfo.ReleaseURL,
		RepoURL:        buildinfo.RepoURL,
		Version:        buildinfo.Version,
		Port:           s.port,
	}
}

// shortFingerprint abbreviates a SHA-256 for display while keeping a prefix
// that is long enough to compare between peers.
func shortFingerprint(full string) string {
	if len(full) <= 12 {
		return full
	}
	return full[:12]
}

// humanBytes formats a byte count for the page.
func humanBytes(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%dB", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f kB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	}
}

func requestLanguage(r *http.Request) string {
	if v := r.URL.Query().Get("lang"); v != "" {
		if c := i18n.Canonical(v); c != "" {
			return c
		}
	}
	for _, part := range strings.Split(r.Header.Get("Accept-Language"), ",") {
		tag := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if c := i18n.Canonical(tag); c != "" {
			return c
		}
	}
	return "en"
}

// quoteArg makes a filename safe to paste into a double-quoted shell argument.
func quoteArg(s string) string {
	if s == "" {
		return s
	}
	if !strings.ContainsAny(s, " \"'$`\\") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "$", `\$`)
	s = strings.ReplaceAll(s, "`", "\\`")
	return `"` + s + `"`
}

func deviceLabel(host string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(host) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		}
	}
	label := strings.Trim(b.String(), "-")
	if label == "" || len(label) > 32 {
		return "host"
	}
	return label
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="12" fill="#FF4D00"/><path d="M22 12H12V52H22" fill="none" stroke="#16140F" stroke-width="6" stroke-linejoin="miter"/><path d="M42 12H52V52H42" fill="none" stroke="#16140F" stroke-width="6" stroke-linejoin="miter"/><rect x="25.5" y="25.5" width="13" height="13" fill="#F2EEE5"/></svg>`

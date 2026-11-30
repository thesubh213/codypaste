package relay

import (
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"strings"

	"github.com/codypaste/cli/internal/buildinfo"
	"github.com/codypaste/cli/internal/i18n"
	"github.com/codypaste/cli/internal/shortid"
	"rsc.io/qr"
)

// joinPageData is everything the join page renders. Strings live in a map so
// the translation catalog and the template stay in sync without a second
// struct per language.
type joinPageData struct {
	Lang           string
	Languages      []i18n.Language
	T              map[string]string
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
	ExpiresISO     string
	ExpiresUnix    int64
	TLS            bool
	Fingerprint    string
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
<style>body{font:15px/1.6 system-ui,sans-serif;background:#0b0d10;color:#e9eef7;max-width:34rem;margin:18vh auto;padding:0 1.5rem}a{color:#8ab4ff}
code{background:#1a2130;padding:.15rem .4rem;border-radius:6px}</style></head><body>
<h1>%s</h1><p>%s</p><p><a href="/">%s</a></p></body></html>`,
			lang, template.HTMLEscapeString(tr["title"]), template.HTMLEscapeString(tr["ended"]),
			template.HTMLEscapeString(tr["codeLabel"]+": "+shortid.Format(s.cfg.ShortID)), template.HTMLEscapeString(tr["heading"]))
		return
	}
	s.renderJoinPage(w, r)
}

func (s *Server) renderJoinPage(w http.ResponseWriter, r *http.Request) {
	lang := requestLanguage(r)
	data := s.joinPageData(lang)
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy",
		"default-src 'none'; style-src 'unsafe-inline'; script-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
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

func (s *Server) joinPageData(lang string) joinPageData {
	tr := i18n.PageStrings(lang)
	name, docLang := s.primaryDocMeta()
	if docLang == "" {
		docLang = "text"
	}
	info := s.Info()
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
	fileArg := ""
	if name != "" {
		fileArg = " --file " + quoteArg(name)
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
	page := s.pageURL()
	return joinPageData{
		Lang:           lang,
		Languages:      i18n.Languages(),
		T:              tr,
		Session:        s.cfg.SessionName,
		Code:           code,
		RawCode:        s.cfg.ShortID,
		FileName:       name,
		DocLang:        docLang,
		Mode:           string(s.cfg.Mode),
		ModeLabel:      modeLabel,
		PinRequired:    pinRequired,
		Peers:          info.Peers,
		MaxPeers:       info.MaxPeers,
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

const faviconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><defs><linearGradient id="g" x1="0" y1="0" x2="1" y2="1"><stop offset="0" stop-color="#6c9bff"/><stop offset="1" stop-color="#4be0b0"/></linearGradient></defs><rect width="64" height="64" rx="16" fill="url(#g)"/><path d="M23 19h9a13 13 0 0 1 0 26h-9z" fill="none" stroke="#0a1020" stroke-width="6" stroke-linejoin="round"/></svg>`

const joinPageHTML = `<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.T.title}}{{if .Session}} · {{.Session}}{{end}}</title>
<meta name="description" content="{{.T.subtitle}}">
<meta name="theme-color" content="#0b0d10">
<meta property="og:title" content="{{.T.title}}">
<meta property="og:description" content="{{.T.subtitle}}">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<style>
*{box-sizing:border-box}
:root{
  color-scheme:dark;
  --bg:#08090c;--bg2:#0d1117;--panel:#12161d;--panel2:#171c25;
  --text:#e9eef7;--muted:#93a0b4;--line:#232b38;--line2:#2e394a;
  --accent:#6c9bff;--accent2:#4be0b0;--warn:#ffc766;--danger:#ff8080;
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,"Liberation Mono",monospace;
}
@media (prefers-color-scheme:light){:root{
  color-scheme:light;--bg:#f5f7fb;--bg2:#eef1f7;--panel:#ffffff;--panel2:#f8fafc;
  --text:#0e131b;--muted:#5b6677;--line:#e2e7ef;--line2:#d4dbe6;
  --accent:#2b5fe0;--accent2:#0b8f6c;--warn:#a86400;--danger:#c02a2a;
}}
html,body{margin:0;padding:0}
body{
  font:15px/1.55 -apple-system,BlinkMacSystemFont,"Segoe UI",Inter,Roboto,Helvetica,Arial,sans-serif;
  color:var(--text);min-height:100vh;
  background:
    radial-gradient(1100px 620px at 12% -12%, rgba(108,155,255,.16), transparent 60%),
    radial-gradient(900px 520px at 102% 2%, rgba(75,224,176,.10), transparent 55%),
    var(--bg);
}
main{max-width:980px;margin:0 auto;padding:26px 20px 56px}
a{color:var(--accent);text-decoration:none}
a:hover{text-decoration:underline}
.top{display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap}
.brand{display:flex;align-items:center;gap:10px;font-weight:700;letter-spacing:-.02em;color:var(--text);font-size:16px}
.mark{width:22px;height:22px;border-radius:7px;background:linear-gradient(135deg,var(--accent),var(--accent2));box-shadow:inset 0 0 0 1px rgba(255,255,255,.10),0 6px 18px rgba(108,155,255,.35)}
.top-right{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.badge{display:inline-flex;align-items:center;gap:8px;border:1px solid var(--line2);background:var(--panel);padding:6px 11px;border-radius:999px;font-size:12px;color:var(--muted);white-space:nowrap}
.pulse{width:8px;height:8px;border-radius:50%;background:var(--accent2);animation:pulse 2.4s infinite}
.badge-warn .pulse{background:var(--warn)}
.badge.dead .pulse{background:var(--danger);animation:none}
@keyframes pulse{0%{box-shadow:0 0 0 0 rgba(75,224,176,.45)}70%{box-shadow:0 0 0 8px rgba(75,224,176,0)}100%{box-shadow:0 0 0 0 rgba(75,224,176,0)}}
select{appearance:none;background:var(--panel);color:var(--text);border:1px solid var(--line2);border-radius:10px;padding:7px 28px 7px 11px;font:500 12px/1 inherit;cursor:pointer;background-image:linear-gradient(45deg,transparent 50%,var(--muted) 50%),linear-gradient(135deg,var(--muted) 50%,transparent 50%);background-position:calc(100% - 15px) 52%,calc(100% - 10px) 52%;background-size:5px 5px,5px 5px;background-repeat:no-repeat}
.hero{margin:46px 0 22px}
.eyebrow{margin:0 0 10px;font-size:12px;letter-spacing:.15em;text-transform:uppercase;color:var(--muted)}
h1{font-size:clamp(28px,5vw,44px);line-height:1.08;letter-spacing:-.03em;margin:0 0 24px;max-width:22ch}
h2{font-size:17px;letter-spacing:-.01em;margin:0 0 12px}
.code-row{display:flex;align-items:flex-end;justify-content:space-between;gap:18px;flex-wrap:wrap;background:linear-gradient(180deg,var(--panel2),var(--panel));border:1px solid var(--line);border-radius:20px;padding:20px 22px}
.code{font:600 clamp(30px,6vw,46px)/1.05 var(--mono);letter-spacing:.08em;color:var(--text);user-select:all}
.label{font-size:11px;letter-spacing:.14em;text-transform:uppercase;color:var(--muted);margin-bottom:8px}
.muted{color:var(--muted)}
.btn{appearance:none;border:1px solid var(--line2);background:var(--panel2);color:var(--text);padding:10px 15px;border-radius:12px;font:600 13px/1 inherit;cursor:pointer;transition:transform .12s ease,background .2s,border-color .2s,color .2s;white-space:nowrap}
.btn:hover{background:var(--line)}
.btn:active{transform:translateY(1px)}
.btn.primary{background:linear-gradient(135deg,var(--accent),#4f7ef0);border-color:transparent;color:#fff;box-shadow:0 10px 26px rgba(70,110,255,.32)}
.btn.ok{border-color:var(--accent2);color:var(--accent2)}
.btn[disabled]{opacity:.6;cursor:progress}
.grid{display:grid;grid-template-columns:1.6fr 1fr;gap:16px;margin:16px 0;align-items:start}
@media (max-width:780px){.grid{grid-template-columns:1fr}}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:18px;padding:20px}
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(128px,1fr));gap:18px}
.stats .value{font-weight:600;overflow-wrap:anywhere}
.stats .sub{color:var(--muted);font-size:12px;margin-top:2px}
.qr-panel{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:12px;text-align:center}
.qr-panel img{width:100%;max-width:188px;height:auto;aspect-ratio:1;border-radius:12px;background:#fff;padding:10px}
.qr-panel img[src=""]{display:none}
.command-panel{margin:16px 0}
.pin-row{display:flex;gap:10px;flex-wrap:wrap;align-items:center}
input#pin{background:var(--bg2);border:1px solid var(--line2);color:var(--text);border-radius:12px;padding:11px 14px;font:600 18px var(--mono);letter-spacing:.25em;width:168px;text-align:center}
input:focus,.btn:focus-visible,select:focus,a:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.error{color:var(--danger);min-height:1.2em;margin:10px 0 0;font-size:13px}
.command{display:flex;gap:8px;align-items:flex-start;background:var(--bg2);border:1px solid var(--line);border-radius:14px;padding:12px 12px 12px 14px;margin:10px 0}
.command pre{margin:0;font:12.5px/1.65 var(--mono);white-space:pre-wrap;word-break:break-word;flex:1;color:var(--text)}
details{margin-top:6px}
summary{cursor:pointer;color:var(--muted);font-size:13px;user-select:none;padding:6px 0}
summary:hover{color:var(--text)}
.steps ol{margin:0;padding-left:22px;display:grid;gap:12px}
.steps li::marker{color:var(--accent);font-weight:700}
.notice{display:flex;gap:10px;align-items:flex-start;margin:18px 0;padding:13px 16px;border:1px solid var(--line);border-radius:14px;background:color-mix(in srgb,var(--warn) 8%,transparent);color:var(--muted);font-size:13px}
.notice .dot{flex:none;width:8px;height:8px;border-radius:50%;background:var(--warn);margin-top:6px}
footer{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;border-top:1px solid var(--line);padding-top:18px;margin-top:26px;color:var(--muted);font-size:12.5px}
.foot-links{display:flex;gap:14px;flex-wrap:wrap}
[hidden]{display:none !important}
.locked{opacity:.45;filter:saturate(.6)}
@media (prefers-reduced-motion:reduce){*{animation:none !important;transition:none !important}}
</style>
</head>
<body data-ended="{{.T.ended}}" data-live="{{.T.live}}">
<main>
  <header class="top">
    <a class="brand" href="/" aria-label="CodyPaste"><span class="mark" aria-hidden="true"></span><span>CodyPaste</span></a>
    <div class="top-right">
      <span class="badge {{if eq .Mode "offline"}}badge-warn{{end}}" id="badge" title="{{.T.status}}"><span class="pulse" aria-hidden="true"></span><span id="state-text">{{.T.live}}</span></span>
      <label class="muted" for="lang" style="font-size:12px">{{.T.translations}}</label>
      <select id="lang">
        {{range .Languages}}<option value="{{.Code}}"{{if eq .Code $.Lang}} selected{{end}}>{{.Native}}</option>{{end}}
      </select>
    </div>
  </header>

  <section class="hero">
    <p class="eyebrow">{{.T.subtitle}}</p>
    <h1>{{if .Session}}{{.Session}}{{else}}{{.T.heading}}{{end}}</h1>
    <div class="code-row">
      <div>
        <div class="label">{{.T.codeLabel}}</div>
        <div class="code" id="code">{{.Code}}</div>
      </div>
      <button class="btn" data-copy="#code" data-copied="{{.T.copied}}">{{.T.copy}}</button>
    </div>
  </section>

  <div class="grid">
    <section class="panel" aria-label="{{.T.status}}">
      <div class="stats">
        <div><div class="label">{{.T.file}}</div><div class="value">{{if .FileName}}{{.FileName}}{{else}}—{{end}}</div></div>
        <div><div class="label">{{.T.language}}</div><div class="value">{{.DocLang}}</div></div>
        <div><div class="label">{{.T.peers}}</div><div class="value"><span id="peers">{{.Peers}}</span><span class="muted"> / </span><span id="max-peers">{{.MaxPeers}}</span></div></div>
        <div><div class="label">{{.T.expires}}</div><div class="value" id="expires" data-expires="{{.ExpiresISO}}">—</div></div>
        <div><div class="label">{{.T.pinLabel}}</div><div class="value">{{if .PinRequired}}{{.T.pinRequired}}{{else}}{{.T.noPin}}{{end}}</div></div>
        <div><div class="label">{{.T.mode}}</div><div class="value">{{.ModeLabel}}</div></div>
      </div>
    </section>
    <aside class="panel qr-panel">
      <div class="label">{{.T.browser}}</div>
      <img src="/qr.png?v={{.RawCode}}" alt="{{.T.qr}}" width="376" height="376" loading="lazy">
      <p class="muted" style="margin:0;font-size:12.5px">{{.T.qr}}</p>
    </aside>
  </div>

  <section class="panel command-panel">
    {{if .PinRequired}}
    <form id="pin-form" autocomplete="off">
      <label class="label" for="pin">{{.T.pinLabel}}</label>
      <div class="pin-row">
        <input id="pin" name="pin" inputmode="numeric" autocomplete="one-time-code" pattern="[0-9]{4,6}" maxlength="6" placeholder="••••" aria-describedby="pin-hint">
        <button class="btn primary" type="submit" data-label="{{.T.unlock}}" data-wait="{{.T.unlocking}}" data-error="{{.T.pinWrong}}">{{.T.unlock}}</button>
      </div>
      <p id="pin-hint" class="muted" style="margin:10px 0 0;font-size:13px">{{.T.lockedHint}}</p>
      <p id="pin-error" class="error" role="alert"></p>
    </form>
    {{end}}
    <div id="unlocked"{{if .PinRequired}} class="locked" hidden{{end}}>
      <div class="command">
        <pre id="join-cmd" class="cmd-text">{{.JoinCommand}}</pre>
        <button class="btn" type="button" data-copy="#join-cmd" data-copied="{{.T.copied}}">{{.T.copyCommand}}</button>
      </div>
      {{if .PinRequired}}<p class="muted" style="margin:0 0 4px;font-size:12.5px">{{.T.pinInCommand}}</p>{{else}}<p class="muted" style="margin:0;font-size:12.5px">{{.T.pinNotRequired}}</p>{{end}}
      <details>
        <summary>{{.T.terminal}}</summary>
        <div class="command">
          <pre id="url-cmd" class="cmd-text">{{.URLCommand}}</pre>
          <button class="btn" type="button" data-copy="#url-cmd" data-copied="{{.T.copied}}">{{.T.copyCommand}}</button>
        </div>
        <div class="command">
          <pre id="pair-cmd" class="cmd-text">{{.PairCommand}}</pre>
          <button class="btn" type="button" data-copy="#pair-cmd" data-copied="{{.T.copied}}">{{.T.copyCommand}}</button>
        </div>
      </details>
    </div>
  </section>

  <section class="panel steps">
    <h2>{{.T.steps}}</h2>
    <ol>
      <li><strong>{{.T.step1}}</strong>
        <div class="command">
          <pre id="install-unix"># Linux / macOS
{{.InstallUnix}}
# Windows (PowerShell)
{{.InstallWindows}}</pre>
          <button class="btn" type="button" data-copy="#install-unix" data-copied="{{.T.copied}}">{{.T.copy}}</button>
        </div>
        <div><a href="{{.ReleaseURL}}" rel="noopener">↓ {{.T.install}}</a></div>
      </li>
      <li><strong>{{.T.step2}}</strong>
        <div class="command">
          <pre class="cmd-text">{{.JoinCommand}}</pre>
        </div>
      </li>
      <li><strong>{{.T.step3}}</strong></li>
    </ol>
  </section>

  <div class="notice"><span class="dot" aria-hidden="true"></span><span>{{.T.hostNote}}</span></div>

  <footer>
    <span>{{.T.footer}}</span>
    <span class="foot-links">
      <span>v{{.Version}}</span>
      <a href="{{.ReleaseURL}}" rel="noopener">GitHub</a>
      <a href="/relay-info">/relay-info</a>
    </span>
  </footer>
</main>
<script>
(function () {
  "use strict";
  var q = function (s, r) { return (r || document).querySelector(s); };
  var qa = function (s, r) { return Array.prototype.slice.call((r || document).querySelectorAll(s)); };

  qa("[data-copy]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var target = q(btn.getAttribute("data-copy"));
      if (!target) return;
      var text = target.tagName === "INPUT" ? target.value : target.textContent;
      var done = function () {
        var prev = btn.textContent;
        btn.textContent = btn.getAttribute("data-copied") || "Copied";
        btn.classList.add("ok");
        setTimeout(function () { btn.textContent = prev; btn.classList.remove("ok"); }, 1300);
      };
      if (navigator.clipboard && navigator.clipboard.writeText) {
        navigator.clipboard.writeText(text).then(done, function () { fallback(text, done); });
      } else {
        fallback(text, done);
      }
    });
  });
  function fallback(text, done) {
    var t = document.createElement("textarea");
    t.value = text;
    t.setAttribute("readonly", "");
    t.style.position = "fixed";
    t.style.opacity = "0";
    document.body.appendChild(t);
    t.select();
    try { document.execCommand("copy"); } catch (e) {}
    document.body.removeChild(t);
    done();
  }

  var form = q("#pin-form");
  if (form) {
    form.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var input = q("#pin");
      var err = q("#pin-error");
      var btn = form.querySelector("button");
      var pin = (input.value || "").trim();
      if (!/^[0-9]{4,6}$/.test(pin)) { err.textContent = btn.getAttribute("data-error"); input.focus(); return; }
      err.textContent = "";
      btn.disabled = true;
      var label = btn.textContent;
      btn.textContent = btn.getAttribute("data-wait");
      fetch("/join", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ pin: pin, name: "browser" })
      }).then(function (res) {
        if (!res.ok) { throw new Error("rejected"); }
        qa(".cmd-text").forEach(function (el) {
          el.textContent = el.textContent.split("<PIN>").join(pin);
        });
        form.hidden = true;
        var box = q("#unlocked");
        box.hidden = false;
        box.classList.remove("locked");
      }).catch(function () {
        err.textContent = btn.getAttribute("data-error");
        input.select();
      }).finally(function () {
        btn.disabled = false;
        btn.textContent = label;
      });
    });
  }

  var expiresEl = q("#expires");
  var ended = document.body.getAttribute("data-ended") || "Session ended";
  function countdown() {
    if (!expiresEl) return;
    var iso = expiresEl.getAttribute("data-expires");
    if (!iso) return;
    var ms = new Date(iso).getTime() - Date.now();
    if (isNaN(ms)) return;
    if (ms <= 0) { expiresEl.textContent = ended; return; }
    var mins = Math.floor(ms / 60000);
    if (mins >= 60) {
      expiresEl.textContent = Math.floor(mins / 60) + "h " + String(mins % 60).padStart(2, "0") + "m";
    } else {
      expiresEl.textContent = Math.max(1, mins) + "m";
    }
  }
  countdown();
  setInterval(countdown, 30000);

  var failures = 0;
  function live() {
    fetch("/relay-info", { cache: "no-store" }).then(function (r) {
      if (!r.ok) throw new Error("status");
      return r.json();
    }).then(function (d) {
      failures = 0;
      var badge = q("#badge");
      if (badge) badge.classList.remove("dead");
      var state = q("#state-text");
      if (state) state.textContent = document.body.getAttribute("data-live") || "Live";
      var peers = q("#peers");
      if (peers && typeof d.peers === "number") peers.textContent = d.peers;
      var max = q("#max-peers");
      if (max && typeof d.maxPeers === "number") max.textContent = d.maxPeers;
      if (expiresEl && d.expiresAt) expiresEl.setAttribute("data-expires", d.expiresAt);
      countdown();
    }).catch(function () {
      failures += 1;
      if (failures >= 3) {
        var badge = q("#badge");
        if (badge) badge.classList.add("dead");
        var state = q("#state-text");
        if (state) state.textContent = ended;
      }
    });
  }
  setInterval(live, 5000);

  var lang = q("#lang");
  if (lang) {
    lang.addEventListener("change", function () {
      var u = new URL(location.href);
      u.searchParams.set("lang", lang.value);
      location.href = u.toString();
    });
  }
})();
</script>
</body>
</html>`

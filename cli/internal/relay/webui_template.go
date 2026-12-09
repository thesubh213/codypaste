package relay

// joinPageHTML is the whole browser join page: one request, no build step, no
// external assets. The design is the site's field manual (ruled lines, mono
// labels, a serif display face) so the LAN page and the website agree.
const joinPageHTML = `<!doctype html>
<html lang="{{.Lang}}">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>{{.T.title}}{{if .Session}} · {{.Session}}{{end}}</title>
<meta name="description" content="{{.T.subtitle}}">
<meta name="theme-color" content="#14120d" media="(prefers-color-scheme: dark)">
<meta name="theme-color" content="#f2eee5" media="(prefers-color-scheme: light)">
<meta property="og:title" content="{{.T.title}}">
<meta property="og:description" content="{{.T.subtitle}}">
<link rel="icon" href="/favicon.svg" type="image/svg+xml">
<style>
*{box-sizing:border-box}
:root{
  color-scheme:dark;
  --bg:#14120d;--bg2:#0f0d09;--panel:#1a1813;--panel2:#211e17;
  --text:#f2eee5;--muted:#b4ab9a;--faint:#9a9181;
  --line:rgba(242,238,229,.16);--line2:rgba(242,238,229,.30);
  --accent:#ff5a1f;--accent-strong:#ff8a5c;--accent2:#74e6a5;--warn:#ffc766;--danger:#ff8a80;
  --grid:rgba(242,238,229,.06);
  --mono:ui-monospace,SFMono-Regular,Menlo,Consolas,"Liberation Mono",monospace;
  --sans:-apple-system,BlinkMacSystemFont,"Segoe UI",Inter,Roboto,Helvetica,Arial,sans-serif;
  --serif:Georgia,"Times New Roman",serif;
}
@media (prefers-color-scheme:light){:root{
  color-scheme:light;--bg:#f2eee5;--bg2:#eae4d8;--panel:#f7f3ea;--panel2:#eae4d8;
  --text:#16140f;--muted:#625c50;--faint:#6b6457;
  --line:rgba(20,19,15,.14);--line2:rgba(20,19,15,.30);
  --accent:#ff4d00;--accent-strong:#b7370a;--accent2:#087447;--warn:#8a5200;--danger:#b42318;
  --grid:rgba(20,19,15,.075);
}}
html,body{margin:0;padding:0}
body{font:15px/1.6 var(--sans);color:var(--text);min-height:100vh;background:var(--bg);overflow-x:hidden}
body::before{content:"";position:fixed;inset:0;z-index:0;pointer-events:none;
  background-image:
  linear-gradient(to right,var(--grid) 1px,transparent 1px),
  linear-gradient(to bottom,var(--grid) 1px,transparent 1px);
  background-size:72px 72px,72px 72px;
  -webkit-mask-image:radial-gradient(ellipse 90% 65% at 50% 0%,#000 15%,transparent 78%);
  mask-image:radial-gradient(ellipse 90% 65% at 50% 0%,#000 15%,transparent 78%)}
main{position:relative;z-index:1;max-width:1000px;margin:0 auto;padding:26px 20px 64px}
a{color:var(--accent-strong);text-decoration:none}
a:hover{text-decoration:underline}
::selection{background:var(--accent);color:#16140f}
.top{display:flex;align-items:center;justify-content:space-between;gap:14px;flex-wrap:wrap;padding-bottom:18px;border-bottom:1px solid var(--line)}
.brand{display:flex;align-items:center;gap:10px;font-family:var(--serif);font-weight:400;letter-spacing:-.02em;color:var(--text);font-size:21px}
.mark{position:relative;display:inline-grid;place-items:center;width:26px;height:26px;border-radius:5px;background:var(--accent);box-shadow:inset 0 0 0 1px rgba(22,20,15,.18)}
.mark svg{display:block;width:17px;height:17px}
.top-right{display:flex;align-items:center;gap:10px;flex-wrap:wrap}
.badge{display:inline-flex;align-items:center;gap:8px;border:1px solid var(--line2);background:var(--panel);padding:7px 12px;border-radius:2px;font:500 11px/1 var(--mono);letter-spacing:.06em;text-transform:uppercase;color:var(--muted);white-space:nowrap}
.pulse{width:7px;height:7px;border-radius:50%;background:var(--accent2);animation:pulse 2.4s infinite}
.badge-warn .pulse{background:var(--warn)}
.badge.dead .pulse{background:var(--danger);animation:none}
@keyframes pulse{0%{box-shadow:0 0 0 0 rgba(116,230,165,.45)}70%{box-shadow:0 0 0 8px rgba(116,230,165,0)}100%{box-shadow:0 0 0 0 rgba(116,230,165,0)}}
select{appearance:none;background:var(--panel);color:var(--text);border:1px solid var(--line2);border-radius:3px;padding:8px 30px 8px 13px;font:500 12px/1 var(--sans);cursor:pointer;background-image:linear-gradient(45deg,transparent 50%,var(--muted) 50%),linear-gradient(135deg,var(--muted) 50%,transparent 50%);background-position:calc(100% - 16px) 52%,calc(100% - 11px) 52%;background-size:5px 5px,5px 5px;background-repeat:no-repeat}
.hero{margin:42px 0 22px}
.eyebrow{margin:0 0 12px;font:500 11px/1.4 var(--mono);letter-spacing:.18em;text-transform:uppercase;color:var(--accent-strong)}
h1{font-family:var(--serif);font-size:clamp(32px,5.2vw,52px);line-height:1;letter-spacing:-.03em;margin:0 0 22px;max-width:22ch;font-weight:400}
h2{font-family:var(--serif);font-size:24px;letter-spacing:-.01em;margin:0 0 14px;font-weight:400}
h3{font:600 12px/1.4 var(--mono);letter-spacing:.12em;text-transform:uppercase;color:var(--faint);margin:0 0 10px}
.code-row{position:relative;overflow:hidden;display:flex;align-items:flex-end;justify-content:space-between;gap:18px;flex-wrap:wrap;background:linear-gradient(180deg,var(--panel2),var(--panel));border:1px solid var(--line);border-radius:4px;padding:20px 22px;box-shadow:6px 6px 0 rgba(20,19,15,.12)}
.code-row::before{content:"";position:absolute;inset:0 0 auto;height:1px;background:linear-gradient(90deg,transparent,rgba(255,90,31,.55),rgba(116,230,165,.35),transparent)}
.code{font:600 clamp(30px,6vw,46px)/1 var(--mono);letter-spacing:.12em;color:var(--text);user-select:all}
.label{font:500 10px/1.4 var(--mono);letter-spacing:.16em;text-transform:uppercase;color:var(--faint);margin-bottom:8px}
.muted{color:var(--muted)}
.btn{appearance:none;border:1px solid var(--line2);background:var(--panel2);color:var(--text);padding:10px 16px;border-radius:3px;font:600 13px/1 var(--sans);cursor:pointer;transition:transform .12s ease,background .2s,border-color .2s,color .2s,filter .2s;white-space:nowrap}
.btn:hover{background:var(--panel);border-color:var(--muted)}
.btn:active{transform:translateY(1px)}
.btn.primary{background:var(--accent);border-color:transparent;color:#16140f}
.btn.primary:hover{filter:brightness(1.08);background:var(--accent)}
.btn.ok{border-color:var(--accent2);color:var(--accent2)}
.btn[disabled]{opacity:.6;cursor:progress}
.grid{display:grid;grid-template-columns:1.55fr 1fr;gap:16px;margin:16px 0;align-items:start}
@media (max-width:780px){.grid{grid-template-columns:1fr}}
.panel{background:var(--panel);border:1px solid var(--line);border-radius:4px;padding:22px;box-shadow:6px 6px 0 rgba(20,19,15,.08)}
.stats{display:grid;grid-template-columns:repeat(auto-fit,minmax(128px,1fr));gap:18px}
.stats .value{font-weight:600;overflow-wrap:anywhere}
.stats .sub{color:var(--muted);font-size:12px;margin-top:2px}
.qr-panel{display:flex;flex-direction:column;align-items:center;justify-content:center;gap:12px;text-align:center}
.qr-panel img{width:100%;max-width:188px;height:auto;aspect-ratio:1;border-radius:3px;background:#fff;padding:10px}
.qr-panel img[src=""]{display:none}
.command-panel{margin:16px 0}
.pin-row{display:flex;gap:10px;flex-wrap:wrap;align-items:center}
input#pin{background:#12110d;border:1px solid var(--line2);color:#f2eee5;border-radius:3px;padding:11px 14px;font:600 18px var(--mono);letter-spacing:.25em;width:176px;text-align:center}
input:focus,.btn:focus-visible,select:focus,a:focus-visible{outline:2px solid var(--accent);outline-offset:2px}
.error{color:var(--danger);min-height:1.2em;margin:10px 0 0;font-size:13px}
.command{display:flex;gap:8px;align-items:flex-start;background:#12110d;border:1px solid rgba(255,255,255,.08);border-radius:3px;padding:12px 12px 12px 14px;margin:10px 0}
.command pre{margin:0;font:12.5px/1.7 var(--mono);white-space:pre-wrap;word-break:break-word;flex:1;color:#f0ebe0}
details{margin-top:6px}
summary{cursor:pointer;color:var(--muted);font-size:13px;user-select:none;padding:6px 0}
summary:hover{color:var(--text)}
.steps ol{margin:0;padding-left:22px;display:grid;gap:14px}
.steps li::marker{color:var(--accent-strong);font-weight:700}
.notice{display:flex;gap:10px;align-items:flex-start;margin:18px 0;padding:13px 16px;border:1px solid var(--line);border-radius:3px;background:color-mix(in srgb,var(--warn) 7%,transparent);color:var(--muted);font-size:13px}
.notice .dot{flex:none;width:8px;height:8px;border-radius:50%;background:var(--warn);margin-top:6px}
footer{display:flex;justify-content:space-between;gap:14px;flex-wrap:wrap;border-top:1px solid var(--line);padding-top:18px;margin-top:26px;color:var(--faint);font-size:12.5px}
.foot-links{display:flex;gap:14px;flex-wrap:wrap}
[hidden]{display:none !important}
.locked{opacity:.45;filter:saturate(.6)}
/* Files table */
.files{display:grid;gap:0;border-top:1px solid var(--line)}
.file{display:grid;grid-template-columns:minmax(0,1fr) auto;gap:14px;align-items:start;padding:14px 0;border-bottom:1px solid var(--line)}
.file-name{font:600 14px/1.4 var(--mono);color:var(--text);overflow-wrap:anywhere}
.file-meta{display:flex;gap:10px;flex-wrap:wrap;color:var(--muted);font:11px/1.6 var(--mono);margin-top:4px}
.file-meta span{white-space:nowrap}
.file-actions{display:flex;gap:6px;flex-wrap:wrap;justify-content:flex-end}
.file-actions .btn{padding:7px 10px;font-size:11.5px}
.file:last-child{border-bottom:0}
/* Members */
.members{display:grid;gap:0}
.member{display:flex;align-items:center;gap:10px;padding:9px 0;border-bottom:1px solid var(--line);font-size:13px}
.member:last-child{border-bottom:0}
.member .who{font-weight:600;overflow-wrap:anywhere}
.member .role{font:500 10px/1 var(--mono);letter-spacing:.1em;text-transform:uppercase;color:var(--muted);border:1px solid var(--line2);padding:4px 7px;border-radius:2px;white-space:nowrap}
.member .kind{color:var(--faint);font:11px/1 var(--mono)}
.member .dot{flex:none;width:7px;height:7px;border-radius:50%;background:var(--accent2)}
.member .dot.typing{background:var(--accent)}
/* Chat */
.chat-log{display:flex;flex-direction:column;gap:8px;max-height:260px;overflow-y:auto;margin:0 0 10px;padding-right:4px}
.chat-empty{color:var(--faint);font-size:13px;padding:8px 0}
.msg{display:flex;flex-direction:column;gap:2px;border-left:2px solid var(--line2);padding:2px 0 2px 10px}
.msg .from{font:500 10.5px/1.4 var(--mono);letter-spacing:.06em;color:var(--faint)}
.msg .body{font-size:13.5px;overflow-wrap:anywhere;white-space:pre-wrap}
.msg.system{border-left-color:var(--warn);color:var(--muted)}
.msg.mine{border-left-color:var(--accent)}
.chat-form{display:flex;gap:8px;align-items:flex-end;flex-wrap:wrap}
.chat-form input[type=text]{flex:1;min-width:180px;background:#12110d;border:1px solid var(--line2);color:#f2eee5;border-radius:3px;padding:10px 12px;font:13px var(--sans)}
.chat-form input[type=text]::placeholder{color:var(--faint)}
/* Print room card */
.room-card{display:none}

/* Preview dialog */
dialog#preview{border:1px solid var(--line2);background:var(--panel);color:var(--text);border-radius:4px;padding:20px;max-width:min(92vw,760px);box-shadow:0 18px 60px rgba(0,0,0,.4)}
dialog#preview::backdrop{background:rgba(10,9,7,.55)}
dialog#preview form{display:flex;justify-content:flex-end;margin:0}
dialog#preview .dlg-actions{display:flex;gap:8px;justify-content:flex-end}

@media (max-width:520px){
  .top-right{width:100%;justify-content:space-between}
  .code-row{align-items:flex-start}
  .code-row .btn{width:100%}
  .file{grid-template-columns:1fr}
  .file-actions{justify-content:flex-start}
}
@media (prefers-reduced-motion:reduce){*{animation:none !important;transition:none !important}}
/* Print: the room card, big and legible, never the PIN */
@media print{
  :root{color-scheme:light;--bg:#fff;--panel:#fff;--panel2:#fff;--text:#000;--muted:#333;--faint:#555;--line:rgba(0,0,0,.25);--line2:rgba(0,0,0,.5);--accent:#b7370a;--accent-strong:#b7370a}
  body{background:#fff !important}
  body::before{display:none}
  main{max-width:none;padding:0}
  .top,.grid,.command-panel,.steps,.notice,footer,.files-panel,.members-panel,.chat-panel,.hero{display:none !important}
  .room-card{display:block !important;text-align:center;padding:1rem}
  .room-card .rc-title{font-family:var(--serif);font-size:22px;margin:0 0 1rem}
  .room-card .rc-code{font:700 96px/1 var(--mono);letter-spacing:.14em;border:4px solid #000;padding:1.5rem 1rem;margin:0 auto 1.5rem;max-width:34rem}
  .room-card .rc-qr{display:block;margin:0 auto 1rem;width:260px;height:260px;image-rendering:pixelated}
  .room-card .rc-url{font:12px/1.5 var(--mono);margin:0 0 1.5rem;word-break:break-all}
  .room-card .rc-cmd{font:14px/1.7 var(--mono);border:1px solid #000;padding:.75rem 1rem;margin:0 auto 1rem;max-width:34rem;text-align:left;white-space:pre-wrap}
  .room-card .rc-note{font-size:11px;color:#333;margin:1rem 0 0}
  .room-card .rc-print-btn{display:none !important}
}
</style>
</head>
<body data-ended="{{.T.ended}}" data-live="{{.T.live}}" data-pin="{{if .PinRequired}}1{{else}}0{{end}}" data-unlocked="{{if .Unlocked}}1{{else}}0{{end}}">
<main>
  <header class="top">
    <a class="brand" href="/" aria-label="CodyPaste"><span class="mark" aria-hidden="true"><svg viewBox="0 0 64 64"><path d="M22 12H12V52H22" fill="none" stroke="#16140f" stroke-width="6" stroke-linejoin="miter"/><path d="M42 12H52V52H42" fill="none" stroke="#16140f" stroke-width="6" stroke-linejoin="miter"/><rect x="25.5" y="25.5" width="13" height="13" fill="#f2eee5"/></svg></span><span>CodyPaste</span></a>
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
      <div id="hero-actions" style="display:flex;gap:8px;flex-wrap:wrap">
        <button class="btn" data-copy="#code" data-copied="{{.T.copied}}">{{.T.copy}}</button>
        <button class="btn" id="print-card" data-print-label="{{.T.printCard}}">🖨 {{.T.printCard}}</button>
      </div>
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
      <p class="muted" style="margin:14px 0 0;font-size:12.5px">{{.T.fileNote}}</p>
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

  <section class="panel files-panel" aria-label="{{.T.files}}" data-preview-more="{{.T.previewMore}}">
    <h2>{{.T.files}}</h2>
    {{if .Unlocked}}
    {{if .MultiFile}}<p class="muted" style="margin:0 0 10px;font-size:13px">{{.T.multiFileNote}}</p>{{end}}
    <div class="files">
      {{range .Docs}}
      <div class="file">
        <div>
          <div class="file-name">{{.Name}}</div>
          <div class="file-meta">
            <span>{{.Language}}</span>
            <span>{{.SizeLabel}}</span>
            <span>{{.Lines}} {{$.T.lines}}</span>
            <span title="{{.SHA256}}">sha256 {{.SHA256Short}}…</span>
          </div>
        </div>
        <div class="file-actions">
          <button class="btn" type="button" data-download="{{.DownloadURL}}" data-filename="{{.Name}}" data-label="{{$.T.download}}" data-pin="{{$.T.pinPromptLabel}}">{{$.T.download}}</button>
          <button class="btn" type="button" data-preview="{{.PreviewURL}}" data-label="{{$.T.preview}}" data-title="{{$.T.preview}} — {{.Name}}" data-close="{{$.T.close}}">{{$.T.preview}}</button>
          <button class="btn" type="button" data-copy-text="{{.JoinCommand}}" data-copied="{{$.T.copied}}">{{$.T.copyCommand}}</button>
        </div>
      </div>
      {{end}}
    </div>
    {{else}}
    <p class="muted" style="margin:0;font-size:13px">{{.T.lockedFiles}}</p>
    {{end}}
  </section>

  <section class="panel members-panel" aria-label="{{.T.members}}">
    <h2>{{.T.members}}</h2>
    {{if .Unlocked}}
    <div class="members" id="members">
      {{range .Members}}
      <div class="member">
        <span class="dot{{if .Typing}} typing{{end}}" aria-hidden="true"></span>
        <span class="who">{{.Name}}</span>
        <span class="kind">{{.Kind}}</span>
        <span class="role">{{.Role}}</span>
      </div>
      {{end}}
    </div>
    {{else}}
    <p class="muted" style="margin:0;font-size:13px">{{.T.lockedMembers}}</p>
    {{end}}
  </section>

  <section class="panel chat-panel" aria-label="{{.T.chat}}">
    <h2>{{.T.chat}}</h2>
    {{if .Unlocked}}
    <div class="chat-log" id="chat-log" aria-live="polite" aria-relevant="additions">
      <p class="chat-empty" id="chat-empty">{{.T.chatEmpty}}</p>
    </div>
    <form class="chat-form" id="chat-form" autocomplete="off">
      <label class="label" for="chat-name" style="margin:0">{{.T.chatName}}</label>
      <input id="chat-name" name="name" type="text" maxlength="64" placeholder="{{.T.chatNamePlaceholder}}" style="max-width:160px">
      <input id="chat-body" name="body" type="text" maxlength="2000" placeholder="{{.T.chatPlaceholder}}" aria-label="{{.T.chatPlaceholder}}">
      <button class="btn primary" type="submit" data-error="{{.T.chatError}}">{{.T.chatSend}}</button>
    </form>
    <p id="chat-error" class="error" role="alert"></p>
    <p class="muted" style="margin:6px 0 0;font-size:12px">{{.T.chatNote}}</p>
    {{else}}
    <p class="muted" style="margin:0;font-size:13px">{{.T.lockedChat}}</p>
    {{end}}
  </section>

  <section class="panel steps">
    <h2>{{.T.steps}}</h2>
    <ol>
      <li><strong>{{.T.step1}}</strong>
        <div class="command">
          <pre id="install-unix"># Linux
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

  <section class="room-card" aria-hidden="true">
    <p class="rc-title">{{if .Session}}{{.Session}}{{else}}CodyPaste{{end}}</p>
    <div class="rc-code">{{.Code}}</div>
    <img class="rc-qr" src="/qr.png?v={{.RawCode}}" alt="" width="520" height="520">
    <p class="rc-url">{{.PageURL}}</p>
    <div class="rc-cmd">{{.JoinCommand}}</div>
    <p class="rc-note">{{.T.cardNote}}</p>
  </section>
</main>
<script>
(function () {
  "use strict";
  var q = function (s, r) { return (r || document).querySelector(s); };
  var qa = function (s, r) { return Array.prototype.slice.call((r || document).querySelectorAll(s)); };
  var pinRequired = document.body.getAttribute("data-pin") === "1";
  var pageUnlocked = document.body.getAttribute("data-unlocked") === "1";
  var storedPin = "";

  // The room PIN never rides in URLs: it is entered in the terminal (or the
  // join form), kept only in this closure, and sent as the X-Codypaste-Pin
  // header on fetch calls.

  // fetchAuthed attaches the stored room PIN as a header (the relay accepts
  // X-Codypaste-Pin), so the PIN never rides in URLs.
  function fetchAuthed(url, opts) {
    opts = opts || {};
    if (storedPin) {
      opts.headers = opts.headers || {};
      opts.headers["X-Codypaste-Pin"] = storedPin;
    }
    return fetch(url, opts);
  }

  function copyText(text, done) {
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () { fallbackCopy(text, done); });
      return;
    }
    fallbackCopy(text, done);
  }
  function fallbackCopy(text, done) {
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
  function flash(btn, attr) {
    var prev = btn.textContent;
    btn.textContent = btn.getAttribute(attr) || "Copied";
    btn.classList.add("ok");
    setTimeout(function () { btn.textContent = prev; btn.classList.remove("ok"); }, 1300);
  }

  qa("[data-copy]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var target = q(btn.getAttribute("data-copy"));
      if (!target) return;
      var text = target.tagName === "INPUT" ? target.value : target.textContent;
      copyText(text, function () { flash(btn, "data-copied"); });
    });
  });
  qa("[data-copy-text]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      copyText(btn.getAttribute("data-copy-text") || "", function () { flash(btn, "data-copied"); });
    });
  });

  // PIN-gated entry points consult one prompt when neither the HttpOnly room
  // cookie nor an in-memory PIN is active; the browser never stores the PIN.
  function withPin(url, cb) {
    if (!pinRequired || pageUnlocked) { cb(url, storedPin); return; }
    if (storedPin) { cb(url, storedPin); return; }
    var form = q("#pin-form");
    var input = q("#pin");
    if (form && input) {
      form.hidden = false;
      input.focus();
      var hint = q("#pin-hint");
      if (hint) hint.textContent = hint.getAttribute("data-ask") || hint.textContent;
      window.__codypastePendingAction = function (pin) { cb(url, pin); };
      return;
    }
    var pin = window.prompt(q("[data-pin-prompt]") && q("[data-pin-prompt]").getAttribute("data-pin-prompt") || "PIN", "");
    if (pin) { storedPin = pin.trim(); cb(url, storedPin); }
  }
  qa("[data-download]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var url = btn.getAttribute("data-download");
      withPin(url, function (base, pin) {
        var opts = { cache: "no-store" };
        if (pin) { opts.headers = { "X-Codypaste-Pin": pin }; }
        fetch(base, opts).then(function (r) {
          if (!r.ok) throw new Error("download");
          return r.blob();
        }).then(function (b) {
          var a = document.createElement("a");
          a.href = URL.createObjectURL(b);
          a.download = btn.getAttribute("data-filename") || "";
          document.body.appendChild(a);
          a.click();
          document.body.removeChild(a);
          URL.revokeObjectURL(a.href);
        }).catch(function () {});
      });
    });
  });

  // Preview: fetch the first lines and show them inline.
  qa("[data-preview]").forEach(function (btn) {
    btn.addEventListener("click", function () {
      var url = btn.getAttribute("data-preview");
      withPin(url, function (base, pin) {
        var opts = { cache: "no-store" };
        if (pin) { opts.headers = { "X-Codypaste-Pin": pin }; }
        fetch(base, opts).then(function (r) {
          if (!r.ok) throw new Error("preview");
          return r.json();
        }).then(function (d) {
          var dlg = q("#preview");
          if (!dlg) return;
          q("#preview-title").textContent = btn.getAttribute("data-title") || "Preview";
          q("#preview-body").textContent = d.text || "";
          q("#preview-note").textContent = d.truncated ? (document.querySelector(".files-panel").getAttribute("data-preview-more") || "") : "";
          if (dlg.showModal) { dlg.showModal(); } else { dlg.setAttribute("open", ""); }
        }).catch(function () {
          var err = q("#pin-error");
          if (err) err.textContent = btn.getAttribute("data-pin") || "PIN required.";
          storedPin = "";
        });
      });
    });
  });
  var preview = q("#preview");
  if (preview) {
    var close = q("#preview-close");
    if (close) close.addEventListener("click", function () { if (preview.close) preview.close(); else preview.removeAttribute("open"); });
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
        body: JSON.stringify({ pin: pin, name: "browser", browser: true })
      }).then(function (res) {
        if (!res.ok) { throw new Error("rejected"); }
        storedPin = pin;
        // Reload so the server renders the unlocked page via the HttpOnly
        // SameSite=Strict session cookie: no PIN ever appears in the URL.
        window.__codypastePendingAction = null;
        var lang = document.documentElement.lang || "en";
        location.href = location.pathname + "?lang=" + encodeURIComponent(lang);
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

  // Members: refreshed from the relay, replaced in place so focus is stable.
  function renderMembers(peers) {
    var wrap = q("#members");
    if (!wrap || !peers) return;
    var html = "";
    peers.forEach(function (p) {
      var name = p.name || p.id || "peer";
      var kind = p.kind || "cli";
      var role = p.role || "viewer";
      html += '<div class="member"><span class="dot' + (p.typing ? " typing" : "") + '" aria-hidden="true"></span>' +
        '<span class="who">' + escapeHtml(name) + '</span>' +
        '<span class="kind">' + escapeHtml(kind) + '</span>' +
        '<span class="role">' + escapeHtml(role) + '</span></div>';
    });
    wrap.innerHTML = html;
  }
  function escapeHtml(s) {
    return String(s).replace(/[&<>"']/g, function (c) {
      return { "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" }[c];
    });
  }

  var failures = 0;
  function live() {
    fetchAuthed("/relay-info", { cache: "no-store" }).then(function (r) {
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
    fetchAuthed("/members", { cache: "no-store" }).then(function (r) { return r.ok ? r.json() : null; })
      .then(function (d) { if (d && d.peers) renderMembers(d.peers); })
      .catch(function () {});
  }
  setInterval(live, 5000);
  live();

  // Chat: post through /chat and poll for messages.
  var lastChat = "";
  function renderChat(messages) {
    var log = q("#chat-log");
    if (!log || !messages) return;
    var key = messages.map(function (m) { return m.id || m.ts || ""; }).join("|");
    if (key === lastChat) return;
    lastChat = key;
    var empty = q("#chat-empty");
    if (messages.length === 0) {
      if (empty) empty.hidden = false;
      qa(".msg", log).forEach(function (n) { n.remove(); });
      return;
    }
    if (empty) empty.hidden = true;
    var html = "";
    messages.forEach(function (m) {
      var from = m.from || "peer";
      var kind = m.kind || "chat";
      var cls = "msg" + (kind === "system" ? " system" : "") + (m.mine ? " mine" : "");
      html += '<div class="' + cls + '"><span class="from">' + escapeHtml(from) + '</span>' +
        '<span class="body">' + escapeHtml(m.body || m.message || "") + '</span></div>';
    });
    qa(".msg", log).forEach(function (n) { n.remove(); });
    log.insertAdjacentHTML("beforeend", html);
    log.scrollTop = log.scrollHeight;
  }
  var chatForm = q("#chat-form");
  if (chatForm) {
    chatForm.addEventListener("submit", function (ev) {
      ev.preventDefault();
      var bodyEl = q("#chat-body");
      var nameEl = q("#chat-name");
      var err = q("#chat-error");
      var body = (bodyEl.value || "").trim();
      if (!body) return;
      var name = (nameEl.value || "").trim() || "browser";
      var payload = { name: name, body: body, kind: "chat" };
      withPin("/chat", function (base, pin) {
        if (pin) payload.pin = pin;
        fetch(base, {
          method: "POST",
          headers: { "Content-Type": "application/json" },
          body: JSON.stringify(payload)
        }).then(function (r) {
          if (!r.ok) throw new Error("chat");
          bodyEl.value = "";
          err.textContent = "";
          pollChat();
        }).catch(function () {
          err.textContent = chatForm.querySelector("button").getAttribute("data-error") || "Could not send.";
          storedPin = "";
        });
      });
    });
  }
  function pollChat() {
    withPinSoft("/chat/messages", function (url) {
      fetchAuthed(url, { cache: "no-store" }).then(function (r) { return r.ok ? r.json() : null; })
        .then(function (d) { if (d && d.messages) renderChat(d.messages); })
        .catch(function () {});
    });
  }
  function withPinSoft(url, cb) {
    if (!pinRequired || pageUnlocked) { cb(url); return; }
    if (!storedPin) return;
    cb(url);
  }
  setInterval(pollChat, 4000);
  pollChat();

  var printBtn = q("#print-card");
  if (printBtn) printBtn.addEventListener("click", function () { window.print(); });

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
<dialog id="preview" aria-labelledby="preview-title">
  <form method="dialog">
    <h3 id="preview-title" style="margin:0 0 8px">Preview</h3>
    <pre id="preview-body" style="max-height:60vh;overflow:auto;white-space:pre-wrap;background:var(--bg2);border:1px solid var(--line);padding:12px;font:12.5px/1.7 var(--mono);margin:0 0 8px"></pre>
    <p id="preview-note" class="muted" style="font-size:12px;margin:0 0 10px"></p>
    <div class="dlg-actions"><button class="btn" id="preview-close" value="close">{{.T.close}}</button></div>
  </form>
</dialog>
</body>
</html>`

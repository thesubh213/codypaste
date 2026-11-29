# Frontend Architecture

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Frontend
**Related:** [stack § frontend](./stack.md#2-frontend-react--vite-static-spa-no-nextjs) · [ADR-0001](../02-decisions/0001-frontend-delivery.md) · [API](./api.md) · [realtime](./realtime.md)
**Requirements:** FR-A11Y-01..05, FR-TOOL-*, FR-MODE-*, NFR-PERF-04..06

A static SPA. No SSR. The editor is the only heavy route, and it is aggressively split.

## 1. Delivery

| Concern | Decision |
|---|---|
| Build | Vite 6 + React 19 + TypeScript (strict) |
| Rendering | Client-side SPA; marketing pages pre-rendered at build time into static HTML |
| Hosting | CDN/static host (Cloudflare Pages or R2 + Workers). Immutable hashed assets, `Cache-Control: immutable` |
| No SSR | Rationale and numbers: [stack § 2.1](./stack.md#21-why-not-nextjs) · [ADR-0001](../02-decisions/0001-frontend-delivery.md) |
| Routing | File-based route manifest, manual `import()` boundaries per route |
| Env | `VITE_*` inlined at build; per-environment builds from CI; no runtime config server |
| Deploy | Atomic asset upload + index swap; rollback = previous asset set (≤ 60 s) |

Marketing and docs content may also live in a separate static build. That is a content decision, not a reason to operate a server.

## 2. Route map and budget

| Route | Bundle budget (gzip) | Content |
|---|---|---|
| `/` landing | ≤ 100 KB | Static, minimal JS for theme + CTA |
| `/pricing`, `/templates`, `/docs/*` | ≤ 100 KB | Static, searchable |
| `/login`, `/register`, `/reset` | ≤ 120 KB | Auth forms only |
| `/dashboard` | ≤ 160 KB | Workspace/project lists, recent pads |
| `/w/:workspaceId` | ≤ 180 KB | Project shell, tree, settings |
| `/w/:workspaceId/:fileId` | ≤ 250 KB + lazy | Editor route. CodeMirror, collab client, presence |
| Lazy: Monaco ("IDE mode") | separate ≥ 1 MB chunk | Only on explicit opt-in |
| Lazy: xterm.js | separate chunk | Only when the terminal pane opens |
| Lazy: Pyodide | separate chunk, CDN-cached | Only on first Python WASM run |
| Lazy: diff viewer, chart libs | separate chunks | On demand |

CI fails the build when a budget is exceeded. A budget increase requires an ADR note — this prevents the "just 20 KB more" drift that makes editors slow.

## 3. Module layout

```
apps/web/src/
├── routes/                  entry points, one chunk each
├── features/
│   ├── editor/
│   │   ├── EditorShell.tsx      layout, panes, resizers
│   │   ├── CodeMirror.tsx       v6, per-language lazy extensions
│   │   ├── MonacoIDE.tsx        lazy "IDE mode"
│   │   ├── presence.ts          decorations for cursors/selections
│   │   └── languages.ts         lazy language packs
│   ├── collab/
│   │   ├── docStore.ts          Y.Doc lifecycle, one per open file
│   │   ├── syncProvider.ts      WS, reconnect, offline queue
│   │   └── localStore.ts        IndexedDB persistence, bounded
│   ├── files/                   tree, tabs, breadcrumbs, upload
│   ├── history/                 snapshot list, diff viewer, restore
│   ├── chat/                    panel, unread, typing
│   ├── comments/                anchors, threads, mentions
│   ├── run/                     output pane, xterm, runtime picker
│   ├── share/                   invite, roles, link settings
│   └── settings/                profile, prefs, billing
├── design-system/
│   ├── tokens.css               color, spacing, radius, motion
│   ├── primitives/              Button, Dialog, Menu, Toast (a11y-built)
│   └── patterns/                EmptyState, ErrorBoundary, Skeletons
├── lib/
│   ├── api.ts                   typed client from contracts, retries, idempotency keys
│   ├── entitlements.ts          plan gates, never the source of truth
│   ├── keyboard.ts              global shortcut registry, conflict detection
│   ├── analytics.ts             self-hosted events, privacy-scrubbed
│   └── flags.ts                 build-time + runtime flags
└── main.tsx                     router, error boundary, theme
```

Rules:

- Features own their components; cross-feature imports go through `design-system` or `lib`.
- Nothing in `features/editor` may import `features/chat` directly — the shell composes panels via slots.
- No component fetches directly; data comes from `lib/api` or a store.

## 4. State model

| State kind | Owner | Examples |
|---|---|---|
| **Document content** | Yjs (`Y.Doc` per file) | text, presence, comment anchors |
| **Server cache** | TanStack Query | project tree, members, snapshots, plan |
| **UI/ephemeral** | Zustand | open tabs, panel sizes, theme, run panel state |
| **Route** | Router | current file, workspace |
| **Persisted local** | IndexedDB | unsent updates, recent files, draft names |

Hard rules:

1. Document text exists in exactly one place: Yjs. Never copy it into React state for rendering the editor.
2. Never write server cache into Yjs or vice versa.
3. Derived UI state (outline, minimap) subscribes to Yjs with selectors and throttles (≤ 10 Hz) to avoid re-render storms.
4. The editor never re-renders on every keystroke: CodeMirror owns its DOM; React renders the shell.

## 5. Editor integration

**Default: CodeMirror 6.**

- Bundle is a fraction of Monaco; language support is lazy per language.
- `y-codemirror.next` provides collab + awareness decorations (remote cursors, selections).
- Keymaps are composable; we keep Vim/Emacs optional extensions lazy.
- Large files: CodeMirror handles viewport rendering efficiently; we cap file size at 2 MB.

**Optional: Monaco "IDE mode"** ([FR-TOOL-04](../00-product/requirements.md#14-language-tooling-fr-tool)):

- Lazy-loaded only when the user enables it, with an explicit "loads ~1 MB" note.
- `y-monaco` binding for collaboration.
- Used for LSP/intellisense where CodeMirror's LSP support is weaker; the LSP service is a separate, quota-bound backend.
- Preference is remembered; the document model is identical, so switching editors does not change content.

Both editors must pass the same contract test suite: typing, paste, undo, multi-cursor, presence decorations, IME input, and large-file scroll performance.

## 6. Performance rules

Mandatory techniques:

| Technique | Applies to |
|---|---|
| Route-level `import()` | All routes |
| `React.lazy` + Suspense boundaries | Every panel not visible on first paint |
| Web workers | Prettier, ESLint, Pyodide, diff computation, search index building |
| Virtualization | File tree (500+ nodes), chat history, snapshot list, long comment threads |
| `content-visibility: auto` | Offscreen panes (chat, run output) |
| `requestIdleCallback` | Prefetching next-likely file, warming language packs |
| `prefers-reduced-motion` | All transitions; default subtle |
| No layout thrash on typing | Editor owns DOM; presence painted in a separate layer |
| Font strategy | System UI stack for chrome; one mono variable font subset for code, `font-display: swap`, preloaded |
| Image policy | SVG icons inlined, no raster sprites, avatars at 2 sizes max |
| Memory budget | Close inactive docs after 10 min (state stays local in IndexedDB) |

Instrumentation: RUM marks for `editor_ready`, `first_remote_edit`, `run_first_chunk`, `snapshot_open`; long-task observer reports > 50 ms tasks during typing. Field data feeds [NFR-PERF-01..06](../00-product/requirements.md#5-performance-nfr-perf).

## 7. Accessibility

WCAG 2.2 AA is a release gate ([FR-A11Y-01](../00-product/requirements.md#19-accessibility-and-compatibility-fr-a11y)).

| Area | Implementation |
|---|---|
| Semantics | Native elements first; ARIA only where native is insufficient. Headings in order, landmarks, skip link |
| Focus | Visible focus ring token, never `outline: none` without replacement; focus trap in dialogs; restore focus on close |
| Keyboard | Every action has a shortcut or is reachable; shortcut registry detects conflicts; `?` opens a help sheet |
| Editor | Screen-reader mode announces line/column and collaborator joins; CodeMirror's a11y extensions enabled; presence changes announced via a polite live region, rate-limited |
| Live regions | One polite region for presence/run events, one assertive for errors; never per-keystroke |
| Contrast | Tokens tested (remote cursor colors ≥ 4.5:1 against editor background, both themes) |
| Motion | `prefers-reduced-motion` disables non-essential transitions; no parallax |
| Zoom | 200% zoom without loss of function; responsive down to 360 px |
| Testing | axe-core in CI on key routes, manual NVDA + VoiceOver pass per phase, keyboard-only scripted flow |

## 8. Responsive and mobile

| Breakpoint | Behavior |
|---|---|
| ≥ 1280 px | Three panes (tree, editor, chat/run), resizable |
| 768–1279 px | Two panes; chat/run as drawers |
| < 768 px | Editor-first, tabs, drawers for tree/chat/run; no split view |
| Mobile | Read/edit supported; terminal and IDE mode hidden with an explanation; run output as a sheet |

Mobile is a supported read/write experience, not a full IDE replacement — stated in-product rather than silently degraded ([FR-A11Y-04](../00-product/requirements.md#19-accessibility-and-compatibility-fr-a11y)).

## 9. Browser support

| Browser | Minimum | Notes |
|---|---|---|
| Chrome/Edge | Last 2 versions | Reference |
| Firefox | Last 2 versions | IME and a11y verified |
| Safari | 16.4+ | IndexedDB and WS behavior tested |
| iOS Safari | 16.4+ | Keyboard quirks documented; external keyboard tested |
| Android Chrome | Last 2 versions | Soft-keyboard handling |

Unsupported browsers get a clear banner, not a broken editor. We test the matrix in CI with Playwright where possible and manually per release otherwise.

## 10. Error handling and offline

- **Error boundaries** per route and per panel; a crashed chat panel never kills the editor.
- **Sync banner** states: `connected`, `reconnecting`, `offline (changes saved locally)`, `read-only`, `rate-limited`.
- **Offline:** Yjs local persistence keeps edits; on reconnect the client syncs. Bounded quota (50 MB) with eviction of oldest closed docs.
- **Conflict-free by design:** there is no "conflict dialog" for text. Restores and permission changes use explicit, server-driven states.
- **Failed saves** never silently drop: the unsent queue is surfaced in the banner and retried with backoff.
- **Telemetry on errors** excludes file content and user text ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)).

## 11. Design system and motion

- Token-driven (CSS custom properties), light/dark, high-contrast variant.
- Motion is functional: 120–200 ms for panels, spring for drawers, no decorative animation in the editor.
- Every interactive element has hover, focus-visible, active, disabled, and loading states defined.
- Density: a compact mode for interview mode (larger type, fewer controls).
- Empty states carry the primary action, never a dead end.
- No modal for destructive actions without typed confirmation only for irreversible account/workspace deletion.

## 12. Testing hooks

Frontend test obligations: [testing](../03-operations/testing.md). Component tests for primitives and a11y; Playwright E2E for create → share → edit → run → restore; visual regression on the editor shell and presence rendering; bundle-budget gate; Lighthouse CI budgets.

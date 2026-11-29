# ADR-0001: Static SPA with Vite; no Next.js / SSR

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Frontend
- **Related:** [stack § 2](../01-architecture/stack.md#2-frontend-react--vite-static-spa-no-nextjs) · [frontend](../01-architecture/frontend.md) · FR-A11Y-*, NFR-PERF-04..06, NFR-COST-01
- **Supersedes:** "Frontend: React with Next.js" in the source report's stack recommendation

## Context

The source report proposes **Next.js** for "SSR/SEO support" plus an SPA editor. Two audiences are being conflated:

1. **Public, crawlable pages** (landing, pricing, templates, docs) — these need static HTML and fast first paint. They do not need a server per request.
2. **Private, authenticated, long-lived app pages** (dashboard, editor) — these are not indexed by crawlers, are highly interactive, and depend on a WebSocket connection. SSR provides no benefit and adds a server hop.

Constraints: a 2–4 person team, a cost target of ≤ $90/mo at beta ([NFR-COST-04](../00-product/requirements.md#10-cost-and-operability-nfr-cost-nfr-maint)), and a latency target of p95 < 1.5 s to an editable session ([NFR-PERF-03](../00-product/requirements.md#5-performance-nfr-perf)).

## Decision

Build the client as a **static React 19 + TypeScript SPA served from a CDN, built with Vite**. Pre-render marketing/template/docs content at build time. **No SSR framework, no Next.js, no server runtime for pages.**

## Options considered

| Option | Pros | Cons | Cost at our scale |
|---|---|---|---|
| **Vite static SPA** | `dist/` deployable anywhere; edge-cached; zero server cost at any traffic; instant rollback; no framework router/server coupling | No per-request HTML for private pages (acceptable); SEO handled by build-time prerender | **$0** hosting; one build |
| Next.js (App Router) | SSR/RSC, file routing, image optimization | A Node server fleet for SSR; RSC complexity; frequent breaking changes; editor route still client-heavy; caching harder | 1+ server process, deploy complexity, higher p95 for first byte |
| Next.js static export | Same static benefit | Framework weight and constraints for no gain over Vite; awkward escape hatches | Similar to Vite but heavier |
| Astro (+ React islands) | Excellent static content, small JS | Two frameworks for app UI; editor is one large SPA island | Extra build complexity |
| Remix | Good data loading | Same SSR cost as Next; snapshot/realtime model fits poorly | Server runtime |
| SvelteKit static | Smaller runtime | Thinner editor/collab ecosystem ([stack § 2.2](../01-architecture/stack.md#22-why-react-and-when-it-would-not-be)) | Comparable |

## Consequences

**Positive**

- Hosting cost is independent of traffic; the CDN absorbs spikes (e.g. a viral pad).
- No page server to patch, scale, or secure; the attack surface is the API only.
- Deploy is an asset upload + index swap; rollback is ≤ 60 s and needs no runtime rollback.
- Forces a clean client/server contract (REST + WS) instead of server-only data paths that would later need duplication for the editor.

**Negative / accepted**

- No per-request HTML for authenticated screens; first paint is a JS shell. Mitigated by budgets ([frontend § 2](../01-architecture/frontend.md#2-route-map-and-budget)) and prerendering public routes.
- SEO for user content is not provided (not a goal; private content must not be indexed).
- Some Next.js conveniences (font/image optimization, server actions) are replaced by explicit tooling (e.g. `unplugin-fonts`, `vite-imagetools`).

**Neutral**

- React is retained for ecosystem reasons; the decision is about *delivery*, not the framework. Swapping React for Svelte later would not change hosting.

## Verification

- Bundle budgets pass in CI for every route ([frontend § 2](../01-architecture/frontend.md#2-route-map-and-budget)).
- Lighthouse LCP p75 ≤ 2.5 s on a 4G profile for the editor shell.
- Beta hosting bill has no page-rendering line item.

## Revisit if

- Marketing grows into a content business requiring per-request personalization or ISR.
- Search engines must index a public template gallery with thousands of dynamic pages (then: static generation at build, not SSR).

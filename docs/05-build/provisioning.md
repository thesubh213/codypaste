# Build Requirements and Provider Provisioning

**Status:** Draft `v0.1` · 2026-11-20
**Owners:** Founders, Platform
**Related:** [stack](../01-architecture/stack.md) · [costs](../03-operations/costs.md) · [deployment](../03-operations/deployment.md) · [security](../03-operations/security.md) · [roadmap](../04-delivery/roadmap.md)

Everything you must create, sign up for, and copy before CodyPaste can run in production — plus the console path for each, the cost-optimized choice, and the traps that turn a $45/month plan into $400.

> **Implemented website:** the marketing site at `https://codypaste.link` and its
> Oracle Cloud + Cloudflare setup are maintained privately, outside this repository.
> This document remains the
> provisioning plan for the hosted application and CLI infrastructure.

> **Cost-optimized principle:** Nothing in Phase 0–2 costs money except a domain. Every provider below has a free tier that covers public beta. You buy nothing until a dashboard proves you need it ([§ 10](#10-what-not-to-buy-yet)).
>
> **UI caveat:** Provider consoles move controls frequently. Each step gives the current path *and* what to search for if the label has moved. Treat the path as a hint, the key name as the contract.

---

## 1. What you need, by phase

Check items off in order. You cannot start a phase until its row is complete.

### Phase 0 — Development (today)

- [ ] A development machine: 4+ cores, 8 GB RAM, Docker, Node 22, pnpm 9
- [ ] A GitHub repository (private) for `codypaste`
- [ ] A domain (or a subdomain of one you own) — reserved, not yet serving
- [ ] Local `.env` generated from `.env.example` (no cloud accounts required)
- [ ] `openssl` available (for local signing keys)

**Cloud accounts needed: none.** `docker compose up` runs the whole product, including WASM execution, offline.

### Phase 1 — Public beta

- [ ] Cloudflare account (free) + domain moved to Cloudflare DNS
- [ ] Cloudflare Pages project (static SPA)
- [ ] Cloudflare R2 bucket + API token
- [ ] Cloudflare Turnstile widget (abuse control)
- [ ] Google Cloud project + OAuth client (login)
- [ ] GitHub OAuth App (login)
- [ ] PostgreSQL (Neon free **or** self-hosted on the VM — [§ 5.2](#52-postgresql-choose-one))
- [ ] One Linux VM with a public IP ([§ 5.9](#59-compute-one-vm))
- [ ] Resend account + verified sending domain
- [ ] Sentry project (errors)
- [ ] Grafana Cloud stack (metrics/logs/traces)
- [ ] Cloudflare Tunnel (so the origin is never publicly exposed)

### Phase 2 — Persistence and trust

- [ ] Nothing new. This phase is code, schema, and tests.
- [ ] Confirm DB free-tier headroom against the projection ([§ 5.2](#52-postgresql-choose-one))

### Phase 3 — Execution

- [ ] A second VM for the runner (can start as the same VM with strict limits, not recommended beyond beta)
- [ ] Runner signing keys + image registry access
- [ ] GitHub App (private repo import) — [§ 5.5](#55-github-app-repository-import)

### Phase 4 — Business

- [ ] Stripe account (test mode is free) + products/prices + webhook endpoint
- [ ] JaaS (8x8) app for embedded video — free to 25 MAU
- [ ] Legal: Terms of Service, Privacy Policy, support inbox, DMCA/takedown contact

### Phase 5 — Scale

- [ ] Nothing until a trigger fires. Then: managed queue, search engine, Redis, multi-region ([§ 10](#10-what-not-to-buy-yet)).

---

## 2. The honest monthly cost

| Stage | What you are paying for | Monthly |
|---|---|---|
| Phase 0 | Nothing (local only) | **$0** |
| Phase 1 beta | Domain (amortized) + 1 VM + everything else free tier | **$6–26** |
| Phase 1 beta, no VM (PaaS) | Domain + free PaaS tier | **$1–3** |
| Phase 2 | Same as Phase 1 | **$6–26** |
| Phase 3 | + runner VM | **$12–50** |
| Phase 4 | + Stripe fees on revenue only | **$12–50 + 3%** |
| Growth (10k DAU) | 2 VMs, bigger DB, runner | **$300–650** |

If your bill in beta exceeds **$30**, something is provisioned wrong. [§ 10](#10-what-not-to-buy-yet) lists the usual suspects.

---

## 3. Complete secret inventory

The authoritative list. Every value here maps to a variable in `.env.example` ([§ 8](#8-env-example-the-canonical-template)).

| Variable | Source | Phase | Required | Safe to expose to browser |
|---|---|---|---|---|
| `DATABASE_URL` | Postgres provider | 1 | Yes | No |
| `DATABASE_URL_DIRECT` | Postgres provider (non-pooled) | 1 | Yes (migrations) | No |
| `SESSION_SECRET` | You generate | 1 | Yes | No |
| `BETTER_AUTH_SECRET` | You generate | 1 | Yes | No |
| `ANON_IDENTITY_SECRET` | You generate | 1 | Yes | No |
| `LEASE_SIGNING_KEY` | You generate (Ed25519) | 2 | Yes (LAN mode) | No |
| `LEASE_VERIFY_KEYS` | Derived from signing key | 2 | Yes (relay) | Public in relay image |
| `LEASE_KEY_ID` | You choose (`k1`, `k2`…) | 2 | Yes | Public |
| `GOOGLE_CLIENT_ID` | Google Cloud | 1 | Yes | No (server-side flow) |
| `GOOGLE_CLIENT_SECRET` | Google Cloud | 1 | Yes | No |
| `GITHUB_CLIENT_ID` | GitHub OAuth App | 1 | Yes | No |
| `GITHUB_CLIENT_SECRET` | GitHub OAuth App | 1 | Yes | No |
| `GITHUB_APP_ID` | GitHub App | 3 | Optional | No |
| `GITHUB_APP_CLIENT_ID` | GitHub App | 3 | Optional | No |
| `GITHUB_APP_CLIENT_SECRET` | GitHub App | 3 | Optional | No |
| `GITHUB_APP_PRIVATE_KEY` | GitHub App (`.pem`) | 3 | Optional | No |
| `GITHUB_APP_WEBHOOK_SECRET` | GitHub App | 3 | Optional | No |
| `R2_ACCOUNT_ID` | Cloudflare dashboard | 1 | Yes | No |
| `R2_ACCESS_KEY_ID` | Cloudflare R2 token | 1 | Yes | No |
| `R2_SECRET_ACCESS_KEY` | Cloudflare R2 token | 1 | Yes | No |
| `R2_BUCKET` | You choose | 1 | Yes | No |
| `R2_ENDPOINT` | Derived from account ID | 1 | Yes | No |
| `TURNSTILE_SITE_KEY` | Cloudflare Turnstile | 1 | Yes | **Yes** (`VITE_`) |
| `TURNSTILE_SECRET_KEY` | Cloudflare Turnstile | 1 | Yes | No |
| `IP_HASH_SALT` | You generate | 1 | Yes | No |
| `RESEND_API_KEY` | Resend | 1 | Yes | No |
| `EMAIL_FROM` | Your verified domain | 1 | Yes | No |
| `SENTRY_DSN` | Sentry | 1 | Yes | **Yes** (`VITE_`) |
| `SENTRY_AUTH_TOKEN` | Sentry | 1 | CI only | No |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Grafana Cloud | 1 | Yes | No |
| `OTEL_EXPORTER_OTLP_HEADERS` | Grafana Cloud token | 1 | Yes | No |
| `RUNNER_TOKEN` | You generate | 3 | Yes (T1+) | No |
| `CODYPASTE_RELAY_TOKEN` | You generate | 2 | Yes (LAN) | No |
| `STRIPE_SECRET_KEY` | Stripe | 4 | Yes | No |
| `STRIPE_WEBHOOK_SECRET` | Stripe webhook | 4 | Yes | No |
| `STRIPE_PRICE_*` | Stripe products | 4 | Yes | **Yes** (`VITE_`) |
| `JAAS_APP_ID` | 8x8 JaaS | 4 | Optional | **Yes** (`VITE_`) |
| `JAAS_KID` | 8x8 JaaS | 4 | Optional | No |
| `JAAS_PRIVATE_KEY` | 8x8 JaaS | 4 | Optional | No |
| `DEPLOY_SSH_KEY` | You generate | 1 | CI only | No |
| `REGISTRY_TOKEN` | GitHub (GHCR) | 1 | CI only | No |
| `CLI_RELEASE_SIGNING_KEY` | You generate (Ed25519) | 2 | CI only (release) | No |
| `CLI_RELEASE_PUBLIC_KEY` | Derived; published at `get.codypaste.link/key.pub` | 2 | Reference | **Yes (public)** |

> **Rule:** anything with `VITE_` is compiled into the browser bundle. If it is not already public information, it does not get that prefix. Review this table whenever you add a variable.

---

## 4. Order of operations

Do these in order — later steps read values from earlier ones.

```mermaid
flowchart LR
    D[Domain] --> CF[Cloudflare<br/>DNS + Pages + R2 + Turnstile]
    CF --> PG[Postgres]
    CF --> VM[VM behind Tunnel]
    PG --> VM
    VM --> ENV[.env on server]
    CF --> ENV
    G[Google OAuth] --> ENV
    GH[GitHub OAuth/App] --> ENV
    R[Resend + DNS] --> ENV
    S[Sentry + Grafana] --> ENV
    ENV --> DEPLOY[First deploy]
    DEPLOY --> ST[Stripe / JaaS<br/>Phase 4 only]
```

---

## 5. Provider setup, step by step

### 5.1 Cloudflare (DNS, static hosting, object storage, abuse control)

One free account covers five needs. This is the highest-leverage signup in the project.

**5.1.1 Account and DNS**

1. `dash.cloudflare.com` → **Sign up**. Email verification required.
2. **Add a site** → enter your domain → select **Free** plan.
3. Cloudflare shows two nameservers. At your registrar, replace the existing nameservers with those two. Propagation is usually < 1 h, up to 24 h.
4. Dashboard → **SSL/TLS** → set mode **Full (strict)** once the origin has a certificate; **Flexible** only while nothing is served.
5. Enable **Always Use HTTPS**, **Automatic HTTPS Rewrites**, and **HSTS** (preload off until you are certain).

*Keys produced:* none. *Cost:* $0.

**5.1.2 Static SPA (Pages)**

1. Dashboard → **Workers & Pages** → **Create** → **Pages** → **Connect to Git**.
2. Authorize GitHub, pick the `codypaste` repo.
3. Build settings: framework **None**, build command `pnpm --filter web build`, output directory `apps/web/dist`, root `/`.
4. Add environment variables `VITE_*` ([§ 8](#8-env-example-the-canonical-template)) — these are public by design.
5. Deploy. Attach the custom domain under **Custom domains** → `codypaste.link`, and let Cloudflare create the DNS record.

*Free limits:* unlimited requests and bandwidth, 500 builds/month, 20,000 files per deployment, 25 MiB per file. **That is more than enough forever at this stage.** Do not buy Pro for hosting.

*Keys produced:* none (the CI deploy hook is optional and secret).

**5.1.3 Object storage (R2)**

1. Dashboard → **R2** → **Create bucket** → name `codypaste-prod`, location **Automatic** (or the closest region), **Create**.
2. On the bucket/overview page, copy the **Account ID** from the R2 overview (top right or in the S3 endpoint URL).
3. **Manage API tokens** (may appear as **API** → **Manage API Tokens**) → **Create API token**.
4. Name `codypaste-app`, permission **Object Read & Write**, **Apply to specific buckets only** → `codypaste-prod`. Scope it — a bucket-scoped token cannot touch anything else.
5. **Create API Token**. Copy the **Access Key ID** and **Secret Access Key**. The secret is shown **once**; store it in your password manager immediately.

*Values:*
```
R2_ACCOUNT_ID=<32-hex account id>
R2_ENDPOINT=https://<R2_ACCOUNT_ID>.r2.cloudflarestorage.com
R2_BUCKET=codypaste-prod
R2_ACCESS_KEY_ID=<access key id>
R2_SECRET_ACCESS_KEY=<secret access key>
```

*Free limits:* 10 GB storage/month, 1M Class A ops, 10M Class B ops, **zero egress fees**. Beta uses < 2 GB. *Cost:* $0.

**5.1.4 Abuse control (Turnstile)**

1. Dashboard → **Turnstile** (under Security) → **Add widget**.
2. Widget name `codypaste-web`, hostnames: `codypaste.link`, `*.codypaste.link`, `localhost`. Widget mode **Managed** (lets Cloudflare decide when to challenge — fewer false positives than Always On).
3. **Create**. Copy **Site Key** (public → `VITE_TURNSTILE_SITE_KEY`) and **Secret Key** (server → `TURNSTILE_SECRET_KEY`).

*Cost:* $0, no MAU limit. Use it only on anonymous pad creation and signup, not on every request.

**5.1.5 Origin ingress (Tunnel)**

1. Dashboard → **Zero Trust** → **Networks** → **Tunnels** → **Create a tunnel** → **Cloudflared** connector.
2. Name `codypaste-prod`. Copy the tunnel token.
3. Add a **Public hostname**: `api.codypaste.link` → service `http://localhost:3000`; `sync.codypaste.link` → same service (WebSockets pass through).
4. Install `cloudflared` on the VM as a systemd service with that token.

This replaces an ALB, a public IP, and a firewall rule. *Cost:* $0. The VM's only inbound need is outbound tunnel traffic.

**5.1.6 WAF and rate rules**

1. Dashboard → **Security** → **WAF** → managed rules: enable **Cloudflare Managed Ruleset** (free).
2. **Security** → **WAF** → **Rate limiting rules** (free tier allows one rule): limit `POST /v1/pads` by IP to a generous burst. Server-side limits in the app are the real control; this is a coarse backstop.
3. **Security** → **Bots** → enable **Bot Fight Mode**.

---

### 5.2 PostgreSQL (choose one)

Two honest options. Pick based on what you value more: **managed backups** or **lowest cost and no cold starts**.

#### Option A — Neon free (recommended for beta)

1. `neon.tech` → **Sign up with GitHub**.
2. **Create project** → name `codypaste`, region closest to your users (Singapore for Asia), Postgres 16.
3. Copy **two** strings from **Connect**:
   - **Pooled** connection string → `DATABASE_URL` (use `-pooler` host; this is what the app uses)
   - **Direct** connection string → `DATABASE_URL_DIRECT` (migrations, jobs that need session settings)
4. Note the **instant restore history** (6 h on Free) — this is your PITR window, not 30 days. Verify it in the console before relying on it.

*Free tier (verified 2026-11-20):* 100 projects, 10 branches each, **100 CU-hours per project/month**, **1 GB storage per project** (20 GB account-wide), 5 GB network transfer, **scales to zero after 5 min — and this cannot be disabled on Free**, max 2 CU (≈ 8 GB RAM), 6-hour instant restore history, 1 manual snapshot.

> **Cost trap — read this.** A month is ~730 hours. At the **0.25 CU minimum**, keeping the database awake would cost ~182 CU-hours — **82% over the 100 CU-hour allowance**. Neon's own FAQ puts it plainly: 100 CU-hours ≈ **400 hours of a 0.25 CU compute**. You have two mitigating facts and one real risk:
>
> 1. **Scale-to-zero cannot be disabled on Free**, so idle time genuinely costs nothing. Accept a **300–500 ms first-query latency** after idle; your pool reconnects. This is what the tier is designed for.
> 2. **No overage billing on Free** — you get suspended, not charged. So the failure mode is an **outage**, not a surprise invoice.
> 3. **The real risk is storage, not compute.** 1 GB per project is a hard wall at [Phase 2](../01-architecture/data-model.md#81-database-size-against-provider-tiers), where snapshots push usage past 1 GB. When that happens the *right* answer is usually reducing history retention, not upgrading.
>
> **Do this:** alert on `pg_database_size` hitting **70% of 1 GB**, and on CU-hour consumption at **70 CU-hours**. Both are visible in the Neon console and via SQL.

#### Options deliberately not chosen

| Service | Why not now |
|---|---|
| AWS RDS / Cloud SQL | $15–50/mo minimum for what Neon does free |
| Supabase free | Pauses projects after inactivity; auth/storage bundled we do not need |
| PlanetScale | MySQL, not Postgres; our schema uses Postgres FTS, arrays, `SKIP LOCKED` |
| Neon Launch | ≈ $19/mo usage-based, no minimum — buy when the 1 GB cap or scale-to-zero actually hurts |

#### Option B — Self-hosted Postgres on the app VM (cheapest, most ops)

Run Postgres 16 in the same Docker Compose, store data on an attached volume, and dump nightly to R2 with `pg_dump | gzip`.

- **Pros:** $0, no cold starts, no CU-hour ceiling, no vendor, one host to reason about.
- **Cons:** you own backups, upgrades, and restore drills. A lost VM without a verified dump is lost data.
- **Only choose this if** you will actually run the restore drill from [deployment § 7](../03-operations/deployment.md#7-backups-and-disaster-recovery).

#### Options deliberately not chosen

| Service | Why not now |
|---|---|
| AWS RDS / Cloud SQL | $15–50/mo minimum for what Neon does free |
| Supabase free | Pauses projects after inactivity; auth/storage bundled we do not need |
| PlanetScale | MySQL, not Postgres; our schema uses Postgres FTS, arrays, `SKIP LOCKED` |
| Neon Launch | $19/mo — buy only when CU-hours are actually exceeded |

*Keys produced:* `DATABASE_URL`, `DATABASE_URL_DIRECT`. *Cost:* $0 (Option A or B).

---

### 5.3 Google OAuth (login)

The console was renamed. In 2026 the OAuth work happens under **Google Auth Platform**, not the old "OAuth consent screen" page.

1. `console.cloud.google.com` → create or select a project (`codypaste`).
2. **APIs & Services** → **OAuth consent screen** (it may redirect to **Google Auth Platform**) → **Get started**.
3. **App information:** app name `CodyPaste`, user support email, developer contact email.
4. **Audience:** choose **External** (public signup) or **Internal** (Workspace-only). External starts in **Testing** with a 100-test-user cap; you must **Publish** before beta.
5. **Contact information** → agree to the policy → **Create**.
6. **Google Auth Platform** → **Clients** → **Create client**.
7. Application type **Web application**, name `codypaste-web`.
8. **Authorized JavaScript origins:** `https://codypaste.link`, `https://staging.codypaste.link`, `http://localhost:5173`.
9. **Authorized redirect URIs:** `https://codypaste.link/v1/auth/oauth/google/callback`, same for staging and `http://localhost:3000/v1/auth/oauth/google/callback`. **These must match exactly**, including `/v1` and the path.
10. **Create** → copy **Client ID** and **Client secret**.

Scopes used by the app: `openid`, `email`, `profile`. Nothing else — no Drive, no Gmail.

*Cost:* $0. *Keys produced:* `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET`.

> **Common failure:** redirect URI mismatch (`redirect_uri_mismatch`). It is almost always a trailing slash, `http` vs `https`, or a missing `/v1`.

---

### 5.4 GitHub OAuth App (login)

Distinct from the GitHub App in §5.5. This one is only for "Sign in with GitHub".

1. GitHub → **Settings** → **Developer settings** → **OAuth Apps** → **New OAuth App**.
2. Application name `CodyPaste`, homepage `https://codypaste.link`.
3. **Authorization callback URL:** `https://codypaste.link/v1/auth/oauth/github/callback`. GitHub allows one URL per app — create a second OAuth App for staging/local, or use a localhost callback for development.
4. **Register application** → copy **Client ID** → **Generate a new client secret** → copy it (shown once).

Scopes: `read:user`, `user:email`. Never request `repo` for login.

*Cost:* $0. *Keys produced:* `GITHUB_CLIENT_ID`, `GITHUB_CLIENT_SECRET`.

---

### 5.5 GitHub App (repository import)

Only for Phase 3 private-repo import. **Skip until then** — public import needs no app at all (unauthenticated REST, rate-limited).

1. GitHub → **Settings** → **Developer settings** → **GitHub Apps** → **New GitHub App**.
2. Name `CodyPaste Importer`, homepage `https://codypaste.link`.
3. **Webhook:** URL `https://api.codypaste.link/v1/git/webhook`, secret = a random 32-byte string (`openssl rand -hex 32`). Subscribe only to `installation` and `installation_repositories`.
4. **Repository permissions:** **Contents: Read-only** (required for clone/import), **Metadata: Read-only** (mandatory, implied). Nothing else — no Actions, no Workflows, no Secrets.
5. **Where can this GitHub App be installed?** Any account (needed for customers) or only this account (private beta).
6. **Create GitHub App** → note **App ID** and **Client ID** → **Generate a private key** → a `.pem` downloads once.
7. **Install App** → install on the target repo/org. The installation ID is the number at the end of the settings URL; the app stores it per workspace.

Store the `.pem` in a secret manager, not the repo. Put the newlines in an env var as `\n` escapes, or mount it as a file and point `GITHUB_APP_PRIVATE_KEY_PATH` at it (preferred).

*Cost:* $0. *Keys produced:* `GITHUB_APP_ID`, `GITHUB_APP_CLIENT_ID`, `GITHUB_APP_CLIENT_SECRET`, `GITHUB_APP_PRIVATE_KEY`, `GITHUB_APP_WEBHOOK_SECRET`.

---

### 5.6 Resend (transactional email)

Free tier is **3,000 emails/month but 100/day** — enough for beta, and the daily cap is the one that bites during a launch spike.

1. `resend.com` → **Sign up**.
2. **Domains** → **Add domain** → `codypaste.link` (or `mail.codypaste.link` for isolation).
3. Resend shows DNS records. At Cloudflare DNS add exactly:
   - **MX** record (for the region Resend shows)
   - **TXT SPF** record (`v=spf1 include:amazonses.com ~all` or as shown — **merge with an existing SPF, never add a second one**)
   - **TXT DKIM** record (`resend._domainkey`)
   - Optional but recommended: **DMARC** `_dmarc` TXT (`v=DMARC1; p=none; rua=mailto:dmarc@codypaste.link`)
4. Wait for **Verified** (minutes to 48 h).
5. **API Keys** → **Create API Key** → permission **Sending access**, domain `codypaste.link` → copy the key (shown once).

*Values:* `RESEND_API_KEY`, `EMAIL_FROM=CodyPaste <no-reply@codypaste.link>`, `EMAIL_REPLY_TO=support@codypaste.link`.

**Before the domain is verified**, Resend only delivers to the address you signed up with. That is enough to develop against.

*Cost:* $0 → $20/mo when you exceed 3,000/month or need more than 100/day.

| Alternative | Verdict |
|---|---|
| Amazon SES | Cheapest at volume ($0.10/1k) but needs production access approval and more DNS work — switch at > 20k emails/mo |
| Postmark | Better deliverability, $15/mo — keep as fallback if deliverability drops |
| Mailgun / SendGrid | Free tiers shrank; no advantage here |

---

### 5.7 Sentry (errors)

1. `sentry.io` → **Create project** → platform **React** for the web, and a second project **Node** for the API. Two DSNs is clearer than one.
2. Copy each **DSN** → `VITE_SENTRY_DSN` (web) and `SENTRY_DSN` (api).
3. **Settings** → **Auth Tokens** → create a token with `project:releases` → `SENTRY_AUTH_TOKEN` (CI only, for source maps).
4. Turn on **PII scrubbing**: Settings → **Security & Privacy** → **Scrub Sensitive Data**, and add our own `beforeSend` filter ([security § 5](../03-operations/security.md#5-transport-and-application-security)).

*Free Developer plan:* 5k errors/month, 1 user, 30-day retention. Adequate through beta.

*Cost:* $0 → $26/mo only if you exceed 5k errors. Fix the errors instead; that is the point of the free tier.

---

### 5.8 Grafana Cloud (metrics, logs, traces)

1. `grafana.com` → **Create free account** → create a stack (choose the region closest to your VM).
2. From the stack page copy:
   - **OTLP endpoint** (e.g. `https://otlp-grafana-prod-<region>.grafana.net/otlp`)
   - **Instance ID** and a **token** — create an **Access Policy token** with scopes `metrics:write`, `logs:write`, `traces:write`. The Basic auth header is `Authorization: Basic base64(<instanceId>:<token>)`.
3. Import the dashboards from [observability § 6](../03-operations/observability.md#6-dashboards) once the first metrics arrive.

*Free tier:* 10,000 metric series, 50 GB logs, 50 GB traces, 14-day retention. This is more than beta needs by a wide margin.

*Cost:* $0. **Do not** buy Datadog ($15+/host) — the only thing it adds at this stage is a bill.

---

### 5.9 Compute (one VM)

The provider matters less than the region. Pick the one closest to your beta users.

| Provider | Instance | Spec | Monthly | Notes |
|---|---|---|---|---|
| **Hetzner Cloud** | CX22 / CPX11 | 2 vCPU / 4 GB / 40 GB | **≈ €4–8** | Cheapest reputable; Singapore + EU + US regions |
| DigitalOcean | Basic Droplet | 2 vCPU / 2 GB | **$18–24** | Better docs, DO Gradient for a later PaaS |
| Vultr | Cloud Compute | 2 vCPU / 4 GB | **$18–24** | Good Asia coverage |
| Fly.io / Render | Shared | varies | **$0–7** | Fastest start; less control over WebSockets and runners |
| AWS EC2 | t3.small | 2 vCPU / 2 GB | **$15–30** | Only if you need AWS for other reasons |

**Recommendation:** Hetzner CX22. At beta load you will use a fraction of it.

Setup:

1. Create the server with **Ubuntu 24.04**, an SSH key (no password login), and a firewall allowing only SSH from your IP. No HTTP/HTTPS — Cloudflare Tunnel handles ingress.
2. Cloud-init: install Docker, `cloudflared`, `ufw`, `unattended-upgrades`, create a `deploy` user.
3. Point the tunnel at it (§5.1.5). Verify `https://api.codypaste.link/healthz` over HTTPS.

*Cost:* $6–24/mo. **Do not** add a load balancer, NAT gateway, or managed K8s at this stage ([ADR-0006](../02-decisions/0006-deployment-topology.md)).

---

### 5.10 Stripe (Phase 4 only)

Test mode is free and unlimited. **Do not enable live mode until A1 is validated** ([risks § 2](../04-delivery/risks.md#2-assumptions-to-validate)).

1. `dashboard.stripe.com` → create account → stay in **Test mode** (toggle, top right).
2. **Developers** → **API keys** → copy **Publishable key** (`pk_test_…`) and **Secret key** (`sk_test_…`).
3. Better: **Create restricted key** with write access to Checkout, Billing, Customers, Subscriptions only → use that as `STRIPE_SECRET_KEY`.
4. **Product catalog** → create **Pro** (monthly + yearly) and **Team** (per seat) → copy each **Price ID** (`price_…`).
5. **Developers** → **Webhooks** → **Add endpoint** → `https://api.codypaste.link/v1/billing/webhook` → events: `checkout.session.completed`, `customer.subscription.created|updated|deleted`, `invoice.paid`, `invoice.payment_failed` → copy the **Signing secret** (`whsec_…`).
6. Install the Stripe CLI and run `stripe listen --forward-to localhost:3000/v1/billing/webhook` for local webhook testing.

*Cost:* $0 fixed + 2.9% + $0.30 per successful charge. **Never** store card data.

---

### 5.11 8x8 JaaS (Phase 4 video)

> **Change from the source report:** `meet.jit.si` **no longer supports embedding**. Any plan that says "Jitsi iframe embed" means **JaaS (Jitsi as a Service)** from 8x8 now. Update [stack § 8](../01-architecture/stack.md#8-auth-media-and-vendors) and [feature-matrix](../00-product/feature-matrix.md) accordingly — the intent (no per-minute cost at launch) is unchanged.

1. `jaas.8x8.vc` → sign in with Google → create an **App** → note the **App ID**.
2. Create an **API key**: note the **`kid`** and download the **private key** (JWT signing).
3. The server mints a short-lived JWT per room with `sub` = app ID, `aud` = `jitsi`, `context.user` and `moderator` claims from the session role.
4. Embed via the IFrame API with `configOverwrite` disabling recording and limiting video quality.

*Free tier:* up to **25 monthly active users** (a unique user in a meeting with ≥ 2 participants). Beyond that, pricing starts around $0.35/MAU.

*Cost:* $0 to 25 MAU. **Do not** adopt Twilio Video (per-minute) at launch.

---

## 6. Keys you generate yourself

No provider needed. Generate once, store in the secret manager, never commit.

```bash
# 1. Session and identity secrets (32 bytes each)
openssl rand -base64 48     # SESSION_SECRET
openssl rand -base64 48     # BETTER_AUTH_SECRET
openssl rand -base64 48     # ANON_IDENTITY_SECRET
openssl rand -hex 32        # IP_HASH_SALT
openssl rand -hex 32        # GITHUB_APP_WEBHOOK_SECRET / webhook HMAC
openssl rand -hex 32        # RUNNER_TOKEN
openssl rand -hex 32        # CODYPASTE_RELAY_TOKEN

# 2. Lease signing key for LAN mode (Ed25519)
openssl genpkey -algorithm ED25519 -out lease-signing-k1.pem
openssl pkey -in lease-signing-k1.pem -pubout -out lease-signing-k1.pub.pem
openssl pkey -pubin -in lease-signing-k1.pub.pem -outform DER | base64 -w0   # -> LEASE_VERIFY_KEYS

# 3. Deploy key (CI -> VM), then restrict it on the server
ssh-keygen -t ed25519 -C 'codypaste-ci' -f deploy_key -N ''

# 4. CLI release signing key: signs checksums.txt for every release
#    Public half is published at https://get.codypaste.link/key.pub
openssl genpkey -algorithm ED25519 -out cli-release-signing.pem
openssl pkey -in cli-release-signing.pem -pubout -out key.pub
```

The CLI release signing key is stored **only** in the release CI environment (protected environment, manual approval). Losing it means users cannot verify new releases; rotate it with an overlapping-validity announcement, never silently ([distribution § 4](../06-cli/distribution.md#4-verifying-a-download)).

Rotation: keep two `kid`s valid (`k1`, `k2`) so you can rotate without breaking running relays ([security § 13](../03-operations/security.md#13-lan-mode-security)). Rotate session and signing secrets every 90 days; provider keys every 180 days or on any suspicion.

---

## 7. Where secrets live

| Environment | Storage | Who can read |
|---|---|---|
| Local | `.env` (gitignored) + `.env.example` (committed, values blank) | You |
| Preview | CI secrets per environment (encrypted) | CI + you |
| Staging | CI → server `.env` written from CI secrets, `chmod 600` | Deploy user |
| Production | Same, plus provider dashboards as source of truth | Deploy user, break-glass |

Rules that prevent the usual incidents:

1. `.env` is **never** committed. Add it to `.gitignore` before the first commit.
2. `git secrets` / gitleaks runs in pre-commit and CI.
3. No secret in Docker build args (they persist in image history). Pass at runtime.
4. No secret in the browser bundle. The `VITE_` prefix is a public promise.
5. Every secret has an **owner and a rotation date** in the secret manager.
6. CI gets the narrowest key it needs: a deploy key that can run `docker compose pull && up`, not a root password.

---

## 8. `.env.example` (the canonical template)

Commit this file with blank values. It is the checklist in code form.

```bash
# ---------- core ----------
NODE_ENV=development
APP_URL=http://localhost:5173
API_URL=http://localhost:3000
PORT=3000
LOG_LEVEL=info

# ---------- database ----------
DATABASE_URL=postgres://user:pass@localhost:5432/codypaste
DATABASE_URL_DIRECT=postgres://user:pass@localhost:5432/codypaste

# ---------- secrets (generate: openssl rand -base64 48) ----------
SESSION_SECRET=
BETTER_AUTH_SECRET=
ANON_IDENTITY_SECRET=
IP_HASH_SALT=

# ---------- lan mode leases (Ed25519) ----------
LEASE_KEY_ID=k1
LEASE_SIGNING_KEY=
LEASE_VERIFY_KEYS={}
CODYPASTE_RELAY_TOKEN=

# ---------- oauth ----------
GOOGLE_CLIENT_ID=
GOOGLE_CLIENT_SECRET=
GITHUB_CLIENT_ID=
GITHUB_CLIENT_SECRET=

# ---------- github app (phase 3, optional) ----------
GITHUB_APP_ID=
GITHUB_APP_CLIENT_ID=
GITHUB_APP_CLIENT_SECRET=
GITHUB_APP_PRIVATE_KEY_PATH=
GITHUB_APP_WEBHOOK_SECRET=

# ---------- object storage (r2) ----------
R2_ACCOUNT_ID=
R2_ACCESS_KEY_ID=
R2_SECRET_ACCESS_KEY=
R2_BUCKET=codypaste-prod
R2_ENDPOINT=

# ---------- email ----------
RESEND_API_KEY=
EMAIL_FROM="CodyPaste <no-reply@example.com>"
EMAIL_REPLY_TO=support@example.com

# ---------- abuse ----------
TURNSTILE_SITE_KEY=
TURNSTILE_SECRET_KEY=

# ---------- observability ----------
SENTRY_DSN=
OTEL_EXPORTER_OTLP_ENDPOINT=
OTEL_EXPORTER_OTLP_HEADERS=

# ---------- execution ----------
EXECUTION_ENABLED=false
RUNNER_URL=
RUNNER_TOKEN=
RUNNER_MAX_CONCURRENCY=2

# ---------- billing (phase 4) ----------
STRIPE_SECRET_KEY=
STRIPE_WEBHOOK_SECRET=
STRIPE_PRICE_PRO_MONTHLY=
STRIPE_PRICE_PRO_YEARLY=
STRIPE_PRICE_TEAM_MONTHLY=

# ---------- video (phase 4, optional) ----------
JAAS_APP_ID=
JAAS_KID=
JAAS_PRIVATE_KEY=

# ---------- web (public by design) ----------
VITE_API_URL=http://localhost:3000
VITE_WS_URL=ws://localhost:3000
VITE_SENTRY_DSN=
VITE_TURNSTILE_SITE_KEY=
VITE_JAAS_APP_ID=
VITE_FEATURE_IDE_MODE=false
VITE_FEATURE_VIDEO=false
```

---

## 9. Verify provisioning

Run through this before calling Phase 1 complete. Each check fails loudly.

| # | Check | Command / action | Pass |
|---|---|---|---|
| 1 | App boots with no secrets missing | `pnpm --filter api start` | Fails fast on a missing var, not at runtime |
| 2 | DB reachable both ways | `psql "$DATABASE_URL" -c 'select 1'` and `$DATABASE_URL_DIRECT` | Both return 1 |
| 2b | DB size headroom | `psql -c 'select pg_database_size(current_database())'` | < 70% of tier cap (1 GB on Neon Free) |
| 3 | R2 round-trip | Upload and sign a 1 MB object | `GET` the signed URL without credentials |
| 4 | Both logins work | Google and GitHub in a browser | Session cookie set, `/v1/me` returns the user |
| 5 | Email delivers | Trigger a verification email | Arrives, passes SPF/DKIM (`dmarc` header says pass) |
| 6 | Turnstile validates | Submit the signup form | Token verified server-side; forged token rejected |
| 7 | Errors arrive | `throw new Error('probe')` | Visible in Sentry within 30 s, source-mapped |
| 8 | Metrics arrive | Hit `/healthz` 100× | `cody_http_requests_total` visible in Grafana |
| 9 | Tunnel serves WS | Connect to `wss://sync.codypaste.link/sync` | Upgrade succeeds; no origin IP exposed |
| 10 | Static app on CDN | `curl -I https://codypaste.link` | `cf-cache-status`, immutable asset headers |
| 11 | Lease signing | Sign and verify a test lease | Relay accepts; tampered lease rejected |
| 12 | Backups | Restore a dump into a scratch DB | Data intact; duration recorded |

---

## 10. What NOT to buy yet

Every item here has a **numeric trigger** in [feature-matrix § 4](../00-product/feature-matrix.md#4-deferral-triggers-cost-control-without-feature-loss). Buying early is the single most common way a lean plan becomes a $400/month plan.

| Tempting purchase | Price | Buy only when | Cheap alternative now |
|---|---|---|---|
| Auth0 / Clerk | $0–$800+/mo | Enterprise SSO demanded | Better Auth, self-hosted |
| Datadog / New Relic | $15+/host/mo | Grafana free tier is genuinely exceeded | Grafana Cloud free |
| Elasticsearch / Algolia | $25–$300/mo | > 250k documents or search p95 > 500 ms | Postgres FTS |
| Kafka / Confluent | $100–$400/mo | > 50k jobs/day | Postgres `SKIP LOCKED` |
| Redis Cloud | $10–$150/mo | > 2 app replicas or DB contention | In-process cache |
| Managed Kubernetes | $70–$150/mo + nodes | Two months at capacity, or 2 deploy incidents | Docker Compose |
| AWS ALB + WAF | $20–$40/mo | You leave Cloudflare | Cloudflare Tunnel + WAF |
| Twilio Video / Daily | per-minute | > 200 min/day video | JaaS (free ≤ 25 MAU) |
| Neon Launch / RDS | $19–$50/mo | CU-hours actually exceeded | Neon Free, scale-to-zero |
| Sentry Team | $26+/mo | > 5k errors/month | Fix the errors |
| Algolia DocSearch | — | Never for private content | Build-time index |
| Vercel Pro / Netlify Pro | $20/mo | Never at this stage | Cloudflare Pages free |
| Paid CI minutes | — | Builds > free minutes | GitHub Actions free for public/low use |
| CDN/WAF "Enterprise" | $200+/mo | Compliance requirement | Cloudflare Free/Pro ($20) |
| A second VM "for HA" | $24+/mo | Uptime SLO demands it (Phase 5) | One VM + fast restore |

**The one thing worth paying for early:** a domain (~$10–15/year). It is on every link you share.

---

## 11. Accounts you will *not* need

Listing these prevents a week of evaluation:

- **Apple Developer / Google Play** — no native apps in scope.
- **AWS** — only if you have credits or an existing org requirement; Hetzner + Cloudflare covers everything cheaper.
- **Firebase** — we self-host auth and have no mobile push.
- **Supabase** — bundled auth/storage we do not use; its free DB pauses.
- **Vercel** — Cloudflare Pages serves the same static build at no cost.
- **Algolia, Mapbox, Mixpanel, Amplitude, Hotjar** — analytics is self-hosted and content-free ([NFR-PRIV-01](../00-product/requirements.md#9-privacy-and-compliance-nfr-priv)).
- **SendGrid, Mailchimp** — transactional email only.
- **Kubernetes providers** — deferred by ADR-0006.
- **Hardware for LAN relays** — customers use the machine they already have.

---

## 12. Re-verification log

Provider limits and console layouts change. Verify before you commit money or architecture.

| Item | Last verified | Verified by | Re-verify |
|---|---|---|---|
| Neon free plan limits / CU-hours / 1 GB per project | 2026-11-20 | Neon FAQ (fetched) | Before beta |
| R2 free tier (10 GB, 1M/10M ops, $0 egress) | 2026-11-20 | Cloudflare docs | Before beta |
| Cloudflare Pages limits (500 builds, 20k files) | 2026-11-20 | Cloudflare docs | Before beta |
| Grafana Cloud free tier (10k series, 50 GB logs) | 2026-11-20 | Grafana docs | At S2 |
| Resend free (3,000/mo, 100/day) | 2026-11-20 | Resend docs | Before beta |
| Sentry Developer plan (5k errors) | 2026-11-20 | Sentry pricing | Before beta |
| Hetzner CX22 / CPX11 pricing | 2026-11-20 | comparison sources | Before provisioning |
| JaaS free ≤ 25 MAU; **meet.jit.si embed removed** | 2026-11-20 | 8x8 docs | Before Phase 4 |
| Stripe fee (2.9% + $0.30) | 2026-11-20 | Stripe docs | Before live mode |
| Google Auth Platform console flow | 2026-11-20 | Google docs | Before beta |

## References

- Cloudflare R2 tokens: <https://developers.cloudflare.com/r2/api/tokens/>
- Cloudflare R2 pricing: <https://developers.cloudflare.com/r2/pricing/>
- Cloudflare Pages limits: <https://developers.cloudflare.com/pages/platform/limits/>
- Cloudflare Turnstile: <https://developers.cloudflare.com/turnstile/get-started/>
- GitHub App private keys: <https://docs.github.com/en/apps/creating-github-apps/authenticating-with-a-github-app/managing-private-keys-for-github-apps>
- GitHub App permissions: <https://docs.github.com/en/apps/creating-github-apps/registering-a-github-app/choosing-permissions-for-a-github-app>
- Neon free plan limits: <https://neon.com/faqs/free-plan-limits-and-quotas>
- Neon plans: <https://neon.com/docs/introduction/plans>
- Resend domain verification: <https://resend.com/docs/add-a-domain>
- Resend DMARC: <https://resend.com/docs/dashboard/domains/dmarc>
- Grafana Cloud usage limits: <https://grafana.com/docs/grafana-cloud/platform/pricing-and-usage/usage-limits/>
- Stripe API keys: <https://docs.stripe.com/keys>
- Stripe restricted keys: <https://docs.stripe.com/keys/restricted-api-keys>
- JaaS embed: <https://developer.8x8.com/jaas/docs/iframe-api-integration/>
- JaaS pricing: <https://cpaas.8x8.com/en/pricing/jitsi-as-a-service-pricing/>

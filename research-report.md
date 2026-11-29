# CodyPaste: Production-Grade Real-Time Code Collaboration Platform

**Overview:** CodyPaste is envisioned as a full-featured, real-time collaborative code editor – an end-to-end product surpassing existing tools like CodeShare.  It combines lessons from CodeShare’s usage and critiques with industry-best collaboration models (Google Docs/Wave) to deliver instant anonymous sessions **and** rich project workspaces.  This blueprint covers required features, architecture, security, deployment, and delivery plan in depth.

## CodeShare.io Today – Usage and Pain Points  
Codeshare.io (and its new.codeshare.io update) is a popular *free* web editor for live coding sessions (interviews, teaching, pair programming).  It requires no login: users open a URL (“pad”) and share it.  Key features: real-time multi-user editing, syntax highlighting, anonymous access, and very low setup barrier.  However, community feedback highlights several issues:

- **No execution/terminal:** CodeShare cannot run code.  As one user noted, “CodeShare doesn’t have the feature to run the code”.  (Interviewers often want built-in execution.)
- **No version history:** Deleted code is effectively gone *visually*, but the server still holds a complete edit log.  Users have discovered that deleted content remains recoverable, a serious privacy concern.  Reviewers request **continuous change tracking** and diffs.
- **No persistent accounts/workspaces:** All pads are ephemeral and anonymous; there’s no login or project management.  This limits features like saved multi-file projects, permissions, or audit logs.
- **Limited collaboration features:** Apart from basic editing, CodeShare lacks chat/comments, multi-file support, granular permissions, and integrations (e.g. Git/GitHub, language tooling).
- **Infrastructure quality:** Being free and ad-supported, it sometimes suffers downtime (user reports on status pages) and unknown scaling limits.  Its ghost-history (full op-log) is a security gap.

*Evidence:* Reviews on G2 emphasize live changes and low-bandwidth performance, but also note missing features. One user says they want “continuously track changes and see differences in version history”.  Another appreciates “video on” support and “real-time integrity” but those are currently limited.  This validates a demand for improved versioning, multimedia, and robustness.

## Collaborative Editing Models (Google Docs, Wave, etc.)  
**Google Docs** (built on technology from Writely and Google Wave) solved large-scale OT-based editing.  Its architecture and lessons inform CodyPaste’s design:

- **Functional requirements:** Multiple users can type in the same document simultaneously, seeing others’ edits and cursors within ~200ms.  Other needs include offline editing sync, comments/suggestions, a robust version history, and fine-grained permissions (owner/editor/commenter/viewer).
- **OT-based model:** Google’s “Jupiter” system assigns a *linear revision log* per document.  Clients apply local edits immediately (optimistic UI) and send operations to the server.  The server orders all ops and *transforms* remote ops to preserve user intent.  For example, concurrent inserts are merged in a deterministic order, and overlapping deletes collapse into no-ops, ensuring all replicas converge to the same text.
- **Scalability:** Google Docs handles tens of millions of concurrent sessions at peak.  Its pipeline: each accepted op is appended to an append-only log; every ~30 ops a full snapshot is saved.  Offline sync simply replays missing ops from the log.  This model guarantees durability (never lose acknowledged edits) and enables undo/history.
- **CRDT alternatives:** Conflict-free Replicated Data Types (CRDTs, used by projects like Yjs/Automerge) eschew central transformation by giving every character a unique ID and merging updates in any order.  This supports offline-first designs and decentralized sync. However, trade-offs include larger metadata (per-character identifiers) and accumulative “tombstones” for deletes.  Google’s engineering analysis notes OT’s benefits: smaller ops, no tombstones, and reuse of existing server infrastructure (auth, search).
- **Decision (OT vs. CRDT):** For CodyPaste, we favor an OT-like approach for core collaboration, citing Google’s rationale.  Code sessions are short-lived and online; a central server easily exists for auth/storage.  Yjs/CRDT (used in Liveblocks, Notion, etc.) is a strong candidate for offline or peer-to-peer features, but at scale its metadata overhead and lack of native history management are drawbacks.  (We may integrate Yjs later for specific use-cases, but primary sync will use a server-ordered model.)  

*Citations:* Google’s docs build detailed what’s required and how OT works.  Reviews of CRDT vs OT show Docs chose OT for efficiency.  Yjs documentation confirms it’s a high-performance CRDT with Monaco/CodeMirror bindings.

## Open-Source Collaboration Stacks  
Several existing projects illustrate the technology space:

- **ShareDB (OT):** A mature Node.js library providing an OT backend for JSON/text.  It handles multi-user sync, presence, history, and offline catch-up.  One can bind a text editor (e.g. CodeMirror) to ShareDB and use a websocket for realtime sync.
- **Yjs (CRDT):** A fast CRDT library.  Its docs state it “syncs automatically” and supports collaborative data types.  It has adapter layers (Hocuspocus WebSocket server, y-websocket, etc.) and editor bindings for Monaco and CodeMirror.  Yjs is used by Liveblocks and others for real-time apps.
- **Other solutions:** Firepad (Firebase+OT), TipTap Collaboration (framework on ProseMirror/Yjs), and Liveblocks (SaaS using Yjs).  They vary in architecture, but all manage presence, cursors, and conflict resolution under the hood.
- **Editor engines:** Monaco Editor (VS Code’s core) provides rich code-language support and LSP integration. CodeMirror (v6) is modular and lighter.  Either can be used; Monaco offers built-in multi-language and debugging features, while CodeMirror is smaller-footprint.  Bindings exist to hook either into ShareDB or Yjs.
- **Voice/Video and Chat:** No single open-source “voice/video plus editor” exists; we’d integrate either a self-hosted SFU (e.g. Jitsi, Janus) or a cloud service (Twilio, Daily).  Text chat can be built in-house or use Slack-like integrations.
- **Presence and Identity:** Presence (user cursors/selections) is typically handled by broadcasting special ops or CRDT types.  We’ll implement this via the chosen collaboration backend (both ShareDB and Yjs have presence protocols).

*Evidence:* ShareDB docs explicitly describe it as an OT-based realtime JSON collaboration library.  Yjs docs emphasize CRDT syncing and list Monaco/CodeMirror bindings.

## CodyPaste Feature Set (Full Scope)  
CodyPaste will include **all** of the following (not a scaled-back MVP):

- **Instant Anonymous Sessions + Accounts:** Any user can start a “scratch” session by sharing a URL, no signup required.  Additionally, users can create accounts/workspaces to manage projects, files, and collaborate over time.
- **Multi-User Code Editing:** Real-time text editing with syntax highlighting for many languages.  Edits are merged live so all participants see changes immediately (optimistic local echo + server sync).  
- **Editor Choice:** Use **Monaco Editor** for rich code support (or CodeMirror as an alternative).  Monaco supports advanced IDE features (LSP, intellisense, etc.), aligning with the goal of a full-code IDE.
- **Presence Indicators:** Display each collaborator’s cursor and text selection in a distinct color, updated in ~100ms (near-Google Docs speed).
- **Chat & Annotations:** An integrated chat panel and ability to leave comments or annotations on code lines (pull-request style).  Optionally, a voice/video panel (using WebRTC) for interviews/teaching.
- **Version History & Snapshots:** Maintain a history of the document workspace. Support “time travel” by showing diffs or replaying edits. On-demand snapshots (e.g. per save or interval) and “undo” across sessions.
- **Permissions & Sharing:** Roles for *owner/editor/commenter/viewer* (as in Google Docs).  Owners can invite users by link or email.  Settings: expiration, read-only links, password-protection.
- **Multi-File Projects:** Treat a pad as a project folder with many files, plus possible boards (like codepen).  Files can be created/renamed/moved.  Could back project in a Git repo.
- **Templates & Snippets:** Pre-built starter templates (web app, algorithm pseudocode, etc.) and code snippet library to bootstrap sessions.
- **Language Tooling:** Integrate linters and formatters (e.g. Prettier, ESLint) and optional Language Server Protocol (LSP) support via a server.  Format-on-save and inline lint errors.
- **Safe Code Execution:** Run user code in isolated sandboxes. Each session/language has a container with strict CPU/memory quotas (cgroups), no outbound networking, and a reset after execution.  Provide a terminal/output pane to show program output or logs.
- **Terminals/IO:** For supported languages (e.g. Python, Node, Go), spawn a real-time terminal (via xterm.js on frontend) connected to the sandbox stdin/out.
- **Import/Export / Git Integration:** 1-click import from GitHub or GitLab.  Option to commit changes back or push snapshots.  Possibly integrate with CI (e.g. run tests).
- **Interview/Teaching Mode:** A special UI mode: maybe spotlight to focus on one editor, record session playback, private problem statements.
- **Accessibility & Mobile:** Responsive design, ARIA support, keyboard navigation.  Mobile browser compatibility (with limitations).
- **Search & Analytics:** Full-text search across user’s files and (optionally) shared sessions.  Dashboard analytics on usage and performance.
- **Notifications & Webhooks:** Email/real-time notifications for invites, comments, and system alerts.  Webhooks or REST API for integrations (e.g. notify on session end).
- **Admin/Moderation:** Tenant admin panel for abuse detection (spam sessions), blacklists.  Audit logs of actions.
- **Billing/Plans:** Tiered plans (Free, Pro, Team). E.g. free users get limited hours or sessions; paid unlock unlimited history, private repos, advanced compute, no ads.
- **Data Controls:** Data export (download workspace), account deletion.  GDPR/CCPA compliance (privacy policy).

*Native vs Third-Party:* Most features will be built-in.  Third-party services may power:
  - **Video/Voice:** (Twilio Video, Jitsi) for conferencing.
  - **Authentication:** (Auth0, Supabase Auth) for email/social logins.
  - **Search:** (Algolia/Elasticsearch) for indexing text.
  - **Payments:** (Stripe/Braintree) for billing.
  - **Execution Backends:** could use managed container service (AWS Fargate) or build our own on K8s with Firecracker/Kata.

## High-Level Architecture  
CodyPaste is a web application with these components:

- **Frontend:** A React/Next.js SPA (TypeScript) hosting the code editor UI, chat, video widget, etc. It connects via WebSockets to the realtime service and via REST/GraphQL for other APIs (auth, file ops, execution).
- **Realtime Collaboration Service:** Either an OT server (e.g. ShareDB) or a CRDT broker (e.g. Yjs via Hocuspocus).  This service maintains document state and propagates edits.  It also broadcasts presence messages (cursor positions).
- **API/Backend:** RESTful or GraphQL API (Node.js/Express or similar) for user auth, workspace/file management, version control, billing, and orchestrating special actions (run code, create snapshots).
- **Database:** PostgreSQL stores persistent data: users, workspaces, permissions, file metadata, version history pointers, billing, logs.  E.g. tables for `Users`, `Workspaces`, `Files`, `Sessions`, `Permissions`, etc.
- **Real-Time Store:** The active document state could be kept in memory (for speed) and **persisted** to the database.  For OT, a Postgres (or Redis) adapter will store OT logs or snapshots.  For Yjs, a Redis or Postgres persistence provider saves updates.
- **Message Broker:** Redis Pub/Sub or Kafka for event messaging (e.g. chat messages, notification events, terminal I/O).
- **Storage:** S3 (or similar) for large blobs (uploaded files, terminal logs, user avatars, code execution outputs).
- **Search Index:** Elasticsearch or Algolia to index files and optionally chat/comments for full-text search.
- **Execution Sandbox:** A separate compute cluster (Kubernetes or serverless pods) that runs untrusted code.  Each job spawns an isolated container with strict limits (no network, read-only base image, in-memory /tmp) as per AWS “firecracker” model.  Containers auto-expire.  The service enqueues code runs and streams logs back to the UI.
- **Media Server (SFU):** If using self-hosted video, a Selective Forwarding Unit (e.g. Jitsi Videobridge or Janus) routes audio/video streams between peers.  Alternatively, use a cloud video API.
- **Authentication/Identity:** OAuth2/JWT system.  Can integrate with OAuth providers (Google/GitHub) or run an Auth0/JWT service.  Role-based Access Control is enforced in the API.
- **DevOps/Infra:** Kubernetes (EKS/GKE/AKS) or container hosts for microservices.  Terraform (or Pulumi) for IaC.  Monitoring stack (Prometheus+Grafana, ELK) collects metrics/logs.  CI/CD pipelines (GitHub Actions) run tests and deploy.

**Data Flow Examples:**

- *Join Session:* Browser requests doc snapshot via REST, then opens a WebSocket to the collab server.  Backend attaches client to a Yjs doc or ShareDB doc.  Any existing ops/snapshot are sent down the socket.
- *Concurrent Edits:* As each user types, client sends edit ops to server.  Server (OT or CRDT engine) integrates and broadcasts to other clients.  Clients apply remote ops via transformation or merge, updating the editor buffer.
- *Offline/Recovery:* If a client disconnects, on reconnect it fetches missed operations from the log and applies them. 
- *Snapshot/Restore:* When a snapshot is created, the system saves the full text (or AST) of all files.  Restoring loads that snapshot, merging or rewriting current state.
- *Run Code:* Frontend sends code and config to API, which queues a job.  The sandbox service runs code, capturing stdout/stderr.  As output is generated, it is streamed back via websockets to the client.
- *Invite/Permissions Change:* Owner updates workspace permissions via API.  A webhook or push event is sent to current collaborators (if online) to enforce new access rights.

**“Ghost History” Fix:** Unlike CodeShare, we will **not** retain all deleted content.  Either we store only snapshots (current state) and discard raw logs, or store logs encrypted.  By default, when a user deletes code, it vanishes from the shared state and any saved snapshot.  Only explicit version-history snapshots (which the user can purge) hold past text.  This ensures privacy of deletions.

## Technology Stack Recommendation

- **Frontend:** React with Next.js (SSR/SEO support) and TypeScript.  Next.js enables static/SSR pages for marketing, and an SPA experience for the editor.
- **Editor:** Monaco Editor (bundled via `@monaco-editor/react`) for rich code features.  Bind to Yjs (via `y-monaco`) or to ShareDB (via `monaco-collab-ext`) for real-time collaboration.  
- **State Management:** Use React Context or Zustand for UI state, WebSocket hooks for live updates.
- **Collaboration Engine:** 
  - *Option A (OT):* **ShareDB** (or [Ot.js](https://github.com/Operational-Transformation/ot.js)).  ShareDB’s maturity and OT history align with Google’s model.
  - *Option B (CRDT):* **Yjs + Hocuspocus** server.  Yjs is ultra-fast and scales; Hocuspocus can plug into different storages.  (If we prioritize offline support, Yjs is strong.)
- **Backend:** Node.js (TypeScript) or Go.  Node has rich ecosystem (ShareDB, Yjs).  Use Express or NestJS for APIs.
- **Database:** PostgreSQL (AWS Aurora or Cloud SQL for managed scaling).  It handles relational data and transactions for permissions.
- **Cache/Session:** Redis for ephemeral state, pub/sub, session caching.
- **Message Queue:** RabbitMQ/Kafka for background tasks (code execution, notifications).
- **Object Storage:** AWS S3 or GCP Storage for static assets and code-run artifacts.
- **Search:** ElasticSearch cluster (or Algolia for SaaS search) for fast text queries.
- **Authentication:** OAuth2 service (Auth0/Firebase) issuing JWTs.  Role checks in backend.
- **Code Execution:** Container runtime using **Firecracker/Kata** or gVisor on Kubernetes.  Follow AWS’s “zero-trust” pattern: each code run in its own microVM with read-only rootFS and no network egress.
- **Video/Voice:** WebRTC-based SFU (e.g. Jitsi, or Twilio Programmable Video).  If enterprise-grade, integrate a hosted API (Twilio Video) for simplicity.
- **Logging/Monitoring:** 
  - Metrics: Prometheus + Grafana dashboards (with alerts on SLO breach).
  - Logs: ELK (Elasticsearch/Logstash/Kibana) or managed (DataDog, Splunk).
- **DevOps:** Dockerized services, Kubernetes (EKS/GKE/AKS) for orchestration.  Terraform for infra-as-code.  Use GitHub Actions for CI/CD pipelines.
- **Edge & CDN:** Host frontend on CDN (e.g. CloudFront) globally.  APIs behind AWS API Gateway or ALB with WAF (protect against DDoS/attacks).
- **Hosting (Region Considerations):** Deploy in multiple regions (e.g. AWS Mumbai + Singapore) to minimize latency in Asia.  Use CloudFront or Cloudflare CDN for static content.  Ensure WebSockets are supported (AWS ALB and CloudFront do support WS).
  - *Low-ops Option:* Use a PaaS (e.g. Render.com, Heroku) with managed Postgres and websockets support.  This simplifies ops but may limit custom infra.
  - *Enterprise Option:* Azure or on-prem Kubernetes for extra compliance. Possibly integrate with corporate SSO (SAML).
- **Capacity Planning:** Assume 10–100 KB/sec per user including edits.  For 10k DAU, estimate ~~500–2000 ops/sec total and a few TB storage.  For 100k DAU, scale accordingly (we’d use auto-scaling groups).
- **Cost Estimates:**  
  - *Early (pre-launch):* ~2-3 servers (t3.large at ~$60/mo each) + small DB ($100/mo) + CloudFront ($20) = **\$300–\$400/mo**.  
  - *10k DAU:* ~10 servers + larger DB + higher network = **\$3k–\$5k/mo**.  
  - *100k DAU:* ~50 servers + sharded DB + multi-region = **\$15k–\$25k/mo**.  
  *(AWS EC2 t3.large example: \$0.0832/hr ≈ \$60/mo.)*  These are rough and assume on-demand pricing; reserved instances/savings plans would lower costs.

## Deployment & Operations

- **Infrastructure:** Use Kubernetes (AWS EKS or self-managed) for scalability.  Each microservice (API, collab server, sandbox, media) runs in pods.  Redis and Kafka are clustered services.  PostgreSQL is managed (multi-AZ).
- **Scaling:** Horizontal pod autoscaling based on CPU/ops.  Use Redis Cluster for large pub/sub load.  Employ blue/green or canary deployments for updates.
- **CI/CD:** Automated pipelines build/test Docker images, run lint/unit tests, and deploy to staging/production.  Deployments gated by integration tests.
- **Monitoring/SLOs:** Define SLIs (e.g. “editor response latency <100ms 99%”, “code-run success >99%” etc) and track with Prometheus.  Alert if error rates rise.
- **Observability:** Central logging (e.g. ELK) with structured logs per request/session.  Collect editor metrics (ops/sec, active sessions).  Use APM (New Relic/Datadog) to trace API latency.
- **Backup/DR:** Regular DB backups (point-in-time recovery enabled).  Snapshot Redis daily.  Code execution logs/backups to S3.  Replicate critical state across regions (DR for region outage).
- **Data Retention/Privacy:** Define a retention policy: auto-delete abandoned pads after a period unless “saved”.  Allow users to permanently delete their data.  All data encrypted at rest and in transit (TLS).  E2EE could be offered as an opt-in in the future (limiting features), but initially use standard TLS.
- **Security:** 
  - OWASP-hardened code; sandbox isolation (container escapes prevented via gVisor/Kata).
  - Rate-limit APIs and code execution requests.  CAPTCHA on abuse.  Secrets stored in AWS Secrets Manager or KMS.
  - WAF rules to block common attacks.
- **Runbooks/Incidents:** Prepare runbooks (restart collab service, failover DB, revoke keys).  On-call rotation for alerts.  Regular chaos testing (kill nodes, network partitions).
- **Legal/Compliance:** Terms of Service/Privacy Policy drafted.  Ensure COPPA/GDPR compliance for user data (especially if used by minors/educational institutions).  Possibly SOC2 certification if targeting enterprises.

## Phased Delivery Roadmap

1. **Phase 1 – Core Collaboration (0–3 months):**  
   - Develop the real-time editor integration (Monaco + OT/CRDT) and session join flow.  
   - Deploy basic chat, presence, cursor coloring.  
   - Implement user accounts and simple workspace creation.

2. **Phase 2 – Persistence & State (2–6 months):**  
   - Add file/project model and persistence (Postgres + object store).  
   - Implement version history: snapshots and diffs.  
   - Offline handling (client caches, resync after disconnect).

3. **Phase 3 – Code Execution & Tools (4–9 months):**  
   - Build sandbox service. Integrate “Run” button and terminal UI.  
   - Introduce language tooling (formatters, linters, LSP).  
   - Import/Export (GitHub integration).

4. **Phase 4 – Collaboration Features (6–12 months):**  
   - Add comments/annotations, polls, presence enhancements.  
   - Integrate voice/video chat.  
   - Implement invitations, permissions, sharing UI.

5. **Phase 5 – Polishing & Scale (9–18 months):**  
   - Performance tuning and load testing (auto-scaling, sharding).  
   - Finalize security/audit, analytics dashboard.  
   - Beta testing and incremental roll-out.

**Milestones/Acceptance Criteria:** Each phase concludes with feature demos, passing automated test suites (unit, integration, E2E), and stakeholder sign-off.  e.g. at Phase 3 completion, code execution is stable under load (simulate 100 simultaneous runs).

**Team Roles:** ~1 Product Manager, 2 Frontend Developers (React/Monaco), 2 Backend Developers (Node/K8s), 1 DevOps Engineer, 1 QA/Tester, 1 UX Designer.  (Total ~7 engineers.)

## Testing Strategy

- **Unit tests:** For frontend components, backend services, and business logic (permission checks, diff logic).
- **Integration tests:** Collaborative editing flows (multi-client sync), API endpoints, auth flows.
- **Concurrency/Fuzz testing:** Generate random concurrent edits (insert/delete at random points) and verify all replicas converge to identical state.  Test network reorder/delay scenarios.
- **Property-based testing:** For OT transforms: ensure that any pair or sequence of operations composes correctly (shuffle apply order should yield the same result).
- **Load testing:** Simulate thousands of clients editing (using tools like Locust), measure ops throughput, UI lag, backend CPU.  Tune sharding.
- **Security testing:** Static code analysis, dependency audits, pen-testing especially on the sandbox (container escape attempts).
- **Accessibility tests:** Automated (aXe) and manual checks against WCAG guidelines.  Ensure keyboard navigation for all UI elements.
- **Cross-browser/device:** Test editor on Chrome/Firefox/Edge/Safari; mobile responsiveness on iOS/Android.
- **End-to-End:** Scripted user scenarios (Cypress) for join/edit/collaborate flows and release pipelines.

## Operations & Monitoring

- **SLIs/SLOs:**  
  - **Latency SLO:** 99th percentile keystroke propagation < 150ms for users in-region (to match Google Docs style).  
  - **Availability SLO:** 99.9% uptime (monthly downtime < 45 minutes).  
  - **Success rate:** 99% of code executions complete within resource limits (no hangs).  
  - **Error budget:** Defined for each (e.g. 0.1% op failures).

- **Dashboards:** Real-time charts for active sessions, ops/sec, error rates, queue length (code-run jobs).  Set alerts for deviation.
- **Runbooks:** Document recovery steps for common incidents (e.g. DB failover procedure, scaling issues in sandbox).
- **Incident Response:** On-call rotations; use ChatOps (Slack/MS Teams) for alerting (PagerDuty).

## Feature Matrix & Prioritization

While the full scope is targeted, features can be prioritized by user impact:

| Feature Category      | Priority | Rationale                                     |
|-----------------------|----------|-----------------------------------------------|
| Real-time Editor Sync | Must     | Core functionality, immediate value           |
| Accounts/Workspaces   | Must     | Persistence beyond ad-hoc sessions            |
| Code Execution        | Must     | Differentiator for coding-focused audience    |
| Version History       | High     | Privacy & collaboration demand (addresses ghost history) |
| Multi-file Projects   | High     | Expected in a “workspace” product             |
| Cursors/Presence      | High     | Essential UX (Google Docs expectation)|
| Chat/Video            | Medium   | Nice-to-have, enhances interviews/teaching    |
| LSP/Formatting        | Medium   | Developer convenience features                |
| Search/Notifications  | Medium   | Improves usability at scale                   |
| Billing/Admin tools   | Lower    | Important but post MVP                        |
| Analytics/Audit Logs  | Lower    | Internal metrics, future business planning    |

All features remain in scope; deprioritization only affects order, not inclusion.  MVP might omit video or LSP initially, but they appear in full product roadmap.

## Timeline & Budget Estimate

- **Development Duration:** ~12–18 months with a team of 6–8.  (6–9 months to MVP, additional months for full feature set and scaling.)
- **Effort:** Roughly 10–15 person-months per core developer (split across frontend/backend/devops roles), plus overlapping QA/PM.
- **Budget:** For 8 engineers at \$120k/year each (including benefits), ~\$800k annually.  Add infrastructure (\$5k–\$10k/mo in early stage) and incidentals, estimate **\$1M–\$1.5M USD** to full release, assuming small dev ops overhead.

(*All budgets assume mid-market salaries and on-demand cloud pricing; actual costs vary by region and resource use.*)

**Assumptions/Uncertainties:** These estimates assume no major scope creep.  Integrating voice/video and extensive language support could raise complexity.  Cloud costs are rough; heavy execution sandboxing (many large containers) could add significantly.

---

**Citations:** Information on CodeShare’s limitations is documented by security research (ghost history) and user reviews.  Google Docs collaboration design and OT vs CRDT trade-offs are taken from published interviews and system design analyses.  ShareDB and Yjs features are drawn from their official docs.  The AWS sandbox patterns are based on AWS Builder blog guidance.  AWS pricing examples are from public AWS pricing data. All key points are backed by these sources.
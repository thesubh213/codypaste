# ADR-0007: LAN mode as a transport profile with server-signed leases

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, Realtime, Security
- **Related:** [lan-mode](../01-architecture/lan-mode.md) · [realtime § 3.2](../01-architecture/realtime.md#32-transport-profiles) · [stack § 12](../01-architecture/stack.md#12-lan-mode-the-same-stack-locally) · FR-LAN-01..14, NFR-PERF-09..10, NFR-SEC-10..11

## Context

The product targets classrooms, on-site interviews, and office pairing. In all three, everyone is on one L2 network, and the dominant latency term is the WAN round-trip (≈ 60–200 ms) plus any uplink contention. Requirements also include working through a WAN outage and supporting multiple teams/sites in one workspace.

The source report proposes a cloud-only topology. It does not address the local-network case, although "interview/teaching mode" and "low-bandwidth performance" are explicit product goals.

Three constraints shape the decision:

1. **No authorization bypass.** We already rejected browser P2P document sync because it cannot re-check roles per frame or survive all peers leaving ([realtime § 8](../01-architecture/realtime.md#8-security-properties-of-the-channel)).
2. **Cost.** Any additional always-on service weakens the free tier ([ADR-0004](./0004-persistence-and-infra.md)).
3. **Browser reality.** Chrome's Private Network Access makes a public HTTPS page talking to a private `ws://` address unreliable; mDNS is not browsable from a page.

## Decision

Ship LAN mode as a **transport profile** of the existing sync protocol:

- A **LAN relay** — a small container/binary that serves the **same app shell** and a **replica** of the workspace — syncs clients locally over the existing binary protocol and syncs the cloud over one outbound WSS.
- Authority is delegated with **server-signed, role-scoped, expiring leases** (Ed25519, ≤ 8 h). The relay verifies them offline and enforces the role per frame.
- **The cloud remains the system of record.** The relay never makes history or permission decisions; it caches snapshots and merges via the same CRDT.
- Ship **L0 loopback** (BroadcastChannel, multi-tab) in Phase 1, **L1 relay** in Phase 2, **L2 multi-site** in Phase 3. **L3 browser P2P for content is rejected.**

## Options considered

| Option | Latency | Authz fidelity | Ops | Cost to us | Verdict |
|---|---|---|---|---|---|
| Cloud only (status quo) | WAN-bound | Full | None | Existing | Baseline; fails outage and classroom cases |
| **LAN relay replica + leases** | **≈ 1–3 ms** | **Full (relay enforces)** | **One container, session-scoped** | **$0 (customer-hosted)** | **Chosen** |
| Browser WebRTC mesh (content) | ≈ 1–5 ms | Weak: no per-frame recheck, no durable replica | None | $0 | Rejected (§11 of the design) |
| Hosted "LAN appliance" (we ship hardware) | Local | Full | Logistics, support | High | Rejected at this stage |
| Desktop app with embedded server | Local | Full | Two platforms, signing, updates | High | Rejected; browser-only is a differentiator |
| TURN/SFU-style local media relay | n/a | n/a | Moderate | Moderate | n/a for content; separate video path |
| Separate standalone sync service | Local | Full | Duplicate deployable, drift risk | Low | Rejected: reuse the gateway module |

## Consequences

**Positive**

- **Same latency class as a native editor** for teams in one room, with no new merge logic and no new data model.
- Works through a WAN outage for the lease window, which converts an outage from "session over" to "degraded".
- Zero marginal infrastructure cost to us: the relay is customer-hosted and ephemeral. It is also the cheapest possible edge presence (one container).
- Strong answer to the report's own criticism of ad-supported tools' downtime.
- Multi-site teams get LAN latency per site with the cloud bridging, without relay-to-relay mesh complexity.

**Negative / accepted**

- A **second artifact to build and support** (relay image), with version-skew and clock-skew failure modes. Mitigated by `contractVersion` checks, NTP guidance, an end-of-session sync summary, and a refusal to run on mismatch.
- **Plaintext `ws://` on the LAN by default.** Documented, badged in-product, with optional `--tls` + CA install for schools/enterprises; residual risk is on the trusted-network assumption.
- **Lease revocation offline is bounded, not immediate** (≤ `exp`). Explicit trade-off; online revocation is ≤ 5 s.
- Origin split: LAN-origin drafts are separate IndexedDB scopes from cloud-origin drafts. Stated in UX; not silently merged.
- Support surface grows: "relay won't start" is a new class of ticket. Mitigated by single-error messages, a doctor command, and a runbook.

**Neutral**

- Relay capacity is modest by cloud standards (50 clients on a 2-core box). That is the intended use, not a limitation for it.
- If we later host relays, the same artifact becomes a paid add-on; no redesign required.

## Verification

- p99 LAN propagation ≤ 20 ms with 50 clients and 20 docs (SLO-11).
- WAN partition 10 min: zero acknowledged edits lost, clean merge.
- Revocation online ≤ 5 s; lease expiry enforced offline.
- Read-only lease rejects update frames at the relay (not just in UI).
- Relay start-to-join ≤ 2 min for a non-engineer with the printed instructions.
- Beta bill shows no line item for relays.

## Revisit if

- Classroom pilots show relay administration is too hard for teachers → hosted appliance or a one-click downloadable installer.
- Relay-to-relay latency becomes a proven need for multi-site → evaluate mesh or site-pinning.
- Browser P2P becomes reliable for content sync under PNA and satisfies per-frame authz → revisit L3 (unlikely).
- Relay support load exceeds 10% of tickets → invest in a managed relay.

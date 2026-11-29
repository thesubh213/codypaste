# ADR-0009: Device pairing and offline hosting

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, CLI, Security
- **Related:** [cli/spec § 4–5](../06-cli/spec.md#4-collaboration-topologies) · [lan-mode](../01-architecture/lan-mode.md) · [ADR-0007](./0007-lan-mode-transport.md) · [entitlements](../00-product/entitlements.md) · FR-DEV-01..14, FR-LAN-06
- **Supersedes:** nothing; extends ADR-0007's lease model to a host a user runs themselves

## Context

Users want to collaborate **between two machines directly**:

```
codypaste connect --device ayesha-laptop
codypaste serve --lan
```

This is attractive for offices, classrooms, and air-gapped rooms. It also directly threatens two invariants we already committed to:

1. **"No browser P2P for document content"** ([ADR-0007](./0007-lan-mode-transport.md)) — direct peer links cannot re-check role per frame or survive all peers leaving.
2. **"LAN mode never grants more access than the cloud role"** ([FR-LAN-06](../00-product/requirements.md#21-lan-mode-and-local-collaboration-fr-lan)) — a peer host must not be able to widen anyone's access.

And there is a third question the LAN design did not answer: what happens on a network with **no internet at all**? A classroom with a blocked uplink is a stated use case; a lease signed by a cloud the room cannot reach is unavailable.

## Decision

Support device-to-device collaboration in **three explicitly bounded forms**, and no fourth:

| Form | Mechanism | Authority | Internet |
|---|---|---|---|
| **`serve --lan`** (default) | One machine runs the relay; peers join over the LAN | **Cloud** (server-signed leases, as ADR-0007) | Needed at start |
| **`connect --device`** | A peer connects **to a relay**, not to a browser | Cloud, relay replicates | Yes |
| **`serve --offline --pin`** | New local session; host is sole authority | **Host machine** | **No** |

Key decisions:

1. **"Device mode" means "a peer runs the relay", not "peers talk directly".** There is still exactly one writer per document, still the Yjs wire protocol, still one authoritative replica. We did not introduce P2P content sync.
2. **PIN + LAN presence replaces the lease only in offline mode**, and offline mode creates a **new local session** rather than exposing cloud content. Publishing later (`codypaste publish`) creates the cloud object under the host's account.
3. **Pairing is authenticated and pinned.** A one-time token (10 min) or a PIN (5 attempts/min, then lockout), plus TOFU key pinning with loud re-pair on change.
4. **`serve` binds to private interfaces only** by default; a public bind requires an explicit, ugly flag and prints a warning.

## Options considered

| Option | Latency | Authz fidelity | Works air-gapped | Complexity | Verdict |
|---|---|---|---|---|---|
| **Peer runs relay; leases (online) or PIN (offline)** | ~1–3 ms | Full online; bounded offline | **Yes** | Moderate | **Chosen** |
| Browser WebRTC data channel | ~1–5 ms | Weak, no durable replica | Yes | High (ICE/PNA) | **Rejected** (ADR-0007) |
| Relay-to-relay mesh | Fast | Needs consensus | Partly | High (split-brain) | Rejected for v1 |
| SSH tunnel + existing cloud session | WAN-bound | Full | No | Low | Documented as a workaround |
| Only cloud mode; no pairing | 60–200 ms | Full | No | None | Rejected: fails stated use cases |
| Offline mode with full cloud content replicated | Low | Weak (no live authority) | Yes | High | Rejected: exposes private data on a host without authorization |

## Consequences

**Positive**

- The requested command exists, and it maps onto machinery already built: the relay, the lease verifier, the sync protocol, the CLI.
- Air-gapped classrooms work. This is the only design in the set that does.
- Offline mode is honest: it is visibly a different trust domain, so no one is misled about who holds the data.
- Peer hosts hold no cloud credentials beyond a scoped machine token, so a compromised host is bounded, as with LAN relays.
- Publishing an offline session is an explicit user action, so nothing leaks into the cloud without intent.

**Negative / accepted**

- **Offline sessions have a single point of failure: the host.** If the host machine dies without spill, content is lost. Stated in the UI (`▲ OFFLINE · this machine is the only copy`) and in the docs.
- **PINs are a weaker authenticator than signed leases.** Bounded by: LAN-only default bind, short-lived PIN, rate limiting and lockout, and the fact that an offline session contains only content the host chose to put in it.
- **Two authority models in one tool** is a conceptual cost. Mitigated by making the mode impossible to miss in the status line, and by refusing to mix modes (no "offline join of a cloud session").
- **Key pinning adds a support case** ("why is it asking me to re-pair?"). Accepted: silent trust after a key change would be worse.
- **Public bind is one flag away.** We refuse it without an explicit override and print a warning, but a determined user can still do it. That is their network, their decision, and it is documented.

**Neutral**

- The CLI now embeds a server. This is the same code path as `relay`, tested by the same conformance suite, not a second implementation.

## Verification

- `serve` refuses to bind a public address without the override, and prints the reason.
- PIN brute force triggers lockout after 5 attempts within a minute.
- A changed host key forces re-pair; no silent trust.
- `serve --offline` creates a new session and never surfaces cloud documents.
- Offline → `publish` produces byte-identical content in the cloud session.
- Online `--device` path produces the same convergence results as `serve --lan` (shared conformance suite).
- 3 CLI peers + 1 browser through one relay converge identically to cloud-only.
- Host `kill -9` with spill enabled recovers; without spill, peers are told the session is gone (no silent data loss claim).

## Revisit if

- Offline sessions are used for content that must not live on a peer (security review), in which case restrict offline mode to Pro with a warning at creation.
- Users routinely want offline mode to *join* an existing cloud session, which would require a fundamentally different trust model — that would need a new ADR, not a flag.
- Pairing support load outweighs adoption (mirror of the LAN relay trigger).
- A WebRTC path becomes viable for **presence only**; content stays on the relay.

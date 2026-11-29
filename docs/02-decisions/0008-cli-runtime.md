# ADR-0008: Go for the CLI, distributed as a static binary

- **Status:** Accepted
- **Date:** 2026-11-20
- **Deciders:** Architecture, CLI
- **Related:** [cli/spec](../06-cli/spec.md) · [cli/distribution](../06-cli/distribution.md) · [ADR-0003](./0003-backend-runtime.md) · FR-CLI-*, NFR-CLI-01..04
- **Supersedes:** nothing; extends ADR-0003's "one language" principle with a documented exception

## Context

The product requires a terminal client so that developers can bind a **local file** to a live session and keep using their own editor:

```bash
codypaste connect src/server.ts
```

The distribution requirement is explicit and non-negotiable: **free, one file, no package manager, works on any Linux distribution**, plus Windows and macOS. "Just download the exe."

ADR-0003 chose Node + TypeScript for the backend, citing ecosystem fit for collaboration and editor tooling. That reasoning does not transfer to the CLI, which:

- does not merge CRDTs (the gateway does),
- has no editor bindings,
- is dominated by filesystem watching, binary protocol handling, and terminal I/O,
- and is judged primarily on **download size, startup time, and portability**.

Constraints that shaped this decision:

1. A Node SEA or `pkg` bundle is ~90–110 MB. Shipping that as "just download it" is a poor experience on a metered or slow connection.
2. glibc-linked binaries fail on Alpine/musl and older distros. The requirement says "all distro".
3. Package-manager-only distribution (`.deb`, `.rpm`, AUR, snap) contradicts "just download the file".
4. A second language has a real cost: two toolchains, two dependency policies, two security surfaces.

## Decision

Implement the CLI in **Go**, built with `CGO_ENABLED=0` into a **fully static single binary**, cross-compiled for Linux (amd64/arm64/arm), Windows (amd64/arm64), and macOS (amd64/arm64).

It shares **no code** with the server — only the documented wire protocol and HTTP API. It also embeds the LAN relay so one download covers both client and local server.

## Options considered

| Option | Binary size | Startup | Portability | Team cost | Verdict |
|---|---|---|---|---|---|
| **Go, static** | **12–16 MB** | **3–8 ms** | Any Linux (glibc/musl), Win, macOS | One extra toolchain | **Chosen** |
| Node SEA | 90–110 MB | 60–120 ms | glibc-sensitive | Reuses TS skills | Rejected: size and portability |
| Node + `pkg`/`bun build --compile` | 60–100 MB | 40–90 ms | Mostly static | Reuses TS | Rejected: same as above |
| Rust | 6–10 MB | 2–5 ms | Excellent | Steep learning, slower iteration for a small team | Rejected: iteration speed |
| Python + PyInstaller | 15–25 MB | 150–300 ms | Fragile | Low | Rejected: startup and packaging fragility |
| Shell script | n/a | n/a | Needs tools | Low | Rejected: no fs watching, no WS, no Windows |
| Electron/Tauri GUI | 50–120 MB | slow | Poor | High | Out of scope: this is a terminal tool |
| Distributed as npm package only | ~0 | 80 ms | Needs Node | Low | Rejected: violates "works anywhere" |

## Consequences

**Positive**

- Honest answer to the distribution requirement: one file, no runtime, runs on Alpine and on CentOS 7, ~13 MB.
- Startup is imperceptible, which matters for `connect` in a loop or a shell alias.
- Cross-compilation from one host gives the entire matrix with `GOOS/GOARCH`; no per-platform CI images.
- `fsnotify`, `cobra`, and terminal handling in Go are mature and small.
- The static binary is a clean security artifact: no interpreter to patch, signed and hash-verified as a unit.
- Embedding the LAN relay in the same binary removes Docker as a prerequisite for classrooms.

**Negative / accepted**

- **Two languages in the project.** Mitigated by a hard boundary: the CLI imports nothing from the server and speaks only the public API. No shared types are generated; the protocol is documented once and tested from both sides.
- A second dependency and vulnerability surface. Mitigated by pinned modules, `govulncheck` in CI, and a minimal dependency set (cobra, fsnotify, yjs bindings, websocket).
- Go's Yjs support is less mature than JavaScript's. Mitigated: the CLI needs only encode/decode/apply of updates, not the full ecosystem; a conformance test against the reference implementation in CI guards it.
- No shared code means protocol drift is possible. Mitigated by the conformance suite and `contractVersion` negotiation ([distribution § 8](../06-cli/distribution.md#8-versioning-and-compatibility)).
- Developers must know or learn Go for CLI work. Acceptable for a component this small and self-contained.

**Neutral**

- The CLI is not a sandbox. `run` executes with local permissions by design ([spec § 11](../06-cli/spec.md#11-security)).
- A future `--tui` mode would still be terminal-only; no GUI ambitions.

## Verification

- `file codypaste_linux_amd64` reports **statically linked**; `ldd` reports "not a dynamic executable".
- Smoke tests pass on **Alpine** (musl) and **Debian slim** (glibc) containers in CI.
- Binary ≤ 16 MB uncompressed for every target.
- Cold start ≤ 10 ms measured on the CI runner.
- Conformance: the CLI's Yjs codec round-trips updates produced by the JS gateway, for the fuzz corpus used in [testing § 3](../03-operations/testing.md#3-realtime-and-convergence-testing).
- Loop-prevention suite passes across the editor matrix ([spec § 14](../06-cli/spec.md#14-testing)).

## Revisit if

- The protocol grows enough that duplicating codecs becomes error-prone → generate a schema and code from one source, or extract a tiny shared Go module.
- Maintenance of two toolchains demonstrably slows releases → reconsider a Node SEA and accept a ~100 MB download.
- A WASM-based portable CLI becomes practical with fs access (not currently).
- Distribution needs move toward managed enterprise deployment (MSI/PKG, MDM) → add packaging, not a new language.

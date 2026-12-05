# CodyPaste documentation

This repository publishes the CodyPaste CLI and the design documents that
describe its shipped behavior.

| Document | Covers |
|---|---|
| [GUIDE.md](../GUIDE.md) | Practical build, install, LAN, pairing, TLS, spill, history, configuration, and troubleshooting |
| [CLI reference](../cli/README.md) | Commands, file bridge, discovery, transport, tests |
| [CLI spec](./06-cli/spec.md) | Commands, flags, sync loop, pairing, gating, limits |
| [CLI distribution](./06-cli/distribution.md) | Static builds, artifacts, verification, install, auto-update |
| [LAN mode](./01-architecture/lan-mode.md) | Relay, discovery, leases, outage behavior, trust model |
| [Security policy](../SECURITY.md) | Vulnerability reporting and the CLI's security guarantees |
| [Contributing](../CONTRIBUTING.md) | Build, tests, commits, and pull requests |

The CLI implementation lives in [`cli/`](../cli/README.md). Release artifacts
are built by [`cli/scripts/release.sh`](../cli/scripts/release.sh); package
manager manifests live in [`dist/`](../dist/README.md).

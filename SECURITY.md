# Security policy

## Reporting a vulnerability

Report privately through GitHub's [private vulnerability reporting](https://github.com/thesubh213/codypaste/security/advisories/new)
or email **security@codypaste.link**. Do not open a public issue for a
vulnerability.

Please include the affected command or endpoint, the version from
`codypaste version`, and the smallest reproduction you can manage. A proof of
concept is welcome but not required.

You can expect an acknowledgement within 72 hours. If a fix is warranted, it
ships in a patch release and the advisory credits you unless you ask otherwise.
Please give us 90 days before publishing details.

## Supported versions

Security fixes land on the latest release line. Older minor versions are not
patched separately.

| Version | Supported |
|---|---|
| 1.0.x | Yes |
| < 1.0 | No |

## What the CLI trusts

Two properties are load-bearing for the threat model. A report that breaks
either is a vulnerability, not a configuration choice.

- **LAN relays bind private interfaces by default.** `0.0.0.0`, a public IP, or
  `--listen public` requires the explicit `--i-know-this-is-public` flag and
  prints a warning. No silent public binds.
- **Joining a room never executes the host's code.** A PIN join grants file
  sync and room chat only. `codypaste run` executes a file on the machine that
  invokes it; a host cannot make a peer run anything.

Other guarantees worth knowing before you test: pairing tokens are single-use
and expire in 10 minutes, PIN attempts are rate limited (5/min, 10-minute
lockout), discovery only probes private, loopback, or `.local` hosts and
rejects the cloud-metadata address, and the join page ships a strict CSP with
no third-party assets and never embeds the PIN in HTML.

The LAN trust model and security design are in
[docs/01-architecture/lan-mode.md](./docs/01-architecture/lan-mode.md). The
CLI's transport, pairing, and file-handling guarantees are in
[cli/README.md](./cli/README.md).

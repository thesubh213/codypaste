# CLI distribution manifests

Release **artifacts** are built by `cli/scripts/release.sh` into `cli/dist/`
(gitignored). This directory holds the **package-manager manifests** that
describe those artifacts, plus the script that updates them.

| Path | What it is |
|---|---|
| `homebrew/codypaste.rb` | Homebrew formula (`brew install thesubh213/tap/codypaste`) |
| `scoop/codypaste.json` | Scoop manifest for Windows |
| `winget/CodyPaste.CLI*.yaml` | winget manifests (version, locale, installer) |
| `update-manifests.sh` | Fills versions and SHA-256 values from a release's `checksums.txt` |

These are a **convenience layer**, not a second artifact. Every package manager
installs the same static binary that is checksummed, Ed25519-signed (when a key
is configured), covered by the SPDX SBOM, and attested with GitHub build
provenance.

## Updating for a release

The release workflow runs this automatically after publishing:

```bash
./dist/update-manifests.sh v1.0.4                       # downloads checksums.txt
./dist/update-manifests.sh v1.0.4 cli/dist/checksums.txt # or use a local copy
```

Then open the update where it belongs:

- **Homebrew:** copy `homebrew/codypaste.rb` to a `homebrew-tap` repository.
- **Scoop:** open a PR to `ScoopInstaller/Extras` or publish your own bucket.
- **winget:** copy `winget/*.yaml` to
  `manifests/c/CodyPaste/CLI/<version>/` in `microsoft/winget-pkgs`.

## macOS binaries are unsigned

The `darwin/amd64` and `darwin/arm64` assets have no Apple Developer
certificate. The shell installer clears the quarantine flag for you; a manual
download needs one of:

```bash
xattr -d com.apple.quarantine ./codypaste
# or: right-click the binary → Open
```

`latest.json` carries the same note, and `codypaste update` verifies the
signature and checksum before replacing anything, so an unsigned binary is still
tamper-evident.

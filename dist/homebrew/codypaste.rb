# Homebrew formula for CodyPaste.
#
# This file is the source of truth that a `homebrew-tap` repository mirrors. It
# installs the same static binary the installers use, so a Homebrew user runs
# the exact artifact that is signed, checksummed, and attested.
#
#   brew install thesubh213/tap/codypaste
#
# `dist/update-manifests.sh` fills the version and every sha256 from the
# published checksums.txt for a tag, so a release is a one-command bump.
class Codypaste < Formula
  desc "Bind a real file to a live collaborative session over the local network"
  homepage "https://codypaste.link"
  version "1.0.4"
  license "AGPL-3.0-only"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/thesubh213/codypaste/releases/download/v#{version}/codypaste_darwin_arm64"
      sha256 "REPLACE_WITH_SHA256_DARWIN_ARM64"
    else
      url "https://github.com/thesubh213/codypaste/releases/download/v#{version}/codypaste_darwin_amd64"
      sha256 "REPLACE_WITH_SHA256_DARWIN_AMD64"
    end
  end

  on_linux do
    if Hardware::CPU.arm? && Hardware::CPU.is_64_bit?
      url "https://github.com/thesubh213/codypaste/releases/download/v#{version}/codypaste_linux_arm64"
      sha256 "REPLACE_WITH_SHA256_LINUX_ARM64"
    elsif Hardware::CPU.arm?
      url "https://github.com/thesubh213/codypaste/releases/download/v#{version}/codypaste_linux_arm"
      sha256 "REPLACE_WITH_SHA256_LINUX_ARM"
    else
      url "https://github.com/thesubh213/codypaste/releases/download/v#{version}/codypaste_linux_amd64"
      sha256 "REPLACE_WITH_SHA256_LINUX_AMD64"
    end
  end

  def install
    # The release asset is the bare binary, not an archive.
    binary = Dir["codypaste_*"].first
    chmod 0755, binary
    bin.install binary => "codypaste"
  end

  def caveats
    on_macos do
      <<~EOS
        The macOS binaries are unsigned. If Gatekeeper refuses the first run,
        clear the download flag once:

          xattr -d com.apple.quarantine #{bin}/codypaste
      EOS
    end
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/codypaste version")
  end
end

# CodyPaste CLI installer for Windows.
#
#   irm https://codypaste.link/install.ps1 | iex
#
# Downloads from GitHub Releases by default and verifies the published SHA-256.
#
# Environment:
#   $env:CODYPASTE_VERSION       specific tag (default: latest)
#   $env:CODYPASTE_REPO          owner/name (default: thesubh213/codypaste)
#   $env:CODYPASTE_RELEASE_BASE  asset base URL (mirrors/self-hosting)
#   $env:CODYPASTE_INSTALL_DIR   install directory (default: $env:LOCALAPPDATA\CodyPaste\bin)
$ErrorActionPreference = "Stop"

$Repo = if ($env:CODYPASTE_REPO) { $env:CODYPASTE_REPO } else { "thesubh213/codypaste" }
$Base = if ($env:CODYPASTE_RELEASE_BASE) { $env:CODYPASTE_RELEASE_BASE } else { "https://github.com/$Repo/releases/download" }
$InstallDir = if ($env:CODYPASTE_INSTALL_DIR) { $env:CODYPASTE_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "CodyPaste\bin" }

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { "amd64" }
  "ARM64" { "arm64" }
  default { throw "unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

$tag = $env:CODYPASTE_VERSION
if (-not $tag) {
  $latest = Invoke-RestMethod -Uri "https://api.github.com/repos/$Repo/releases/latest" -UseBasicParsing
  $tag = $latest.tag_name
}
if (-not $tag) { throw "could not resolve the latest release" }

$name = "codypaste_windows_${arch}.exe"
$url = "$Base/$tag/$name"
$tmp = Join-Path $env:TEMP ("codypaste-" + [guid]::NewGuid().ToString("N") + ".exe")

Write-Host "downloading $name $tag"
Invoke-WebRequest -Uri $url -OutFile $tmp -UseBasicParsing

# Verify against the checksums published with the release.
try {
  $checksums = (Invoke-WebRequest -Uri "$Base/$tag/checksums.txt" -UseBasicParsing).Content
  $line = ($checksums -split "`n" | Where-Object { $_ -match [regex]::Escape($name) } | Select-Object -First 1)
  if ($line) {
    $expected = ($line -split "\s+")[0].ToLower()
    $actual = (Get-FileHash -Path $tmp -Algorithm SHA256).Hash.ToLower()
    if ($expected -ne $actual) {
      Remove-Item $tmp -Force
      throw "sha256 mismatch; refusing to install"
    }
    Write-Host "checksum verified"
  } else {
    Write-Warning "checksums.txt does not list $name"
  }
} catch {
  if ($_.Exception.Message -like "*mismatch*") { throw }
  Write-Warning "checksums unavailable; continuing over HTTPS"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$target = Join-Path $InstallDir "codypaste.exe"
Move-Item -Force $tmp $target
Write-Host "installed $target ($tag)"

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($userPath -notlike "*$InstallDir*") {
  [Environment]::SetEnvironmentVariable("Path", "$userPath;$InstallDir", "User")
  Write-Host "added $InstallDir to the user PATH (open a new terminal)"
}
& $target version

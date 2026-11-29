# CodyPaste CLI installer for Windows.
#
#   irm https://get.codypaste.dev/install.ps1 | iex
#
# Environment:
#   $env:CODYPASTE_VERSION       specific version (default: latest)
#   $env:CODYPASTE_RELEASE_BASE  artifact base
#   $env:CODYPASTE_INSTALL_DIR   install directory (default: $env:LOCALAPPDATA\CodyPaste\bin)
$ErrorActionPreference = "Stop"

$Base = if ($env:CODYPASTE_RELEASE_BASE) { $env:CODYPASTE_RELEASE_BASE } else { "https://get.codypaste.dev/releases" }
$InstallDir = if ($env:CODYPASTE_INSTALL_DIR) { $env:CODYPASTE_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "CodyPaste\bin" }

$arch = switch ($env:PROCESSOR_ARCHITECTURE) {
  "AMD64" { "amd64" }
  "ARM64" { "arm64" }
  default { throw "unsupported architecture: $env:PROCESSOR_ARCHITECTURE" }
}

$version = $env:CODYPASTE_VERSION
if (-not $version) {
  $latest = Invoke-RestMethod -Uri "$Base/latest.json" -UseBasicParsing
  $version = $latest.version
}
if (-not $version) { throw "could not resolve the latest version" }

$name = "codypaste_windows_${arch}.exe"
$url = "$Base/$version/$name"
$tmp = Join-Path $env:TEMP ("codypaste-" + [guid]::NewGuid().ToString("N") + ".exe")

Write-Host "downloading $name $version"
Invoke-WebRequest -Uri $url -OutFile $tmp -UseBasicParsing

# Verify against the signed checksums when available.
try {
  $checksums = (Invoke-WebRequest -Uri "$Base/$version/checksums.txt" -UseBasicParsing).Content
  $line = ($checksums -split "`n" | Where-Object { $_ -match [regex]::Escape($name) } | Select-Object -First 1)
  if ($line) {
    $expected = ($line -split "\s+")[0].ToLower()
    $actual = (Get-FileHash -Path $tmp -Algorithm SHA256).Hash.ToLower()
    if ($expected -ne $actual) {
      Remove-Item $tmp -Force
      throw "sha256 mismatch; refusing to install"
    }
    Write-Host "checksum verified"
  }
} catch {
  if ($_.Exception.Message -like "*mismatch*") { throw }
  Write-Warning "checksums unavailable; continuing with the direct download"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$target = Join-Path $InstallDir "codypaste.exe"
Move-Item -Force $tmp $target
Write-Host "installed $target ($version)"

$userPath = [Environment]::GetEnvironmentVariable("Path", "User")
if ($userPath -notlike "*$InstallDir*") {
  [Environment]::SetEnvironmentVariable("Path", "$userPath;$InstallDir", "User")
  Write-Host "added $InstallDir to the user PATH (open a new terminal)"
}
& $target version

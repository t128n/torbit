#requires -Version 5.1
# Builds the Outlook bridge (packages/torbit-bridge/, Rust + Rune) into packages/torbit-bridge/dist/torbit-bridge.exe.
[CmdletBinding()]
param([string]$Version)

$ErrorActionPreference = "Stop"
. "$PSScriptRoot/lib/common.ps1"

if (-not (Get-Command cargo -ErrorAction SilentlyContinue)) { throw "cargo is not on PATH" }
if (-not $Version) { $Version = (Get-Content (Join-Path $script:TorbitRoot "VERSION") -Raw).Trim() }
if ($Version -notmatch '^[0-9A-Za-z.+-]+$') { throw "invalid version '$Version'" }

$bridge = Join-Path $script:TorbitRoot "packages/torbit-bridge"
$distDir = Join-Path $bridge "dist"
$out = Join-Path $distDir "torbit-bridge.exe"

Write-Step "Building torbit-bridge.exe $Version"
Push-Location $bridge
try {
    & cargo build --locked --release
    Assert-LastExitCode "cargo build --release"
} finally {
    Pop-Location
}

$built = Join-Path $bridge "target/release/torbit-bridge.exe"
if (-not (Test-Path $built)) { throw "missing $built after the build" }
New-Item -ItemType Directory -Force $distDir | Out-Null
Copy-Item $built $out -Force
Write-Host "Built $out"

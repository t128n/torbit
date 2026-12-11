#requires -Version 5.1
# Builds the Outlook bridge (packages/torbit-bridge/, Go + mygo) into packages/torbit-bridge/dist/torbit-bridge.exe.
[CmdletBinding()]
param([string]$Version)

$ErrorActionPreference = "Stop"
. "$PSScriptRoot/lib/common.ps1"

if (-not (Get-Command go -ErrorAction SilentlyContinue)) { throw "go is not on PATH" }
if (-not $Version) { $Version = (Get-Content (Join-Path $script:TorbitRoot "VERSION") -Raw).Trim() }
if ($Version -notmatch '^[0-9A-Za-z.+-]+$') { throw "invalid version '$Version'" }

# The binary reports the release version without the overlay suffix, as the Rust bridge did.
$bridgeVersion = ($Version -split '\+')[0]
$bridge = Join-Path $script:TorbitRoot "packages/torbit-bridge"
$distDir = Join-Path $bridge "dist"
$out = Join-Path $distDir "torbit-bridge.exe"

Write-Step "Building torbit-bridge.exe $bridgeVersion"
Push-Location $bridge
try {
    $env:CGO_ENABLED = "0"
    $env:GOOS = "windows"
    $env:GOARCH = "amd64"
    & go build -trimpath -ldflags "-s -w -X main.Version=$bridgeVersion" -o $out .
    Assert-LastExitCode "go build"
} finally {
    Remove-Item Env:CGO_ENABLED, Env:GOOS, Env:GOARCH -ErrorAction SilentlyContinue
    Pop-Location
}

if (-not (Test-Path $out)) { throw "missing $out after the build" }
Write-Host "Built $out"

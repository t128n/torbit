#requires -Version 5.1
[CmdletBinding()]
param(
    [string]$RepoPath,
    [switch]$SkipWeb
)

$ErrorActionPreference = "Stop"
. "$PSScriptRoot/lib/common.ps1"

$repo = Resolve-OrbitRepo -RepoPath $RepoPath
$requiredCommands = @("go")
if (-not $SkipWeb) {
    $requiredCommands = @("bun", "go")
}
foreach ($command in $requiredCommands) {
    if (-not (Get-Command $command -ErrorAction SilentlyContinue)) {
        throw "$command is not on PATH"
    }
}

$revision = (& git -C $repo rev-parse --short=12 HEAD).Trim()
Assert-LastExitCode "git rev-parse"

$webPackageJson = Join-Path $repo "apps/web/package.json"
$orbitVersion = ((Get-Content -LiteralPath $webPackageJson -Raw | ConvertFrom-Json).version).Trim()
if (-not $orbitVersion) {
    throw "could not read version from $webPackageJson"
}

# "target/release/" is the legacy Rust (Cargo) build output path, kept so
# downstream scripts and docs don't have to change for the Go build.
$binary = Join-Path $repo "target/release/orbit.exe"
$binaryDir = Split-Path -Parent $binary

Push-Location $repo
try {
    if (-not $SkipWeb) {
        Write-Step "Installing the web workspace"
        & bun install --frozen-lockfile --filter web
        Assert-LastExitCode "bun install"

        Write-Step "Building the web frontend"
        Push-Location (Join-Path $repo "apps/web")
        try {
            & bun run build
            Assert-LastExitCode "bun run build"
        } finally {
            Pop-Location
        }
    }

    $webDist = Join-Path $repo "apps/web/dist"
    if (-not (Test-Path $webDist)) {
        throw "missing $webDist; build the web frontend before running with -SkipWeb"
    }

    New-Item -ItemType Directory -Force $binaryDir | Out-Null

    Write-Step "Building orbit.exe (Orbit $orbitVersion, revision $revision)"
    $previousCgo = $env:CGO_ENABLED
    $env:CGO_ENABLED = "0"
    try {
        & go build -trimpath -tags webdist -ldflags "-s -w -X main.version=$orbitVersion" -o $binary ./server/cmd/orbit
        Assert-LastExitCode "go build"
    } finally {
        if ($null -eq $previousCgo) {
            Remove-Item Env:CGO_ENABLED -ErrorAction SilentlyContinue
        } else {
            $env:CGO_ENABLED = $previousCgo
        }
    }
} finally {
    Pop-Location
}

if (-not (Test-Path $binary)) {
    throw "build finished without $binary"
}

& $binary --help | Out-Null
Assert-LastExitCode "orbit.exe --help"

Write-Host "Built $binary"

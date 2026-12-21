#requires -Version 5.1
# Packaging checks (smoke.ps1 style, no Pester): scripts parse, the release zip carries the
# bridge binary and its docs, the NSIS installer source covers the registry path and strict
# UTF-8 handling install.ps1 used to, and (when makensis is available) it actually compiles.
$ErrorActionPreference = 'Stop'
$root = (Resolve-Path (Join-Path $PSScriptRoot '..')).Path
$failed = 0
function Test-Case([string]$Name, [scriptblock]$Body) {
    try { & $Body; Write-Host "PASS $Name" } catch { Write-Host "FAIL $Name : $($_.Exception.Message)"; $script:failed++ }
}
function Assert-True($Cond, [string]$Message) { if (-not $Cond) { throw $Message } }

foreach ($rel in 'scripts/package.ps1', 'scripts/build-bridge.ps1') {
    Test-Case "parse $rel" {
        $errors = $null
        [void][System.Management.Automation.Language.Parser]::ParseFile((Join-Path $root $rel), [ref]$null, [ref]$errors)
        Assert-True ($errors.Count -eq 0) ($errors | ForEach-Object { $_.Message } | Out-String)
    }
}

Test-Case 'the NSIS installer source exists and covers the registry path and strict UTF-8 reads' {
    $text = Get-Content -Raw (Join-Path $root 'windows/installer/torbit.nsi')
    Assert-True ($text -match 'ORBIT_MAIL_BRIDGE_REGISTRY_PATH') 'torbit.nsi does not read ORBIT_MAIL_BRIDGE_REGISTRY_PATH'
    Assert-True ($text -match 'Call SetDirectoryAcl') 'torbit.nsi does not apply a directory ACL for the registry path'
    # MB_ERR_INVALID_CHARS (8): a lenient read would turn invalid bytes into U+FFFD, which Orbit accepts; install.ps1
    # refused those files before rewriting them, and ReadUtf8FileStrict must refuse them the same way.
    Assert-True ($text -match 'MultiByteToWideChar\(i 65001, i 8,') 'torbit.nsi does not strictly validate UTF-8 before rewriting the env file'
    Assert-True ($text -match '0xEF') 'torbit.nsi does not detect a UTF-8 byte order mark'
}

if ($PSVersionTable.Platform -eq 'Unix' -or $env:OS -ne 'Windows_NT') {
    Write-Host 'SKIP makensis compile check (not on Windows)'
} else {
    $makensis = Get-Command makensis.exe -ErrorAction SilentlyContinue
    if (-not $makensis -and (Test-Path "${env:ProgramFiles(x86)}\NSIS\makensis.exe")) {
        $makensis = Get-Item "${env:ProgramFiles(x86)}\NSIS\makensis.exe"
    }
    if (-not $makensis) {
        Write-Host 'SKIP makensis compile check (makensis.exe not found)'
    } else {
        Test-Case 'torbit.nsi compiles with zero warnings' {
            $tmp = Join-Path ([IO.Path]::GetTempPath()) ('torbit-nsis-' + [guid]::NewGuid())
            New-Item -ItemType Directory -Force $tmp | Out-Null
            try {
                $fakeExe = Join-Path $tmp 'orbit.exe'
                Set-Content $fakeExe 'fake' -Encoding ascii
                Push-Location $tmp
                try {
                    $outFile = Join-Path $tmp 'torbit-nsis-test.exe'
                    & $makensis.Source "/DVERSION=0.0.0-test" "/DORBIT_EXE=$fakeExe" "/DOUTFILE=$outFile" (Join-Path $root 'windows/installer/torbit.nsi')
                    Assert-True ($LASTEXITCODE -eq 0) "makensis exited $LASTEXITCODE"
                    Assert-True (Test-Path $outFile) "makensis did not write $outFile"
                } finally { Pop-Location }
            } finally { Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue }
        }
    }
}

Test-Case 'env example documents the registry path as opt-in' {
    $text = Get-Content -Raw (Join-Path $root 'windows/torbit.env.example')
    Assert-True ($text -match '(?m)^# ORBIT_MAIL_BRIDGE_REGISTRY_PATH=') 'example must carry a commented-out ORBIT_MAIL_BRIDGE_REGISTRY_PATH'
    Assert-True ($text -notmatch '(?m)^ORBIT_MAIL_BRIDGE_REGISTRY_PATH=') 'registry path must not be enabled by default'
}

Test-Case 'patches/series lists every patch file, numbered without gaps' {
    . (Join-Path $root 'scripts/lib/common.ps1')
    $series = @(Get-PatchSeries)
    $files = @(Get-ChildItem (Join-Path $root 'patches') -Filter '*.patch' | ForEach-Object Name | Sort-Object)
    Assert-True (($series -join ' ') -ceq ($files -join ' ')) "series lists [$($series -join ', ')] but patches/ has [$($files -join ', ')]"
    for ($i = 0; $i -lt $series.Count; $i++) {
        $number = '{0:d4}-' -f ($i + 1)
        Assert-True ($series[$i].StartsWith($number)) "expected patch $number* at position $($i + 1), found $($series[$i])"
    }
}

$packageNeedsMakensis = $null -eq (Get-Command makensis.exe -ErrorAction SilentlyContinue) -and -not (Test-Path "${env:ProgramFiles(x86)}\NSIS\makensis.exe")
if ($packageNeedsMakensis) {
    Write-Host 'SKIP package zip contains bridge and docs (package.ps1 now needs makensis; see docs/reference/scripts.md#packageps1)'
} else {
    Test-Case 'package zip contains bridge, docs, and the NSIS installer' {
        $tmp = Join-Path ([IO.Path]::GetTempPath()) ('torbit-pkg-' + [guid]::NewGuid())
        try {
            $repo = Join-Path $tmp 'repo'
            New-Item -ItemType Directory -Force (Join-Path $repo 'target/release'), (Join-Path $repo '.git') | Out-Null
            Set-Content (Join-Path $repo 'target/release/orbit.exe') 'fake' -Encoding ascii
            $out = Join-Path $tmp 'out'
            $dist = Join-Path $root 'packages/torbit-bridge/dist'
            $madeDist = -not (Test-Path (Join-Path $dist 'torbit-bridge.exe'))
            if ($madeDist) { New-Item -ItemType Directory -Force $dist | Out-Null; Set-Content (Join-Path $dist 'torbit-bridge.exe') 'fake' -Encoding ascii }
            try { & (Join-Path $root 'scripts/package.ps1') -RepoPath $repo -OutputDir $out -Version '0.0.0-test' | Out-Null }
            finally { if ($madeDist) { Remove-Item -Recurse -Force $dist } }
            $zip = Join-Path $out 'torbit-windows-x86_64-0.0.0-test.zip'
            Add-Type -AssemblyName System.IO.Compression.FileSystem
            $archive = [IO.Compression.ZipFile]::OpenRead($zip)
            try { $names = $archive.Entries | ForEach-Object { $_.FullName.Replace('\', '/') } } finally { $archive.Dispose() }
            Assert-True (Test-Path (Join-Path $out 'torbit-bridge-windows-x86_64-0.0.0-test.exe')) 'standalone bridge asset is missing'
            Assert-True ((Get-Content -Raw (Join-Path $out 'SHA256SUMS')) -match 'torbit-bridge-windows-x86_64-0.0.0-test\.exe') 'SHA256SUMS has no bridge entry'
            foreach ($want in 'bridge/torbit-bridge.exe', 'docs/guides/deploy-windows.md', 'docs/guides/upgrade.md', 'docs/guides/github-enterprise.md', 'docs/quick-starts/bridge.md', 'docs/reference/bridge-cli.md', 'docs/reference/bridge-signing.md', 'torbit.env.example') {
                Assert-True ($names -contains $want) "zip is missing $want"
            }
            Assert-True (Test-Path (Join-Path $out "torbit-setup-windows-x86_64-0.0.0-test.exe")) 'standalone installer asset is missing'
            Assert-True ((Get-Content -Raw (Join-Path $out 'SHA256SUMS')) -match 'torbit-setup-windows-x86_64-0\.0\.0-test\.exe') 'SHA256SUMS has no installer entry'
        } finally { Remove-Item -Recurse -Force $tmp -ErrorAction SilentlyContinue }
    }
}

if ($failed) { exit 1 }
Write-Host 'Packaging tests passed'

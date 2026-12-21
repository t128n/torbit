#requires -Version 5.1
[CmdletBinding()]
param(
    [string]$Source = (Join-Path $PSScriptRoot "orbit.exe"),
    # Existing installs keep the pre-rebrand "Worbit" folders; new installs use "Torbit".
    [string]$InstallDir = $(if ((Test-Path (Join-Path $env:ProgramFiles "Worbit")) -and -not (Test-Path (Join-Path $env:ProgramFiles "Torbit"))) { Join-Path $env:ProgramFiles "Worbit" } else { Join-Path $env:ProgramFiles "Torbit" }),
    [string]$DataDir = $(if ((Test-Path (Join-Path $env:ProgramData "Worbit")) -and -not (Test-Path (Join-Path $env:ProgramData "Torbit"))) { Join-Path $env:ProgramData "Worbit" } else { Join-Path $env:ProgramData "Torbit" }),
    [string]$ServiceName = "Orbit",
    [string]$EnvFile,
    [string]$Account,
    [string]$Password,
    [System.Management.Automation.PSCredential]$Credential,
    [switch]$NoStart
)

$ErrorActionPreference = "Stop"

if (-not $Credential -and $Account -and $Password) {
    $Credential = [System.Management.Automation.PSCredential]::new($Account, (ConvertTo-SecureString $Password -AsPlainText -Force))
}
if ($Credential -and -not $Account) {
    $Account = $Credential.UserName
}

function Assert-Administrator {
    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = New-Object Security.Principal.WindowsPrincipal($identity)
    if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw "run this from an elevated PowerShell prompt"
    }
}

function Assert-ExitCode {
    param([string]$Operation)
    if ($LASTEXITCODE -ne 0) {
        throw "$Operation failed with exit code $LASTEXITCODE"
    }
}

function Set-DirectoryAcl {
    param([string]$Path)
    & icacls.exe $Path /inheritance:r /grant:r `
        "*S-1-5-18:(OI)(CI)F" `
        "*S-1-5-32-544:(OI)(CI)F" | Out-Null
    Assert-ExitCode "icacls $Path"
    if ($Account) {
        & icacls.exe $Path /grant:r "${Account}:(OI)(CI)F" | Out-Null
        Assert-ExitCode "icacls $Path /grant $Account"
    }
}

function Set-FileAclReadOnly {
    param(
        [string]$Path,
        # Administrators need to overwrite this file on reinstall (e.g. a new -EnvFile);
        # the service account itself only ever reads it.
        [switch]$AdminFullControl
    )
    $adminRights = if ($AdminFullControl) { "F" } else { "R" }
    & icacls.exe $Path /inheritance:r /grant:r "*S-1-5-18:R" "*S-1-5-32-544:${adminRights}" | Out-Null
    Assert-ExitCode "icacls $Path"
    if ($Account) {
        & icacls.exe $Path /grant:r "${Account}:R" | Out-Null
        Assert-ExitCode "icacls $Path /grant $Account"
    }
}

# Reads one setting from the env file with the same rules Orbit uses: KEY=VALUE,
# an optional leading `export `, and matching single or double quotes around the
# value are stripped. The last occurrence wins. Returns $null when the setting
# is absent.
function Get-EnvFileValue {
    param(
        [string]$Path,
        [string]$Name
    )
    $value = $null
    foreach ($raw in Get-Content -LiteralPath $Path -Encoding UTF8) {
        $line = $raw.Trim().TrimStart([char]0xFEFF)
        if (-not $line -or $line.StartsWith("#")) {
            continue
        }
        if ($line.StartsWith("export ")) {
            $line = $line.Substring(7).TrimStart()
        }
        $separator = $line.IndexOf("=")
        if ($separator -lt 0) {
            continue
        }
        if ($line.Substring(0, $separator).Trim() -ne $Name) {
            continue
        }
        $value = $line.Substring($separator + 1).Trim()
        if ($value.Length -ge 2) {
            $first = $value.Substring(0, 1)
            $last = $value.Substring($value.Length - 1, 1)
            if (($first -eq '"' -and $last -eq '"') -or ($first -eq "'" -and $last -eq "'")) {
                $value = $value.Substring(1, $value.Length - 2)
            }
        }
    }
    return $value
}

Assert-Administrator

if (-not (Test-Path $Source)) {
    throw "orbit.exe not found at $Source"
}
$Source = (Resolve-Path $Source).Path

New-Item -ItemType Directory -Force $InstallDir, $DataDir | Out-Null
foreach ($dir in @("data", "backups", "logs", "config")) {
    New-Item -ItemType Directory -Force (Join-Path $DataDir $dir) | Out-Null
}

Set-DirectoryAcl $InstallDir
Set-DirectoryAcl $DataDir

$ConfigPath = Join-Path $DataDir "config/torbit.env"
$LegacyConfigPath = Join-Path $DataDir "config/worbit.env"
if (-not (Test-Path $ConfigPath) -and (Test-Path $LegacyConfigPath)) {
    # Pre-rebrand installs: keep the configuration under its new name.
    Move-Item $LegacyConfigPath $ConfigPath
}
if ($EnvFile) {
    $EnvFile = (Resolve-Path $EnvFile).Path
    $resolvedConfig = [System.IO.Path]::GetFullPath($ConfigPath)
    if ($EnvFile -ne $resolvedConfig) {
        Copy-Item $EnvFile $ConfigPath -Force
    }
} elseif (-not (Test-Path $ConfigPath)) {
    Copy-Item (Join-Path $PSScriptRoot "torbit.env.example") $ConfigPath
    throw @"
Created $ConfigPath from the example.
Edit ORBIT_PUBLIC_ORIGIN, ORBIT_TRUSTED_PROXIES, and the paths, then rerun install.ps1.
The app key is generated automatically on the next run if it is missing.
"@
}

# Orbit refuses to start without an app key. Create the configured file on the
# first install so setup does not need a separate key-generation step.
$AppKeyPath = Get-EnvFileValue -Path $ConfigPath -Name "ORBIT_APP_KEY_FILE"
$AppKeyValue = Get-EnvFileValue -Path $ConfigPath -Name "ORBIT_APP_KEY"
$AppKeyFileConfigured = $null -ne $AppKeyPath
if (-not $AppKeyFileConfigured) {
    $AppKeyPath = Join-Path $DataDir "config/app.key"
}
if ($null -eq $AppKeyValue) {
    if ($AppKeyPath -eq "") {
        throw "ORBIT_APP_KEY_FILE is set but empty in $ConfigPath"
    }
    if (-not [System.IO.Path]::IsPathRooted($AppKeyPath)) {
        throw "ORBIT_APP_KEY_FILE must be an absolute path: $AppKeyPath"
    }
    $AppKeyPath = [System.IO.Path]::GetFullPath($AppKeyPath)
    if (-not (Test-Path -LiteralPath $AppKeyPath)) {
        New-Item -ItemType Directory -Force (Split-Path -Parent $AppKeyPath) | Out-Null
        $bytes = [byte[]]::new(32)
        $rng = [Security.Cryptography.RandomNumberGenerator]::Create()
        try {
            $rng.GetBytes($bytes)
        } finally {
            $rng.Dispose()
        }
        [System.IO.File]::WriteAllText(
            $AppKeyPath,
            [Convert]::ToBase64String($bytes),
            [System.Text.Encoding]::ASCII)
        Set-FileAclReadOnly $AppKeyPath
        Write-Host "Generated app key: $AppKeyPath"
        Write-Host "Back it up now: without it, saved secrets cannot be decrypted."
    }
    if (-not $AppKeyFileConfigured) {
        # The env file did not name a key file, so point it at the generated one.
        # Strict UTF-8: a lenient read would replace the bytes of an ANSI file and write the damage back.
        try {
            $contents = [System.IO.File]::ReadAllText($ConfigPath, (New-Object System.Text.UTF8Encoding($false, $true)))
        } catch {
            throw "Cannot read $ConfigPath as UTF-8; save it as UTF-8 and rerun install.ps1. $($_.Exception.Message)"
        }
        if ($contents.Length -gt 0 -and -not ($contents.EndsWith("`n") -or $contents.EndsWith("`r"))) {
            $contents += [Environment]::NewLine
        }
        $contents += "ORBIT_APP_KEY_FILE=$AppKeyPath" + [Environment]::NewLine
        [System.IO.File]::WriteAllText(
            $ConfigPath,
            $contents,
            (New-Object System.Text.UTF8Encoding($false)))
        Write-Host "Added ORBIT_APP_KEY_FILE=$AppKeyPath to $ConfigPath"
    }
}

Set-FileAclReadOnly $ConfigPath -AdminFullControl

# Optional bridge device registry. The feature is on only when the env file sets
# ORBIT_MAIL_BRIDGE_REGISTRY_PATH. The service writes the file (a temporary file
# in the same directory, then a replace), so the ACL always goes on the directory
# and the new file inherits it. The file itself is not created here: a missing
# file means no devices.
$RegistryPath = Get-EnvFileValue -Path $ConfigPath -Name "ORBIT_MAIL_BRIDGE_REGISTRY_PATH"
if ($null -ne $RegistryPath) {
    if ($RegistryPath -eq "") {
        throw "ORBIT_MAIL_BRIDGE_REGISTRY_PATH is set but empty in $ConfigPath"
    }
    if (-not [System.IO.Path]::IsPathRooted($RegistryPath)) {
        throw "ORBIT_MAIL_BRIDGE_REGISTRY_PATH must be an absolute path: $RegistryPath"
    }
    $RegistryPath = [System.IO.Path]::GetFullPath($RegistryPath)
    $RegistryDir = Split-Path -Parent $RegistryPath
    New-Item -ItemType Directory -Force $RegistryDir | Out-Null
    # The same ACL as the app key's directory, whether or not the file exists yet and wherever the
    # directory is: the service creates the file later and it inherits this.
    Set-DirectoryAcl $RegistryDir
    if (Test-Path -LiteralPath $RegistryPath) {
        # Same principals as the app key; the service also needs to write.
        & icacls.exe $RegistryPath /inheritance:r /grant:r "*S-1-5-18:F" "*S-1-5-32-544:F" | Out-Null
        Assert-ExitCode "icacls $RegistryPath"
        if ($Account) {
            & icacls.exe $RegistryPath /grant:r "${Account}:M" | Out-Null
            Assert-ExitCode "icacls $RegistryPath /grant $Account"
        }
    }
    Write-Host "Bridge registry: $RegistryPath"
}

$InstalledExe = Join-Path $InstallDir "orbit.exe"
$existing = Get-Service -Name $ServiceName -ErrorAction SilentlyContinue
if ($existing) {
    Write-Host "Stopping the existing $ServiceName service"
    if ($existing.Status -ne "Stopped") {
        Stop-Service -Name $ServiceName -Force
        $existing.WaitForStatus("Stopped", [TimeSpan]::FromSeconds(30))
    }
    if (Test-Path $InstalledExe) {
        & $InstalledExe service uninstall --name $ServiceName | Out-Null
        Assert-ExitCode "orbit service uninstall"
    } else {
        & sc.exe delete $ServiceName | Out-Null
        Assert-ExitCode "sc.exe delete $ServiceName"
    }
}

$sourcePath = [System.IO.Path]::GetFullPath($Source)
$installedPath = [System.IO.Path]::GetFullPath($InstalledExe)
if ($sourcePath -ne $installedPath) {
    Copy-Item $sourcePath $installedPath -Force
}

# Make config check and service install see the same file the service will read.
$env:ORBIT_ENV_FILE = $ConfigPath
Write-Host "Validating $ConfigPath"
& $InstalledExe config check
Assert-ExitCode "orbit config check"

Write-Host "Registering the $ServiceName service"
& $InstalledExe service install --name $ServiceName --env-file $ConfigPath
Assert-ExitCode "orbit service install"

if ($Account) {
    Write-Host "Setting the $ServiceName service logon account to $Account"
    # Go through CIM instead of `sc.exe config ... password= "$Password"`: a plain-text
    # password on a command line is visible to any process enumerating argv on the box.
    $service = Get-CimInstance -ClassName Win32_Service -Filter "Name='$ServiceName'"
    if (-not $service) {
        throw "service $ServiceName not found for CIM account configuration"
    }
    $changeArgs = @{ StartName = $Account }
    if ($Credential) {
        $changeArgs.StartPassword = $Credential.GetNetworkCredential().Password
    }
    $result = Invoke-CimMethod -InputObject $service -MethodName Change -Arguments $changeArgs
    if ($result.ReturnValue -ne 0) {
        throw "Win32_Service.Change for $ServiceName failed with return code $($result.ReturnValue)"
    }
}

if (-not $NoStart) {
    Write-Host "Starting $ServiceName"
    try {
        Start-Service -Name $ServiceName
        (Get-Service -Name $ServiceName).WaitForStatus("Running", [TimeSpan]::FromSeconds(30))
    } catch {
        $log = Join-Path $DataDir "logs/orbit.log"
        if (Test-Path $log) {
            Write-Host "Last log lines from $log"
            Get-Content $log -Tail 100
        }
        throw
    }
}

Write-Host ""
Write-Host "Installed $ServiceName"
Write-Host "  binary: $InstalledExe"
Write-Host "  config: $ConfigPath"
Write-Host "  data:   $DataDir"
Write-Host "  logs:   $(Join-Path $DataDir 'logs/orbit.log')"
if ($AppKeyPath -and (Test-Path -LiteralPath $AppKeyPath)) {
    Write-Host "  key:    $AppKeyPath"
}
Write-Host "  status: sc.exe query $ServiceName"

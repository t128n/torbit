# Deploy torbit on Windows Server

Run `orbit.exe` in production behind a TLS-terminating reverse proxy on Windows Server 2022 or 2025.

This guide assumes you understand [Native Windows Service](../learn/index.md#native-windows-service). For a minimal first install, start with the [Server operator quick start](../quick-starts/server.md).

## 1. Prerequisites

- Windows Server 2022 or 2025 with Windows PowerShell 5.1 or later
- A DNS name and TLS certificate for the public origin
- A reverse proxy (IIS with ARR, Caddy, or equivalent)
- Local disk for the SQLite database, attachments, and backups (never use SMB shares for SQLite or its WAL files)

## 2. Try before installing (optional)

To test `orbit.exe` from an extracted folder without registering the service, create a development [env file](../learn/index.md#native-windows-service) (`test.env`):

```dotenv
ORBIT_ENV=development
ORBIT_BIND=127.0.0.1
ORBIT_PORT=8080
ORBIT_DATABASE_PATH=C:\Temp\torbit\data\orbit.sqlite
ORBIT_ATTACHMENTS_PATH=C:\Temp\torbit\data\attachments
ORBIT_BACKUPS_PATH=C:\Temp\torbit\backups
ORBIT_APP_KEY_FILE=C:\Temp\torbit\app.key
```

Generate a 32-byte base64 [app key](../learn/index.md#native-windows-service) once:

```powershell
$bytes = [byte[]]::new(32)
$rng = [Security.Cryptography.RandomNumberGenerator]::Create()
try { $rng.GetBytes($bytes) } finally { $rng.Dispose() }
[System.IO.File]::WriteAllText(
  "C:\Temp\torbit\app.key",
  [Convert]::ToBase64String($bytes),
  [System.Text.Encoding]::ASCII)
```

Start Orbit using [`ORBIT_ENV_FILE`](../reference/config.md#orbit_env_file):

```powershell
$env:ORBIT_ENV_FILE = "C:\Temp\torbit\test.env"
.\orbit.exe config check
.\orbit.exe serve
```

Verify the listener in a second prompt:

```powershell
Get-NetTCPConnection -State Listen -LocalPort 8080
Invoke-WebRequest http://127.0.0.1:8080/health/live -UseBasicParsing
```

## 3. Install the Windows Service

Run [`install.ps1`](../reference/scripts.md#installps1) from an elevated PowerShell prompt:

```powershell
Expand-Archive .\torbit-windows-x86_64-0.6.0+1.zip C:\Temp\torbit
Set-Location C:\Temp\torbit
Copy-Item .\torbit.env.example .\torbit.env
notepad .\torbit.env
.\install.ps1 -EnvFile .\torbit.env
```

Back up `C:\ProgramData\Torbit\config\app.key` immediately; see [Native Windows Service](../learn/index.md#native-windows-service).

## 4. Offline and air-gapped bridge installs

If users will run the [Outlook bridge](../learn/index.md#outlook-bridge) in an offline environment, mirror `msoutlook-mcp.exe` (0.2.0 or later) next to `torbit-windows-x86_64-<version>.zip` on internal media, then install and verify `msoutlook-mcp` on each PC before running [`torbit-bridge setup`](../reference/bridge-cli.md#setup).

## 5. Verify production health

```powershell
Get-Service Orbit
Invoke-WebRequest http://127.0.0.1:8080/health/ready -UseBasicParsing
Get-Content C:\ProgramData\Torbit\logs\orbit.log -Tail 100
```

## 6. Outbound proxy

If the server reaches GitHub only through a proxy, set [`HTTPS_PROXY`](../reference/config.md#https_proxy) (and `NO_PROXY`) in the [env file](../learn/index.md#native-windows-service) and restart the service. The service account does not use the Windows system proxy settings.

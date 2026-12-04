# Upgrade and rollback

Upgrade an existing `torbit` (or legacy `worbit`) installation safely and roll back using a verified backup if needed.

This guide assumes you understand [Native Windows Service](../learn/index.md#native-windows-service) and [Unmanaged database tables](../learn/index.md#unmanaged-database-tables).

## 1. Back up before upgrading

Read the upstream release notes for the tag in [`upstream.lock`](../reference/config.md#upstreamlock), then stop the service and create a verified backup using [`ORBIT_ENV_FILE`](../reference/config.md#orbit_env_file):

```powershell
Stop-Service Orbit
$env:ORBIT_ENV_FILE = "C:\ProgramData\Torbit\config\torbit.env"
& "C:\Program Files\Torbit\orbit.exe" backup create
& "C:\Program Files\Torbit\orbit.exe" backup verify <id>
```

Keep a copy of the current `orbit.exe` and back up `C:\ProgramData\Torbit\config\app.key` outside the database backup.

## 2. Replace the binary

```powershell
Copy-Item .\orbit.exe "C:\Program Files\Torbit\orbit.exe" -Force
Start-Service Orbit
```

If the install path or service flags changed, run [`install.ps1`](../reference/scripts.md#installps1) instead:

```powershell
.\install.ps1 -EnvFile C:\ProgramData\Torbit\config\torbit.env
```

## 3. Upgrading from `worbit`

When upgrading from `worbit` (prior to `0.4.1+3`):

- [`install.ps1`](../reference/scripts.md#installps1) and [`uninstall.ps1`](../reference/scripts.md#uninstallps1) keep existing `C:\Program Files\Worbit` and `C:\ProgramData\Worbit` paths.
- `orbit.exe` renames `worbit_github_host_binding` to `torbit_github_host_binding` on first start, preserving the [host binding](../learn/index.md#github-enterprise-host-binding).
- Upgrade the server and every PC's `torbit-bridge.exe` together (using [`torbit-bridge upgrade`](../reference/bridge-cli.md#upgrade)) so both use [`torbit-bridge-v1`](../reference/bridge-signing.md).

## 4. Verify

```powershell
Get-Service Orbit
Invoke-WebRequest http://127.0.0.1:8080/health/ready -UseBasicParsing
Get-Content C:\ProgramData\Torbit\logs\orbit.log -Tail 100
```

## 5. Rollback

An older binary cannot read a database migrated by a newer one. Restore the pre-upgrade backup with the saved executable:

```powershell
Stop-Service Orbit
Copy-Item .\orbit.exe.bak "C:\Program Files\Torbit\orbit.exe" -Force
& "C:\Program Files\Torbit\orbit.exe" backup restore <id>
Start-Service Orbit
```

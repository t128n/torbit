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

## 2. Run the new installer

Download the new release's `torbit-setup-windows-x86_64-<version>.exe` and run it. The [Windows installer](../reference/scripts.md#windows-installer) detects the existing install from the registry (or, for a `worbit`-era install, from its default folders) and shows an "Upgrade" summary page instead of the configuration wizard. It keeps the install directory, data directory, config, app key, service name, and service account as-is, stops the service, saves the current `orbit.exe` as `orbit.exe.previous` next to it, installs the new binary, runs `orbit.exe config check`, reinstalls the service, and starts it again:

```powershell
.\torbit-setup-windows-x86_64-0.6.0+6.exe
```

Run it silently from an elevated prompt instead (no switches are required; everything is read from the existing install):

```powershell
.\torbit-setup-windows-x86_64-0.6.0+6.exe /S
```

It refuses to install an older version than what is currently installed, both interactively (a checkbox you must tick) and silently (exits non-zero unless `/ALLOWDOWNGRADE` is passed). If `orbit.exe config check` or starting the service fails after replacing the binary, the installer restores `orbit.exe.previous` automatically, restarts the service, and reports failure (see [Rollback](#5-rollback)).

### Verify the download

Releases from `torbit-v0.6.0+7` publish `SHA256SUMS.sig`, an Ed25519 signature over `SHA256SUMS` from the key in [`torbit-release.pub.pem`](../../torbit-release.pub.pem) (see [Release checksum signing](../reference/release-signing.md)). [`torbit-bridge upgrade`](../reference/bridge-cli.md#upgrade) already checks this before replacing itself; verify the installer or zip by hand with OpenSSL 3:

```powershell
openssl pkeyutl -verify -pubin -inkey torbit-release.pub.pem -rawin -in SHA256SUMS -sigfile SHA256SUMS.sig
```

Releases before `torbit-v0.6.0+7` have no `SHA256SUMS.sig`; verify those by SHA-256 hash alone (`Get-FileHash <file> -Algorithm SHA256`, compared against the matching line in `SHA256SUMS`).

### Upgrading from Orbit `v0.5.1` (Rust) to `v0.6.0` (Go)

`torbit` `0.6.0+1` is the first release built on the Go server. Upstream states that `v0.6.0` keeps the same environment variables, migrations and backups as `v0.5.1`, so no manual database step is expected. The server install layout, [env file](../learn/index.md#native-windows-service), [device registry](../learn/index.md#outlook-bridge) and [`torbit-bridge-v1`](../reference/bridge-signing.md) are unchanged. PCs that still run the TypeScript bridge need [their own upgrade](#upgrading-a-pc-from-the-typescript-bridge), including a new enrollment.

- Replace the binary as above; take the backup first.
- `RUST_LOG` accepts a bare level or directives for Orbit modules only.
- [`HTTPS_PROXY`](../reference/config.md#https_proxy) in the env file keeps working.

### Upgrading a PC from the TypeScript bridge

The TypeScript [Outlook bridge](../learn/index.md#outlook-bridge), shipped up to `0.5.1+1`, kept its key in Windows CNG, and its last versions read mail through the `msoutlook-mcp` 0.2.x daemon. The current bridge reads only a key file and starts `msoutlook-mcp` 0.3.0 or later itself, so each PC enrolls again.

1. Stop the old bridge, and note `workspace_id` and `device_id` from its configuration:

   ```powershell
   Stop-ScheduledTask -TaskName "Torbit Bridge"
   Get-Content "$env:LOCALAPPDATA\Torbit\Bridge\config.json"
   ```

2. If the PC has the 0.2.x daemon, remove its logon tasks with that executable:

   ```powershell
   msoutlook-mcp uninstall
   ```

3. Install `msoutlook-mcp` 0.3.x and sign in, as in [step 1 of the bridge quick start](../quick-starts/bridge.md#1-install-msoutlook-mcp).
4. From the `bridge\` folder of the new release zip, replace the installed bridge and enroll with [`setup --force`](../reference/bridge-cli.md#setup):

   ```powershell
   .\torbit-bridge.exe install
   .\torbit-bridge.exe setup --force
   .\torbit-bridge.exe doctor
   ```

`setup --force` keeps the delivery state, so the next [sweep](../learn/index.md#outlook-bridge) continues where the old bridge stopped. Mail from the 10 minutes before that point can arrive twice, because the two bridges identify messages differently.

Enrolling again doesn't revoke the old device. Revoke it with an API token, using the IDs from step 1:

```powershell
$server = "https://orbit.example.com"
$devices = "$server/api/v1/workspaces/your_workspace_id/mail/bridge/devices"
Invoke-RestMethod -Method Delete -Uri "$devices/your_old_device_id" `
  -Headers @{ Authorization = "Bearer your_api_token"; Origin = $server }
```

## 3. Upgrading from an `install.ps1`-based install, or from `worbit`

Releases before `0.6.0+7` installed with `windows\install.ps1` and `windows\uninstall.ps1` instead of a standalone installer. Run the new `torbit-setup-windows-x86_64-<version>.exe` the same way as any other upgrade (see [step 2](#2-run-the-new-installer)): it detects an `install.ps1`-based install by its default folders (there is no registry entry yet) and upgrades it in place, including a pre-rebrand `worbit` install (prior to `0.4.1+3`):

- It keeps existing `C:\Program Files\Worbit` and `C:\ProgramData\Worbit` paths, migrating `worbit.env` to `torbit.env` if needed.
- `orbit.exe` renames `worbit_github_host_binding` to `torbit_github_host_binding` on first start, preserving the [host binding](../learn/index.md#github-enterprise-host-binding).
- Upgrade the server and every PC's bridge together so both use [`torbit-bridge-v1`](../reference/bridge-signing.md). The current bridge doesn't read a `Worbit` bridge folder, so install it as in the [bridge quick start](../quick-starts/bridge.md) and enroll the PC.

After this first run, the installer records the install in the registry, and `uninstall.exe` in the install directory replaces `windows\uninstall.ps1` (see [Uninstalling](../reference/scripts.md#uninstalling)).

## 4. Verify

```powershell
Get-Service Orbit
Invoke-WebRequest http://127.0.0.1:8080/health/ready -UseBasicParsing
Get-Content C:\ProgramData\Torbit\logs\orbit.log -Tail 100
```

## 5. Rollback

An older binary cannot read a database migrated by a newer one. The installer already restores `orbit.exe.previous` automatically when `orbit.exe config check` or starting the service fails right after an upgrade; for a manual rollback (for example, the service starts but the database migration itself causes problems later), restore the pre-upgrade backup with the saved executable:

```powershell
Stop-Service Orbit
Copy-Item "C:\Program Files\Torbit\orbit.exe.previous" "C:\Program Files\Torbit\orbit.exe" -Force
& "C:\Program Files\Torbit\orbit.exe" backup restore <id>
Start-Service Orbit
```

`orbit.exe.previous` is overwritten by the next upgrade, so also keep the [backed-up binary](#1-back-up-before-upgrading) if you need to roll back further than one version.

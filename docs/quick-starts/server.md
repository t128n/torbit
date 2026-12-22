# Server operator quick start

Install `orbit.exe` as a [native Windows Service](../learn/index.md#native-windows-service) and verify it answers on `127.0.0.1:8080`.

This quick start assumes no prior knowledge of `torbit`.

## 1. Extract the release zip

Download `torbit-windows-x86_64-<version>.zip` from the releases page and extract it to a temporary directory on Windows Server 2022 or 2025:

```powershell
Expand-Archive .\torbit-windows-x86_64-0.6.0+1.zip C:\Temp\torbit
Set-Location C:\Temp\torbit
```

## 2. Create the env file

Copy `torbit.env.example` to `torbit.env` and set `ORBIT_PUBLIC_ORIGIN` and `ORBIT_TRUSTED_PROXIES` for your reverse proxy:

```powershell
Copy-Item .\torbit.env.example .\torbit.env
notepad .\torbit.env
```

See [env file](../learn/index.md#native-windows-service) for how `orbit.exe` loads configuration.

## 3. Run the installer

Download `torbit-setup-windows-x86_64-<version>.exe` from the releases page and run it. It self-elevates via UAC; walk through the wizard and pick `.\torbit.env` as the configuration file, or run it silently from an elevated prompt with the [Windows installer](../reference/scripts.md#windows-installer):

```powershell
.\torbit-setup-windows-x86_64-0.6.0+7.exe /S /CONFIG=.\torbit.env
```

The installer copies `orbit.exe` to `C:\Program Files\Torbit`, generates an [app key](../learn/index.md#native-windows-service) if missing, restricts ACLs, and starts the `Orbit` service.

## 4. Verify the service

```powershell
Get-Service Orbit
Invoke-WebRequest http://127.0.0.1:8080/health/ready -UseBasicParsing
```

Back up the [app key](../learn/index.md#native-windows-service) at `C:\ProgramData\Torbit\config\app.key` immediately. Next, see [Deploy torbit on Windows Server](../guides/deploy-windows.md) to configure TLS termination.

# PowerShell scripts reference

Hand-written reference for the server installation scripts in `windows/` and the overlay build scripts in `scripts/`.

## Windows installer

`torbit-setup-windows-x86_64-<version>.exe` installs `orbit.exe` as a [native Windows Service](../learn/index.md#native-windows-service), creates data directories with SYSTEM/Administrators ACLs, generates an [app key](../learn/index.md#native-windows-service) if absent, validates configuration with `orbit.exe config check`, and starts the service. Built from `windows/installer/torbit.nsi` with [NSIS](https://nsis.sourceforge.io/). Requires an elevated prompt (it self-elevates via UAC when run interactively).

Running it again over an existing install upgrades in place: it keeps the install directory, data directory, config, app key, service name, and service account, and shows a summary page instead of the configuration wizard. Before replacing `orbit.exe` it saves the previous binary as `orbit.exe.previous` next to it; if `orbit.exe config check` or starting the service fails afterward, the installer restores that binary, restarts the service, and reports failure. See [Upgrade and rollback](../guides/upgrade.md).

Interactively, it walks through: directory selection (fresh installs only), a configuration wizard (`ORBIT_PUBLIC_ORIGIN`, bind address, port, trusted proxies, optional GitHub Enterprise URL, and an Outlook bridge checkbox — skipped when a config already exists), and an optional service logon account page.

##### Silent installs (`/S`)

```powershell
.\torbit-setup-windows-x86_64-0.6.0+6.exe /S [/D=<install dir>] [/CONFIG=<path>] [/ORIGIN=<url>] [/BIND=<address>] [/PORT=<port>] [/PROXIES=<cidr list>] [/GITHUBURL=<url>] [/BRIDGE] [/ACCOUNT=<account>] [/PASSWORD=<password>] [/SERVICENAME=<name>] [/NOSTART] [/ALLOWDOWNGRADE]
```

Exits non-zero on failure. `/D=<install dir>` must be the last argument, unquoted, with no trailing backslash (an NSIS requirement).

| Switch | Meaning |
| --- | --- |
| `/D=<dir>` | Install directory (fresh installs only; must be last and unquoted). |
| `/CONFIG=<path>` | Copy an existing env file in as `torbit.env` instead of rendering one from the switches below. |
| `/ORIGIN=<url>` | `ORBIT_PUBLIC_ORIGIN` (must be `https://`). |
| `/BIND=<address>` | `ORBIT_BIND` (default `127.0.0.1`). |
| `/PORT=<port>` | `ORBIT_PORT` (default `8080`). |
| `/PROXIES=<cidr list>` | `ORBIT_TRUSTED_PROXIES` (default `127.0.0.1/32`; never `0.0.0.0/0` or `::/0`). |
| `/GITHUBURL=<url>` | Optional [`ORBIT_GITHUB_URL`](config.md#orbit_github_url). |
| `/BRIDGE` | Enable the Outlook bridge device registry (sets [`ORBIT_MAIL_BRIDGE_REGISTRY_PATH`](config.md#orbit_mail_bridge_registry_path)). |
| `/ACCOUNT=<account>` / `/PASSWORD=<password>` | Windows service logon account. |
| `/SERVICENAME=<name>` | Windows service name (default `Orbit`). |
| `/NOSTART` | Register the service without starting it. |
| `/ALLOWDOWNGRADE` | Allow installing an older version than what is currently installed; otherwise a silent downgrade attempt exits non-zero. |

None of `/CONFIG`, `/ORIGIN`, `/BIND`, `/PORT`, `/PROXIES` are required on an upgrade (the existing config is kept) or when `/CONFIG` or an existing config supplies them; a fresh silent install needs either `/CONFIG` or `/ORIGIN`.

##### Uninstalling

Use "Apps & features" (it registers an Add/Remove Programs entry) or run `uninstall.exe` from the install directory directly:

```powershell
"C:\Program Files\Torbit\uninstall.exe" [/S] [/REMOVEDATA]
```

Stops and unregisters the service and removes the install directory. The data directory (database, attachments, backups, config, app key, logs) is kept unless `/REMOVEDATA` is passed or its checkbox is checked interactively.

## Overlay build scripts

### `bootstrap.ps1`

```powershell
./scripts/bootstrap.ps1 [-RepoPath <string>]
```

Clones or resets the [upstream](../learn/index.md#the-unvendored-overlay) checkout at the commit pinned in [`upstream.lock`](config.md#upstreamlock).

- `-RepoPath`: Target checkout directory (default `.work/orbit`).

### `verify.ps1`

```powershell
./scripts/verify.ps1 [-RepoPath <string>]
```

Verifies that the entire [patch series](../learn/index.md#the-unvendored-overlay) applies cumulatively using a temporary git index, leaving the working tree untouched. Fails on the first patch that does not apply cleanly.

- `-RepoPath`: Orbit checkout directory (default `.work/orbit`).

### `apply.ps1`

```powershell
./scripts/apply.ps1 [-RepoPath <string>] [-Reverse] [-SkipVerify]
```

Applies (or reverses) the [patch series](../learn/index.md#the-unvendored-overlay) in `.work/orbit`.

- `-RepoPath`: Orbit checkout directory (default `.work/orbit`).
- `-Reverse`: Unapply the series, last patch first.
- `-SkipVerify`: Skip running [`verify.ps1`](#verifyps1) first.

### `build.ps1`

```powershell
./scripts/build.ps1 [-RepoPath <string>] [-SkipWeb]
```

Builds the Orbit web frontend (`apps/web/dist`) with Bun, then compiles `orbit.exe` with Go from the patched [overlay](../learn/index.md#the-unvendored-overlay) checkout into `target/release/orbit.exe`:

```powershell
$env:CGO_ENABLED = "0"
go build -trimpath -tags webdist -ldflags "-s -w -X main.version=<orbit version>" -o target/release/orbit.exe ./server/cmd/orbit
```

The Orbit version comes from `apps/web/package.json`.

- `-RepoPath`: Orbit checkout directory (default `.work/orbit`).
- `-SkipWeb`: Skip the Bun web build (only valid if `apps/web/dist` already exists).

### `build-bridge.ps1`

```powershell
./scripts/build-bridge.ps1 [-Version <string>]
```

Compiles the [Outlook bridge](../learn/index.md#outlook-bridge) (`packages/torbit-bridge/`, Go + mygo) with `GOOS=windows GOARCH=amd64 CGO_ENABLED=0` into a single Windows executable at `packages/torbit-bridge/dist/torbit-bridge.exe`.

- `-Version`: Version shown in the build output (defaults to `VERSION`). The version embedded in the executable is `VERSION` without the overlay suffix.

### `package.ps1`

```powershell
./scripts/package.ps1 [-RepoPath <string>] [-OutputDir <string>] [-Version <string>]
```

Stages `orbit.exe`, `torbit-bridge.exe`, and docs into `artifacts/torbit-windows-x86_64-<version>.zip`, compiles the [Windows installer](#windows-installer) with `makensis` into `artifacts/torbit-setup-windows-x86_64-<version>.exe`, and writes `artifacts/SHA256SUMS` covering both for the [overlay](../learn/index.md#the-unvendored-overlay) release.

- `-RepoPath`: Orbit checkout directory (default `.work/orbit`).
- `-OutputDir`: Output directory (default `artifacts`).
- `-Version`: Release version string (defaults to `VERSION`).

Requires `makensis.exe` on `PATH` or at the default NSIS install location (`choco install nsis`).

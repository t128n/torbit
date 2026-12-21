# PowerShell scripts reference

Hand-written reference for the server installation scripts in `windows/` and the overlay build scripts in `scripts/`.

## Windows deployment scripts

### `install.ps1`

```powershell
.\install.ps1 [-Source <string>] [-InstallDir <string>] [-DataDir <string>] [-ServiceName <string>] [-EnvFile <string>] [-Account <string>] [-Password <string>] [-NoStart]
```

Installs `orbit.exe` as a [native Windows Service](../learn/index.md#native-windows-service), creates data directories with SYSTEM/Administrators ACLs, generates an [app key](../learn/index.md#native-windows-service) if absent, validates configuration with `orbit.exe config check`, and starts the service. Requires an elevated PowerShell 5.1+ prompt.

- `-Source`: Path to `orbit.exe` (default `.\orbit.exe`).
- `-InstallDir`: Target binary directory (defaults to existing `Worbit` folder on upgrades, otherwise `C:\Program Files\Torbit`).
- `-DataDir`: Target data/config/logs directory (defaults to existing `Worbit` folder on upgrades, otherwise `C:\ProgramData\Torbit`).
- `-ServiceName`: Windows service name (default `Orbit`).
- `-EnvFile`: Path to the [env file](../learn/index.md#native-windows-service) to copy into `<DataDir>\config\torbit.env`.
- `-Account` / `-Password`: Optional Windows service account credentials.
- `-NoStart`: Register the service without starting it.

### `uninstall.ps1`

```powershell
.\uninstall.ps1 [-InstallDir <string>] [-DataDir <string>] [-ServiceName <string>] [-RemoveFiles]
```

Stops and unregisters the [native Windows Service](../learn/index.md#native-windows-service). Requires an elevated PowerShell 5.1+ prompt.

- `-InstallDir`: Installed binary directory (defaults to `Worbit` if present, otherwise `C:\Program Files\Torbit`).
- `-DataDir`: Data directory (defaults to `Worbit` if present, otherwise `C:\ProgramData\Torbit`).
- `-ServiceName`: Windows service name (default `Orbit`).
- `-RemoveFiles`: Delete `-InstallDir` and `-DataDir` (database, attachments, backups, config, logs). Omitted by default so data is preserved.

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

Stages `orbit.exe`, `torbit-bridge.exe`, Windows install scripts, and docs into `artifacts/torbit-windows-x86_64-<version>.zip` and writes `artifacts/SHA256SUMS` for the [overlay](../learn/index.md#the-unvendored-overlay) release.

- `-RepoPath`: Orbit checkout directory (default `.work/orbit`).
- `-OutputDir`: Output directory (default `artifacts`).
- `-Version`: Release version string (defaults to `VERSION`).

# Configuration reference

Hand-written reference for `torbit`-specific environment variables and [`upstream.lock`](#upstreamlock). Stock Orbit settings are documented in [`windows/torbit.env.example`](../../windows/torbit.env.example).

## Server environment variables

### `ORBIT_ENV_FILE`

```dotenv
ORBIT_ENV_FILE=C:\ProgramData\Torbit\config\torbit.env
```

Path to the [env file](../learn/index.md#native-windows-service) loaded by `orbit.exe` at startup. Set automatically in the [native Windows Service](../learn/index.md#native-windows-service) launch arguments by [`install.ps1`](scripts.md#installps1); set it in your shell before running `orbit.exe` CLI commands manually.

### `ORBIT_GITHUB_URL`

```dotenv
ORBIT_GITHUB_URL=https://acme.ghe.com
```

Base URL for GitHub Enterprise Server or GitHub Enterprise Cloud with data residency. Leave unset for `github.com`. Controls [host binding](../learn/index.md#github-enterprise-host-binding) in `torbit_github_host_binding`; changing it after GitHub data exists causes startup to fail.

### `ORBIT_MAIL_BRIDGE_REGISTRY_PATH`

```dotenv
ORBIT_MAIL_BRIDGE_REGISTRY_PATH=C:\ProgramData\Torbit\config\bridge-registry.json
```

Path to the JSON [device registry](../learn/index.md#outlook-bridge) for the [Outlook bridge](../learn/index.md#outlook-bridge). When unset, bridge enrollment and delivery routes return `404`. [`install.ps1`](scripts.md#installps1) creates the parent directory with write ACLs for the service account.

## Bridge environment variables

### `TORBIT_SESSION_TOKEN`

```powershell
$env:TORBIT_SESSION_TOKEN = "<__Host-orbit_session cookie value>"
```

Non-interactive alternative to `--session-token` for [`torbit-bridge setup`](bridge-cli.md#setup) and [`revoke`](bridge-cli.md#revoke) during [Outlook bridge](../learn/index.md#outlook-bridge) enrollment.

### `TORBIT_API_TOKEN`

```powershell
$env:TORBIT_API_TOKEN = "<orbit api token>"
```

Non-interactive alternative to `--api-token` for [`torbit-bridge setup`](bridge-cli.md#setup) and [`revoke`](bridge-cli.md#revoke) during [Outlook bridge](../learn/index.md#outlook-bridge) enrollment.

## Repository files

### `upstream.lock`

```toml
[upstream]
repository = "https://github.com/coollabsio/orbit.git"
tag = "v0.5.1"
commit = "484b74f3c0e97cb18c2a30500e94279d91e223d3"
verified = "2026-12-03"
```

Pins the exact [upstream](../learn/index.md#the-unvendored-overlay) repository, release tag, and commit SHA used by [`bootstrap.ps1`](scripts.md#bootstrapps1).

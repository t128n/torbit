# Configuration reference

Hand-written reference for `torbit`-specific environment variables and [`upstream.lock`](#upstreamlock). Stock Orbit settings are documented in [`windows/torbit.env.example`](../../windows/torbit.env.example).

## Server environment variables

### `ORBIT_ENV_FILE`

```dotenv
ORBIT_ENV_FILE=C:\ProgramData\Torbit\config\torbit.env
```

Path to the [env file](../learn/index.md#native-windows-service) loaded by every `orbit.exe` command; `--env-file <path>` does the same and wins over this variable. Values in the file replace process environment variables. Save the file as UTF-8, with or without a byte order mark; `orbit.exe` refuses a file that is not valid UTF-8, such as the ANSI output of `Set-Content` in Windows PowerShell 5.1 when it holds non-ASCII characters. [`install.ps1`](scripts.md#installps1) records the path as `--env-file` in the [native Windows Service](../learn/index.md#native-windows-service) launch arguments; set the variable in your shell before running `orbit.exe` CLI commands manually.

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

### `ORBIT_LOG_FILE`

```dotenv
ORBIT_LOG_FILE=C:\ProgramData\Torbit\logs\orbit.log
```

File that `orbit.exe` appends its logs to, creating parent directories. Unset, or if the file cannot be opened, logs go to stdout. `RUST_LOG` still sets the level (a bare level, or directives for Orbit modules). Needed for the [native Windows Service](../learn/index.md#native-windows-service), which has no console.

### `HTTPS_PROXY`

```dotenv
HTTPS_PROXY=http://proxy.example.com:3128
NO_PROXY=localhost,127.0.0.1,.internal.example.com
```

Standard Go proxy variables (`HTTPS_PROXY`, `HTTP_PROXY`, `NO_PROXY`) for outbound requests, including GitHub sign-in and API calls on the [bound GitHub host](../learn/index.md#github-enterprise-host-binding). Put them in the [env file](../learn/index.md#native-windows-service) so the service sees them. Fetches of user-supplied URLs ignore the proxy by design, and the Windows system proxy settings and `ALL_PROXY` are not read.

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
tag = "v0.6.0"
commit = "0b1a26ec9ecc886559c16ead2668a55da0c6dfa9"
verified = "2026-12-08"
```

Pins the exact [upstream](../learn/index.md#the-unvendored-overlay) repository, release tag, and commit SHA used by [`bootstrap.ps1`](scripts.md#bootstrapps1).

# Bridge CLI reference

Hand-written reference for every `torbit-bridge` command in [`bridge/src/main.ts`](../../packages/torbit-bridge/src/cli.rs). For concepts, see [Outlook bridge](../learn/index.md#outlook-bridge).

## Commands

### `setup`

```text
torbit-bridge setup [--server <url>] [--workspace <id>] [--name <name>] [--session-token <token>] [--api-token <token>] [--force] [--no-task] [--interval <seconds>]
```

Guides first-time setup: verifies `msoutlook-mcp`, runs [enrollment](../learn/index.md#outlook-bridge), checks Outlook, registers the per-user [logon task](../learn/index.md#outlook-bridge), and runs [`doctor`](#doctor).

- `--server <url>`: Orbit server URL (`https://...`). Prompts interactively if omitted.
- `--workspace <id>`: Workspace ID. Prompts interactively if omitted.
- `--name <name>`: Device display name (defaults to the computer name).
- `--session-token <token>`: Orbit session cookie value (`__Host-orbit_session`). Also read from [`TORBIT_SESSION_TOKEN`](config.md#torbit_session_token).
- `--api-token <token>`: Orbit API token. Also read from [`TORBIT_API_TOKEN`](config.md#torbit_api_token).
- `--force`: Re-enroll even if this PC is already enrolled.
- `--no-task`: Skip registering the logon task.
- `--interval <seconds>`: Sweep interval passed to [`install`](#install) (seconds or duration such as `1m30s`; default `60`).

Returns exit code `0` on success, `1` on runtime or check failure, `2` on invalid flags.

### `doctor`

```text
torbit-bridge doctor
```

Checks `msoutlook-mcp`, enrollment, Windows CNG key, Orbit reachability, system clock skew, and the [logon task](../learn/index.md#outlook-bridge), printing remediation steps for any failure. Returns `0` when all checks pass and `1` when any check fails.

### `install`

```text
torbit-bridge install [--interval <seconds>] [--no-start]
```

Copies `torbit-bridge.exe` to `%LOCALAPPDATA%\Torbit\Bridge\bin\torbit-bridge.exe`, registers the per-user [logon task](../learn/index.md#outlook-bridge), ensures the `msoutlook-mcp` logon task is registered and running, and starts the bridge task.

- `--interval <seconds>`: Sweep interval (seconds or duration such as `1m30s`; default `60`).
- `--no-task` is not supported here; use `--no-start` to register the task without starting it immediately.

Fails with exit code `1` on non-Windows platforms.

### `uninstall`

```text
torbit-bridge uninstall [--purge]
```

Stops and removes the `Torbit Bridge` [logon task](../learn/index.md#outlook-bridge) and installed executable. Leaves `msoutlook-mcp` installed.

- `--purge`: Also deletes the local device key, config, and state on this PC (does not revoke the device in Orbit; use [`revoke`](#revoke) for that).

Fails with exit code `1` on non-Windows platforms.

### `upgrade`

```text
torbit-bridge upgrade [--check] [--version <version>] [--repo <owner/name>]
```

Downloads and replaces `torbit-bridge.exe` (and the installed copy) from GitHub releases for the [Outlook bridge](../learn/index.md#outlook-bridge). Never upgrades `msoutlook-mcp`.

- `--check`: Report whether a newer release exists without modifying files.
- `--version <version>`: Install a specific release tag (allows downgrades).
- `--repo <owner/name>`: GitHub repository publishing releases (default `t128n/torbit`).

Fails with exit code `1` on non-Windows platforms.

### `revoke`

```text
torbit-bridge revoke [--local-only] [--session-token <token>] [--api-token <token>]
```

Revokes this [device](../learn/index.md#outlook-bridge) in Orbit's [device registry](../learn/index.md#outlook-bridge) and deletes the local key, config, and state.

- `--local-only`: Skip the server API call and remove only local state (when the device is already revoked in Orbit).
- `--session-token <token>` / `--api-token <token>`: Orbit credentials (not required with `--local-only`).

### `status`

```text
torbit-bridge status
```

Prints the enrolled [device](../learn/index.md#outlook-bridge) ID, server URL, mailbox address, Windows CNG key status, last run timestamp, delivery counts, and [logon task](../learn/index.md#outlook-bridge) state.

### `run`

```text
torbit-bridge run [--interval <seconds>] [--background]
```

Runs the [Outlook bridge](../learn/index.md#outlook-bridge) delivery loop in the foreground (the logon task invokes this command).

- `--interval <seconds>`: Sweep interval (seconds or duration such as `1m30s`; default `60`).
- `--background`: Detach from the console window on Windows.

### `backfill`

```text
torbit-bridge backfill --since <date>
```

Delivers inbox mail received since `<date>` once and exits, using the [Outlook bridge](../learn/index.md#outlook-bridge) delivery pipeline.

- `--since <date>`: Required local date or timestamp (`YYYY-MM-DD` or `YYYY-MM-DDTHH:MM`). Fails with exit code `1` if missing or malformed.

### `start`

```text
torbit-bridge start
```

Starts the registered [logon task](../learn/index.md#outlook-bridge) immediately. Fails with exit code `1` if not on Windows or if the task is not installed.

### `stop`

```text
torbit-bridge stop
```

Stops the running [logon task](../learn/index.md#outlook-bridge) until the next Windows sign-in or [`start`](#start). Fails with exit code `1` on non-Windows platforms.

### `logs`

```text
torbit-bridge logs [--n <lines>]
```

Prints the last lines of the [Outlook bridge](../learn/index.md#outlook-bridge) log file (`%LOCALAPPDATA%\Torbit\Bridge\bridge.log`).

- `--n <lines>`: Number of trailing lines to print (default `40`).

### `version`

```text
torbit-bridge version [--short]
```

Prints the [Outlook bridge](../learn/index.md#outlook-bridge) version and platform (`--short` prints only the version string).

# Bridge CLI reference

Hand-written reference for every `torbit-bridge` command in [`packages/torbit-bridge/src/cli.rs`](../../packages/torbit-bridge/src/cli.rs). For concepts, see [Outlook bridge](../learn/index.md#outlook-bridge).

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
torbit-bridge install
```

Copies the `torbit-bridge` binary to the per-user bin directory (`%LOCALAPPDATA%\Torbit\Bridge\bin\torbit-bridge.exe` on Windows, `~/.local/share/bin/torbit-bridge` on macOS and Linux) and registers per-user auto-start for the [Outlook bridge](../learn/index.md#outlook-bridge):

- **Windows**: creates the `Torbit Bridge` logon task via Windows Task Scheduler (`schtasks.exe`).
- **macOS**: writes and loads `~/Library/LaunchAgents/dev.torbit.bridge.plist` via `launchctl`.
- **Linux**: writes `$XDG_CONFIG_HOME/autostart/torbit-bridge.desktop` (defaulting to `~/.config/autostart/torbit-bridge.desktop`).

### `uninstall`

```text
torbit-bridge uninstall
```

Removes the platform auto-start registration (deletes the `Torbit Bridge` Windows scheduled task, unloads and removes the macOS LaunchAgent plist, or deletes the Linux XDG autostart `.desktop` file) and deletes the installed [Outlook bridge](../learn/index.md#outlook-bridge) executable. Leaves `msoutlook-mcp` and local device state untouched (use [`revoke`](#revoke) to revoke the device in Orbit and delete local key, config, and state).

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

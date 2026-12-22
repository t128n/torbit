# Bridge CLI reference

Hand-written reference for every `torbit-bridge` command in [`packages/torbit-bridge/cli.go`](../../packages/torbit-bridge/cli.go). For concepts, see [Outlook bridge](../learn/index.md#outlook-bridge).

Flags take their value as `--flag value` or `--flag=value`. The bridge ignores flags it doesn't know. `help`, `-h`, and `--help` list the commands.

## Desktop app

Running `torbit-bridge` with no command, or with a first argument that isn't a command, starts the desktop app in the tray. It starts hidden, with no taskbar button (and no Dock icon on macOS). The window appears in the taskbar/Dock only while it is shown, from the tray menu or tray click or by launching `torbit-bridge` again; closing the window hides it back to the tray. **Quit** in the tray menu or the app menu stops it.

- **Status**: Outlook and Orbit state, delivery counts, enrollment, **Install** and **Uninstall**, **Start at login**, software updates, and **Unenroll**. **Sync Now** appears when the PC is enrolled and signed in to Outlook; otherwise the button is **Recheck**.
- **Diagnostics**: the [`doctor`](#doctor) checks.
- **Logs**: recent log lines.
- **Auto-sync** (on by default): sweeps every 60 seconds while the app runs, reusing one `msoutlook-mcp` process for sweeps and status checks and reconnecting if it exits.

The enrollment form treats a token starting with `orb_` as an API token and anything else as a session cookie. It replaces an existing enrollment without asking. **Unenroll** removes only local data, like [`revoke --local-only`](#revoke).

## Commands

### `setup`

```text
torbit-bridge setup [--server <url>] [--workspace <id>] [--name <name>]
                    [--session-token <token>] [--api-token <token>] [--force]
```

Runs [enrollment](../learn/index.md#outlook-bridge): creates the device key, registers it with Orbit, and writes `config.json`. It doesn't check `msoutlook-mcp` (despite what `help` says) or register auto-start; run [`doctor`](#doctor) and [`install`](#install) for those.

- `--server <url>`: Orbit server URL. Must use `https`; `http` is accepted for loopback addresses only. Prompts if omitted.
- `--workspace <id>`: Workspace ID. Prompts if omitted.
- `--name <name>`: Device display name, cut to 80 characters. Defaults to `COMPUTERNAME`, then `HOSTNAME`, then `Outlook bridge`.
- `--session-token <token>`: Orbit session cookie value (`__Host-orbit_session`). Also read from [`TORBIT_SESSION_TOKEN`](config.md#torbit_session_token). Prompts if no credential is given.
- `--api-token <token>`: Orbit API token. Also read from [`TORBIT_API_TOKEN`](config.md#torbit_api_token). Wins over a session token.
- `--force`: Enroll again. This doesn't revoke the previous device. Messages skipped with `401` or `404` are retried.

Returns `0` on success and `1` on failure, including when the PC is already enrolled and `--force` is missing.

### `doctor`

```text
torbit-bridge doctor
```

Checks the [Outlook bridge](../learn/index.md#outlook-bridge) setup and prints one `[ ok ]`, `[warn]`, or `[fail]` line per check, with a `->` hint under problems. Returns `1` if any check fails, otherwise `0`, warnings included. It doesn't check the logon task.

| Check | Fails when | Warns when |
|---|---|---|
| `msoutlook-mcp` | the server doesn't start, answers with an error, or is older than 0.3.0 | never |
| `Outlook auth` | not signed in; omitted if the server is unavailable | the token needs a refresh |
| `Bridge folder` | the folder isn't writable | never |
| `Enrollment` | not enrolled, or `config.json` is damaged | never |
| `Server URL` | the saved URL isn't allowed; the line appears only then | never |
| `Signing key` | the key file is missing or can't sign | never |
| `Orbit server` | unreachable | `/health/live` doesn't answer `200` |
| `System clock` | more than 240 seconds from the server | never; omitted without a server date |
| `Delivery` | never | items are skipped or waiting to retry |
| `Last run` | never | no sweep yet, or none for 30 minutes |

Checks after `Enrollment` don't run on a PC that isn't enrolled.

The install hint under a failed `msoutlook-mcp` check currently names a `mise` command that doesn't install 0.3.x. Follow the [quick start](../quick-starts/bridge.md#1-install-msoutlook-mcp) instead.

### `install`

```text
torbit-bridge install
```

Copies the running binary to `%LOCALAPPDATA%\Torbit\Bridge\bin\torbit-bridge.exe` (Windows) or `~/.local/share/bin/torbit-bridge` (macOS and Linux) and registers per-user auto-start of the [Outlook bridge](../learn/index.md#outlook-bridge) [desktop app](#desktop-app):

- **Windows**: creates or replaces the `Torbit Bridge` scheduled task with an at-logon trigger, using `schtasks.exe`. The task runs the binary without arguments.
- **macOS**: writes `~/Library/LaunchAgents/dev.torbit.bridge.plist` and loads it with `launchctl`.
- **Linux**: writes `$XDG_CONFIG_HOME/autostart/torbit-bridge.desktop` (default `~/.config/autostart/`).

It doesn't enroll the PC or install `msoutlook-mcp`. Returns `1` if copying or registration fails.

### `uninstall`

```text
torbit-bridge uninstall
```

Removes the auto-start registration made by [`install`](#install) and deletes the installed [Outlook bridge](../learn/index.md#outlook-bridge) binary. The enrollment, state, and key stay (use [`revoke`](#revoke) to remove them), and so does `msoutlook-mcp`.

### `upgrade`

```text
torbit-bridge upgrade [--check] [--version <version>] [--repo <owner/name>]
```

Checks GitHub releases for a newer [Outlook bridge](../learn/index.md#outlook-bridge) and, on Windows, replaces the running binary and the installed copy after verifying `SHA256SUMS.sig` against an [embedded release signing key](release-signing.md#the-bridges-embedded-trust-list), then `SHA256SUMS` itself. Restart the app afterwards. It never upgrades `msoutlook-mcp`.

- `--check`: Report only; change nothing.
- `--version <version>`: Install a specific release, such as `0.7.0+1` or `torbit-v0.7.0+1` (allows downgrades).
- `--repo <owner/name>`: GitHub repository publishing releases (default `t128n/torbit`). Changes which repository's releases are checked, but verification always uses the signing key embedded in this binary, never anything fetched from that repository.

Versions are compared without the overlay suffix. `0.6.0+2` therefore counts as the same version as an installed `0.6.0`, and `upgrade` doesn't install it: download that release's binary and run [`install`](#install) from it. Without `--check`, returns `1` on macOS and Linux.

Refuses to install a release with no `SHA256SUMS.sig`, a signature that doesn't verify, or a binary whose hash doesn't match, with a specific error for each case. Releases before `0.6.0+7` have no `SHA256SUMS.sig` and must be installed manually; see [Release checksum signing](release-signing.md).

### `revoke`

```text
torbit-bridge revoke [--local-only] [--session-token <token>] [--api-token <token>]
```

Revokes this [device](../learn/index.md#outlook-bridge) in Orbit's [device registry](../learn/index.md#outlook-bridge), then deletes the local key, `config.json`, and `state.json`. The log stays. If Orbit refuses or can't be reached, nothing local is removed.

- `--local-only`: Skip the server call and remove local data only.
- `--session-token <token>` / `--api-token <token>`: Orbit credentials, resolved as for [`setup`](#setup). Prompts for a session cookie if none is given.

### `status`

```text
torbit-bridge status
```

Prints the [device](../learn/index.md#outlook-bridge) ID, server URL, mailbox address, key provider and presence, last run, delivered, skipped, and pending counts, and version. Returns `0`, also on a PC that isn't enrolled.

### `run`

```text
torbit-bridge run [--interval <seconds>] [--once]
```

Runs [Outlook bridge](../learn/index.md#outlook-bridge) sweeps in the foreground until Ctrl+C. It keeps one `msoutlook-mcp` process; if that process dies, restart `run`.

- `--interval <seconds>`: Whole seconds between sweeps (default `60`, minimum `5`). Other formats, such as `1m30s`, fall back to `60`.
- `--once`: Sweep once and exit.

The first sweep starts at the enrollment time. Later ones start 10 minutes before the newest message of the last sweep, or before the oldest one still pending. A sweep works on up to 4 new messages at a time. Once a delivery fails temporarily, no new messages start; that message is tried 4 times, with waits of 5, 15, and 45 seconds, and messages already in flight may finish or stay pending. If it still fails, that sweep stops, and it plus every message not yet delivered stay pending for the next sweep. A permanent failure marks the message skipped. A sweep that fails outright is logged and the loop continues.

Returns `1` if the PC isn't enrolled, the key can't be read, `msoutlook-mcp` can't start, or a `--once` sweep fails.

### `backfill`

```text
torbit-bridge backfill --since <timestamp>
```

Delivers inbox mail received since `<timestamp>` once, through the [Outlook bridge](../learn/index.md#outlook-bridge) delivery pipeline. Messages already delivered or skipped aren't sent again, and the position of regular sweeps doesn't change.

- `--since <timestamp>`: Required RFC 3339 timestamp with offset, such as `2026-12-01T00:00:00Z`. A date alone is rejected.

Returns `2` if `--since` is missing or invalid and `1` if delivery fails to run.

### `logs`

```text
torbit-bridge logs [--n <lines>]
```

Prints the last lines of the [Outlook bridge](../learn/index.md#outlook-bridge) log, `bridge.log` in the [bridge folder](#files). Returns `1` if the log is empty.

- `--n <lines>`: Number of lines (default `40`).

### `version`

```text
torbit-bridge version [--short]
```

Prints the [Outlook bridge](../learn/index.md#outlook-bridge) version and platform (`--short` prints only the version). `-v` and `--version` do the same. The version has no overlay suffix such as `+1`.

## Files

The bridge folder holds everything the bridge stores about this PC. [`TORBIT_BRIDGE_HOME`](config.md#torbit_bridge_home) puts all of these in one directory instead.

| File | Windows | macOS and Linux |
|---|---|---|
| `config.json` (enrollment) | `%LOCALAPPDATA%\Torbit\Bridge` | `$XDG_CONFIG_HOME/torbit-bridge`, default `~/.config/torbit-bridge` |
| `state.json`, `bridge.log` | same folder | `$XDG_DATA_HOME/torbit-bridge`, default `~/.local/share/torbit-bridge` |
| `keys/<key name>.pkcs8.pem` | same folder | same as `state.json` |

The key file is an unencrypted PKCS#8 private key. On macOS and Linux only its owner can read it (mode `600`); on Windows it inherits the folder's permissions.

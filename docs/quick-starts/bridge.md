# Outlook bridge quick start

Enroll a Windows PC and start delivering your Outlook inbox to Orbit using the [Outlook bridge](../learn/index.md#outlook-bridge).

You need:

- the Orbit server URL and workspace ID from an administrator who has enabled [`ORBIT_MAIL_BRIDGE_REGISTRY_PATH`](../reference/config.md#orbit_mail_bridge_registry_path) on the server
- a Microsoft account with an Outlook mailbox
- Git, Node.js 20 or later, and Microsoft Edge on the PC

Desktop Outlook doesn't need to be installed or running.

## 1. Install `msoutlook-mcp`

The bridge needs [`msoutlook-mcp`](https://github.com/t128n/msoutlook-mcp) 0.3.0 or later and starts it itself over stdio. The 0.3.x releases have no downloadable binaries, so build it from source.

> Don't install the npm package named `msoutlook-mcp`: it is a different project by another author. `mise use -g github:t128n/msoutlook-mcp`, which [`doctor`](../reference/bridge-cli.md#doctor) suggests, installs the old 0.2.3 daemon, which the bridge can't use.

Clone and build into a folder whose path has no spaces:

```powershell
git clone --branch v0.3.1 --depth 1 `
  https://github.com/t128n/msoutlook-mcp C:\Tools\msoutlook-mcp
Set-Location C:\Tools\msoutlook-mcp
npm ci
npm run build
```

`msoutlook-mcp` 0.3.x doesn't create its `config.json`, and the bridge's health check fails without one. Create an empty configuration, which keeps every default, including sending turned off:

```powershell
$dir = "$env:LOCALAPPDATA\msoutlook-mcp"
New-Item -ItemType Directory -Force $dir | Out-Null
if (-not (Test-Path "$dir\config.json")) {
  Set-Content "$dir\config.json" "{}" -Encoding ascii
}
```

Tell the bridge how to start the server, using [`MSOUTLOOK_MCP_BIN`](../reference/config.md#msoutlook_mcp_bin) and [`MSOUTLOOK_MCP_ARGS`](../reference/config.md#msoutlook_mcp_args) as user environment variables:

```powershell
$entry = "C:\Tools\msoutlook-mcp\dist\index.js"
[Environment]::SetEnvironmentVariable("MSOUTLOOK_MCP_BIN", "node", "User")
[Environment]::SetEnvironmentVariable("MSOUTLOOK_MCP_ARGS", $entry, "User")
```

Sign in to Microsoft in the browser window that opens. This is the same as `msoutlook login` in the bridge's messages:

```powershell
node C:\Tools\msoutlook-mcp\dist\cli.js login
```

Close PowerShell and open a new window so that it sees the two variables.

## 2. Copy your Orbit session cookie

Sign in to Orbit in a browser and copy the value of the `__Host-orbit_session` cookie. To use an Orbit API token instead, set [`TORBIT_API_TOKEN`](../reference/config.md#torbit_api_token) before the next step; the interactive prompt accepts only a session cookie.

## 3. Run `torbit-bridge setup`

Open PowerShell in the `bridge\` folder of the release zip. Enroll the PC with [`setup`](../reference/bridge-cli.md#setup), copy the bridge into place and register its [logon task](../learn/index.md#outlook-bridge) with [`install`](../reference/bridge-cli.md#install), then check the result with [`doctor`](../reference/bridge-cli.md#doctor):

```powershell
.\torbit-bridge.exe setup
.\torbit-bridge.exe install
.\torbit-bridge.exe doctor
```

`setup` only enrolls, so run all three. Before the first sweep, a working PC shows `ok` for every check except `Last run`:

```text
[ ok ] msoutlook-mcp    v0.3.1 (stdio MCP)
[ ok ] Outlook auth     Authenticated
[ ok ] Bridge folder    C:\Users\jane\AppData\Local\Torbit\Bridge
[ ok ] Enrollment       device <device id> delivers to <address>
[ ok ] Signing key      file-p256, signs and verifies
[ ok ] Orbit server     https://orbit.example.com is reachable
[ ok ] System clock     skew 0s
[ ok ] Delivery         no items waiting; 0 delivered
[warn] Last run         never
       -> Start the bridge: torbit-bridge run
```

## 4. Start delivering

The logon task starts the [desktop app](../reference/bridge-cli.md#desktop-app) in the tray the next time you sign in to Windows. To start it now:

```powershell
& "$env:LOCALAPPDATA\Torbit\Bridge\bin\torbit-bridge.exe"
```

It starts hidden, with no taskbar button. Open the window from the tray icon (or run the command again). With **Auto-sync** on, the app sweeps every 60 seconds; **Sync Now** sweeps at once. The first sweep delivers mail received since enrollment. For older mail, use [`backfill`](../reference/bridge-cli.md#backfill).

Closing the window hides it back to the tray and removes it from the taskbar. While it runs, don't also start [`torbit-bridge run`](../reference/bridge-cli.md#run): nothing stops the two from writing the same delivery state.

## Troubleshooting

Start with [`doctor`](../reference/bridge-cli.md#doctor). In this section, `torbit-bridge` stands for the installed binary from [step 4](#4-start-delivering). Automatic sweeps in the desktop app don't record their errors: to see why nothing arrives, quit the app and run `torbit-bridge run --once`.

| What you see | What to do |
|---|---|
| `could not start ...` | Check `MSOUTLOOK_MCP_BIN` and that Node.js is on `PATH`, then open a new window |
| `no config at ...config.json` | Create `config.json` as in [step 1](#1-install-msoutlook-mcp) |
| `msoutlook-mcp exited without answering` | Check the path in `MSOUTLOOK_MCP_ARGS`. Run `node` with that path to see the error, which the bridge discards |
| `msoutlook-mcp` older than required | The bridge is starting an old install; repeat [step 1](#1-install-msoutlook-mcp) |
| `Outlook auth` fails, or a message asks you to run `msoutlook login` | Run the sign-in command from [step 1](#1-install-msoutlook-mcp) again |
| `Signing key ... missing` | Run `torbit-bridge setup --force` |
| `Orbit answered 404` during `setup` | Check the workspace ID, and ask the administrator whether the bridge is enabled |
| `Skipped` grows and the log shows `Permanent (401)` or `(404)` | The device is revoked or unknown; run `torbit-bridge setup --force`, which retries those messages |
| The log shows `Permanent (413` | The message is over 2 MiB, or `msoutlook-mcp` couldn't return an attachment; the bridge doesn't send it |

[`torbit-bridge logs`](../reference/bridge-cli.md#logs) prints the log.
